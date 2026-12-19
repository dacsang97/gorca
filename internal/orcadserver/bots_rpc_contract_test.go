package orcadserver

// RPC-level tests for the bots.* contract Orca's CLI and 1s-cli read: every call goes through
// runtimeServer.dispatch, the entry point the local socket and the websocket both use.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// rpc sends one request through the server's dispatch entry and returns its JSON object result.
func (e *botsTestEnv) rpc(t *testing.T, method string, params any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, rpcErr := e.srv.dispatch(context.Background(), nil, localrpc.Request{ID: "1", Method: method, Params: raw})
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: result is not an object: %s", method, b)
	}
	return m, nil
}

func (e *botsTestEnv) mustRPC(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	out, rpcErr := e.rpc(t, method, params)
	if rpcErr != nil {
		t.Fatalf("%s: %s %s", method, rpcErr.Code, rpcErr.Message)
	}
	return out
}

func (e *botsTestEnv) wantRPCErr(t *testing.T, method string, params any, code string) {
	t.Helper()
	out, rpcErr := e.rpc(t, method, params)
	if rpcErr == nil || rpcErr.Code != code {
		t.Fatalf("%s: want error %s, got %+v (result %v)", method, code, rpcErr, out)
	}
}

func rosterEntries(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	list, ok := out["bots"].([]any)
	if !ok {
		t.Fatalf("roster bots is %T, want an array: %v", out["bots"], out)
	}
	entries := make([]map[string]any, len(list))
	for i, v := range list {
		entries[i] = v.(map[string]any)
	}
	return entries
}

func TestBotsRemovedAndUnknownMethodsAreMethodNotFound(t *testing.T) {
	for _, settings := range []string{`{"theme":"dark"}`, botsOn} {
		e := setupBotsTestServer(t, map[string]string{"settings": settings}, nil)
		for _, m := range []string{
			// Connectors GOrca no longer offers.
			"bots.telegram.state", "bots.telegram.startPairing", "bots.lark.state", "bots.lark.people",
			"bots.slack.state", "bots.slack.saveGrant", "bots.linear.state", "bots.linear.connect",
			"bots.composio.status", "bots.composio.events", "bots.googleSetup.read", "bots.imessage.setup",
			"google.status", "google.gmail.search", "google.signIn.start",
			// Cloud-only features with nothing to back them.
			"bots.links.list", "bots.links.unlink", "bots.teamShares.add", "bots.teamShares.remove", "bots.teamShares.resend",
			"bots.avatar.slackIcon.upload", "bots.avatar.slackIcon.wanted",
			// A continuation chat GOrca never makes.
			"bots.chats.adoptContinuedHome",
			// Unknown.
			"bots.nonsense", "bots.items.explode",
		} {
			e.wantRPCErr(t, m, map[string]any{"botId": "x"}, "method_not_found")
		}
	}
}

func TestBotsRosterEmptyAndPopulatedStores(t *testing.T) {
	e := newBotChatEnv(t)
	empty := e.mustRPC(t, "bots.roster", map[string]any{})
	if got := rosterEntries(t, empty); len(got) != 0 {
		t.Fatalf("empty roster: %v", empty)
	}
	a := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha", "purpose": "Triage the inbox"})["bot"].(map[string]any)
	b := e.mustRPC(t, "bots.create", map[string]any{"name": "Beta", "agent": "codex"})["bot"].(map[string]any)
	entries := rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{}))
	if len(entries) != 2 {
		t.Fatalf("roster: %v", entries)
	}
	byID := map[string]map[string]any{}
	for _, en := range entries {
		byID[en["id"].(string)] = en
	}
	alpha, beta := byID[a["id"].(string)], byID[b["id"].(string)]
	if alpha["name"] != "Alpha" || alpha["agent"] != "claude" || alpha["paused"] != false || beta["agent"] != "codex" {
		t.Fatalf("entries: %v %v", alpha, beta)
	}
	if alpha["specialty"] != "Triage the inbox" || beta["specialty"] != nil {
		t.Fatalf("specialty: %v / %v", alpha["specialty"], beta["specialty"])
	}
	if l, ok := alpha["linked"].([]any); !ok || len(l) != 0 {
		t.Fatalf("linked must be an empty array: %v", alpha["linked"])
	}
	// 1s-cli skips a roster entry that names a hostId; a bot on this computer names none.
	if _, has := alpha["hostId"]; has {
		t.Fatalf("a local bot must not carry hostId: %v", alpha)
	}
	if _, has := alpha["self"]; has {
		t.Fatalf("no caller, so no self: %v", alpha)
	}
	if chats := alpha["chats"].(map[string]any); chats["count"] != float64(0) || chats["home"] != false {
		t.Fatalf("chats of a bot with none: %v", chats)
	}
	paused := e.mustRPC(t, "bots.update", map[string]any{"botId": b["id"], "updates": map[string]any{"paused": true}})
	_ = paused
	for _, en := range rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{})) {
		if en["id"] == b["id"] && en["paused"] != true {
			t.Fatalf("paused flag: %v", en)
		}
	}
}

