package ptyhost

import (
	"strconv"
	"strings"
)

// sgrPen is the graphic rendition in effect, kept as state rather than as a
// growing list of codes: a program that only switches attributes off (22, 27,
// 39, 49, …) and never sends a full reset — as TUIs such as Claude Code do —
// must not accumulate codes, and an RGB component must never be read as an
// attribute of its own.
type sgrPen struct {
	attrs   uint32 // bit n set: attribute code n (1..9, 21, 53) is on
	ulStyle string // underline with a style subparameter, e.g. "4:3"
	fg      string // canonical color: "31", "91", "38;5;n" or "38;2;r;g;b"
	bg      string
	ul      string // underline color: "58;5;n" or "58;2;r;g;b"
}

var sgrAttrCodes = [...]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 21, 53}

func (p *sgrPen) set(code int)   { p.attrs |= 1 << code }
func (p *sgrPen) clear(code int) { p.attrs &^= 1 << code }

// appendTo appends the canonical parameter list that selects p.
func (p *sgrPen) appendTo(dst []byte) []byte {
	start := len(dst)
	sep := func() {
		if len(dst) > start {
			dst = append(dst, ';')
		}
	}
	for _, code := range sgrAttrCodes {
		if p.attrs&(1<<code) == 0 {
			continue
		}
		sep()
		if code == 4 && p.ulStyle != "" {
			dst = append(dst, p.ulStyle...)
			continue
		}
		dst = strconv.AppendInt(dst, int64(code), 10)
	}
	for _, color := range [...]string{p.fg, p.bg, p.ul} {
		if color != "" {
			sep()
			dst = append(dst, color...)
		}
	}
	return dst
}

// sgrStep is an SGR parameter list applied to an interned style. Programs
// repeat a small set of these, so the style each leads to is remembered.
type sgrStep struct {
	from   uint32
	params string
}

const (
	maxSGRSteps      = 4096
	maxSGRStepParams = 64
)

// applySGR folds one SGR parameter list into the current pen.
func (v *vtState) applySGR(params []byte) {
	if id, ok := v.sgrSteps[sgrStep{v.curSGRID, string(params)}]; ok {
		v.curSGRID = id
		v.curSGR = v.sgrString(id)
		return
	}
	step := sgrStep{v.curSGRID, string(params)}
	pen := parseSGRPen(v.curSGR)
	pen.apply(step.params)
	var buf [96]byte
	canonical := pen.appendTo(buf[:0])
	id, ok := v.sgrIndex[string(canonical)]
	switch {
	case len(canonical) == 0:
		id = 0
	case !ok:
		id = v.internSGRLocked(string(canonical))
	}
	v.curSGRID = id
	v.curSGR = v.sgrString(id)
	if v.sgrSteps == nil {
		// Interning may have renumbered the styles; this step is not kept then.
		v.sgrSteps = make(map[sgrStep]uint32)
		return
	}
	if len(params) <= maxSGRStepParams {
		if len(v.sgrSteps) >= maxSGRSteps {
			clear(v.sgrSteps)
		}
		v.sgrSteps[step] = v.curSGRID
	}
}

func parseSGRPen(canonical string) sgrPen {
	var pen sgrPen
	if canonical != "" {
		pen.apply(canonical)
	}
	return pen
}

func (p *sgrPen) apply(params string) {
	if params == "" {
		*p = sgrPen{}
		return
	}
	for more := true; more; {
		tail := params
		var part string
		part, params, more = strings.Cut(params, ";")
		if strings.IndexByte(part, ':') >= 0 {
			p.applyColon(part)
			continue
		}
		code, err := strconv.Atoi(part)
		if part == "" {
			code, err = 0, nil
		}
		if err != nil {
			continue
		}
		switch {
		case code == 0:
			*p = sgrPen{}
		case code == 4:
			p.set(4)
			p.ulStyle = ""
		case code >= 1 && code <= 9, code == 21, code == 53:
			p.set(code)
		case code == 22:
			p.clear(1)
			p.clear(2)
		case code == 23:
			p.clear(3)
		case code == 24:
			p.clear(4)
			p.clear(21)
			p.ulStyle = ""
		case code == 25:
			p.clear(5)
			p.clear(6)
		case code == 27:
			p.clear(7)
		case code == 28:
			p.clear(8)
		case code == 29:
			p.clear(9)
		case code == 55:
			p.clear(53)
		case code >= 30 && code <= 37, code >= 90 && code <= 97:
			p.fg = part
		case code == 39:
			p.fg = ""
		case code >= 40 && code <= 47, code >= 100 && code <= 107:
			p.bg = part
		case code == 49:
			p.bg = ""
		case code == 59:
			p.ul = ""
		case code == 38 || code == 48 || code == 58:
			// Only the parameters a color can take are looked at.
			var args [4]string
			n := 0
			for rest, ok := params, more; ok && n < len(args); n++ {
				args[n], rest, ok = strings.Cut(rest, ";")
			}
			used, ok := extendedColor(args[:n])
			size := len(part)
			for _, arg := range args[:used] {
				size += len(";") + len(arg)
				_, params, more = strings.Cut(params, ";")
			}
			if !ok {
				continue
			}
			color := tail[:size]
			if len(part) != len("38") { // leading zeros
				color = strconv.Itoa(code) + tail[len(part):size]
			}
			p.setColor(code, color)
		}
	}
}

// extendedColor checks the "5;n" or "2;r;g;b" parameters of 38/48/58 and
// returns how many of them it consumed. A malformed tail consumes what it names
// so its numbers are never taken for attributes.
func extendedColor(args []string) (used int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "5":
		used = 2
	case "2":
		used = 4
	default:
		return 1, false
	}
	if len(args) < used {
		return len(args), false
	}
	for _, component := range args[1:used] {
		if !isColorComponent(component) {
			return used, false
		}
	}
	return used, true
}

// applyColon handles ITU T.416 subparameters: "38:2::r:g:b", "38:2:r:g:b",
// "38:5:n" and underline styles such as "4:3".
func (p *sgrPen) applyColon(part string) {
	sub := strings.Split(part, ":")
	code, err := strconv.Atoi(sub[0])
	if err != nil {
		return
	}
	switch code {
	case 4:
		if len(sub) > 1 && sub[1] == "0" {
			p.clear(4)
			p.ulStyle = ""
			return
		}
		p.set(4)
		p.ulStyle = ""
		if len(sub) > 1 && isColorComponent(sub[1]) && sub[1] != "1" {
			p.ulStyle = "4:" + sub[1]
		}
	case 38, 48, 58:
		args := sub[1:]
		if len(args) >= 5 && args[0] == "2" {
			args = append([]string{"2"}, args[2:5]...) // drop the color-space id
		}
		if used, ok := extendedColor(args); ok {
			p.setColor(code, strconv.Itoa(code)+";"+strings.Join(args[:used], ";"))
		}
	}
}

func (p *sgrPen) setColor(code int, color string) {
	switch code {
	case 38:
		p.fg = color
	case 48:
		p.bg = color
	case 58:
		p.ul = color
	}
}

func isColorComponent(s string) bool {
	n, err := strconv.Atoi(s)
	return err == nil && n >= 0 && n <= 255
}
