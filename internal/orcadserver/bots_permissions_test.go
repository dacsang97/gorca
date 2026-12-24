package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// callAs calls a bots method as the given principal (nil: this computer's bare socket).
func (e *botsTestEnv) callAs(t *testing.T, p *paired.Principal, method string, params map[string]any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	raw, _ := json.Marshal(params)
	ctx := context.Background()
	if p != nil {
		ctx = withRPCPrincipal(ctx, p)
	}
	out, rpcErr, _ := e.srv.dispatchBotsDomain(ctx, reqOf(method, raw))
	if rpcErr != nil {
		return nil, rpcErr
	}
	return asMap(out), nil
}

// fakeOwnerDialog stands in for orcad's own confirmation; answer runs while the owner is asked.
func fakeOwnerDialog(t *testing.T, answer func(title, detail string) error) *[]string {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	old := ownerDialog
	ownerDialog = func(_ context.Context, title, _, detail string) error {
		mu.Lock()
		asked = append(asked, title+"\n"+detail)
		mu.Unlock()
		return answer(title, detail)
	}
	t.Cleanup(func() { ownerDialog = old })
	return &asked
}

func botByID(t *testing.T, e *botsTestEnv, id string) map[string]any {
	t.Helper()
	for _, b := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
		if m := b.(map[string]any); m["id"] == id {
			return m
		}
	}
	t.Fatalf("no bot %s", id)
	return nil
}

