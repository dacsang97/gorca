package chatpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// foldCount summarizes the intermediate rows folded behind a settled turn bar.
type foldCount struct {
	tools, thoughts, approvals, other int
}

func (c foldCount) total() int {
	return c.tools + c.thoughts + c.approvals + c.other
}

func (c *foldCount) add(it *orcarpc.ChatItem) {
	switch it.Body.Kind {
	case "tool-call":
		c.tools++
	case "message":
		if it.Body.Role == "reasoning" {
			c.thoughts++
			return
		}
		c.other++
	case "approval":
		c.approvals++
	default:
		c.other++
	}
}

func (c foldCount) summary() string {
	var parts []string
	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(c.tools, "tool call", "tool calls")
	add(c.thoughts, "thought", "thoughts")
	add(c.approvals, "approval", "approvals")
	add(c.other, "step", "steps")
	return strings.Join(parts, ", ")
}

// timeline is the journal's rows as the pane draws them.
type timeline struct {
	// rows are the visible rows of the list, top to bottom, ids their
	// ItemIDs, and at the place of each in the list.
	rows []*orcarpc.ChatItem
	ids  []string
	at   map[string]int
	// prompts are the ItemIDs of the messages the user wrote.
	prompts []string
	// children are the rows drawn inside a tool row, by its ItemID.
	children map[string][]*orcarpc.ChatItem
	// byID holds every journal row, including ones folded behind a turn bar,
	// so individual row disclosure state survives collapsing a turn.
	byID map[string]*orcarpc.ChatItem
	// foldable marks settled turn rows that hide intermediate work; foldCounts
	// summarizes what each foldable turn hides.
	foldable   map[string]bool
	foldCounts map[string]foldCount
	// asking says an approval or a question waits for the user.
	asking bool
	// closes marks, by row, the reply that ends the agent's answer to a
	// message: the one that takes the answer's actions.
	closes []bool
	// latest is the row of the reply no message came after, or -1.
	latest int
}