func TestBotsRosterChatsSelfAndPerBotIsolation(t *testing.T) {
	e := newBotChatEnv(t)
	a := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)
	b := e.mustRPC(t, "bots.create", map[string]any{"name": "Beta"})["bot"].(map[string]any)
	homeA := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": a["id"]})["sessionId"].(string)
	e.mustRPC(t, "bots.session.start", map[string]any{"botId": a["id"], "title": "Side"})
	e.mustRPC(t, "bots.chat.open", map[string]any{"botId": b["id"]})
	e.m.mu.Lock()
	e.m.sessions[homeA].ToolToken = "tt_alpha"
	e.m.toolTokens["tt_alpha"] = map[string]string{"ORCA_AGENT_SESSION_ID": homeA}
	e.m.mu.Unlock()

	read := func(params map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, en := range rosterEntries(t, e.mustRPC(t, "bots.roster", params)) {
			out[en["name"].(string)] = en
		}
		return out
	}
	got := read(map[string]any{"callerToolToken": "tt_alpha"})
	alpha, beta := got["Alpha"], got["Beta"]
	if alpha["self"] != true {
		t.Fatalf("the asking bot is marked self: %v", alpha)
	}
	if _, has := beta["self"]; has {
		t.Fatalf("another bot is not self: %v", beta)
	}
	ac := alpha["chats"].(map[string]any)
	if ac["count"] != float64(2) || ac["home"] != true {
		t.Fatalf("alpha chats: %v", ac)
	}
	cur := ac["current"].(map[string]any)
	if cur["home"] != true {
		t.Fatalf("current chat is the Home chat: %v", cur)
	}
	bc := beta["chats"].(map[string]any)
	if bc["count"] != float64(1) || bc["home"] != true {
		t.Fatalf("beta chats must not include alpha's: %v", bc)
	}
	if _, has := bc["current"]; has {
		t.Fatalf("beta has no asking chat: %v", bc)
	}
	// A session id a caller names proves nothing (as everywhere else in the bots RPC).
	for _, en := range read(map[string]any{"callerSessionId": homeA}) {
		if _, has := en["self"]; has {
			t.Fatalf("callerSessionId must not mark self: %v", en)
		}
	}
	// withoutChats reads no chats at all.
	for name, en := range read(map[string]any{"withoutChats": true, "callerToolToken": "tt_alpha"}) {
		if _, has := en["chats"]; has {
			t.Fatalf("%s: withoutChats still has chats: %v", name, en)
		}
	}
	// A retired Home chat stops counting once a new Home Chat replaces it.
	e.mustRPC(t, "bots.chat.reset", map[string]any{"botId": b["id"]})
	if bc := read(map[string]any{})["Beta"]["chats"].(map[string]any); bc["count"] != float64(1) {
		t.Fatalf("beta after a new Home chat: %v", bc)
	}
}

