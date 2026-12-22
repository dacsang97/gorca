package ptyhost

import (
	"bytes"
	"context"
	"time"
)

type terminalQueryKind uint8

const (
	queryDA1 terminalQueryKind = iota + 1
	queryKittyFlags
	queryDSRStatus
	queryOSCColor
)

type pendingTerminalQuery struct {
	kind        terminalQueryKind
	askerFg     int32
	askerExited bool
	recordedAt  time.Time
}

type queryReplyToken struct {
	kind terminalQueryKind
	raw  []byte
}

const (
	// A short-lived program can exit right after emitting a query. Let the
	// foreground settle before answering so its reply never reaches the shell.
	terminalQueryAskerGrace = 20 * time.Millisecond
	// Leaving the alternate screen or resetting the Kitty stack starts a
	// teardown; queries that follow belong to the exiting program.
	terminalTeardownWindow = 500 * time.Millisecond
	terminalQueryTTL       = 10 * time.Second
	maxPendingQueries      = 64
	maxQueryScanTail       = 64
)

// isKittyKeyInput reports whether data is one or more Kitty keyboard protocol
// key events (CSI code[:alt][;mods[:event]][;text]u), not a query reply.
func isKittyKeyInput(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	tokens := 0
	for i := 0; i < len(data); {
		if data[i] != 0x1b || i+1 >= len(data) || data[i+1] != '[' {
			return false
		}
		j := i + 2
		if j >= len(data) || data[j] < '0' || data[j] > '9' {
			return false
		}
		for j < len(data) && data[j] != 'u' {
			c := data[j]
			if (c < '0' || c > '9') && c != ';' && c != ':' {
				return false
			}
			j++
		}
		if j >= len(data) {
			return false
		}
		tokens++
		i = j + 1
	}
	return tokens > 0
}

// scanTerminalQueries returns viewer-answered queries that end in data and the
// bounded incomplete tail to resume with the next PTY read.
func scanTerminalQueries(data, tail []byte) (queries []terminalQueryKind, nextTail []byte) {
	buf := data
	if len(tail) > 0 {
		buf = make([]byte, 0, len(tail)+len(data))
		buf = append(buf, tail...)
		buf = append(buf, data...)
	}
	for i := 0; i < len(buf); {
		if buf[i] != 0x1b {
			i++
			continue
		}
		start := i
		if i+1 >= len(buf) {
			nextTail = append([]byte(nil), buf[start:]...)
			return queries, nextTail
		}
		switch buf[i+1] {
		case '[':
			j := i + 2
			for j < len(buf) && !csiFinishedOrCancelled(buf[j]) {
				j++
			}
			if j >= len(buf) {
				if len(buf)-start <= maxQueryScanTail {
					nextTail = append([]byte(nil), buf[start:]...)
				}
				return queries, nextTail
			}
			if buf[j] >= 0x40 && buf[j] <= 0x7e {
				if kind, ok := classifyTerminalQueryCSI(buf[i+2:j], buf[j]); ok {
					queries = append(queries, kind)
				}
			}
			if buf[j] == 0x1b {
				i = j
			} else {
				i = j + 1
			}
		case ']':
			j := i + 2
			terminated := false
			bodyEnd := -1
			for j < len(buf) {
				if buf[j] == 0x07 {
					bodyEnd, j, terminated = j, j+1, true
					break
				}
				if buf[j] == 0x1b {
					if j+1 >= len(buf) {
						if len(buf)-start <= maxQueryScanTail {
							nextTail = append([]byte(nil), buf[start:]...)
						}
						return queries, nextTail
					}
					if buf[j+1] == '\\' {
						bodyEnd, j, terminated = j, j+2, true
					}
					break
				}
				j++
			}
			if terminated {
				body := buf[i+2 : bodyEnd]
				if bytes.Equal(body, []byte("10;?")) || bytes.Equal(body, []byte("11;?")) {
					queries = append(queries, queryOSCColor)
				}
				i = j
				continue
			}
			if j < len(buf) && buf[j] == 0x1b {
				// ESC aborted the OSC and starts a new escape sequence.
				i = j
				continue
			}
			if len(buf)-start <= maxQueryScanTail {
				nextTail = append([]byte(nil), buf[start:]...)
			}
			return queries, nextTail
		default:
			i += 2
		}
	}
	return queries, nil
}

