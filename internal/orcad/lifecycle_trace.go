package orcad

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ProcessTrace identifies the process doing a lifecycle action on a profile
// (launching Orcad, rotating its host identity) so the log can name who did
// it, even when that process is not the Orcad writing the log.
type ProcessTrace struct {
	PID        int      `json:"pid"`
	PPID       int      `json:"ppid"`
	Executable string   `json:"executable,omitempty"`
	Args       []string `json:"args,omitempty"`
	Caller     []string `json:"caller,omitempty"`
}

// TraceCurrentProcess describes this process and the Go call path that led
// here, skipping skip frames above the caller.
func TraceCurrentProcess(skip int) ProcessTrace {
	exe, _ := os.Executable()
	args := os.Args
	if len(args) > 12 {
		args = append(append([]string{}, args[:12]...), "…")
	}
	return ProcessTrace{
		PID:        os.Getpid(),
		PPID:       os.Getppid(),
		Executable: exe,
		Args:       args,
		Caller:     callerFrames(skip+2, 10),
	}
}

func callerFrames(skip, limit int) []string {
	pcs := make([]uintptr, limit+8)
	n := runtime.Callers(skip+1, pcs)
	frames := runtime.CallersFrames(pcs[:n])
	out := make([]string, 0, limit)
	for len(out) < limit {
		f, more := frames.Next()
		if f.Function != "" && !strings.HasPrefix(f.Function, "runtime.") {
			out = append(out, f.Function+" "+filepath.Base(f.File)+":"+strconv.Itoa(f.Line))
		}
		if !more {
			break
		}
	}
	return out
}

// AppendLifecycleLog appends one JSON line to `<root>/orcad-go.log` when that
// log exists. Lifecycle actions use it because they may run in a process whose
// own output does not reach this profile's log.
func AppendLifecycleLog(root, event string, fields map[string]any) {
	path := filepath.Join(root, "orcad-go.log")
	if _, err := os.Lstat(path); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	WriteLifecycleLine(f, event, fields)
}

// WriteLifecycleLine writes one `orcad_lifecycle` JSON line to w.
func WriteLifecycleLine(w io.Writer, event string, fields map[string]any) {
	entry := map[string]any{"ts": time.Now().Format(time.RFC3339Nano), "type": "orcad_lifecycle", "event": event}
	for k, v := range fields {
		entry[k] = v
	}
	if line, err := json.Marshal(entry); err == nil {
		_, _ = w.Write(append(line, '\n'))
	}
}