func TestBotsRosterLinkedPlacesAreGitHubAndDiscordOnly(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	if err := e.srv.mutateBotDomains(context.Background(), func(d *botDomains) error {
		_, b := findBot(d.Bots, id)
		b["github"] = map[string]any{}
		b["discordServers"] = []any{map[string]any{"guildId": "g1", "guildName": "Acme"}, map[string]any{"guildId": "g2"}}
		b["slackApps"] = []any{map[string]any{"teamId": "T1"}}
		b["telegramBots"] = []any{map[string]any{"telegramBotId": "1"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	linked := rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{"withoutChats": true}))[0]["linked"].([]any)
	var got []string
	for _, v := range linked {
		got = append(got, v.(string))
	}
	if strings.Join(got, "|") != "GitHub|Discord Acme|Discord g2" {
		t.Fatalf("linked: %v", got)
	}
}

func TestBotsRosterAllComputersReadsPairedServers(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})
	var asked []string
	e.srv.botsHostHooks = &botsHostHooks{
		pairedServers: func() []orcarpc.SavedRemoteSummary {
			return []orcarpc.SavedRemoteSummary{{ID: "env-1", Name: "Studio"}, {ID: "env-2", Name: "Laptop"}, {ID: "env-3", Name: "Laptop"}}
		},
		remoteRoster: func(_ context.Context, hostID string, params map[string]any) (json.RawMessage, error) {
			asked = append(asked, hostID)
			if params["withoutChats"] != true || params["allComputers"] == true {
				t.Errorf("a paired server is asked for its own bots only, without chats: %v", params)
			}
			switch hostID {
			case "env-1":
				return json.RawMessage(`{"bots":[{"id":"r1","name":"Remote","agent":"claude","paused":false,"specialty":null,"linked":[]},{"id":"","name":"bad"}]}`), nil
			case "env-2":
				return json.RawMessage(`{"bots":[{"id":"r2","name":"Twin","agent":"codex","paused":true,"specialty":"x","linked":["GitHub"]}]}`), nil
			}
			return nil, errBotHostUnavailable
		},
	}
	own := e.mustRPC(t, "bots.roster", map[string]any{"withoutChats": true})
	if len(asked) != 0 {
		t.Fatalf("no paired server is read without allComputers: %v", asked)
	}
	if _, has := own["unreachable"]; has {
		t.Fatalf("unreachable only with allComputers: %v", own)
	}
	out := e.mustRPC(t, "bots.roster", map[string]any{"allComputers": true, "withoutChats": true})
	byName := map[string]map[string]any{}
	for _, en := range rosterEntries(t, out) {
		byName[en["name"].(string)] = en
	}
	if len(byName) != 3 || byName["Alpha"] == nil {
		t.Fatalf("own bot first, then each server's: %v", out)
	}
	if srv := byName["Remote"]["server"].(map[string]any); srv["name"] != "Studio" || srv["on"] != "Studio" {
		t.Fatalf("remote server: %v", byName["Remote"])
	}
	// Two servers share a name, so the selector falls back to the id.
	if srv := byName["Twin"]["server"].(map[string]any); srv["on"] != "env-2" {
		t.Fatalf("ambiguous name must select by id: %v", byName["Twin"])
	}
	if _, has := byName["Alpha"]["server"]; has {
		t.Fatalf("own bot has no server: %v", byName["Alpha"])
	}
	unreachable := out["unreachable"].([]any)
	if len(unreachable) != 1 || unreachable[0].(map[string]any)["name"] != "Laptop" {
		t.Fatalf("unreachable: %v", out["unreachable"])
	}
}

func TestBotsRosterDoesNotHideEmptyOrDisabledFromTheCLIFallback(t *testing.T) {
	// 1s-cli falls back to `orca bot list` only when bots.roster ERRORS. An empty roster is a real
	// answer (no bots), and a runtime with bots off must answer it too, not fail.
	e := setupBotsTestServer(t, nil, nil)
	out := e.mustRPC(t, "bots.roster", map[string]any{"allComputers": false, "withoutChats": true})
	if got := rosterEntries(t, out); len(got) != 0 {
		t.Fatalf("bots off: %v", out)
	}
	on := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	if got := rosterEntries(t, on.mustRPC(t, "bots.roster", map[string]any{"allComputers": false, "withoutChats": true})); len(got) != 0 {
		t.Fatalf("bots on, none made: %v", got)
	}
}

func installAgentBinaries(t *testing.T, agents ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell launch command")
	}
	// An empty PATH and no overrides: only what the test names is installed.
	t.Setenv("PATH", t.TempDir())
	for _, a := range []string{"claude", "codex", "omp"} {
		t.Setenv("GORCA_"+strings.ToUpper(a)+"_BIN", "")
	}
	for _, a := range agents {
		bin := filepath.Join(t.TempDir(), a)
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("GORCA_"+strings.ToUpper(a)+"_BIN", bin)
	}
}