func classifyTerminalQueryCSI(params []byte, final byte) (terminalQueryKind, bool) {
	switch final {
	case 'c':
		if len(params) == 0 || bytes.Equal(params, []byte("0")) {
			return queryDA1, true
		}
	case 'u':
		if bytes.Equal(params, []byte("?")) {
			return queryKittyFlags, true
		}
	case 'n':
		if bytes.Equal(params, []byte("5")) {
			return queryDSRStatus, true
		}
	}
	return 0, false
}

// splitQueryReplyTokens splits data when it consists solely of complete
// terminal query replies. Ordinary typing and mixed payloads return false.
func splitQueryReplyTokens(data []byte) ([]queryReplyToken, bool) {
	var tokens []queryReplyToken
	for i := 0; i < len(data); {
		if data[i] != 0x1b || i+1 >= len(data) {
			return nil, false
		}
		switch data[i+1] {
		case '[':
			j := i + 2
			for j < len(data) && !csiFinishedOrCancelled(data[j]) {
				j++
			}
			if j >= len(data) || data[j] < 0x40 || data[j] > 0x7e {
				return nil, false
			}
			kind, ok := classifyTerminalReplyCSI(data[i+2:j], data[j])
			if !ok {
				return nil, false
			}
			tokens = append(tokens, queryReplyToken{kind: kind, raw: data[i : j+1]})
			i = j + 1
		case ']':
			j := i + 2
			end, bodyEnd := -1, -1
			for j < len(data) {
				if data[j] == 0x07 {
					end, bodyEnd = j+1, j
					break
				}
				if data[j] == 0x1b && j+1 < len(data) && data[j+1] == '\\' {
					end, bodyEnd = j+2, j
					break
				}
				j++
			}
			if end < 0 {
				return nil, false
			}
			body := data[i+2 : bodyEnd]
			if !bytes.HasPrefix(body, []byte("10;")) && !bytes.HasPrefix(body, []byte("11;")) {
				return nil, false
			}
			tokens = append(tokens, queryReplyToken{kind: queryOSCColor, raw: data[i:end]})
			i = end
		default:
			return nil, false
		}
	}
	return tokens, len(tokens) > 0
}

func classifyTerminalReplyCSI(params []byte, final byte) (terminalQueryKind, bool) {
	switch final {
	case 'c':
		if len(params) > 1 && params[0] == '?' && allDigitsOrSemicolons(params[1:]) {
			return queryDA1, true
		}
	case 'u':
		if len(params) > 1 && params[0] == '?' && allDigitsOrSemicolons(params[1:]) && !bytes.ContainsRune(params[1:], ';') {
			return queryKittyFlags, true
		}
	case 'n':
		if bytes.Equal(params, []byte("0")) {
			return queryDSRStatus, true
		}
	}
	return 0, false
}

func allDigitsOrSemicolons(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		if (c < '0' || c > '9') && c != ';' {
			return false
		}
	}
	return true
}

