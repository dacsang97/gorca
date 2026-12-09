package agenthooks

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	codexRootScanBytes   = 256 * 1024
	codexChildScanBytes  = 32 * 1024
	codexRosterLimit     = 64
	codexDirectoryLimit  = 2048
	codexDirectoryBudget = 8
)

// CodexRosterUpdate is evidence from a verified rollout, not a foreground transition.
// AtMS is zero when Codex did not timestamp the record.
type CodexRosterUpdate struct {
	ID, State, Label string
	AtMS             int64
}

// CodexRosterReader reconciles one foreground rollout with its known child rollouts.
// The zero value is ready to use; callers must serialize Read calls on each reader.
type CodexRosterReader struct {
	path, sessionID string
	parent          codexRolloutCursor
	parentTurn      string
	children        map[string]*codexRosterChild
}

type codexRosterChild struct {
	id, path, label, parentTurn              string
	activity, boundary                       string
	activityAt, boundaryAt, interruptAt       int64
	boundaryOffset, interruptOffset          int64
	spawnAt                                  time.Time
	fromItem, linked, interrupted, fenceNew  bool
	cursor                                   codexRolloutCursor
	published                                CodexRosterUpdate
}

// Read returns changed evidence and whether the scan was incomplete (a budget was hit,
// or a file is not yet readable). Neither a partial read nor a missing record proves completion.
// knownChildIDs lets direct hook children participate even if the parent emits no activity items.
func (r *CodexRosterReader) Read(path, sessionID string, knownChildIDs []string) ([]CodexRosterUpdate, bool) {
	if r.path != path || r.sessionID != sessionID {
		*r = CodexRosterReader{path: path, sessionID: sessionID}
	}
	canonical := trustedCodexRolloutPath(path, sessionID)
	if canonical == "" {
		return nil, true
	}
	f, info := openCodexRollout(canonical)
	if f == nil {
		return nil, true
	}
	defer f.Close()
	if !os.SameFile(r.parent.file, info) {
		identity, ok := readCodexRolloutHeader(f, sessionID)
		if !ok || identity.parent != "" {
			return nil, true
		}
		r.children = make(map[string]*codexRosterChild)
		r.parentTurn = ""
	}

	now := time.Now()
	partial := false
	// A current direct child is substantive evidence, ahead of historical rollout entries.
	for _, id := range knownChildIDs {
		if safeCodexThreadID(id) && id != sessionID && r.trackChild(id, now) == nil {
			partial = true
		}
	}
	partial = r.parent.read(f, info, codexRootScanBytes, func(rec codexRolloutRecord) {
		p := rec.Payload
		if p.Type == "task_started" || p.Type == "turn_started" {
			r.parentTurn = p.TurnID
			return
		}
		var activity codexActivity
		fromItem := false
		switch {
		case p.Type == "sub_agent_activity":
			activity = p.codexActivity
		case p.Type == "item_completed" && p.Item.Type == "SubAgentActivity":
			activity = p.Item
			fromItem = true
		default:
			return
		}
		kind := strings.ToLower(activity.Kind)
		if !safeCodexThreadID(activity.ThreadID) || activity.ThreadID == sessionID ||
			(kind != "started" && kind != "interacted" && kind != "interrupted") {
			return
		}
		at := rec.timeMS(activity.AtMS, p.CompletedAtMS, p.StartedAtMS)
		spawnAt := now
		if at > 0 {
			spawnAt = time.UnixMilli(at)
		}
		child := r.trackChild(activity.ThreadID, spawnAt)
		if child == nil {
			partial = true
			return
		}
		if child.activityAt > 0 && at > 0 && at < child.activityAt {
			return
		}
		if kind == "interrupted" {
			child.interrupted, child.fenceNew, child.interruptAt = true, true, at
		}
		if kind == "started" && child.path == "" {
			child.spawnAt = spawnAt
		}
		child.activity, child.activityAt, child.fromItem, child.linked = kind, at, fromItem, true
		child.parentTurn = p.TurnID
		if child.parentTurn == "" {
			child.parentTurn = r.parentTurn
		}
		if label := codexAgentPathLabel(activity.Path); label != "" {
			child.label = label
		}
	}) || partial

	var updates []CodexRosterUpdate
	directories := make(map[string][]os.DirEntry)
	for _, child := range r.children {
		partial = r.readChild(canonical, child, directories) || partial
		if child.fenceNew {
			child.fenceNew, child.interruptOffset = false, child.cursor.offset
		}
		known := false
		for _, id := range knownChildIDs {
			if id == child.id {
				known = true
				break
			}
		}
		evidence := child.evidence()
		if evidence.State != "" && evidence != child.published && (evidence.State != "done" || known || child.published.State != "") {
			child.published = evidence
			updates = append(updates, evidence)
		}
	}
	return updates, partial
}

