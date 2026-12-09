package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type developerLogSource struct {
	name, file, about string
}

var developerLogSources = []developerLogSource{
	{"orcad", orcad.OrcadLogFile, "Orcad daemon: lifecycle, RPC errors, terminals, pairing, Tailscale"},
	{"orcad.previous", orcad.OrcadLogFile + ".1", "Orcad daemon log before its last rollover"},
	{"desktop", orcad.DesktopLogFile, "GOrca desktop app: runtime connection, UI actions, window errors"},
	{"desktop.previous", orcad.DesktopLogFile + ".1", "Desktop log before its last rollover"},
}

const (
	developerLogWindow      = 8 << 20
	developerLogDefaultRows = 200
	developerLogMaxRows     = 2000
	developerLogMaxLineLen  = 4000
	developerRPCMaxResult   = 256 << 10
)

// developerRPCMethods are the read-only runtime calls an agent may make while debugging.
var developerRPCMethods = map[string]string{
	"status.get":           "Runtime status: version, host, terminal counts.",
	"gorca.tailnet.status": "Embedded Tailscale node state.",
	"repo.list":            "Registered repositories.",
	"worktree.list":        "Worktrees of the registered repositories.",
	"folderWorkspace.list": "Folder workspaces.",
	"session.tabs.listAll": "Open workspace tabs of every worktree.",
	"session.tabs.list":    "Open tabs of one worktree; params {\"worktree\": \"<worktree id>\"}.",
	"terminal.list":        "Terminals and their handles; params {\"worktree\": \"<worktree id>\"} optional.",
	"terminal.read":        "Screen and scrollback of one terminal; params {\"terminal\": \"<handle>\", \"scrollbackRows\": 200}.",
	"agent.list":           "Running and recent coding agents.",
}

func developerLogFiles(root string) []orcarpc.DeveloperLogFile {
	var out []orcarpc.DeveloperLogFile
	for _, src := range developerLogSources {
		path := filepath.Join(root, src.file)
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		out = append(out, orcarpc.DeveloperLogFile{
			Name: src.name, Path: path, Size: st.Size(), ModifiedAt: st.ModTime().Format(time.RFC3339),
		})
	}
	return out
}

func developerMCPTools() []map[string]any {
	logNames := make([]string, 0, len(developerLogSources))
	var about strings.Builder
	for _, src := range developerLogSources {
		logNames = append(logNames, src.name)
		fmt.Fprintf(&about, " '%s': %s.", src.name, src.about)
	}
	methods := make([]string, 0, len(developerRPCMethods))
	var methodAbout strings.Builder
	for m := range developerRPCMethods {
		methods = append(methods, m)
	}
	slices.Sort(methods)
	for _, m := range methods {
		fmt.Fprintf(&methodAbout, " %s: %s", m, developerRPCMethods[m])
	}
	readOnly := map[string]any{"readOnlyHint": true, "openWorldHint": false}
	return []map[string]any{
		{
			"name":        "gorca_status",
			"title":       "GOrca runtime status",
			"description": "Which GOrca build this is (production or development), its Orcad process, profile folder, Tailscale state, MCP endpoints and available logs.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": readOnly,
		},
		{
			"name":        "gorca_list_logs",
			"title":       "List GOrca logs",
			"description": "Log files of this GOrca profile with size and last change." + about.String(),
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			"annotations": readOnly,
		},
		{
			"name":  "gorca_read_log",
			"title": "Read a GOrca log",
			"description": "Read the newest lines of a GOrca log, optionally filtered. The result starts with a cursor; " +
				"pass it back as `cursor` to read only lines written since (follow a log while reproducing a bug). " +
				"Orcad diagnostic lines are JSON with `ts`, `type` and `category` (rpc_error, lifecycle, …). Logs may contain local paths and command output.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":     map[string]any{"type": "string", "enum": logNames, "default": "orcad", "description": "Which log to read."},
					"lines":    map[string]any{"type": "integer", "minimum": 1, "maximum": developerLogMaxRows, "default": developerLogDefaultRows, "description": "Most matching lines to return (the newest)."},
					"contains": map[string]any{"type": "string", "description": "Keep lines containing this text (case-insensitive)."},
					"regex":    map[string]any{"type": "string", "description": "Keep lines matching this Go regular expression."},
					"since":    map[string]any{"type": "string", "description": "Keep lines at or after this time: RFC 3339 (2026-12-09T16:30:00+07:00) or an age such as 15m or 2h."},
					"cursor":   map[string]any{"type": "string", "description": "Cursor from an earlier result of the same log; returns only newer lines."},
				},
			},
			"annotations": readOnly,
		},
		{
			"name":        "gorca_rpc",
			"title":       "Call a read-only Orcad RPC",
			"description": "Call one read-only Orcad RPC method and return its JSON result." + methodAbout.String(),
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"method": map[string]any{"type": "string", "enum": methods},
					"params": map[string]any{"type": "object", "description": "Method parameters.", "additionalProperties": true},
				},
				"required": []string{"method"},
			},
			"annotations": readOnly,
		},
	}
}

