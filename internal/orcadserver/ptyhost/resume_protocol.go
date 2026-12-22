package ptyhost

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	resumeOSCOpen  = "\x1b]7577;"
	resumeC1Open   = "\x9d7577;" // Strip this spelling too, but never authenticate it.
	resumeOSCLimit = 8192        // Full sequence, including opener and terminator.
	resumeArgLimit = 64
	resumeTimeSkew = 60 // seconds
)

type resumeReport struct {
	pid   int
	stamp int64
	argv  []string
	cwd   string
	clear bool
}

// parseResumeReport distinguishes an untrusted report (false) from an
// authenticated report whose fields are unusable (true with no argv or clear).
// Only the latter identifies an owner whose previous command must be discarded.
func parseResumeReport(body, token string, now int64) (resumeReport, bool) {
	const macKey = ":mac="
	i := len(body) - len(macKey) - sha256.Size*2
	if token == "" || i < 0 || len(body)+len(resumeOSCOpen)+1 > resumeOSCLimit || body[i:i+len(macKey)] != macKey {
		return resumeReport{}, false
	}
	fields := body[:i]
	hash := sha256.New()
	_, _ = hash.Write([]byte(fields))
	_, _ = hash.Write([]byte(":"))
	_, _ = hash.Write([]byte(token))
	var digest [sha256.Size]byte
	var expected [sha256.Size * 2]byte
	hex.Encode(expected[:], hash.Sum(digest[:0]))
	if subtle.ConstantTimeCompare([]byte(body[i+len(macKey):]), expected[:]) != 1 {
		return resumeReport{}, false
	}

	var pidText, timeText string
	var havePID, haveTime bool
	for pair := range strings.SplitSeq(fields, ":") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			continue
		}
		switch key {
		case "pid":
			if havePID && pidText != value {
				return resumeReport{}, false
			}
			pidText, havePID = value, true
		case "time":
			if haveTime && timeText != value {
				return resumeReport{}, false
			}
			timeText, haveTime = value, true
		}
	}
	stamp, ok := resumeNumber(timeText, 64)
	if !ok || now < 0 || max(now, stamp)-min(now, stamp) > resumeTimeSkew {
		return resumeReport{}, false
	}
	pid, ok := resumeNumber(pidText, 32) // pid_t is signed on the supported hosts.
	if !ok {
		return resumeReport{}, false
	}
	authenticated := resumeReport{pid: int(pid), stamp: stamp}
	report := authenticated
	if !report.parseFields(fields) {
		return authenticated, true
	}
	return report, true
}

func resumeNumber(text string, bits int) (int64, bool) {
	if len(text) == 0 || text[0] < '1' || text[0] > '9' {
		return 0, false
	}
	n, err := strconv.ParseInt(text, 10, bits)
	return n, err == nil
}

func (r *resumeReport) parseFields(fields string) bool {
	seen := map[string]struct{}{"mac": {}}
	for pair := range strings.SplitSeq(fields, ":") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok || key == "" || !validResumePair(key, value) {
			return false
		}
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = struct{}{}
		switch key {
		case "argv":
			n := 1 + strings.Count(value, ",")
			if n > resumeArgLimit {
				return false
			}
			r.argv = make([]string, 0, n)
			for arg := range strings.SplitSeq(value, ",") {
				decoded, ok := decodeResumeText(arg)
				if !ok || (len(r.argv) == 0 && !validResumeCommand(decoded)) {
					return false
				}
				r.argv = append(r.argv, decoded)
			}
		case "cwd":
			dir, ok := decodeResumeText(value)
			if !ok || !strings.HasPrefix(dir, "/") {
				return false
			}
			r.cwd = dir
		case "clear":
			if value != "1" {
				return false
			}
			r.clear = true
		case "need":
			for required := range strings.SplitSeq(value, ",") {
				switch required {
				case "pid", "time", "mac", "argv", "cwd", "clear", "need":
				default:
					return false
				}
			}
		}
	}
	return r.clear != (r.argv != nil)
}

func validResumePair(key, value string) bool {
	for i := range len(key) {
		if key[i] < 'a' || key[i] > 'z' {
			return false
		}
	}
	for i := range len(value) {
		b := value[i]
		if !resumeASCIILetter(b) && !(b >= '0' && b <= '9') && strings.IndexByte("_.,+/=-", b) < 0 {
			return false
		}
	}
	return true
}

func resumeASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func decodeResumeText(text string) (string, bool) {
	encoding := base64.RawStdEncoding
	if strings.HasSuffix(text, "=") {
		encoding = base64.StdEncoding
	}
	// The already-validated wire alphabet excludes CR/LF, which DecodeString
	// would otherwise skip. Strict requires zero trailing bits.
	decoded, err := encoding.Strict().DecodeString(text)
	if err != nil || !utf8.Valid(decoded) {
		return "", false
	}
	value := string(decoded)
	for _, r := range value {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return value, true
}

func validResumeCommand(command string) bool {
	// Resume is supported on POSIX hosts. An absolute path is used as-is.
	if strings.HasPrefix(command, "/") {
		return true
	}
	return command != "" && command != "." && command != ".." && command[0] != '-' &&
		!strings.ContainsAny(command, `/\`) && !(len(command) >= 2 && command[1] == ':' && resumeASCIILetter(command[0]))
}

// resumeOSCStream filters private OSC frames before bytes reach VT replay or
// the public PTY stream. Its lexical context is deliberately independent of
// the VT emulator's recovery (which can drop malformed/long escape prefixes).
// Recovery must not promote an opener embedded in a control string to ground.
// Only a complete 7-bit frame that starts at ground and consists of live bytes
// is eligible for authentication.
type resumeOSCStream struct {
	context        resumeVTContext
	utfLeft        uint8
	utfMin, utfMax byte
	prefix         int
	c1Open         bool
	eligible       bool
	retainEnd      bool
	escaped        bool
	body           []byte
}

func (s *resumeOSCStream) filter(chunk []byte, report func(string)) []byte {
	var out []byte
	keep, prefixStart := 0, -s.prefix
	if report == nil {
		// Replay can affect display context but can never supply any bytes of
		// an authenticated report, even if the remainder arrives live.
		s.eligible = false
	}
	open := resumeOSCOpen
	if s.c1Open {
		open = resumeC1Open
	}
	for i := 0; i < len(chunk); i++ {
		before := s.context
		if before == resumeGround && s.prefix == 0 && s.utfLeft == 0 {
			if i += groundRun(chunk[i:]); i == len(chunk) {
				break
			}
		}
		b := chunk[i]
		c1 := s.isC1(b)
		s.context.advance(b, c1)
		if s.prefix == len(open) {
			keep = i + 1
			st := s.escaped && b == '\\'
			if st || b == 0x07 || b == 0x18 || b == 0x1a || c1 && b == 0x9c {
				bel := b == 0x07 && !s.escaped
				if s.eligible && (bel || st && len(s.body)+len(open)+2 <= resumeOSCLimit) {
					report(string(s.body))
				}
				if s.retainEnd {
					// The surrounding public control string still needs its end.
					if st {
						out = appendResumeOutput(out, []byte("\x1b\\"))
					} else {
						out = appendResumeOutput(out, chunk[i:i+1])
					}
				}
				s.prefix = 0
				s.escaped = false
				s.body = s.body[:0]
			} else {
				if s.escaped {
					s.eligible = false // An interrupt cannot restart a private frame.
				}
				s.escaped = b == 0x1b && !s.escaped
				if s.eligible && !s.escaped {
					if len(s.body) == resumeOSCLimit-len(open)-1 {
						s.eligible = false
					} else {
						s.body = append(s.body, b)
					}
				}
			}
			continue
		}
		if s.prefix > 0 {
			if b == open[s.prefix] {
				s.prefix++
				if s.prefix == len(open) {
					out = appendResumeOutput(out, chunk[keep:max(keep, prefixStart)])
					keep = i + 1
				}
				continue
			}
			if prefixStart < 0 {
				// A potential opener held back in an earlier chunk was ordinary
				// output after all. Return those bytes before the current chunk.
				out = appendResumeOutput(out, []byte(open[:-prefixStart]))
			}
			s.prefix = 0
		}
		if b == 0x1b || c1 && b == 0x9d {
			s.c1Open = b == 0x9d
			open = resumeOSCOpen
			if s.c1Open {
				open = resumeC1Open
			}
			prefixStart, s.prefix = i, 1
			s.eligible = report != nil && !s.c1Open && before == resumeGround
			s.retainEnd = before.isString()
		}
	}
	end := len(chunk)
	if s.prefix > 0 {
		end = max(keep, prefixStart)
	}
	return appendResumeOutput(out, chunk[keep:end])
}

// groundRun is the length of the prefix of data that, read at ground, ends at
// ground and cannot open a private frame: text and whole CSI sequences.
func groundRun(data []byte) int {
	i := 0
	for i < len(data) {
		switch b := data[i]; {
		case b == 0x1b:
			n := completeCSI(data[i:])
			if n == 0 {
				return i
			}
			i += n
		case b < utf8.RuneSelf:
			i++
			for len(data)-i >= 8 && plainASCII(binary.LittleEndian.Uint64(data[i:])) {
				i += 8
			}
		default:
			r, n := utf8.DecodeRune(data[i:])
			if r == utf8.RuneError && n <= 1 {
				return i
			}
			i += n
		}
	}
	return i
}

// plainASCII reports whether all eight bytes are ASCII and none is ESC. A
// borrow can only make it say no for eight bytes that do hold an ESC.
func plainASCII(x uint64) bool {
	const ones, highs = 0x0101010101010101, 0x8080808080808080
	esc := x ^ 0x1b*ones
	return (x|(esc-ones)&^esc)&highs == 0
}

// Keep the common single-segment output zero-copy and never append into chunk.
func appendResumeOutput(out, more []byte) []byte {
	if len(out) == 0 {
		return more[:len(more):len(more)]
	}
	return append(out, more...)
}

// A C1 byte used as a continuation of UTF-8 is not a VT control.
func (s *resumeOSCStream) isC1(b byte) bool {
	if b < utf8.RuneSelf {
		s.utfLeft = 0
		return false
	}
	if s.utfLeft > 0 && b >= s.utfMin && b <= s.utfMax {
		s.utfLeft--
		s.utfMin, s.utfMax = 0x80, 0xbf
		return false
	}
	s.utfLeft, s.utfMin, s.utfMax = 0, 0x80, 0xbf
	switch {
	case b >= 0xc2 && b <= 0xdf:
		s.utfLeft = 1
	case b >= 0xe0 && b <= 0xef:
		s.utfLeft = 2
		if b == 0xe0 {
			s.utfMin = 0xa0
		} else if b == 0xed {
			s.utfMax = 0x9f
		}
	case b >= 0xf0 && b <= 0xf4:
		s.utfLeft = 3
		if b == 0xf0 {
			s.utfMin = 0x90
		} else if b == 0xf4 {
			s.utfMax = 0x8f
		}
	}
	return b <= 0x9f
}

type resumeVTContext uint8

const (
	resumeGround resumeVTContext = iota
	resumeEscape
	resumeIntermediate
	resumeCSI
	resumeOSC
	resumeOSCEscape
	resumeString
	resumeStringEscape
)

func (c resumeVTContext) isString() bool {
	return c >= resumeOSC
}

func (c *resumeVTContext) advance(b byte, c1 bool) {
	if b == 0x18 || b == 0x1a {
		*c = resumeGround
		return
	}
	if c.isString() {
		osc := *c == resumeOSC || *c == resumeOSCEscape
		switch {
		case c1 && b == 0x9c, b == '\\' && (*c == resumeOSCEscape || *c == resumeStringEscape), b == 0x07 && osc:
			*c = resumeGround
		case b == 0x1b && osc:
			if *c == resumeOSCEscape {
				*c = resumeOSC
				return
			}
			*c = resumeOSCEscape
		case b == 0x1b:
			if *c == resumeStringEscape {
				*c = resumeString
				return
			}
			*c = resumeStringEscape
		case osc:
			*c = resumeOSC
		default:
			*c = resumeString
		}
		return
	}
	if c1 {
		switch b {
		case 0x90, 0x98, 0x9e, 0x9f: // DCS, SOS, PM, APC
			*c = resumeString
		case 0x9b:
			*c = resumeCSI
		case 0x9d:
			*c = resumeOSC
		case 0x9c:
			*c = resumeGround
		}
		return
	}
	if b == 0x1b {
		*c = resumeEscape
		return
	}
	switch *c {
	case resumeEscape:
		switch {
		case b == ']':
			*c = resumeOSC
		case b == 'P' || b == 'X' || b == '^' || b == '_':
			*c = resumeString
		case b == '[':
			*c = resumeCSI
		case b >= 0x20 && b <= 0x2f:
			*c = resumeIntermediate
		case b >= 0x30 && b <= 0x7e:
			*c = resumeGround
		}
	case resumeIntermediate:
		if b >= 0x30 && b <= 0x7e {
			*c = resumeGround
		}
	case resumeCSI:
		if b >= 0x40 && b <= 0x7e {
			*c = resumeGround
		}
	}
}