func (r *CodexRosterReader) trackChild(id string, started time.Time) *codexRosterChild {
	if child := r.children[id]; child != nil {
		return child
	}
	if len(r.children) == codexRosterLimit {
		var oldest *codexRosterChild
		for _, child := range r.children {
			if (child.published.State == "done" || (child.published.State == "" && child.boundary == "done")) &&
				(oldest == nil || child.spawnAt.Before(oldest.spawnAt)) {
				oldest = child
			}
		}
		if oldest == nil {
			return nil
		}
		delete(r.children, oldest.id)
	}
	child := &codexRosterChild{id: id, spawnAt: started}
	r.children[id] = child
	return child
}

func (r *CodexRosterReader) readChild(rootPath string, child *codexRosterChild, dirs map[string][]os.DirEntry) bool {
	partial := false
	if child.path == "" {
		for _, dir := range codexChildDirectories(rootPath, child.spawnAt) {
			entries, listed := dirs[dir]
			if !listed {
				if len(dirs) >= codexDirectoryBudget {
					return true
				}
				d, err := os.Open(dir)
				if err == nil {
					entries, _ = d.ReadDir(codexDirectoryLimit + 1)
					_ = d.Close()
				}
				dirs[dir] = entries
			}
			partial = partial || len(entries) > codexDirectoryLimit
			for _, entry := range entries[:min(len(entries), codexDirectoryLimit)] {
				if isCodexRolloutName(entry.Name(), child.id) {
					if path := trustedCodexRolloutPath(filepath.Join(dir, entry.Name()), child.id); path != "" {
						child.path = path
						break
					}
				}
			}
			if child.path != "" {
				break
			}
		}
	}
	if child.path == "" {
		return true
	}
	f, info := openCodexRollout(child.path)
	if f == nil {
		child.path = ""
		return true
	}
	defer f.Close()
	if !os.SameFile(child.cursor.file, info) {
		identity, ok := readCodexRolloutHeader(f, child.id)
		// A root activity record can name a nested descendant whose immediate parent is not the root.
		// Otherwise require the child header to attribute it to this root.
		if !ok || identity.parent == "" || (!child.linked && identity.parent != r.sessionID) {
			child.path = ""
			return true
		}
		if identity.label != "" {
			child.label = identity.label
		}
		child.boundary, child.boundaryAt, child.boundaryOffset = "", 0, 0
		if child.interrupted {
			child.fenceNew = true
		}
	}
	return child.cursor.read(f, info, codexChildScanBytes, func(rec codexRolloutRecord) {
		p := rec.Payload
		if p.TurnID != "" && (p.TurnID == child.parentTurn || p.TurnID == r.parentTurn) {
			return // Forked rollouts can contain a copy of the lead's turn boundaries.
		}
		switch p.Type {
		case "task_started", "turn_started":
			child.boundary = "working"
		case "task_complete", "turn_complete", "turn_aborted":
			child.boundary = "done"
		default:
			return
		}
		child.boundaryAt = rec.timeMS(p.CompletedAtMS, p.StartedAtMS)
		child.boundaryOffset = child.cursor.offset
	}) || partial
}

func (c *codexRosterChild) evidence() CodexRosterUpdate {
	e := CodexRosterUpdate{ID: c.id, Label: c.label}
	newerThanInterrupt := c.boundaryOffset > c.interruptOffset
	if c.boundaryAt > 0 && c.interruptAt > 0 {
		newerThanInterrupt = c.boundaryAt > c.interruptAt
	}
	switch {
	case c.interrupted && !newerThanInterrupt:
		e.State, e.AtMS = "done", c.interruptAt
	case c.boundary != "":
		e.State, e.AtMS = c.boundary, c.boundaryAt
	case c.activity != "" && !c.fromItem:
		// Pre-paginated rollouts give direct spawn evidence. Paginated items can be replayed
		// on resume and need a real child turn rather than an old started/interacted item.
		e.State, e.AtMS = "working", c.activityAt
	}
	return e
}

type codexActivity struct {
	Type     string `json:"type"`
	Kind     string `json:"kind"`
	ThreadID string `json:"agent_thread_id"`
	Path     string `json:"agent_path"`
	AtMS     int64  `json:"occurred_at_ms"`
}

type codexRolloutRecord struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Payload   struct {
		codexActivity
		Item          codexActivity `json:"item"`
		TurnID        string        `json:"turn_id"`
		CompletedAtMS int64         `json:"completed_at_ms"`
		StartedAtMS   int64         `json:"started_at_ms"`
	} `json:"payload"`
}

func (r codexRolloutRecord) timeMS(values ...int64) int64 {
	for _, n := range values {
		if n > 0 {
			return n
		}
	}
	if t, err := time.Parse(time.RFC3339Nano, r.Timestamp); err == nil {
		return t.UnixMilli()
	}
	return 0
}

type codexRolloutCursor struct {
	file     os.FileInfo
	offset   int64
	skipLine bool
}

