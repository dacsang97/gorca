package chatpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// timeline is the journal's rows as the pane draws them.
type timeline struct {
	// rows are the rows of the list, top to bottom, ids their ItemIDs, and
	// at the place of each in the list.
	rows []*orcarpc.ChatItem
	ids  []string
	at   map[string]int
	// prompts are the ItemIDs of the messages the user wrote.
	prompts []string
	// children are the rows drawn inside a tool row, by its ItemID.
	children map[string][]*orcarpc.ChatItem
	byID     map[string]*orcarpc.ChatItem
	// asking says an approval or a question waits for the user.
	asking bool
	// closes marks, by row, the reply that ends the agent's answer to a
	// message: the one that takes the answer's actions.
	closes []bool
	// latest is the row of the reply no message came after, or -1.
	latest int
}

// buildTimeline arranges journal rows for drawing: a row that came out of
// a tool goes under that tool, and a turn's row goes after the rows of its
// turn, where its timer and its outcome read as the turn's last line.
func buildTimeline(rows []*orcarpc.ChatItem) timeline {
	t := timeline{
		rows:     make([]*orcarpc.ChatItem, 0, len(rows)),
		children: make(map[string][]*orcarpc.ChatItem),
		byID:     make(map[string]*orcarpc.ChatItem, len(rows)),
	}
	for _, it := range rows {
		t.byID[it.ItemID] = it
		if kind := it.Body.Kind; (kind == "approval" || kind == "question") && promptState(&it.Body) == "pending" {
			t.asking = true
		}
	}
	var turn *orcarpc.ChatItem
	flush := func() {
		if turn != nil {
			t.rows = append(t.rows, turn)
			turn = nil
		}
	}
	for _, it := range rows {
		if parent := t.byID[it.ParentItemID]; parent != nil && parent.Body.Kind == "tool-call" {
			t.children[parent.ItemID] = append(t.children[parent.ItemID], it)
			continue
		}
		if it.Body.Kind == "turn" {
			flush()
			turn = it
			continue
		}
		if blank(it) {
			continue
		}
		if turn != nil {
			// A running turn keeps rows that name no turn above its line.
			if scope := it.TurnItemID(); scope != turn.ItemID && (scope != "" || turn.Body.State != "running") {
				flush()
			}
		}
		if it.Body.Kind == "message" && it.Body.Role == "user" && !botCreated(&it.Body) {
			t.prompts = append(t.prompts, it.ItemID)
		}
		t.rows = append(t.rows, it)
	}
	flush()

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