func TestBotsAgentChoicesAreTheDetectedAgents(t *testing.T) {
	installAgentBinaries(t, "codex", "omp")
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	out := e.mustRPC(t, "bots.agentChoices", map[string]any{})
	if got := anyStrings(out["agents"]); strings.Join(got, ",") != "codex,omp" {
		t.Fatalf("only installed agents are offered: %v", out)
	}
	if out["defaultAgent"] != "codex" {
		t.Fatalf("default is the first runnable agent: %v", out["defaultAgent"])
	}
	un := out["unavailable"].(map[string]any)
	if len(un) != 1 || un["claude"] != "not-installed" {
		t.Fatalf("unavailable: %v", un)
	}
	modes := out["permissionModes"].(map[string]any)
	if _, has := modes["claude"]; has || len(anyStrings(modes["omp"])) == 0 {
		t.Fatalf("permission modes only for offered agents: %v", modes)
	}
	chat := out["newChatAgents"].([]any)
	if len(chat) != 2 || chat[0].(map[string]any)["agent"] != "codex" {
		t.Fatalf("newChatAgents: %v", chat)
	}
}

func TestBotsAgentChoicesWithNothingInstalledAndProposedName(t *testing.T) {
	installAgentBinaries(t)
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	out := e.mustRPC(t, "bots.agentChoices", map[string]any{})
	if len(anyStrings(out["agents"])) != 0 || out["defaultAgent"] != nil {
		t.Fatalf("nothing installed: %v", out)
	}
	if un := out["unavailable"].(map[string]any); len(un) != 3 {
		t.Fatalf("every agent is unavailable: %v", un)
	}
	installAgentBinaries(t, "claude")
	e.mustRPC(t, "bots.create", map[string]any{"name": "Taken"})
	free := e.mustRPC(t, "bots.agentChoices", map[string]any{"proposedName": "Fresh"})
	if offer := free["offer"].(map[string]any); offer["nameTaken"] != false || offer["botsEnabled"] != true || len(anyStrings(free["agents"])) != 1 {
		t.Fatalf("free name: %v", free)
	}
	taken := e.mustRPC(t, "bots.agentChoices", map[string]any{"proposedName": "taken"})
	if offer := taken["offer"].(map[string]any); offer["nameTaken"] != true || len(anyStrings(taken["agents"])) != 0 {
		t.Fatalf("a taken name offers no agent: %v", taken)
	}
}

func TestBotsAsksAreTheCallingBotsQuestions(t *testing.T) {
	e := newBotChatEnv(t)
	a := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)
	b := e.mustRPC(t, "bots.create", map[string]any{"name": "Beta"})["bot"].(map[string]any)
	homeA := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": a["id"]})["sessionId"].(string)
	homeB := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": b["id"]})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[homeA].ToolToken = "tt_alpha"
	e.m.toolTokens["tt_alpha"] = map[string]string{"ORCA_AGENT_SESSION_ID": homeA}
	e.m.sessions[homeA].Items = append(e.m.sessions[homeA].Items,
		&agentRenderItem{ID: "q1", Kind: "question", Title: "Deploy where?", Resolution: ""},
		&agentRenderItem{ID: "q2", Kind: "question", Title: "Which branch?", Resolution: "main"},
		&agentRenderItem{ID: "q3", Kind: "question", Title: "Ship it?", Resolution: "cancelled"},
		&agentRenderItem{ID: "u1", Kind: "user", Text: "not an ask"})
	e.m.sessions[homeB].Items = append(e.m.sessions[homeB].Items,
		&agentRenderItem{ID: "qb", Kind: "question", Title: "Beta's secret question", Resolution: ""})
	e.m.mu.Unlock()

	out := e.mustRPC(t, "bots.asks", map[string]any{"botToken": "tt_alpha"})
	if out["bot"] != "Alpha" {
		t.Fatalf("bot: %v", out)
	}
	asks := out["asks"].([]any)
	if len(asks) != 3 {
		t.Fatalf("asks (Beta's must not leak, a user line is no ask): %v", asks)
	}
	states := map[string]string{}
	for _, v := range asks {
		ask := v.(map[string]any)
		if ask["chatId"] != homeA {
			t.Fatalf("chatId: %v", ask)
		}
		states[ask["question"].(string)] = ask["state"].(string)
	}
	if states["Deploy where?"] != "pending" || states["Which branch?"] != "answered" || states["Ship it?"] != "cancelled" {
		t.Fatalf("states: %v", states)
	}
	e.wantRPCErr(t, "bots.asks", map[string]any{}, "invalid_argument")
	e.wantRPCErr(t, "bots.asks", map[string]any{"botToken": "tt_forged"}, "invalid_argument")
}