// callTool runs one tool. found is false for an unknown tool name.
func (d *developerMCPService) callTool(ctx context.Context, name string, args json.RawMessage) (text string, err error, found bool) {
	switch name {
	case "gorca_status":
		text, err = d.statusText(ctx)
	case "gorca_list_logs":
		text, err = indentJSON(developerLogFiles(d.root))
	case "gorca_read_log":
		var in developerReadLogArgs
		if json.Unmarshal(args, &in) != nil {
			return "", errors.New("invalid arguments"), true
		}
		text, err = readDeveloperLog(d.root, in, time.Now())
	case "gorca_rpc":
		text, err = d.callRPC(ctx, args)
	default:
		return "", nil, false
	}
	return text, err, true
}

func indentJSON(v any) (string, error) {
	raw, err := json.MarshalIndent(v, "", "  ")
	return string(raw), err
}

func (d *developerMCPService) statusText(ctx context.Context) (string, error) {
	st := d.status()
	st.MCPToken = ""
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := map[string]any{
		"build":            st.Build,
		"version":          orcad.GoCandidateVersion,
		"runtimeId":        d.server.id,
		"pid":              os.Getpid(),
		"startedAt":        d.started.Format(time.RFC3339),
		"uptime":           time.Since(d.started).Round(time.Second).String(),
		"platform":         runtime.GOOS + "/" + runtime.GOARCH,
		"goVersion":        runtime.Version(),
		"profileRoot":      d.root,
		"orcadBinary":      d.server.opts.OrcadBinary,
		"helperGeneration": d.server.opts.HelperGeneration,
		"tailnet":          d.server.tailnet.status(ctx),
		"mcp":              map[string]any{"localUrl": st.MCPLocalURL, "tailnetUrl": st.MCPTailnetURL, "tailnetError": st.MCPTailnetError},
		"logs":             st.Logs,
	}
	return indentJSON(out)
}