func TestBotPermissionIsTheOwnersAndFullAccessIsConfirmedHere(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "claude"})["bot"].(map[string]any)["id"].(string)
	phone := &paired.Principal{Scope: "mobile"}
	update := func(p *paired.Principal, updates map[string]any) *orcarpc.RPCError {
		t.Helper()
		_, rpcErr := e.callAs(t, p, "bots.update", map[string]any{"botId": id, "updates": updates})
		return rpcErr
	}
	// No one but the owner's app changes the mode, down or up: not a bare socket, not an agent.
	allow := true
	asked := fakeOwnerDialog(t, func(string, string) error {
		if allow {
			return nil
		}
		return errOwnerDeclined
	})
	if rpcErr := update(nil, map[string]any{"permissionMode": "acceptEdits"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("bare socket: %+v", rpcErr)
	}
	raw, _ := json.Marshal(map[string]any{"botId": id, "callerToolToken": "tt_x", "updates": map[string]any{"permissionMode": "acceptEdits"}})
	if _, rpcErr, _ := e.srv.dispatchBotsDomain(withRPCPrincipal(context.Background(), phone), reqOf("bots.update", raw)); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("an agent's tool token: %+v", rpcErr)
	}
	if len(*asked) != 0 {
		t.Fatalf("asked before any raise: %v", *asked)
	}
	// Old fields keep their contract.
	if rpcErr := update(nil, map[string]any{"name": "Scout Two"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}

	// A raise asks the owner on this computer even from a paired phone; a no leaves the bot as it was.
	allow = false
	if rpcErr := update(phone, map[string]any{"permissionMode": "full-access"}); rpcErr == nil || rpcErr.Code != "not_confirmed" {
		t.Fatalf("declined: %+v", rpcErr)
	}
	if b := botByID(t, e, id); b["permissionMode"] == "full-access" || b["permissionRevision"] != nil {
		t.Fatalf("declined raise saved: %v", b)
	}
	allow = true
	if rpcErr := update(phone, map[string]any{"permissionMode": "full-access"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	b := botByID(t, e, id)
	if b["permissionMode"] != "full-access" || b["permissionRevision"] != float64(1) {
		t.Fatalf("after the raise: %v", b)
	}
	last := (*asked)[len(*asked)-1]
	for _, want := range []string{"Scout Two", "Claude", "computer", "Every chat", "automation", "URLs", "outside the bot's folder", "commands"} {
		if !strings.Contains(last, want) {
			t.Fatalf("the confirmation does not say %q:\n%s", want, last)
		}
	}
	// The same mode again changes nothing and asks nothing.
	n := len(*asked)
	if rpcErr := update(phone, map[string]any{"permissionMode": "full-access"}); rpcErr != nil || len(*asked) != n {
		t.Fatalf("repeat: %+v, asked %d", rpcErr, len(*asked)-n)
	}

	// Another agent never inherits Full access: an agent change alone drops to Ask.
	if rpcErr := update(nil, map[string]any{"agent": "codex"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if b := botByID(t, e, id); b["agent"] != "codex" || b["permissionMode"] != "default" || b["permissionRevision"] != float64(2) {
		t.Fatalf("after the agent change: %v", b)
	}
	// Asking for both is confirmed for the new agent.
	if rpcErr := update(phone, map[string]any{"agent": "omp", "permissionMode": "full-access"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if last := (*asked)[len(*asked)-1]; !strings.Contains(last, "Oh My Pi") {
		t.Fatalf("confirmed for the wrong agent:\n%s", last)
	}
	// Oh My Pi offers Ask and Full access only; aliases are never accepted.
	for _, mode := range []string{"acceptEdits", "plan", "bypassPermissions", "yolo"} {
		if rpcErr := update(phone, map[string]any{"permissionMode": mode}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
			t.Fatalf("omp %s: %+v", mode, rpcErr)
		}
	}
	// Lowering needs the owner, not a confirmation.
	n = len(*asked)
	if rpcErr := update(phone, map[string]any{"permissionMode": "default"}); rpcErr != nil || len(*asked) != n {
		t.Fatalf("lower: %+v", rpcErr)
	}
	if rpcErr := update(nil, map[string]any{"permissionRevision": 99}); rpcErr == nil {
		t.Fatal("a client wrote the revision")
	}
	// A mode the new agent would run as something else drops to Ask with the agent alone.
	if rpcErr := update(nil, map[string]any{"agent": "claude"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if rpcErr := update(phone, map[string]any{"permissionMode": "plan"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if rpcErr := update(nil, map[string]any{"agent": "codex"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if b := botByID(t, e, id); b["permissionMode"] != "default" {
		t.Fatalf("plan carried to codex: %v", b)
	}
	// Creating never grants Full access.
	if _, rpcErr := e.call(t, "bots.create", map[string]any{"name": "Wide", "permissionMode": "full-access"}); rpcErr == nil {
		t.Fatal("created with Full access")
	}
}

// A change while the owner is asked, even one undone, makes the confirmation stale.
func TestBotFullAccessConfirmationGoesStale(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Racer", "agent": "claude"})["bot"].(map[string]any)["id"].(string)
	phone := &paired.Principal{Scope: "mobile"}
	fakeOwnerDialog(t, func(string, string) error {
		for _, mode := range []string{"acceptEdits", "default"} {
			if _, rpcErr := e.callAs(t, phone, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": mode}}); rpcErr != nil {
				t.Errorf("meanwhile: %+v", rpcErr)
			}
		}
		return nil
	})
	if _, rpcErr := e.callAs(t, phone, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "full-access"}}); rpcErr == nil || rpcErr.Code != "bot_changed" {
		t.Fatalf("stale confirmation: %+v", rpcErr)
	}
	if b := botByID(t, e, id); b["permissionMode"] != "default" || b["permissionRevision"] != float64(2) {
		t.Fatalf("after: %v", b)
	}
}

// Full access reaches each agent's launch; Oh My Pi keeps its tool list and asks, and orcad's ACP
// driver answers its requests.
func TestBotFullAccessLaunch(t *testing.T) {
	claude := strings.Join(relayAgentArgs("claude", "", "", botFullAccess, nil, "", true, "/home/bot"), " ")
	if !strings.Contains(claude, "--dangerously-skip-permissions") || !strings.Contains(claude, "--permission-mode default") || !strings.Contains(claude, "--setting-sources user") {
		t.Fatalf("claude: %s", claude)
	}
	codex := strings.Join(relayAgentArgs("codex", "", "", botFullAccess, nil, "", true, "/home/bot"), " ")
	if !strings.Contains(codex, `approval_policy="never"`) || !strings.Contains(codex, `sandbox_mode="danger-full-access"`) || strings.Contains(codex, "workspace-write") {
		t.Fatalf("codex: %s", codex)
	}
	omp := strings.Join(relayAgentArgs("omp", "", "", botFullAccess, nil, "", true, "/home/bot"), " ")
	if omp != strings.Join(relayAgentArgs("omp", "", "", "default", nil, "", true, "/home/bot"), " ") || !strings.Contains(omp, "--approval-mode always-ask") {
		t.Fatalf("omp: %s", omp)
	}
}

// Each turn starts with the bot's mode as it is then; a look around always asks.
func TestBotTurnTakesTheModeOfTheRecord(t *testing.T) {
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Turner"})["bot"].(map[string]any)
	id := bot["id"].(string)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	fakeOwnerDialog(t, func(string, string) error { return nil })
	if _, rpcErr := e.callAs(t, &paired.Principal{Scope: "mobile"}, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "full-access"}}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	e.send(t, context.Background(), sid, "go")
	if got := e.lastSend(t).perm; got != botFullAccess {
		t.Fatalf("turn after the raise ran with %q", got)
	}
	e.m.mu.Lock()
	e.m.sessions[sid].Bot.LookAround = true
	e.m.sessions[sid].Status, e.m.sessions[sid].AwaitingTurnEnd = "idle", false
	e.m.mu.Unlock()
	e.send(t, context.Background(), sid, "look")
	if got := e.lastSend(t).perm; got != "default" {
		t.Fatalf("a look around ran with %q", got)
	}
}

// A chat's frames name the mode its running turn started with, which a change to the bot leaves be.
func TestBotChatTellsTheRunningTurnsMode(t *testing.T) {
	e := newBotChatEnv(t)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Turner"})["bot"].(map[string]any)["id"].(string)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	fakeOwnerDialog(t, func(string, string) error { return nil })
	setMode := func(mode string) {
		t.Helper()
		if _, rpcErr := e.callAs(t, &paired.Principal{Scope: "mobile"}, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": mode}}); rpcErr != nil {
			t.Fatal(rpcErr)
		}
	}
	told := func() any {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return agentSessionHistoryPageLocked(e.m.sessions[sid], "tail", nil, journalHistoryInitialLimit)["turnPermissionMode"]
	}
	setMode("full-access")
	e.send(t, context.Background(), sid, "go")
	setMode("default")
	if got := told(); got != botFullAccess {
		t.Fatalf("running turn tells %v", got)
	}
	e.m.mu.Lock()
	e.m.sessions[sid].Status, e.m.sessions[sid].AwaitingTurnEnd = "idle", false
	e.m.mu.Unlock()
	if got := told(); got != nil {
		t.Fatalf("between turns it tells %v", got)
	}
}