func TestBotsItemsReassignIsTheBotsOwnWrite(t *testing.T) {
	e := newBotChatEnv(t)
	a := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)
	b := e.mustRPC(t, "bots.create", map[string]any{"name": "Beta"})["bot"].(map[string]any)
	c := e.mustRPC(t, "bots.create", map[string]any{"name": "Gamma"})["bot"].(map[string]any)
	homeA := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": a["id"]})["sessionId"].(string)
	homeC := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": c["id"]})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[homeA].ToolToken = "tt_alpha"
	e.m.toolTokens["tt_alpha"] = map[string]string{"ORCA_AGENT_SESSION_ID": homeA}
	e.m.sessions[homeC].ToolToken = "tt_gamma"
	e.m.toolTokens["tt_gamma"] = map[string]string{"ORCA_AGENT_SESSION_ID": homeC}
	e.m.mu.Unlock()
	ref := e.mustRPC(t, "bots.items.add", map[string]any{"callerToolToken": "tt_alpha", "title": "Fix login"})["item"].(map[string]any)["number"]
	// Only the owning bot reassigns, and only to a bot that exists.
	e.wantRPCErr(t, "bots.items.reassign", map[string]any{"callerToolToken": "tt_gamma", "item": ref, "to": "Beta"}, "forbidden")
	e.wantRPCErr(t, "bots.items.reassign", map[string]any{"callerToolToken": "tt_alpha", "item": ref, "to": "Nobody"}, "not_found")
	e.wantRPCErr(t, "bots.items.reassign", map[string]any{"item": ref, "to": "Beta"}, "forbidden")
	moved := e.mustRPC(t, "bots.items.reassign", map[string]any{"callerToolToken": "tt_alpha", "item": ref, "to": "bot:Beta", "note": "yours now"})
	if got := moved["item"].(map[string]any); got["botId"] != b["id"] || got["version"] == float64(1) {
		t.Fatalf("owner after reassign: %v", moved)
	}
	// Alpha no longer owns it, so it cannot move it again.
	e.wantRPCErr(t, "bots.items.reassign", map[string]any{"callerToolToken": "tt_alpha", "item": ref, "to": "Gamma"}, "forbidden")
	// Reassigning to "owner" has nothing to hold it in GOrca's items: a refusal, never a fake success.
	e.wantRPCErr(t, "bots.items.reassign", map[string]any{"callerToolToken": "tt_alpha", "item": ref, "to": "owner"}, "not_supported_yet")
}

func TestBotsOwnerCommentRepeatByRequestIDMakesOneComment(t *testing.T) {
	// A retried write must not post twice: the owner's comment carries the sender's requestId, and
	// a repeat returns the comment already made (the host advertises bots.item-comment-request-id.v1).
	e := newBotChatEnv(t)
	a := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)
	home := e.mustRPC(t, "bots.chat.open", map[string]any{"botId": a["id"]})["sessionId"].(string)
	e.m.mu.Lock()
	e.m.sessions[home].ToolToken = "tt_alpha"
	e.m.toolTokens["tt_alpha"] = map[string]string{"ORCA_AGENT_SESSION_ID": home}
	e.m.mu.Unlock()
	ref := e.mustRPC(t, "bots.items.add", map[string]any{"callerToolToken": "tt_alpha", "title": "Fix login"})["item"].(map[string]any)["number"]
	comments := func() int {
		db, err := e.srv.botItemsDB()
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM item_events WHERE kind = 'commented'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := comments()
	params := map[string]any{"botId": a["id"], "item": ref, "text": "Looks good", "requestId": "req-1"}
	for range 3 {
		e.mustRPC(t, "bots.items.owner.comment", params)
	}
	if got := comments() - before; got != 1 {
		t.Fatalf("the same requestId made %d comments, want 1", got)
	}
	params["requestId"] = "req-2"
	e.mustRPC(t, "bots.items.owner.comment", params)
	if got := comments() - before; got != 2 {
		t.Fatalf("a new requestId is a new comment: %d", got)
	}
	// With no requestId every call is its own comment (the old behavior).
	delete(params, "requestId")
	e.mustRPC(t, "bots.items.owner.comment", params)
	e.mustRPC(t, "bots.items.owner.comment", params)
	if got := comments() - before; got != 4 {
		t.Fatalf("no requestId: %d", got)
	}
}

