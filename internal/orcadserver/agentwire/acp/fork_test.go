package acp

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const ompSource = "01a28dde-0000-7000-8000-000000000001"

func forkOpts() agentwire.Options {
	return agentwire.Options{Cwd: "/w", Fork: &agentwire.Fork{SessionID: ompSource}}
}

// promptText is the text of a session/prompt frame.
func promptText(t *testing.T, frame string) string {
	t.Helper()
	var m struct {
		Method string `json:"method"`
		Params struct {
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(frame), &m); err != nil || m.Method != "session/prompt" || len(m.Params.Prompt) == 0 {
		t.Fatalf("not a prompt: %s", frame)
	}
	return m.Params.Prompt[0].Text
}

func TestForkCopiesTheConversation(t *testing.T) {
	o := forkOpts()
	h := harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "what is the hint?", ForkFallback: "[excerpt]"}, o)
	_, frames := h.apply(ompInit)
	sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":2,"method":"session/fork","params":{"sessionId":"`+ompSource+`","cwd":"/w","mcpServers":[]}}`)
	events, frames := h.apply(ompNew)
	wantKinds(t, events, agentwire.SessionBound, agentwire.CatalogChanged)
	if events[0].ProviderSessionID != ompSession {
		t.Fatalf("bound %q", events[0].ProviderSessionID)
	}
	if got := promptText(t, one(t, frames)); got != "what is the hint?" {
		t.Fatalf("prompt %q", got)
	}
}

func TestForkFallsBackToTheExcerpt(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		o := forkOpts()
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "what is the hint?", ForkFallback: "[excerpt]"}, o)
		h.apply(ompInit)
		events, frames := h.apply(`{"jsonrpc":"2.0","id":2,"error":{"code":-32002,"message":"Resource not found","data":{"details":"Session not found"}}}`)
		wantKinds(t, events, agentwire.ForkFailed, agentwire.ItemUpsert)
		if row := events[1].Item; row.Kind != agentwire.ItemNotice || !strings.Contains(row.Text, "sent with yours instead") {
			t.Fatalf("notice %+v", row)
		}
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":3,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`)
		_, frames = h.apply(strings.Replace(ompNew, `"id":2`, `"id":3`, 1))
		if got := promptText(t, one(t, frames)); got != "[excerpt]\n\nwhat is the hint?" {
			t.Fatalf("prompt %q", got)
		}
	})
	t.Run("not offered", func(t *testing.T) {
		o := forkOpts()
		h := harness{t, New(OMP)}
		h.d.Start(o)
		h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi", ForkFallback: "[excerpt]"}, o)
		events, frames := h.apply(strings.Replace(ompInit, `"fork":{},`, "", 1))
		wantKinds(t, events, agentwire.ForkFailed, agentwire.ItemUpsert)
		sameJSON(t, one(t, frames), `{"jsonrpc":"2.0","id":2,"method":"session/new","params":{"cwd":"/w","mcpServers":[]}}`)
		_, frames = h.apply(ompNew)
		if got := promptText(t, one(t, frames)); got != "[excerpt]\n\nhi" {
			t.Fatalf("prompt %q", got)
		}
	})
}

func TestRetriedHandshakeDoesNotForkAgain(t *testing.T) {
	o := forkOpts()
	h := harness{t, New(OMP)}
	h.d.Start(o)
	h.d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi", ForkFallback: "[excerpt]"}, o)
	events, _ := h.apply(`{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"boom"}}`)
	if e := ended(t, events); e.Outcome != agentwire.Failed {
		t.Fatalf("first turn %+v", e)
	}
	// The next turn carries the excerpt: the retried handshake opens a session of its own.
	frames := h.d.Turn(agentwire.Turn{MessageID: "m2", Text: "[excerpt]\n\nhi"}, o)
	if got := method(t, one(t, frames)); got != "initialize" {
		t.Fatalf("retry sent %s", got)
	}
	_, frames = h.apply(strings.Replace(ompInit, `"id":1`, `"id":2`, 1))
	if got := method(t, one(t, frames)); got != "session/new" {
		t.Fatalf("retry opened %s", got)
	}
}
