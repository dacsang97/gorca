package codex

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/linediff"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

func (d *driver) notification(method string, p obj) ([]agentwire.Event, []string) {
	if method == "serverRequest/resolved" {
		return d.resolved(p), nil
	}
	// Sub-agent threads report on the same connection; their rows are not
	// this chat's.
	if id := p.str("threadId"); id != "" && d.s.ThreadID != "" && id != d.s.ThreadID {
		return nil, nil
	}
	if method == "thread/compacted" && d.s.Opts.BotMode != "" {
		return []agentwire.Event{{Kind: agentwire.ContextCompacted}}, nil
	}
	t := d.s.Turn
	if t == nil {
		return nil, nil
	}
	switch method {
	case "turn/started":
		// Normally the turn/start response names the turn first.
		return d.bindTurn(p.obj("turn").str("id"))
	case "turn/completed":
		return d.turnCompleted(t, p.obj("turn")), nil
	case "thread/tokenUsage/updated":
		tokens := p.obj("tokenUsage")
		if u := usage(tokens.obj("last")); u != nil {
			t.Usage = u
		}
		// last.totalTokens is the context the latest request read (it shrinks
		// after compaction); total is the thread's spend. The window sits
		// beside them, not inside last.
		used, _ := tokens.obj("last").num("totalTokens")
		window, _ := tokens.num("modelContextWindow")
		if c := agentwire.NewContextUsage(used, window); c != nil && c.Used > 0 {
			return []agentwire.Event{{Kind: agentwire.ContextUsageChanged, Context: c}}, nil
		}
		return nil, nil
	}
	if id := p.str("turnId"); id != "" && t.ProviderID != "" && id != t.ProviderID {
		return nil, nil
	}
	switch method {
	case "item/started":
		return t.item(p.obj("item"), false), nil
	case "item/completed":
		return t.item(p.obj("item"), true), nil
	case "item/agentMessage/delta":
		return t.delta(p.str("itemId"), agentwire.ItemAssistant, p.str("delta")), nil
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		return t.delta(p.str("itemId"), agentwire.ItemReasoning, p.str("delta")), nil
	case "item/reasoning/summaryPartAdded":
		// A break between summary parts, not before the first.
		if s := t.Streams[p.str("itemId")]; s != nil && s.Text != "" {
			return t.delta(p.str("itemId"), agentwire.ItemReasoning, "\n\n"), nil
		}
	case "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		if it := t.Tools[p.str("itemId")]; it != nil && p.str("delta") != "" {
			it.Tool.Output += p.str("delta")
			return []agentwire.Event{upsert(it)}, nil
		}
	case "item/fileChange/patchUpdated":
		if it := t.Tools[p.str("itemId")]; it != nil {
			setChanges(it.Tool, p.arr("changes"))
			return []agentwire.Event{upsert(it)}, nil
		}
	case "turn/plan/updated":
		var plan []agentwire.PlanEntry
		for _, raw := range p.arr("plan") {
			e := parse(raw)
			if step := e.str("step"); step != "" {
				plan = append(plan, agentwire.PlanEntry{Text: step, Status: planStatus(e.str("status"))})
			}
		}
		return t.plan(plan), nil
	case "thread/compacted":
		return t.compacted(), nil
	case "error":
		e := p.obj("error")
		msg := e.str("message")
		if msg == "" {
			return nil, nil
		}
		if p.flag("willRetry") {
			msg += " — retrying"
		}
		t.Notices++
		return []agentwire.Event{upsert(&agentwire.Item{
			ID:   t.rowID("error:" + strconv.Itoa(t.Notices)),
			Kind: agentwire.ItemNotice,
			Tone: agentwire.ToneError,
			Text: msg,
		})}, nil
	}
	return nil, nil
}

// turnCompleted ends the turn when the frame is about it; a late frame of an
// earlier turn must not settle this one.
func (d *driver) turnCompleted(t *turn, wire obj) []agentwire.Event {
	if id := wire.str("id"); id == "" || id != t.ProviderID {
		return nil
	}
	switch wire.str("status") {
	case "completed":
		return d.endTurn(agentwire.Completed, "")
	case "interrupted":
		return d.endTurn(agentwire.Cancelled, "")
	}
	e := wire.obj("error")
	msg := e.str("message")
	if msg == "" {
		msg = "Codex could not finish the turn."
	}
	return d.endTurn(agentwire.Failed, failure(msg, e))
}