func TestBotsDiscordRPCHappyAndErrorPaths(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		switch {
		case r.Method == http.MethodGet && path == "users/@me":
			if r.Header.Get("Authorization") != "Bot good-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "10000000000000001", "username": "alpha"})
		case r.Method == http.MethodGet && path == "users/@me/guilds":
			_ = json.NewEncoder(w).Encode([]any{map[string]any{"id": "20000000000000001", "name": "Acme"}})
		case r.Method == http.MethodGet && path == "guilds/20000000000000001":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "20000000000000001", "name": "Acme"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer api.Close()
	old := discordAPIBase
	discordAPIBase = api.URL + "/"
	t.Cleanup(func() { discordAPIBase = old })

	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	// A token Discord refuses is an error, and links nothing.
	if _, rpcErr := e.rpc(t, "bots.discord.connectToken", map[string]any{"botId": id, "token": "bad-token"}); rpcErr == nil {
		t.Fatal("a refused token must be an error")
	}
	if linked := rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{"withoutChats": true}))[0]["linked"].([]any); len(linked) != 0 {
		t.Fatalf("nothing linked after a refused token: %v", linked)
	}
	e.mustRPC(t, "bots.discord.connectToken", map[string]any{"botId": id, "token": "good-token"})
	e.mustRPC(t, "bots.discord.join", map[string]any{"botId": id, "guildId": "20000000000000001"})
	if linked := rosterEntries(t, e.mustRPC(t, "bots.roster", map[string]any{"withoutChats": true}))[0]["linked"].([]any); len(linked) != 1 || linked[0] != "Discord Acme" {
		t.Fatalf("roster shows the Discord link: %v", linked)
	}
	e.mustRPC(t, "bots.discord.disconnect", map[string]any{"botId": id, "guildId": "20000000000000001"})
	e.wantRPCErr(t, "bots.discord.setDefaultBot", map[string]any{"botId": id, "guildId": "20000000000000001", "callerInAgentSession": true}, "forbidden")
}

func TestBotsGitHubRPCHappyAndErrorPaths(t *testing.T) {
	signedIn := true
	installFakeGH(t, func(req ghRequest) ghReply {
		if !signedIn {
			return ghReply{Status: http.StatusUnauthorized, Body: []byte(`{"message":"Bad credentials"}`)}
		}
		switch {
		case req.Path == "user":
			return ghReply{Status: 200, Body: []byte(`{"id":42,"login":"octo"}`)}
		case strings.HasPrefix(req.Path, "user/installations"):
			return ghReply{Status: 200, Body: []byte(`{"installations":[{"id":7,"account":{"login":"acme"}}]}`)}
		}
		return ghReply{Status: 404, Body: []byte(`{}`)}
	})
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	id := e.mustRPC(t, "bots.create", map[string]any{"name": "Alpha"})["bot"].(map[string]any)["id"].(string)
	st := e.mustRPC(t, "bots.github.state", map[string]any{"botId": id})
	if st["connected"] != true || st["account"].(map[string]any)["login"] != "octo" {
		t.Fatalf("state: %v", st)
	}
	e.mustRPC(t, "bots.github.setDefaultBot", map[string]any{"botId": id, "userId": "42"})
	if st := e.mustRPC(t, "bots.github.state", map[string]any{"botId": id}); st["defaultBotId"] != id {
		t.Fatalf("default bot: %v", st)
	}
	e.mustRPC(t, "bots.github.unlink", map[string]any{"botId": id, "userId": "42"})
	e.wantRPCErr(t, "bots.github.setDefaultBot", map[string]any{"botId": id, "userId": "42", "callerInAgentSession": true}, "forbidden")
	// gh signed out on a fresh runtime: the state says so instead of faking a connection.
	signedIn = false
	out := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil).mustRPC(t, "bots.github.state", map[string]any{})
	if out["connected"] != false || out["gh"] != "signed-out" {
		t.Fatalf("signed out state must say so, not fake a connection: %v", out)
	}
}

