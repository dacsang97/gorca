package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Inspect the paired wire before any client-side filtering and replay it through
// the desktop journal. Neither reader should see a partial or completed marker.
func TestBotQuietStreamAndReconnect(t *testing.T) {
	for _, mode := range []string{"whole", "append"} {
		t.Run(mode, func(t *testing.T) {
			c := newScriptedChat(t)
			c.rec.Bot = &botSessionState{BotID: "bot"}
			frames := c.subscribe(mode == "append")
			var journal orcarpc.ChatJournal
			apply := func(frame any) {
				t.Helper()
				b, err := json.Marshal(frame)
				if err != nil || strings.Contains(string(b), "NO_RE") || !journal.Apply(b) {
					t.Fatalf("leaked marker or unusable frame: %s (%v)", b, err)
				}
			}
			apply(c.m.snapshotEventLocked(c.rec))
			for _, chunk := range []string{"**NO_RE", "PLY**"} {
				c.feed(chunk, textDelta("answer", chunk))
				apply(nextChatFrame(t, frames))
				if journal.Row("answer") != nil || !journal.Working {
					t.Fatal("a growing marker showed as a row or ended the turn")
				}
			}
			c.feed("closed", agentwire.Event{Kind: agentwire.ItemUpsert, Item: &agentwire.Item{ID: "answer", Kind: agentwire.ItemAssistant, Text: "**NO_REPLY**"}})
			apply(nextChatFrame(t, frames))
			if journal.Row("answer") != nil {
				t.Fatal("reported silence before the turn ended")
			}
			c.feed("end", agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})
			apply(nextChatFrame(t, frames))
			if row := journal.Row("answer"); journal.Working || row == nil || row.Body.Kind != "status" || row.Body.Text != "Nothing to report" {
				t.Fatalf("direct silent turn: %+v", row)
			}
			apply(c.m.snapshotEventLocked(c.rec))
			if row := journal.Row("answer"); row == nil || row.Body.Kind != "status" || c.rec.TurnReceipts["turn"].ReplyText != "**NO_REPLY**" {
				t.Fatal("reconnect changed the result or lost the internal quiet receipt")
			}
		})
	}
}

func TestBotStreamRestoresRealWordsAndDropsQuietTail(t *testing.T) {
	c := newScriptedChat(t)
	c.rec.Bot = &botSessionState{BotID: "bot"}
	frames := c.subscribe(true)
	var journal orcarpc.ChatJournal
	snap, _ := json.Marshal(c.m.snapshotEventLocked(c.rec))
	if !journal.Apply(snap) {
		t.Fatal("snapshot rejected")
	}
	for _, chunk := range []string{"NO_RE", "TRY: đã xong.", "\n\nNO_RE", "PLY"} {
		c.feed(chunk, textDelta("a", chunk))
		b, _ := json.Marshal(nextChatFrame(t, frames))
		if !journal.Apply(b) {
			t.Fatalf("append rejected: %s", b)
		}
		if row := journal.Row("a"); chunk != "NO_RE" && (row == nil || row.Body.MessageText() != "NO_RETRY: đã xong.") {
			t.Fatalf("wrong visible text after %q: %+v", chunk, row)
		}
	}
	c.feed("end", textDelta("quiet", "NO_REPLY"), agentwire.Event{Kind: agentwire.TurnEnded, Outcome: agentwire.Completed})
	b, _ := json.Marshal(nextChatFrame(t, frames))
	if !journal.Apply(b) || journal.Row("quiet") != nil || journal.Working {
		t.Fatalf("redundant quiet acknowledgement: %s", b)
	}
	if got := c.m.structuredAlertRequest("workspace", "chat", "done").AgentLastAssistant; got != "" {
		t.Fatalf("quiet notification quoted %q", got)
	}
}

func TestBotQuietHistoryAndAgentReads(t *testing.T) {
	m, rec := newAgentSessionHistoryWireTestManager(t)
	t.Cleanup(m.Close)
	rec.Bot = &botSessionState{BotID: "bot"}
	mail := botMailTurnText([]orchMessage{{ID: "msg_1", Type: "status", Body: "Build passed."}}, "gorca")
	rec.QueuedMessages = []queuedUserMessage{{MessageID: "mail_msg_1", Text: mail}}
	rec.Items = []*agentRenderItem{
		{ID: "mail_msg_0", Kind: rowUser, TurnID: "turn", Text: mail},
		{ID: "turn", Kind: rowTurn, Outcome: "success"},
		{ID: "a", Kind: rowAssistant, TurnID: "turn", Text: "Posted.\nNO_REPLY", BotReply: true, Images: []string{"shot.png"}},
		{ID: "end", Kind: rowAssistant, TurnID: "turn", Text: "NO_REPLY"},
	}
	for _, method := range []string{"agentSession.history", "agentSession.item", "agent.show", "agent.read"} {
		req := localrpc.Request{Method: method, Params: json.RawMessage(`{"sessionId":"chat","itemId":"end"}`)}
		var out any
		var err *orcarpc.RPCError
		if strings.HasPrefix(method, "agent.") {
			out, err = m.chatConversation(req)
		} else {
			out, err, _ = m.dispatch(context.Background(), nil, req)
		}
		b, marshalErr := json.Marshal(out)
		if err != nil || marshalErr != nil || strings.Contains(string(b), botQuietMarker) || strings.Contains(string(b), "Nothing to report") {
			t.Fatalf("%s: %s, %v, %v", method, b, err, marshalErr)
		}
		if method == "agentSession.item" {
			if out.(map[string]any)["item"] != nil {
				t.Fatalf("quiet item still readable: %s", b)
			}
		} else if !strings.Contains(string(b), "Posted.") || !strings.Contains(string(b), "Build passed.") {
			t.Fatalf("lost real content: %s", b)
		}
	}
	page := agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","limit":1}`)
	if len(page["items"].([]any)) != 0 || page["window"].(map[string]any)["nextCursor"].(journalCursor).Sequence != 4 {
		t.Fatalf("quiet-only window skipped a position: %v", page)
	}
	page = agentSessionHistoryPageOf(t, m, `{"sessionId":"chat","direction":"before","cursor":{"epoch":"ep_1","sequence":4},"limit":1}`)
	blocks := agentSessionBodyOf(t, page, "a")["blocks"].([]any)
	if len(blocks) != 2 || blocks[0].(map[string]any)["text"] != "Posted." || blocks[1].(map[string]any)["path"] != "shot.png" {
		t.Fatalf("interim reply or attachment lost: %v", blocks)
	}
	if excerpt := handoffPromptWith(rec, forkPreamble); strings.Contains(excerpt, botQuietMarker) || !strings.Contains(excerpt, "Posted.") {
		t.Fatalf("fork reintroduced a marker: %q", excerpt)
	}
	if _, why := forkBoundaryLocked(rec, "end"); why == "" {
		t.Fatal("allowed a fork from a hidden row")
	}
	rec.Items[0].Text = "NO_REPLY"
	if got := storedItemsLocked(rec)[0].Text; got != "NO_REPLY" {
		t.Fatal("rewrote user text")
	}
	rec.Bot = nil
	if got := storedItemsLocked(rec)[3].Text; got != "NO_REPLY" {
		t.Fatal("rewrote an ordinary agent's words")
	}
}