// buildTimeline arranges journal rows for drawing: a row that came out of
// a tool goes under that tool, a settled turn with intermediate work folds
// those steps behind its turn bar right above the answer, and a running or
// non-foldable turn's row stays after its rows.
func buildTimeline(rows []*orcarpc.ChatItem, expanded map[string]bool) timeline {
	t := timeline{
		rows:       make([]*orcarpc.ChatItem, 0, len(rows)),
		children:   make(map[string][]*orcarpc.ChatItem),
		byID:       make(map[string]*orcarpc.ChatItem, len(rows)),
		foldable:   make(map[string]bool),
		foldCounts: make(map[string]foldCount),
	}
	turns := make(map[string]*orcarpc.ChatItem)
	for _, it := range rows {
		t.byID[it.ItemID] = it
		switch it.Body.Kind {
		case "turn":
			turns[it.ItemID] = it
		case "approval", "question":
			if promptState(&it.Body) == "pending" {
				t.asking = true
			}
		}
	}

	// Collect top-level rows in drawing order, identifying children of tools.
	top := make([]*orcarpc.ChatItem, 0, len(rows))
	for _, it := range rows {
		if parent := t.byID[it.ParentItemID]; parent != nil && parent.Body.Kind == "tool-call" {
			t.children[parent.ItemID] = append(t.children[parent.ItemID], it)
			continue
		}
		if it.Body.Kind != "turn" && blank(it) {
			continue
		}
		top = append(top, it)
	}

	// Derive each settled turn's kept answer row(s): the last assistant prose
	// before a user steer, a question, or the end of the turn.
	answers := make(map[string]bool)
	latestAnswer := make(map[string]string)
	for _, it := range top {
		turnID := it.TurnItemID()
		if turnID == "" {
			continue
		}
		turnRow := turns[turnID]
		if turnRow == nil || turnRow.Body.State == "running" {
			continue
		}
		body := &it.Body
		switch {
		case body.Kind == "message" && body.Role == "user":
			if id := latestAnswer[turnID]; id != "" {
				answers[id] = true
				delete(latestAnswer, turnID)
			}
		case body.Kind == "question":
			if id := latestAnswer[turnID]; id != "" {
				answers[id] = true
				delete(latestAnswer, turnID)
			}
		case body.Kind == "message" && body.Role == "assistant" && (strings.TrimSpace(body.MessageText()) != "" || len(pictures(body.Blocks)) > 0):
			latestAnswer[turnID] = it.ItemID
		}
	}
	for _, id := range latestAnswer {
		answers[id] = true
	}

	// Mark intermediate rows inside settled turns as foldable.
	foldedItem := make(map[string]bool)
	for _, it := range top {
		if it.Body.Kind == "turn" {
			continue
		}
		turnID := it.TurnItemID()
		if turnID == "" {
			continue
		}
		turnRow := turns[turnID]
		if turnRow == nil || turnRow.Body.State == "running" {
			continue
		}
		if keepsOutsideTurnFold(it, answers) {
			continue
		}
		foldedItem[it.ItemID] = true
		c := t.foldCounts[turnID]
		c.add(it)
		t.foldCounts[turnID] = c
	}
	for turnID, c := range t.foldCounts {
		if c.total() > 0 {
			t.foldable[turnID] = true
		}
	}

	// Emit visible rows. A foldable settled turn places its bar right before
	// its first folded row (under the prompt, above the final answer); other
	// turns keep their bar after their rows.
	var turn *orcarpc.ChatItem
	emittedTurn := make(map[string]bool)
	flush := func() {
		if turn != nil {
			if !emittedTurn[turn.ItemID] {
				t.rows = append(t.rows, turn)
				emittedTurn[turn.ItemID] = true
			}
			turn = nil
		}
	}
	for _, it := range top {
		if it.Body.Kind == "turn" {
			flush()
			if t.foldable[it.ItemID] {
				// Placed at the turn's first folded row below.
				continue
			}
			turn = it
			continue
		}
		if turn != nil {
			// A running turn keeps rows that name no turn above its line.
			if scope := it.TurnItemID(); scope != turn.ItemID && (scope != "" || turn.Body.State != "running") {
				flush()
			}
		}
		if turnID := it.TurnItemID(); foldedItem[it.ItemID] {
			if !emittedTurn[turnID] && turns[turnID] != nil {
				t.rows = append(t.rows, turns[turnID])
				emittedTurn[turnID] = true
			}
			if !expanded[turnID] {
				continue
			}
		}
		if it.Body.Kind == "message" && it.Body.Role == "user" && !botCreated(&it.Body) {
			t.prompts = append(t.prompts, it.ItemID)
		}
		t.rows = append(t.rows, it)
	}
	flush()
	for turnID := range t.foldable {
		if !emittedTurn[turnID] && turns[turnID] != nil {
			t.rows = append(t.rows, turns[turnID])
		}
	}

	t.ids, t.at = make([]string, len(t.rows)), make(map[string]int, len(t.rows))
	for i, it := range t.rows {
		t.ids[i], t.at[it.ItemID] = it.ItemID, i
	}
	t.closes, t.latest = make([]bool, len(t.rows)), -1
	answered, last := false, true
	for i := len(t.rows) - 1; i >= 0; i-- {
		body := &t.rows[i].Body
		switch {
		case body.Kind != "message":
		case body.Role == "user":
			answered, last = false, false
		case body.Role == "assistant" && !answered && strings.TrimSpace(body.MessageText()) != "":
			t.closes[i], answered = true, true
			if last {
				t.latest = i
			}
		}
	}
	return t
}

// keepsOutsideTurnFold reports rows that remain visible even when their
// settled turn is collapsed behind its duration bar.
func keepsOutsideTurnFold(it *orcarpc.ChatItem, answers map[string]bool) bool {
	if answers[it.ItemID] {
		return true
	}
	body := &it.Body
	switch body.Kind {
	case "message":
		return body.Role == "user"
	case "question":
		return true
	case "approval":
		return promptState(body) == "pending"
	case "status":
		return body.Presentation == "plan-document" || body.Tone == "error" || switchesAgent(body)
	}
	return false
}

// botCreatedNotice stands in for the runtime's first turn to a new bot, in the chat and in lists.
const botCreatedNotice = "Getting set up"

// botCreated reports the runtime's own first turn to a new bot.
func botCreated(body *orcarpc.ChatBody) bool {
	return body.Kind == "message" && body.Role == "user" && body.Origin == "bot-created"
}

// blank reports rows that would draw nothing.
func blank(it *orcarpc.ChatItem) bool {
	body := &it.Body
	switch body.Kind {
	case "message":
		if body.Role == "reasoning" || body.State == "running" {
			return false
		}
		return strings.TrimSpace(body.MessageText()) == "" && len(pictures(body.Blocks)) == 0
	case "status":
		return strings.TrimSpace(body.Text) == "" && !switchesAgent(body)
	case "tool-call", "diff", "approval", "question":
		return false
	}
	return true
}