func usage(last obj) *agentwire.Usage {
	if last == nil {
		return nil
	}
	count := func(k string) *int64 {
		if n, ok := last.num(k); ok {
			return &n
		}
		return nil
	}
	return &agentwire.Usage{
		InputTokens:     count("inputTokens"),
		OutputTokens:    count("outputTokens"),
		CacheReadTokens: count("cachedInputTokens"),
		ReasoningTokens: count("reasoningOutputTokens"),
		TotalTokens:     count("totalTokens"),
	}
}

func (t *turn) delta(itemID string, kind agentwire.ItemKind, text string) []agentwire.Event {
	if itemID == "" || text == "" {
		return nil
	}
	s := t.Streams[itemID]
	if s == nil {
		s = &stream{Kind: kind}
		t.Streams[itemID] = s
	}
	s.Text += text
	channel := agentwire.ChannelAssistant
	if kind == agentwire.ItemReasoning {
		channel = agentwire.ChannelReasoning
	}
	return []agentwire.Event{{Kind: agentwire.TextDelta, ItemID: t.rowID(itemID), Channel: channel, Text: text}}
}

// item handles item/started (done false) and item/completed.
func (t *turn) item(item obj, done bool) []agentwire.Event {
	id := item.str("id")
	if id == "" {
		return nil
	}
	switch kind := item.str("type"); kind {
	case "agentMessage":
		if done {
			return t.prose(id, agentwire.ItemAssistant, item.text("text", "\n"), item.text("content", "\n"))
		}
	case "reasoning":
		if done {
			return t.prose(id, agentwire.ItemReasoning,
				item.text("text", "\n\n"), item.text("summary", "\n\n"), item.text("content", "\n\n"))
		}
	case "commandExecution", "fileChange", "mcpToolCall", "webSearch", "collabAgentToolCall":
		return t.tool(id, kind, item, done)
	case "plan":
		if done {
			return t.plan(planLines(item.text("text", "\n")))
		}
	case "contextCompaction":
		if done {
			return t.compacted()
		}
	}
	return nil
}