func (s *workerSession) recordPTYQueries(data []byte, askerFg int32, askerExited bool) {
	s.mu.Lock()
	queries, tail := scanTerminalQueries(data, s.queryTail)
	s.queryTail = tail
	if len(queries) == 0 {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	s.prunePendingQueriesLocked(now)
	for _, kind := range queries {
		s.pendingQueries = append(s.pendingQueries, pendingTerminalQuery{
			kind:        kind,
			askerFg:     askerFg,
			askerExited: askerExited,
			recordedAt:  now,
		})
	}
	if n := len(s.pendingQueries); n > maxPendingQueries {
		s.pendingQueries = s.pendingQueries[n-maxPendingQueries:]
	}
	s.mu.Unlock()
}

func (s *workerSession) takePendingQuery(kind terminalQueryKind, now time.Time) (pendingTerminalQuery, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunePendingQueriesLocked(now)
	for i, q := range s.pendingQueries {
		if q.kind == kind {
			s.pendingQueries = append(s.pendingQueries[:i], s.pendingQueries[i+1:]...)
			return q, true
		}
	}
	return pendingTerminalQuery{}, false
}

func (s *workerSession) prunePendingQueriesLocked(now time.Time) {
	keep := s.pendingQueries[:0]
	for _, q := range s.pendingQueries {
		if now.Sub(q.recordedAt) <= terminalQueryTTL {
			keep = append(keep, q)
		}
	}
	s.pendingQueries = keep
}

// writeTerminalInput forwards client input, dropping synthetic sequences that
// belong to a program that has already handed the PTY back to the shell.
func (w *daemonWorker) writeTerminalInput(sess *workerSession, data string) error {
	raw := []byte(data)
	if len(raw) == 0 {
		return nil
	}
	// A viewer can still have the exited program's Kitty keyboard mode cached
	// between its exit output and the client rendering it. Forwarding those
	// events would paint them on, and type them into, the shell prompt.
	if isKittyKeyInput(raw) && sess.vt != nil && sess.vt.kittyKeyboardFlags() == 0 {
		return nil
	}
	tokens, allReplies := splitQueryReplyTokens(raw)
	if !allReplies {
		return w.bridge.Write(sess.ptyID, raw)
	}
	type plannedReply struct {
		token   queryReplyToken
		askerFg int32
		drop    bool
		gated   bool
	}
	planned := make([]plannedReply, 0, len(tokens))
	needGrace := false
	now := time.Now()
	for _, tok := range tokens {
		entry, found := sess.takePendingQuery(tok.kind, now)
		if !found {
			planned = append(planned, plannedReply{token: tok})
			continue
		}
		if entry.askerExited {
			planned = append(planned, plannedReply{token: tok, drop: true})
			continue
		}
		if entry.askerFg > 0 {
			planned = append(planned, plannedReply{token: tok, askerFg: entry.askerFg, gated: true})
			needGrace = true
		} else {
			planned = append(planned, plannedReply{token: tok})
		}
	}
	if needGrace {
		time.Sleep(terminalQueryAskerGrace)
	}
	for _, p := range planned {
		switch {
		case p.drop:
			continue
		case p.gated:
			if !w.terminalAskerPresent(sess, p.askerFg) {
				continue
			}
			if err := w.bridge.WriteFenced(sess.ptyID, p.askerFg, p.token.raw); err != nil {
				return err
			}
		default:
			if err := w.bridge.Write(sess.ptyID, p.token.raw); err != nil {
				return err
			}
		}
	}
	return nil
}

// deliverUnattachedReplies answers terminal queries itself when no viewer is
// attached, still gated on the querying program still owning the PTY.
func (w *daemonWorker) deliverUnattachedReplies(sess *workerSession, replies [][]byte, askerFg int32, askerExited bool) {
	if len(replies) == 0 || w.bridge == nil {
		return
	}
	type delivery struct {
		reply   []byte
		askerFg int32
		drop    bool
	}
	planned := make([]delivery, 0, len(replies))
	needGrace := false
	now := time.Now()
	for _, reply := range replies {
		toks, ok := splitQueryReplyTokens(reply)
		if !ok || len(toks) != 1 {
			if askerExited {
				continue
			}
			planned = append(planned, delivery{reply: reply, askerFg: askerFg})
			continue
		}
		entry, found := sess.takePendingQuery(toks[0].kind, now)
		if !found {
			if askerExited {
				continue
			}
			planned = append(planned, delivery{reply: reply, askerFg: askerFg})
			continue
		}
		if entry.askerExited {
			planned = append(planned, delivery{reply: reply, drop: true})
			continue
		}
		if entry.askerFg > 0 {
			needGrace = true
		}
		planned = append(planned, delivery{reply: reply, askerFg: entry.askerFg})
	}
	if len(planned) == 0 {
		return
	}
	if needGrace {
		time.Sleep(terminalQueryAskerGrace)
	}
	for _, d := range planned {
		if d.drop {
			continue
		}
		if d.askerFg > 0 {
			if !w.terminalAskerPresent(sess, d.askerFg) {
				continue
			}
			_ = w.bridge.WriteFenced(sess.ptyID, d.askerFg, d.reply)
			continue
		}
		_ = w.bridge.Write(sess.ptyID, d.reply)
	}
}

func (w *daemonWorker) terminalAskerPresent(sess *workerSession, askerFg int32) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if insp, err := w.bridge.Inspect(ctx, sess.ptyID); err == nil {
		if !insp.Alive {
			return false
		}
		if insp.FgPgid != nil && *insp.FgPgid > 0 {
			return *insp.FgPgid == askerFg
		}
	}
	sess.mu.Lock()
	alive, fg := sess.alive, sess.fgPgid
	sess.mu.Unlock()
	if !alive {
		return false
	}
	if fg > 0 {
		return fg == askerFg
	}
	return true
}
