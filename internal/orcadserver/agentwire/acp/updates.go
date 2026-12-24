package acp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// update is a session/update of any kind; each kind reads its own members.
type update struct {
	Kind string `json:"sessionUpdate"`

	// Content is one block on a chunk, a list of results on a tool call.
	Content   json.RawMessage `json:"content"`
	MessageID string          `json:"messageId"`

	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	ToolKind   string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`

	Entries []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	} `json:"entries"`

	ConfigOptions json.RawMessage `json:"configOptions"`
	CurrentModeID string          `json:"currentModeId"`

	// usage_update: the context the conversation fills (Used) of the window (Size).
	Used *float64 `json:"used"`
	Size *float64 `json:"size"`
}

func (d *driver) sessionUpdate(o *out, params json.RawMessage) {
	var n struct {
		SessionID string          `json:"sessionId"`
		Update    json.RawMessage `json:"update"`
		Meta      struct {
			IsReplay bool `json:"isReplay"`
		} `json:"_meta"`
	}
	decode(params, &n)
	st := &d.st
	// A conversation being loaded replays its history before the load
	// returns, and its id is bound only then: the replay is dropped here.
	if st.SessionID == "" || n.SessionID != st.SessionID || n.Meta.IsReplay {
		return
	}
	var u update
	decode(n.Update, &u)
	switch u.Kind {
	case "config_option_update":
		d.adoptOptions(o, u.ConfigOptions, nil)
		return
	case "current_mode_update":
		if mode := st.option(choiceMode); mode != nil && u.CurrentModeID != "" {
			mode.Current = u.CurrentModeID
		}
		return
	case "session_info_update":
		if title := strings.TrimSpace(u.Title); title != "" && title != st.Title {
			st.Title = title
			o.event(agentwire.Event{Kind: agentwire.TitleChanged, Text: title})
		}
		return
	case "usage_update":
		// How full the context is now (Orca's acp-context-usage): the turn's
		// final totalTokens counts cached reads and is spend, not context.
		if u.Used != nil && u.Size != nil {
			if c := agentwire.NewContextUsage(int64(*u.Used), int64(*u.Size)); c != nil {
				o.event(agentwire.Event{Kind: agentwire.ContextUsageChanged, Context: c})
			}
		}
		return
	}
	// Output belongs to the running prompt; none arrives for a turn still
	// held, and what follows a settled turn has no row to go to.
	t := st.Turn
	if t == nil || !t.Sent {
		return
	}
	switch u.Kind {
	case "agent_message_chunk":
		d.chunk(o, t, u, agentwire.ChannelAssistant)
	case "agent_thought_chunk":
		d.chunk(o, t, u, agentwire.ChannelReasoning)
	case "tool_call", "tool_call_update":
		d.tool(o, t, u)
	case "plan":
		d.plan(o, t, u)
	}
}

func (d *driver) chunk(o *out, t *turn, u update, channel agentwire.Channel) {
	var block struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	decode(u.Content, &block)
	if block.Type != "text" || block.Text == "" {
		return
	}
	message := u.MessageID
	if message == "" {
		message = "msg"
	}
	id := fmt.Sprintf("%s:%s:%s:%d", t.MessageID, message, channel, t.Segment)
	var row *textRow
	for _, r := range t.Rows {
		if r.ID == id {
			row = r
		} else if r.Shown && !r.Closed {
			// The other channel took over: that row has all its text.
			r.Closed = true
			o.event(rowEvent(r))
		}
	}
	if d.dialect.kind == kindAntigravity && channel == agentwire.ChannelAssistant && d.agyNotice(o, t, row, u.MessageID, block.Text) {
		return
	}
	if strings.TrimSpace(block.Text) != "" {
		// The model went on, so an earlier notice was not the turn's end.
		t.Failure = ""
	}
	if row == nil {
		row = &textRow{ID: id, Channel: channel}
		t.Rows = append(t.Rows, row)
	}
	row.Text += block.Text
	row.Closed = false
	delta := block.Text
	if !row.Shown {
		if strings.TrimSpace(row.Text) == "" {
			return
		}
		row.Shown = true
		delta = row.Text
	}
	o.event(agentwire.Event{Kind: agentwire.TextDelta, ItemID: id, Channel: channel, Text: delta})
}

const (
	agyWarning = "⚠"
	// agyRetry is sent each time Antigravity retries an empty model reply.
	agyRetry = "Model produced invalid output."
)

// agyNotice takes a reply chunk that is Antigravity's own notice, which it
// frames as "\n⚠ …\n", out of the prose. A failure it names fails the turn
// unless model output follows. row is the prose row the chunk would join.
func (d *driver) agyNotice(o *out, t *turn, row *textRow, messageID, chunk string) bool {
	words, ok := strings.CutPrefix(strings.TrimSpace(chunk), agyWarning)
	if !ok {
		return false
	}
	if row != nil && row.Shown {
		// Inside a streamed message the sign is the model's own text: a
		// keyed chunk continues its message, an unframed one the open line.
		framed := strings.HasPrefix(chunk, "\n") || strings.HasPrefix(chunk, "\r\n") || strings.HasSuffix(chunk, "\n")
		if messageID != "" || !framed {
			return false
		}
	}
	words = strings.TrimSpace(words)
	if words == "" {
		return false
	}
	if words == agyRetry {
		d.notice(o, "", agentwire.ToneInfo, words)
		return true
	}
	t.Failure = words
	d.notice(o, "", agentwire.ToneError, words)
	return true
}

func rowEvent(r *textRow) agentwire.Event {
	kind := agentwire.ItemAssistant
	if r.Channel == agentwire.ChannelReasoning {
		kind = agentwire.ItemReasoning
	}
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{ID: r.ID, Kind: kind, Text: r.Text}}
}

// closeRows completes the open prose rows: ACP never says a message ended,
// so a tool call, a plan and the end of the turn do.
func closeRows(o *out, t *turn) {
	for _, r := range t.Rows {
		if r.Shown && !r.Closed {
			o.event(rowEvent(r))
		}
	}
	t.Rows = nil
}

// breakProse makes the prose that follows start new rows.
func breakProse(o *out, t *turn) {
	if len(t.Rows) == 0 {
		return
	}
	closeRows(o, t)
	t.Segment++
}

func (d *driver) plan(o *out, t *turn, u update) {
	entries := make([]agentwire.PlanEntry, 0, len(u.Entries))
	for _, e := range u.Entries {
		if strings.TrimSpace(e.Content) == "" {
			continue
		}
		status := agentwire.PlanPending
		switch e.Status {
		case "in_progress":
			status = agentwire.PlanInProgress
		case "completed":
			status = agentwire.PlanCompleted
		}
		entries = append(entries, agentwire.PlanEntry{Text: e.Content, Status: status})
	}
	// An empty plan clears the one shown; with none shown it says nothing.
	if len(entries) == 0 && !t.Plan {
		return
	}
	breakProse(o, t)
	t.Plan = true
	t.Failure = ""
	o.event(agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID:   t.MessageID + ":plan",
		Kind: agentwire.ItemPlan,
		Plan: entries,
	}})
}

// toolContent is one entry of a tool call's content list.
type toolContent struct {
	Type    string `json:"type"`
	Content struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Path    string  `json:"path"`
	OldText *string `json:"oldText"`
	NewText string  `json:"newText"`
}

func (c toolContent) text() (string, bool) {
	return c.Content.Text, c.Type == "content" && c.Content.Type == "text"
}

func toolEvent(row *toolRow) agentwire.Event {
	tool := row.Tool
	return agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{
		ID:   "tool:" + row.ID,
		Kind: agentwire.ItemTool,
		Tool: &tool,
	}}
}

func (t *turn) tool(id string) *toolRow {
	for _, row := range t.Tools {
		if row.ID == id {
			return row
		}
	}
	return nil
}

// tool merges a tool call or an update of one, which carries only what
// changed, into the call's row.
func (d *driver) tool(o *out, t *turn, u update) {
	if u.ToolCallID == "" {
		return
	}
	// An ended call's row is final; its state is gone, so a late update
	// could only overwrite the row with less.
	if t.Settled[u.ToolCallID] {
		return
	}
	row := t.tool(u.ToolCallID)
	if row == nil {
		breakProse(o, t)
		t.Failure = ""
		row = &toolRow{ID: u.ToolCallID, Tool: agentwire.Tool{Status: agentwire.ToolRunning}}
		t.Tools = append(t.Tools, row)
	}
	tool := &row.Tool
	switch {
	case u.Name == "":
	case row.Named == "":
		row.Named = u.Name
	case row.Named != u.Name:
		row.Named = "?"
	}
	antigravity := d.dialect.kind == kindAntigravity

	switch {
	// Antigravity titles a shell call with its whole command line.
	case antigravity && u.ToolKind == "execute":
		tool.Name = "execute"
	case u.Name != "":
		tool.Name = u.Name
	case tool.Name != "":
	case u.ToolKind != "":
		tool.Name = u.ToolKind
	case u.Title != "":
		tool.Name = u.Title
	default:
		tool.Name = "tool"
	}

	switch u.Status {
	case "pending", "in_progress":
		tool.Status = agentwire.ToolRunning
		if u.Status == "in_progress" {
			tool.Started = true
		}
	case "completed":
		tool.Status = agentwire.ToolCompleted
		tool.Started = true
	case "failed":
		tool.Status = agentwire.ToolFailed
		tool.Started = true
	}

	if present(u.RawInput) {
		tool.Input = u.RawInput
		if antigravity {
			tool.Input = agyInput(u.RawInput)
		}
	}

	var content []toolContent
	decode(u.Content, &content)
	var stdout *string
	var exit *int
	if d.dialect.kind == kindOMP {
		content, stdout, exit = ompCommandResult(content, u.RawOutput, tool.Input, u.Status)
	}
	var texts []string
	var diffs []agentwire.Diff
	for _, c := range content {
		if s, ok := c.text(); ok {
			texts = append(texts, s)
		} else if c.Type == "diff" && c.Path != "" {
			diff := agentwire.Diff{Path: c.Path, New: c.NewText}
			if c.OldText != nil {
				diff.Old = *c.OldText
			}
			diffs = append(diffs, diff)
		}
	}
	switch {
	case len(texts) > 0:
		tool.Output = strings.Join(texts, "\n")
	case stdout != nil:
		tool.Output = *stdout
	case present(u.RawOutput):
		tool.Output = rawOutputText(u.RawOutput, antigravity)
	}
	if exit == nil {
		exit = rawExitCode(u.RawOutput)
	}
	if exit != nil {
		tool.ExitCode = exit
	}
	if len(diffs) > 0 {
		tool.Diffs = diffs
	}

	o.event(toolEvent(row))
	if tool.Status != agentwire.ToolRunning {
		t.Tools = slices.DeleteFunc(t.Tools, func(r *toolRow) bool { return r == row })
		if t.Settled == nil {
			t.Settled = map[string]bool{}
		}
		t.Settled[u.ToolCallID] = true
	}
}

// rawOutputText is a tool's raw result as text, for a call that reports no
// content: the result itself, its text blocks, its streams, else its JSON.
func rawOutputText(raw json.RawMessage, antigravity bool) string {
	if s, ok := text(raw); ok {
		return s
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return compact(raw)
	}
	if antigravity {
		for _, key := range []string{"combinedOutput", "combined_output"} {
			if s, ok := text(obj[key]); ok {
				return s
			}
		}
	}
	if blocks, ok := textBlocks(obj["content"]); ok {
		return strings.Join(blocks, "\n")
	}
	stdout, hasOut := text(obj["stdout"])
	stderr, hasErr := text(obj["stderr"])
	switch {
	case hasOut && hasErr && stdout != "" && stderr != "":
		return stdout + "\n" + stderr
	case hasOut || hasErr:
		return stdout + stderr
	case len(obj) == 0:
		return ""
	}
	return compact(raw)
}

// textBlocks reads the texts of a `[{type:"text",text}]` list.
func textBlocks(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var blocks []struct {
		Type string          `json:"type"`
		Text json.RawMessage `json:"text"`
	}
	decode(raw, &blocks)
	texts := []string{}
	for _, b := range blocks {
		if s, ok := text(b.Text); ok && b.Type == "text" {
			texts = append(texts, s)
		}
	}
	return texts, true
}

func compact(raw json.RawMessage) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

func rawExitCode(raw json.RawMessage) *int {
	var obj map[string]json.RawMessage
	decode(raw, &obj)
	for _, key := range []string{"exitCode", "exit_code"} {
		if code := integer(obj[key]); code != nil {
			return code
		}
	}
	return nil
}

// integer is raw when it is a JSON integer.
func integer(raw json.RawMessage) *int {
	n, err := strconv.Atoi(string(raw))
	if err != nil {
		return nil
	}
	return &n
}

var ompWallTime = regexp.MustCompile(`\n\nWall time: \d+(?:\.\d+)? seconds$`)

// ompCommandResult undoes how OMP reports a shell call: its content opens
// with a `$ command` echo and repeats the result that rawOutput holds as
// text blocks. It returns the content without both, the result text as
// stdout and the exit code the details imply; content unchanged and no
// stdout when the update is not of that shape.
func ompCommandResult(content []toolContent, rawOutput, input json.RawMessage, status string) (kept []toolContent, stdout *string, exit *int) {
	if len(content) == 0 {
		return content, nil, nil
	}
	echo, ok := content[0].text()
	if !ok || !strings.HasPrefix(echo, "$ ") {
		return content, nil, nil
	}
	var result map[string]json.RawMessage
	decode(rawOutput, &result)
	texts, parsed := textBlocks(result["content"])
	if parsed {
		// A result that already names its streams or its end needs no help.
		for _, key := range []string{"exitCode", "exit_code", "stdout", "stderr", "output_for_prompt"} {
			if _, has := result[key]; has {
				return content, nil, nil
			}
		}
		if present(result["signal"]) || string(result["timed_out"]) == "true" {
			return content, nil, nil
		}
	}
	if slices.Contains(texts, echo) {
		return content, nil, nil
	}
	for _, c := range content[1:] {
		if s, isText := c.text(); !isText || !slices.Contains(texts, s) {
			kept = append(kept, c)
		}
	}
	if !parsed {
		return kept, nil, nil
	}
	var details map[string]json.RawMessage
	decode(result["details"], &details)
	_, timed := details["wallTimeMs"]
	exit = integer(details["exitCode"])
	// The exit and timing lines repeat what the row shows on its own.
	output := strings.Join(texts, "\n")
	if exit != nil {
		output = strings.TrimSuffix(output, fmt.Sprintf("\n\nCommand exited with code %d", *exit))
	}
	if timed {
		output = ompWallTime.ReplaceAllString(output, "")
	}
	if exit == nil && status == "completed" && timed {
		// Only a timed foreground run that ended on its own proves exit
		// zero; a background or service launch proves nothing.
		_, async := details["async"]
		_, service := details["service"]
		var in struct {
			Async json.RawMessage `json:"async"`
		}
		decode(input, &in)
		if string(details["timedOut"]) != "true" && !present(details["signal"]) && !async && !service && string(in.Async) != "true" {
			exit = new(int)
		}
	}
	return kept, &output, exit
}

// member is one key of a JSON object, in document order.
type member struct {
	Key   string
	Value json.RawMessage
}

// members reads a JSON object keeping the order of its keys.
func members(raw json.RawMessage) ([]member, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	var out []member
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil, false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, false
		}
		out = append(out, member{Key: key, Value: value})
	}
	return out, true
}

func object(ms []member) json.RawMessage {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.WriteString(agentwire.Frame(m.Key))
		buf.WriteByte(':')
		buf.Write(m.Value)
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

func lookup(ms []member, key string) (json.RawMessage, bool) {
	for _, m := range ms {
		if m.Key == key {
			return m.Value, true
		}
	}
	return nil, false
}

// Antigravity spells tool arguments with capitalised keys; these map them
// to the spellings the other agents send, which the rows read.
var (
	agyKeys = map[string]string{
		"Path":               "file_path",
		"AbsolutePath":       "file_path",
		"TargetFile":         "file_path",
		"Content":            "content",
		"CodeContent":        "content",
		"Url":                "url",
		"Query":              "query",
		"Pattern":            "pattern",
		"SearchDirectory":    "directory",
		"DirectoryPath":      "directory",
		"TargetContent":      "old_string",
		"ReplacementContent": "new_string",
		"Edits":              "edits",
		"ReplacementChunks":  "edits",
	}
	// agyEditKeys are those of one entry of an edit list. An edit call that
	// sends a top-level Replacement takes them too; other tools keep their
	// own Target.
	agyEditKeys = map[string]string{
		"Target":             "old_string",
		"Replacement":        "new_string",
		"TargetContent":      "old_string",
		"ReplacementContent": "new_string",
	}
	agyCommandKeys = []string{"CommandLine", "command_line", "commandLine"}
	agyCwdKeys     = []string{"Cwd", "WorkingDirectory", "working_dir", "workingDir", "cwd"}
)

// agyInput normalizes Antigravity's tool input: a command line in any of its
// spellings becomes {command, cwd}, other capitalised keys their aliases.
func agyInput(raw json.RawMessage) json.RawMessage {
	ms, ok := members(raw)
	if !ok {
		return raw
	}
	if command, ok := firstText(ms, agyCommandKeys); ok {
		in := struct {
			Command string `json:"command"`
			Cwd     string `json:"cwd,omitempty"`
		}{Command: command}
		in.Cwd, _ = firstText(ms, agyCwdKeys)
		return json.RawMessage(agentwire.Frame(in))
	}
	_, edit := lookup(ms, "Replacement")
	return agyAlias(raw, ms, edit)
}

func firstText(ms []member, keys []string) (string, bool) {
	for _, key := range keys {
		if raw, ok := lookup(ms, key); ok {
			if s, ok := text(raw); ok {
				return s, true
			}
		}
	}
	return "", false
}

// agyAlias renames the aliased keys of ms. A canonical key already present
// wins, so an input sending both spellings keeps its own.
func agyAlias(raw json.RawMessage, ms []member, edit bool) json.RawMessage {
	changed := false
	for i, m := range ms {
		next, ok := agyKeys[m.Key]
		if alias, isEdit := agyEditKeys[m.Key]; edit && isEdit {
			next, ok = alias, true
		}
		if !ok {
			continue
		}
		if _, has := lookup(ms, next); has {
			continue
		}
		// The rows read `path` as the file too.
		if _, has := lookup(ms, "path"); has && next == "file_path" {
			continue
		}
		changed = true
		ms[i].Key = next
		if next == "edits" {
			ms[i].Value = agyEdits(m.Value)
		}
	}
	if !changed {
		return raw
	}
	return object(ms)
}

func agyEdits(raw json.RawMessage) json.RawMessage {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return raw
	}
	for i, entry := range entries {
		if ms, ok := members(entry); ok {
			entries[i] = agyAlias(entry, ms, true)
		}
	}
	return json.RawMessage(agentwire.Frame(entries))
}
