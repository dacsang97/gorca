package ptyhost

import (
	"strconv"
	"strings"
	"time"
)

const programStatusQueryReply = "\x1b]7501;?:states=idle,working,blocked,done,error:kinds=permission,question,auth\x1b\\"

// Project only the root status. OSC reports are untrusted; the server infers
// agent identity separately and never promotes these reports to hook events.
func (v *vtState) handleProgramStatus(body string) {
	if len(body) > 4087 {
		return
	}
	if body == "?" {
		v.statusQuery = true
		return
	}
	var state, kind string
	for field := range strings.SplitSeq(body, ":") {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "id":
			return // Child reports never overwrite the root, even with a malformed ID.
		case "state":
			state = strings.TrimSpace(value)
		case "kind":
			kind = strings.TrimSpace(value)
		}
	}
	if state == "done" {
		// Renewal of an unchanged verdict is not evidence that a later turn ended.
		const prefix = `{"state":"done","programStateAt":`
		if !strings.HasPrefix(v.lastAgentStatus, prefix) {
			v.lastAgentStatus = prefix + strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`
		}
		return
	}
	switch state {
	case "clear":
		v.lastAgentStatus = ""
		return
	case "blocked":
		if kind == "question" {
			state = "waiting"
		}
	case "error":
		state = "done" // The existing agent-row vocabulary has no error state.
	case "idle", "working":
	default:
		return
	}
	v.lastAgentStatus = `{"state":"` + state + `"}`
}