// prose closes an assistant or reasoning row with the first non-empty text
// the completed item carries, else what streamed.
func (t *turn) prose(id string, kind agentwire.ItemKind, texts ...string) []agentwire.Event {
	text := ""
	for _, s := range texts {
		if text == "" {
			text = s
		}
	}
	if s := t.Streams[id]; s != nil {
		if text == "" {
			text = s.Text
		}
		delete(t.Streams, id)
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return []agentwire.Event{upsert(&agentwire.Item{ID: t.rowID(id), Kind: kind, Text: text})}
}

// tool merges the item into its open row; item/completed closes the row.
func (t *turn) tool(id, kind string, item obj, done bool) []agentwire.Event {
	it := t.Tools[id]
	if it == nil {
		it = &agentwire.Item{ID: t.rowID(id), Kind: agentwire.ItemTool, Tool: &agentwire.Tool{}}
	}
	tool := it.Tool
	tool.Status = runState(item, done)
	switch kind {
	case "commandExecution":
		tool.Name = "shell"
		tool.Input = jsonOf(struct {
			Command json.RawMessage `json:"command"`
			Cwd     json.RawMessage `json:"cwd"`
		}{item.raw("command"), item.raw("cwd")})
		if out := item.str("aggregatedOutput"); out != "" {
			tool.Output = out
		} else if out := item.str("aggregated_output"); out != "" {
			tool.Output = out
		}
		if code, ok := item.num("exitCode"); ok {
			n := int(code)
			tool.ExitCode = &n
		}
	case "fileChange":
		tool.Name = "apply_patch"
		if changes := item.arr("changes"); changes != nil || tool.Input == nil {
			setChanges(tool, changes)
		}
	case "mcpToolCall":
		tool.Name = "mcp__" + item.str("server") + "__" + item.str("tool")
		tool.Input = item.raw("arguments")
		if msg := item.obj("error").str("message"); msg != "" {
			tool.Output = msg
			tool.Status = agentwire.ToolFailed
		} else if out := item.obj("result").text("content", "\n"); out != "" {
			tool.Output = out
		}
	case "webSearch":
		tool.Name = "web_search"
		query := item.str("query")
		if query == "" {
			query = item.obj("action").str("query")
		}
		tool.Input = jsonOf(struct {
			Query string `json:"query"`
		}{query})
	case "collabAgentToolCall":
		if tool.Name = item.str("tool"); tool.Name == "" {
			tool.Name = kind
		}
		tool.Input = jsonOf(struct {
			Prompt            string          `json:"prompt"`
			ReceiverThreadIDs json.RawMessage `json:"receiverThreadIds,omitempty"`
		}{item.str("prompt"), item.raw("receiverThreadIds")})
	}
	if done {
		delete(t.Tools, id)
	} else {
		t.Tools[id] = it
	}
	return []agentwire.Event{upsert(it)}
}

// runState reads item.status; a finished command that exited non-zero
// failed whatever its status says.
func runState(item obj, done bool) agentwire.ToolStatus {
	switch item.str("status") {
	case "", "inProgress":
		// webSearch has no status; its item/completed is its end.
		if !done {
			return agentwire.ToolRunning
		}
	case "completed":
	default:
		return agentwire.ToolFailed
	}
	if code, ok := item.num("exitCode"); ok && code != 0 {
		return agentwire.ToolFailed
	}
	return agentwire.ToolCompleted
}

// setChanges splits a fileChange's changes into the call's input (path and
// kind) and its diffs.
func setChanges(tool *agentwire.Tool, changes []json.RawMessage) {
	type change struct {
		Path string          `json:"path"`
		Kind json.RawMessage `json:"kind"`
	}
	input := struct {
		Changes []change `json:"changes"`
	}{Changes: make([]change, 0, len(changes))}
	tool.Diffs = nil
	for _, raw := range changes {
		c := parse(raw)
		path := c.str("path")
		if path == "" {
			continue
		}
		input.Changes = append(input.Changes, change{Path: path, Kind: c.raw("kind")})
		diff := c.str("diff")
		// Codex sends whole file contents for adds and deletes, not hunks.
		switch c.obj("kind").str("type") {
		case "add":
			diff = linediff.Unified(path, "", diff)
		case "delete":
			diff = linediff.Unified(path, diff, "")
		}
		if diff != "" {
			tool.Diffs = append(tool.Diffs, agentwire.Diff{Path: path, Patch: diff})
		}
	}
	tool.Input = jsonOf(input)
}

func jsonOf(v any) json.RawMessage { return json.RawMessage(agentwire.Frame(v)) }

// plan stores the turn's one plan row.
func (t *turn) plan(entries []agentwire.PlanEntry) []agentwire.Event {
	if len(entries) == 0 {
		return nil
	}
	return []agentwire.Event{upsert(&agentwire.Item{ID: t.rowID("plan"), Kind: agentwire.ItemPlan, Plan: entries})}
}

func planStatus(s string) agentwire.PlanStatus {
	switch s {
	case "inProgress", "in_progress":
		return agentwire.PlanInProgress
	case "completed":
		return agentwire.PlanCompleted
	}
	return agentwire.PlanPending
}

// planLines reads a plan item's markdown as one entry per line, without its
// list markers.
func planLines(text string) []agentwire.PlanEntry {
	var out []agentwire.PlanEntry
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSpace(strings.TrimLeft(line, "#-*+"))
		if i := strings.IndexAny(line, ".)"); i > 0 && strings.Trim(line[:i], "0123456789") == "" {
			line = strings.TrimSpace(line[i+1:])
		}
		status := agentwire.PlanPending
		if rest, ok := strings.CutPrefix(line, "[ ]"); ok {
			line = strings.TrimSpace(rest)
		} else if len(line) >= 3 && (line[:3] == "[x]" || line[:3] == "[X]") {
			line, status = strings.TrimSpace(line[3:]), agentwire.PlanCompleted
		}
		if line != "" {
			out = append(out, agentwire.PlanEntry{Text: line, Status: status})
		}
	}
	return out
}

// compacted reports a compaction once per turn: Codex announces one both as
// a contextCompaction item and as thread/compacted.
func (t *turn) compacted() []agentwire.Event {
	return []agentwire.Event{upsert(&agentwire.Item{
		ID:   t.rowID("compacted"),
		Kind: agentwire.ItemNotice,
		Tone: agentwire.ToneInfo,
		Text: "Context compacted",
	})}
}