func TestWebhooksRPCThroughTheServerEntry(t *testing.T) {
	e := newMailEnv(t)
	e.withBetaToken()
	_, hook := e.webhookHook(t, `webhook.call`)
	call := func(method string, params map[string]any) (map[string]any, *orcarpc.RPCError) {
		t.Helper()
		raw, _ := json.Marshal(params)
		out, rpcErr := e.srv.dispatch(context.Background(), nil, localrpc.Request{ID: "1", Method: method, Params: raw})
		if rpcErr != nil {
			return nil, rpcErr
		}
		b, _ := json.Marshal(out)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return m, nil
	}
	list, rpcErr := call("webhooks.list", map[string]any{"callerToolToken": "tt_alpha"})
	if rpcErr != nil || !strings.Contains(fmt.Sprint(list["hooks"]), hook) {
		t.Fatalf("a bot lists its own hook: %v %v", list, rpcErr)
	}
	// Another bot sees none of Alpha's hooks, and cannot read, pause or delete them.
	if l, rpcErr := call("webhooks.list", map[string]any{"callerToolToken": "tt_beta"}); rpcErr != nil || strings.Contains(fmt.Sprint(l["hooks"]), hook) {
		t.Fatalf("beta's list: %v %v", l, rpcErr)
	}
	for _, m := range []string{"webhooks.card", "webhooks.delete"} {
		if _, rpcErr := call(m, map[string]any{"hookId": hook, "callerToolToken": "tt_beta"}); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("%s from another bot: %v", m, rpcErr)
		}
	}
	card, rpcErr := call("webhooks.card", map[string]any{"hookId": hook})
	if rpcErr != nil || card["hookId"] != hook && !strings.Contains(fmt.Sprint(card), hook) {
		t.Fatalf("owner reads the card: %v %v", card, rpcErr)
	}
	paused, rpcErr := call("webhooks.pause", map[string]any{"hookId": hook, "paused": true})
	if rpcErr != nil || paused["state"] != "paused" {
		t.Fatalf("pause: %v %v", paused, rpcErr)
	}
	if _, rpcErr := call("webhooks.pause", map[string]any{"hookId": hook}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("pause without paused: %v", rpcErr)
	}
	if _, rpcErr := call("webhooks.card", map[string]any{"hookId": "nope"}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("a malformed hook id: %v", rpcErr)
	}
	if _, rpcErr := call("webhooks.card", map[string]any{"hookId": "wh_AAAAAAAAAAAAAAAA"}); rpcErr == nil || rpcErr.Code != "webhook_not_found" {
		t.Fatalf("an unknown hook: %v", rpcErr)
	}
	// A webhooks method GOrca has not built is method_not_found, never {"ok":true}.
	if _, rpcErr := call("webhooks.explode", map[string]any{}); rpcErr == nil || rpcErr.Code != "method_not_found" {
		t.Fatalf("unknown webhooks method: %v", rpcErr)
	}
	if _, rpcErr := call("webhooks.delete", map[string]any{"hookId": hook}); rpcErr != nil {
		t.Fatalf("owner deletes: %v", rpcErr)
	}
	if _, rpcErr := call("webhooks.card", map[string]any{"hookId": hook}); rpcErr == nil || rpcErr.Code != "webhook_not_found" {
		t.Fatalf("a deleted hook: %v", rpcErr)
	}
	// Bots off: reads answer empty, writes say bots are off.
	off := setupBotsTestServer(t, nil, nil)
	if l := off.mustRPC(t, "webhooks.list", map[string]any{"botId": "x"}); len(l["hooks"].([]any)) != 0 {
		t.Fatalf("bots off: %v", l)
	}
	off.wantRPCErr(t, "webhooks.delete", map[string]any{"hookId": "wh_AAAAAAAAAAAAAAAA"}, "bots_disabled")
}

// 1s-cli's discover (internal/gorca/orca.go) decodes bots.roster into this shape and keeps a bot
// only when it is not paused, names no hostId and names an agent. Pin that its bots survive.
func TestBotsRosterSurvivesOneSCLIDiscover(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	live := e.mustRPC(t, "bots.create", map[string]any{"name": "Live"})["bot"].(map[string]any)
	idle := e.mustRPC(t, "bots.create", map[string]any{"name": "Idle"})["bot"].(map[string]any)
	e.mustRPC(t, "bots.update", map[string]any{"botId": idle["id"], "updates": map[string]any{"paused": true}})
	raw, _ := json.Marshal(e.mustRPC(t, "bots.roster", map[string]any{"allComputers": false, "withoutChats": true}))
	var r struct {
		Bots []struct {
			ID, Name, Agent, HostID string
			Paused                  bool
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, b := range r.Bots {
		if b.Paused || b.HostID != "" || b.Agent == "" {
			continue
		}
		kept = append(kept, b.ID)
	}
	if len(kept) != 1 || kept[0] != live["id"] {
		t.Fatalf("1s-cli would route %v, want only the live bot %v (roster %s)", kept, live["id"], raw)
	}
}
