package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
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

// noOwnerDialog fails the test if orcad shows its own confirmation (and so macOS's owner check).
func noOwnerDialog(t *testing.T) {
	t.Helper()
	old := ownerDialog
	ownerDialog = func(_ context.Context, title, _, _ string) error {
		t.Errorf("orcad asked the owner: %s", title)
		return errOwnerDeclined
	}
	t.Cleanup(func() { ownerDialog = old })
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

// Only the owner's app picks a mode, and the pick is all Full access takes: no dialog, as in Orca.
func TestBotPermissionIsTheOwnersPick(t *testing.T) {
	noOwnerDialog(t)
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "claude"})["bot"].(map[string]any)["id"].(string)
	phone := &paired.Principal{Scope: "mobile"}
	update := func(p *paired.Principal, updates map[string]any) *orcarpc.RPCError {
		t.Helper()
		_, rpcErr := e.callAs(t, p, "bots.update", map[string]any{"botId": id, "updates": updates})
		return rpcErr
	}
	// No one but the owner's app changes the mode, down or up: not a bare socket, not an agent.
	for _, mode := range []string{"acceptEdits", "full-access"} {
		if rpcErr := update(nil, map[string]any{"permissionMode": mode}); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("bare socket, %s: %+v", mode, rpcErr)
		}
		raw, _ := json.Marshal(map[string]any{"botId": id, "callerToolToken": "tt_x", "updates": map[string]any{"permissionMode": mode}})
		if _, rpcErr, _ := e.srv.dispatchBotsDomain(withRPCPrincipal(context.Background(), phone), reqOf("bots.update", raw)); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("an agent's tool token, %s: %+v", mode, rpcErr)
		}
	}
	if b := botByID(t, e, id); b["permissionMode"] == "full-access" || b["permissionRevision"] != nil {
		t.Fatalf("a refused change was saved: %v", b)
	}
	// Old fields keep their contract.
	if rpcErr := update(nil, map[string]any{"name": "Scout Two"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}

	if rpcErr := update(phone, map[string]any{"permissionMode": "full-access"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	b := botByID(t, e, id)
	if b["permissionMode"] != "full-access" || b["permissionRevision"] != float64(1) {
		t.Fatalf("after the raise: %v", b)
	}
	// The same mode again changes nothing, so anyone may send it with other fields.
	if rpcErr := update(nil, map[string]any{"permissionMode": "full-access"}); rpcErr != nil {
		t.Fatalf("repeat: %+v", rpcErr)
	}
	if b := botByID(t, e, id); b["permissionRevision"] != float64(1) {
		t.Fatalf("after the repeat: %v", b)
	}
	// The same mode on another agent is a new pick, the owner's.
	if rpcErr := update(nil, map[string]any{"agent": "codex", "permissionMode": "full-access"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("full access carried to another agent: %+v", rpcErr)
	}

	// Another agent never inherits Full access: an agent change alone drops to Ask.
	if rpcErr := update(nil, map[string]any{"agent": "codex"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if b := botByID(t, e, id); b["agent"] != "codex" || b["permissionMode"] != "default" || b["permissionRevision"] != float64(2) {
		t.Fatalf("after the agent change: %v", b)
	}
	// The owner may pick both at once.
	if rpcErr := update(phone, map[string]any{"agent": "omp", "permissionMode": "full-access"}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if b := botByID(t, e, id); b["agent"] != "omp" || b["permissionMode"] != "full-access" {
		t.Fatalf("after both: %v", b)
	}
	// Oh My Pi offers Ask and Full access only; aliases are never accepted.
	for _, mode := range []string{"acceptEdits", "plan", "bypassPermissions", "yolo"} {
		if rpcErr := update(phone, map[string]any{"permissionMode": mode}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
			t.Fatalf("omp %s: %+v", mode, rpcErr)
		}
	}
	if rpcErr := update(phone, map[string]any{"permissionMode": "default"}); rpcErr != nil {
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

// A change of the bot's mode reaches a turn already running where the agent can take it, and the
// chat's frames name the mode the turn really runs in.
func TestBotModeReachesTheRunningTurn(t *testing.T) {
	noOwnerDialog(t)
	fakeAgentBinary(t, "omp")
	type chat struct {
		*botChatEnv
		id, sid string
	}
	open := func(t *testing.T, agent string) chat {
		t.Helper()
		e := newBotChatEnv(t)
		id := e.mustCall(t, "bots.create", map[string]any{"name": "Turner", "agent": agent})["bot"].(map[string]any)["id"].(string)
		return chat{e, id, e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)}
	}
	setMode := func(t *testing.T, c chat, mode string) {
		t.Helper()
		if _, rpcErr := c.callAs(t, &paired.Principal{Scope: "mobile"}, "bots.update", map[string]any{"botId": c.id, "updates": map[string]any{"permissionMode": mode}}); rpcErr != nil {
			t.Fatal(rpcErr)
		}
	}
	told := func(c chat) any {
		c.m.mu.Lock()
		defer c.m.mu.Unlock()
		return agentSessionHistoryPageLocked(c.m.sessions[c.sid], "tail", nil, journalHistoryInitialLimit)["turnPermissionMode"]
	}
	wantTold := func(t *testing.T, c chat, want any) {
		t.Helper()
		if got := told(c); got != want {
			t.Fatalf("the running turn tells %v, want %v", got, want)
		}
	}
	// asked is the control request Claude has yet to answer.
	asked := func(t *testing.T, c chat) string {
		t.Helper()
		c.m.mu.Lock()
		ld := c.m.drivers[c.sid]
		c.m.mu.Unlock()
		ld.mu.Lock()
		defer ld.mu.Unlock()
		raw, _ := ld.drv.State()
		var st struct {
			ModeSwitches map[string]json.RawMessage `json:"modeSwitches"`
		}
		_ = json.Unmarshal(raw, &st)
		if len(st.ModeSwitches) != 1 {
			t.Fatalf("waiting switches: %s", raw)
		}
		for id := range st.ModeSwitches {
			return id
		}
		return ""
	}

	t.Run("omp", func(t *testing.T) {
		c := open(t, "omp")
		c.send(t, context.Background(), c.sid, "go")
		wantTold(t, c, "default")
		setMode(t, c, "full-access")
		wantTold(t, c, "full-access")
		setMode(t, c, "default")
		wantTold(t, c, "default")
	})
	t.Run("claude", func(t *testing.T) {
		c := open(t, "claude")
		c.send(t, context.Background(), c.sid, "go")
		needsReply := func() bool {
			chats := c.mustCall(t, "bots.chats", map[string]any{"botId": c.id})["chats"].([]any)
			return chats[0].(map[string]any)["needsReply"] == true
		}
		c.claude(c.sid,
			`{"type":"control_request","request_id":"bash","request":{"subtype":"can_use_tool","tool_name":"Bash","input":{"command":"ls"},"tool_use_id":"t1"}}`,
			`{"type":"control_request","request_id":"plan","request":{"subtype":"can_use_tool","tool_name":"ExitPlanMode","input":{"plan":"p"},"tool_use_id":"t2"}}`)
		resolutions := func() string {
			c.m.mu.Lock()
			defer c.m.mu.Unlock()
			var out []string
			for _, it := range c.m.sessions[c.sid].Items {
				if it.Kind == rowApproval {
					out = append(out, it.Resolution)
				}
			}
			return strings.Join(out, ",")
		}
		setMode(t, c, "full-access")
		wantTold(t, c, "default") // until Claude answers
		if got := resolutions(); got != "," || !needsReply() {
			t.Fatalf("before Claude is in full access: %q", got)
		}
		c.claude(c.sid, `{"type":"control_response","response":{"subtype":"success","request_id":"`+asked(t, c)+`"}}`)
		wantTold(t, c, "full-access")
		// The open tool approval is allowed; the plan is still the owner's.
		waitFor(t, "the open approval allowed", func() bool { return resolutions() == "allow," })
		if !needsReply() {
			t.Fatal("the plan no longer waits")
		}
		c.m.mu.Lock()
		c.m.sessions[c.sid].Status, c.m.sessions[c.sid].AwaitingTurnEnd = "idle", false
		c.m.mu.Unlock()
		wantTold(t, c, nil)
	})
	t.Run("claude refuses", func(t *testing.T) {
		c := open(t, "claude")
		c.send(t, context.Background(), c.sid, "go")
		setMode(t, c, "full-access")
		c.claude(c.sid, `{"type":"control_response","response":{"subtype":"error","request_id":"`+asked(t, c)+`","error":"not launched for it"}}`)
		wantTold(t, c, "default")
		items := c.session(c.sid).Items
		if last := items[len(items)-1]; !strings.Contains(last.Text, "applies to your next message") {
			t.Fatalf("no notice: %+v", last)
		}
	})
	t.Run("codex cannot", func(t *testing.T) {
		c := open(t, "codex")
		c.send(t, context.Background(), c.sid, "go")
		setMode(t, c, "full-access")
		wantTold(t, c, "default")
	})
	t.Run("a look around stays read-only", func(t *testing.T) {
		c := open(t, "omp")
		c.m.mu.Lock()
		c.m.sessions[c.sid].Bot.LookAround = true
		c.m.mu.Unlock()
		c.send(t, context.Background(), c.sid, "look")
		setMode(t, c, "full-access")
		wantTold(t, c, nil)
		c.m.mu.Lock()
		drv := c.m.drivers[c.sid].drv.(agentwire.ModeSwitcher)
		c.m.mu.Unlock()
		if got := drv.RunningMode(); got != "default" {
			t.Fatalf("a look around runs in %q", got)
		}
	})
	t.Run("picked while the agent starts", func(t *testing.T) {
		c := open(t, "omp")
		start := c.m.relaySendForTest
		c.m.relaySendForTest = func(ctx context.Context, sid, agent, bin, cwd, wt, model, effort, perm string, dirs []string, prov, msg, text string, paths []string) error {
			setMode(t, c, "full-access")
			return start(ctx, sid, agent, bin, cwd, wt, model, effort, perm, dirs, prov, msg, text, paths)
		}
		c.send(t, context.Background(), c.sid, "go")
		wantTold(t, c, "full-access")
	})
}

// The flag that lets a running Claude be raised goes only to a Claude that knows it.
func TestClaudeTakesBypassLater(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("POSIX shell fake agent; root never takes the flag")
	}
	for name, tc := range map[string]struct {
		script string
		want   bool
	}{
		"new":    {"echo '  --allow-dangerously-skip-permissions  Enable bypassing'", true},
		"old":    {"echo '  --dangerously-skip-permissions  Bypass'", false},
		"broken": {"echo '--allow-dangerously-skip-permissions'; exit 1", false},
	} {
		path := filepath.Join(t.TempDir(), "claude")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tc.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := claudeTakesBypassLater(context.Background(), path); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	if claudeTakesBypassLater(context.Background(), filepath.Join(t.TempDir(), "none")) {
		t.Error("a missing Claude")
	}
}

func TestBotsListReportsIsOwnerAppForConfirmedPairedDesktop(t *testing.T) {
	noOwnerDialog(t)
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "agent": "omp"})["bot"].(map[string]any)["id"].(string)

	// Local loopback WebSocket runtime credential (reach="this-computer") is never treated as a person's app.
	localRuntimeCred := &paired.Principal{DeviceID: "gorca-local", Scope: "runtime", PairingReach: "this-computer", SourceClass: "loopback", Grants: []string{"desktop-control"}}
	if out, rpcErr := e.callAs(t, localRuntimeCred, "bots.list", nil); rpcErr != nil || out["isOwnerApp"] != false || out["isDesktop"] != false {
		t.Fatalf("local loopback runtime credential should report isOwnerApp=false: out=%v err=%v", out, rpcErr)
	}
	if _, rpcErr := e.callAs(t, localRuntimeCred, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "full-access"}}); rpcErr == nil || rpcErr.Code != "forbidden" || strings.Contains(rpcErr.Message, "Only the owner does this:") {
		t.Fatalf("expected non-stuttering forbidden refusal for local loopback runtime credential, got %+v", rpcErr)
	}

	// Orca-migrated or network-paired remote desktop (without owner-app grant) CAN change permissions, matching Orca's isPersonRpcCaller.
	orcaPairedDesktop := &paired.Principal{DeviceID: "orca-mac", Scope: "runtime", PairingReach: "network", Grants: []string{"desktop-control"}}
	if out, rpcErr := e.callAs(t, orcaPairedDesktop, "bots.list", nil); rpcErr != nil || out["isOwnerApp"] != true || out["isDesktop"] != false {
		t.Fatalf("paired remote desktop should report isOwnerApp=true, isDesktop=false: out=%v err=%v", out, rpcErr)
	}
	if _, rpcErr := e.callAs(t, orcaPairedDesktop, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "full-access"}}); rpcErr != nil {
		t.Fatalf("paired remote desktop should update permissionMode like Orca: %+v", rpcErr)
	}

	// A CLI caller over the same paired device credential (declaring caller.orca-cli.v1) is refused, matching Orca's isAgentRpcCaller.
	pairedCLI := &paired.Principal{
		DeviceID:           "orca-mac",
		Scope:              "runtime",
		PairingReach:       "network",
		Grants:             []string{"desktop-control", "owner-app"},
		ClientCapabilities: []string{orcarpc.CLIAgentCallerClientCapability},
	}
	if out, rpcErr := e.callAs(t, pairedCLI, "bots.list", nil); rpcErr != nil || out["isOwnerApp"] != false {
		t.Fatalf("paired CLI with caller.orca-cli.v1 should report isOwnerApp=false: out=%v err=%v", out, rpcErr)
	}
	if _, rpcErr := e.callAs(t, pairedCLI, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "ask"}}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("paired CLI with caller.orca-cli.v1 should be refused permissionMode changes: %+v", rpcErr)
	}
}
