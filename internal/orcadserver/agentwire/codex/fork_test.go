package codex

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

func forkOpts() agentwire.Options {
	return agentwire.Options{
		Cwd: "/work", Model: "gpt-5.5", Permission: agentwire.PermissionAsk,
		Fork: &agentwire.Fork{SessionID: "thr_src", ThroughTurnID: "turn_2"},
	}
}

func TestForkCopiesTheThreadThroughTheTurn(t *testing.T) {
	o := forkOpts()
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "what is the hint?", ForkFallback: "[excerpt]"}, o)
	_, out := d.Apply([]byte(`{"id":1,"result":{}}`))
	wantJSON(t, one(t, out), `{"method":"thread/fork","id":2,"params":{"threadId":"thr_src","lastTurnId":"turn_2","cwd":"/work",
		"approvalPolicy":"on-request","sandbox":"read-only","approvalsReviewer":"user","threadSource":"user","model":"gpt-5.5","excludeTurns":true}}`)

	events, out := d.Apply([]byte(`{"id":2,"result":{"thread":{"id":"thr_copy"}}}`))
	wantKinds(t, events, agentwire.SessionBound)
	if events[0].ProviderSessionID != "thr_copy" {
		t.Fatalf("bound to %q", events[0].ProviderSessionID)
	}
	// The copy holds the conversation: the turn goes out as typed, without the excerpt.
	f := one(t, out)
	input := params(t, f)["input"].([]any)[0].(map[string]any)
	if f["method"] != "turn/start" || params(t, f)["threadId"] != "thr_copy" || input["text"] != "what is the hint?" {
		t.Fatalf("held turn = %v", f)
	}
	// Codex's id of the turn is reported, so a later fork can name it.
	events, _ = d.Apply([]byte(`{"id":3,"result":{"turn":{"id":"turn_9"}}}`))
	wantKinds(t, events, agentwire.TurnBound)
	if events[0].ProviderTurnID != "turn_9" {
		t.Fatalf("turn id %q", events[0].ProviderTurnID)
	}
}

func TestRefusedForkStartsNewThreadWithTheExcerpt(t *testing.T) {
	o := forkOpts()
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "what is the hint?", ForkFallback: "[excerpt]"}, o)
	d.Apply([]byte(`{"id":1,"result":{}}`))
	events, out := d.Apply([]byte(`{"id":2,"error":{"code":-32600,"message":"no rollout found for thread id thr_src"}}`))
	wantKinds(t, events, agentwire.ForkFailed, agentwire.ItemUpsert)
	if n := events[1].Item; n.Kind != agentwire.ItemNotice || n.Tone != agentwire.ToneWarning || !strings.Contains(n.Text, "sent with yours instead") {
		t.Fatalf("notice = %+v", n)
	}
	if f := one(t, out); f["method"] != "thread/start" || params(t, f)["threadId"] != nil {
		t.Fatalf("fallback = %v", f)
	}
	_, out = d.Apply([]byte(`{"id":3,"result":{"thread":{"id":"thr_new"}}}`))
	input := params(t, one(t, out))["input"].([]any)[0].(map[string]any)
	if input["text"] != "[excerpt]\n\nwhat is the hint?" {
		t.Fatalf("turn text %q", input["text"])
	}
	// A copy named as its own source is no copy.
	d = New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi", ForkFallback: "[excerpt]"}, o)
	d.Apply([]byte(`{"id":1,"result":{}}`))
	events, out = d.Apply([]byte(`{"id":2,"result":{"thread":{"id":"thr_src"}}}`))
	wantKinds(t, events, agentwire.ForkFailed, agentwire.ItemUpsert)
	if f := one(t, out); f["method"] != "thread/start" {
		t.Fatalf("fallback = %v", f)
	}
}

func TestResumeIgnoresFork(t *testing.T) {
	o := forkOpts()
	o.ResumeID = "thr_own"
	d := New()
	d.Start(o)
	_, out := d.Apply([]byte(`{"id":1,"result":{}}`))
	if f := one(t, out); f["method"] != "thread/resume" || params(t, f)["threadId"] != "thr_own" {
		t.Fatalf("open = %v", f)
	}
}

func TestRetriedHandshakeDoesNotForkAgain(t *testing.T) {
	o := forkOpts()
	d := New()
	d.Start(o)
	d.Turn(agentwire.Turn{MessageID: "m1", Text: "hi", ForkFallback: "[excerpt]"}, o)
	d.Apply([]byte(`{"id":1,"error":{"code":-32000,"message":"boom"}}`))
	// The next turn already carries the excerpt: it starts a thread of its own.
	out := d.Turn(agentwire.Turn{MessageID: "m2", Text: "[excerpt]\n\nhi"}, o)
	if f := decode(t, out[0]); f["method"] != "initialize" {
		t.Fatalf("retry = %v", f)
	}
	_, out = d.Apply([]byte(`{"id":2,"result":{}}`))
	if f := one(t, out); f["method"] != "thread/start" {
		t.Fatalf("open = %v", f)
	}
}