func (c *codexRolloutCursor) read(f *os.File, info os.FileInfo, budget int64, visit func(codexRolloutRecord)) bool {
	if c.file == nil || !os.SameFile(c.file, info) || c.offset > info.Size() {
		*c = codexRolloutCursor{file: info}
	}
	end := info.Size()
	partial := false
	if end-c.offset > budget {
		// Reconcile the recent bounded tail rather than replay an entire resumed session.
		c.offset = end - budget
		var prior [1]byte
		_, _ = f.ReadAt(prior[:], c.offset-1)
		c.skipLine = prior[0] != '\n'
		partial = true
	}
	if end <= c.offset {
		return partial
	}
	chunk := make([]byte, end-c.offset)
	if n, _ := f.ReadAt(chunk, c.offset); n != len(chunk) {
		return true
	}
	for len(chunk) > 0 {
		n := bytes.IndexByte(chunk, '\n')
		if n < 0 {
			// Re-read the tail when the provider writes the record's remaining bytes.
			return true
		}
		line := chunk[:n]
		chunk = chunk[n+1:]
		c.offset += int64(n + 1)
		if c.skipLine {
			c.skipLine = false
			continue
		}
		if !bytes.Contains(line, []byte(`"event_msg"`)) {
			continue
		}
		var rec codexRolloutRecord
		if json.Unmarshal(line, &rec) == nil && rec.Type == "event_msg" {
			visit(rec)
		}
	}
	return partial
}

type codexRolloutIdentity struct{ parent, label string }

func readCodexRolloutIdentity(path, id string) (codexRolloutIdentity, bool) {
	f, _ := openCodexRollout(path)
	if f == nil {
		return codexRolloutIdentity{}, false
	}
	defer f.Close()
	return readCodexRolloutHeader(f, id)
}

func readCodexRolloutHeader(f *os.File, id string) (codexRolloutIdentity, bool) {
	line, err := bufio.NewReaderSize(f, codexChildScanBytes).ReadSlice('\n')
	if err != nil {
		return codexRolloutIdentity{}, false
	}
	type agent struct {
		Parent   string `json:"parent_thread_id"`
		Path     string `json:"agent_path"`
		Nickname string `json:"agent_nickname"`
	}
	var header struct {
		Type string `json:"type"`
		Payload struct {
			agent
			ID     string          `json:"id"`
			Source json.RawMessage `json:"source"`
		} `json:"payload"`
	}
	if json.Unmarshal(bytes.TrimPrefix(line, []byte("\xef\xbb\xbf")), &header) != nil || header.Type != "session_meta" || header.Payload.ID != id {
		return codexRolloutIdentity{}, false
	}
	var source struct {
		Subagent struct {
			Spawn agent `json:"thread_spawn"`
		} `json:"subagent"`
	}
	_ = json.Unmarshal(header.Payload.Source, &source) // Root source can be a string such as "cli".
	meta := source.Subagent.Spawn
	if meta.Parent == "" {
		meta.Parent = header.Payload.Parent
	}
	label := codexAgentPathLabel(meta.Path)
	if label == "" {
		label = codexAgentPathLabel(header.Payload.Path)
	}
	if label == "" {
		label = meta.Nickname
	}
	if label == "" {
		label = header.Payload.Nickname
	}
	return codexRolloutIdentity{parent: meta.Parent, label: TruncateUTF8(strings.Join(strings.Fields(label), " "), MaxToolNameBytes)}, true
}

func codexAgentPathLabel(path string) string {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "root" {
		return ""
	}
	return strings.TrimPrefix(path, "root/")
}

func safeCodexThreadID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func isCodexRolloutName(name, id string) bool {
	return strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, "-"+id+".jsonl")
}

func trustedCodexRolloutPath(path, id string) string {
	if !safeCodexThreadID(id) || !filepath.IsAbs(path) || !isCodexRolloutName(filepath.Base(path), id) {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	sessions, err := filepath.EvalSymlinks(filepath.Join(codexHomeDir(home), "sessions"))
	if err != nil {
		return ""
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || !isCodexRolloutName(filepath.Base(canonical), id) {
		return ""
	}
	rel, err := filepath.Rel(sessions, canonical)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return canonical
}

func openCodexRollout(path string) (*os.File, os.FileInfo) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		_ = f.Close()
		return nil, nil
	}
	return f, opened
}

func codexChildDirectories(parentPath string, started time.Time) []string {
	day := filepath.Dir(parentPath)
	month := filepath.Dir(day)
	year := filepath.Dir(month)
	if _, err := time.Parse("2006/01/02", filepath.Base(year)+"/"+filepath.Base(month)+"/"+filepath.Base(day)); err == nil {
		startDay := filepath.Join(filepath.Dir(year), filepath.FromSlash(started.Local().Format("2006/01/02")))
		if day != startDay {
			return []string{day, startDay}
		}
	}
	return []string{day}
}
