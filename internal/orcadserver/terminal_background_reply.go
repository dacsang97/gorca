package orcadserver

import (
	"bytes"
	"regexp"
	"sync"
)

const osc11Probe = "\x1b]11;?"

var osc11Reply = regexp.MustCompile(`^\x1b\]11;rgb:[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$`)

type terminalBackgroundReplies struct {
	mu    sync.Mutex
	byPTY map[string]backgroundProbe
}

type backgroundProbe struct {
	prefix  int
	pending bool
}

// Observe live output once, before it fans out to viewers. Snapshot replay
// must not authorize a new answer. A probe can span any number of PTY reads.
func (r *terminalBackgroundReplies) observe(handle string, data []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	probe := r.byPTY[handle]
	for len(data) != 0 {
		if probe.prefix == 0 {
			i := bytes.IndexByte(data, '\x1b')
			if i < 0 {
				break
			}
			data = data[i+1:]
			probe.prefix = 1
			continue
		}
		b := data[0]
		data = data[1:]
		switch {
		case probe.prefix < len(osc11Probe) && b == osc11Probe[probe.prefix]:
			probe.prefix++
		case probe.prefix == len(osc11Probe) && b == '\x1b':
			probe.prefix++ // ST may arrive in the next read.
		case probe.prefix == len(osc11Probe) && b == '\a', probe.prefix == len(osc11Probe)+1 && b == '\\':
			probe.pending, probe.prefix = true, 0
		case probe.prefix == len(osc11Probe)+1 && b == ']':
			probe.prefix = 2 // The ESC started a new OSC instead of ending the previous one.
		case b == '\x1b':
			probe.prefix = 1
		default:
			probe.prefix = 0
		}
	}
	if probe.prefix == 0 && !probe.pending {
		delete(r.byPTY, handle)
		return
	}
	if r.byPTY == nil {
		r.byPTY = make(map[string]backgroundProbe)
	}
	r.byPTY[handle] = probe
}

// A PTY needs one answer to its background probe, not one per viewer. Consume
// the allowance before writing because a failed write may already have reached
// the application. The next live OSC 11 probe arms the PTY again.
func (r *terminalBackgroundReplies) take(handle string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	probe := r.byPTY[handle]
	if !probe.pending {
		return false
	}
	if probe.prefix == 0 {
		delete(r.byPTY, handle)
	} else {
		probe.pending = false
		r.byPTY[handle] = probe
	}
	return true
}

func (r *terminalBackgroundReplies) forget(handle string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if handle == "" {
		clear(r.byPTY)
	} else {
		delete(r.byPTY, handle)
	}
}