func (d *developerMCPService) callRPC(ctx context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(args, &in) != nil {
		return "", errors.New("invalid arguments")
	}
	if _, ok := developerRPCMethods[in.Method]; !ok {
		return "", fmt.Errorf("method %q is not available; use one of the listed read-only methods", in.Method)
	}
	if len(in.Params) == 0 || string(in.Params) == "null" {
		in.Params = json.RawMessage("{}")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, rpcErr := d.server.dispatchLocal(ctx, localrpc.Request{ID: "developer-mcp", Method: in.Method, Params: in.Params})
	if rpcErr != nil {
		return "", fmt.Errorf("%s: %s", rpcErr.Code, rpcErr.Message)
	}
	text, err := indentJSON(out)
	if err != nil {
		return "", err
	}
	text = orcarpc.RedactSecrets(text)
	if len(text) > developerRPCMaxResult {
		text = text[:developerRPCMaxResult] + "\n…(truncated)"
	}
	return text, nil
}

type developerReadLogArgs struct {
	Name     string `json:"name"`
	Lines    int    `json:"lines"`
	Contains string `json:"contains"`
	Regex    string `json:"regex"`
	Since    string `json:"since"`
	Cursor   string `json:"cursor"`
}

// readDeveloperLog returns the newest matching complete lines of a log and
// the byte offset just past them.
func readDeveloperLog(root string, in developerReadLogArgs, now time.Time) (string, error) {
	if in.Name == "" {
		in.Name = "orcad"
	}
	var src *developerLogSource
	for i := range developerLogSources {
		if developerLogSources[i].name == in.Name {
			src = &developerLogSources[i]
		}
	}
	if src == nil {
		return "", fmt.Errorf("unknown log %q", in.Name)
	}
	rows := in.Lines
	if rows <= 0 {
		rows = developerLogDefaultRows
	}
	rows = min(rows, developerLogMaxRows)
	var re *regexp.Regexp
	if in.Regex != "" {
		if len(in.Regex) > 512 {
			return "", errors.New("regex is too long")
		}
		var err error
		if re, err = regexp.Compile(in.Regex); err != nil {
			return "", fmt.Errorf("invalid regex: %v", err)
		}
	}
	var since time.Time
	if s := strings.TrimSpace(in.Since); s != "" {
		if age, err := time.ParseDuration(s); err == nil {
			since = now.Add(-age)
		} else if t, err := time.Parse(time.RFC3339, s); err == nil {
			since = t
		} else {
			return "", errors.New("since must be RFC 3339 or a duration such as 15m")
		}
	}
	contains := strings.ToLower(in.Contains)

	path := filepath.Join(root, src.file)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("log %q has not been written yet (%s)", in.Name, path)
		}
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := st.Size()
	id, err := developerLogFileID(f)
	if err != nil {
		return "", err
	}
	var notes []string
	tail := max(size-developerLogWindow, 0)
	start, exact := tail, false
	if in.Cursor != "" {
		curID, rawOff, ok := strings.Cut(in.Cursor, ":")
		off, perr := strconv.ParseInt(rawOff, 10, 64)
		if !ok || perr != nil || off < 0 {
			return "", errors.New("cursor must come from an earlier gorca_read_log result")
		}
		switch {
		case curID != id || off > size:
			notes = append(notes, "the log rolled over since that cursor; reading the new file (see "+src.name+".previous for lines in between)")
			if tail == 0 {
				exact = true
			}
		case size-off > developerLogWindow:
			notes = append(notes, "more than 8 MiB was written since that cursor; older lines were skipped")
		default:
			start, exact = off, true
		}
	}
	buf := make([]byte, size-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	// Whole lines only: skip a partial first line when starting mid-file,
	// and leave an unfinished last line for the next cursor.
	if start > 0 && !exact {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf, start = buf[i+1:], start+int64(i+1)
		} else {
			buf = nil
		}
	}
	end := bytes.LastIndexByte(buf, '\n') + 1
	next := start + int64(end)
	buf = buf[:end]

	var kept []string
	matched := 0
	var lastTS time.Time
	for line := range bytes.Lines(buf) {
		text := strings.TrimRight(string(line), "\r\n")
		if text == "" {
			continue
		}
		if ts, ok := developerLogLineTime(text); ok {
			lastTS = ts
		}
		if !since.IsZero() && (lastTS.IsZero() || lastTS.Before(since)) {
			continue
		}
		if contains != "" && !strings.Contains(strings.ToLower(text), contains) {
			continue
		}
		if re != nil && !re.MatchString(text) {
			continue
		}
		if len(text) > developerLogMaxLineLen {
			text = text[:developerLogMaxLineLen] + "…(line truncated)"
		}
		matched++
		kept = append(kept, text)
	}
	if len(kept) > rows {
		kept = kept[len(kept)-rows:]
	}
	var b strings.Builder
	fmt.Fprintf(&b, "log=%s path=%s size=%d returned=%d matched=%d cursor=%s:%d\n", in.Name, path, size, len(kept), matched, id, next)
	for _, n := range notes {
		b.WriteString("note: " + n + "\n")
	}
	if matched > len(kept) {
		fmt.Fprintf(&b, "note: %d older matching lines omitted; raise lines or narrow the filter\n", matched-len(kept))
	}
	b.WriteString("---\n")
	for _, line := range kept {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// developerLogFileID names one generation of a log file by its first
// complete line (at most 256 bytes, which never change once written), so a
// cursor taken before a rollover is not applied to the new file.
func developerLogFileID(f *os.File) (string, error) {
	head := make([]byte, 256)
	n, err := f.ReadAt(head, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	head = head[:n]
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		head = head[:i]
	} else if n < 256 {
		return "0", nil // no complete line yet
	}
	h := fnv.New64a()
	_, _ = h.Write(head)
	return strconv.FormatUint(h.Sum64(), 36), nil
}

// developerLogLineTime reads the time of a JSON line's "ts" field or of a
// standard Go log prefix ("2006/01/02 15:04:05").
func developerLogLineTime(line string) (time.Time, bool) {
	if strings.HasPrefix(line, "{") {
		if _, rest, ok := strings.Cut(line, `"ts":"`); ok {
			if raw, _, ok := strings.Cut(rest, `"`); ok {
				if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
					return t, true
				}
			}
		}
		return time.Time{}, false
	}
	if len(line) >= 19 && line[4] == '/' && line[7] == '/' {
		if t, err := time.ParseInLocation("2006/01/02 15:04:05", line[:19], time.Local); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
