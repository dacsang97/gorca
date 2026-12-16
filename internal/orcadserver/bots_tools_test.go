package orcadserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestBotToolSourcesAreRead(t *testing.T) {
	for _, c := range []struct {
		source, name, wantName, wantKind string
		ok                               bool
	}{
		{"https://mcp.notion.com/mcp", "", "notion", "http", true},
		{"https://api.githubcopilot.com/mcp/", "gh", "gh", "http", true},
		{"http://127.0.0.1:9000/mcp", "", "mcp", "http", true},
		{"pnpm dlx @acme/srv@1.2", "", "srv", "stdio", true},
		{"/opt/bin/my-server serve --port 1", "", "my-server", "stdio", true},
		{"http://mcp.example.com/mcp", "", "", "", false}, // http only on this computer
		{"https://user:pw@mcp.example.com", "", "", "", false},
		{"npx -y @notionhq/notion-mcp-server", "", "notion-mcp-server", "stdio", true},
		{`uvx "mcp-server-fetch"`, "", "mcp-server-fetch", "stdio", true},
		{"npx x; rm -rf ~", "", "", "", false},
		{"npx $(evil)", "", "", "", false},
		{"npx x", "Bad Name!", "", "", false},
		{"npx x", "orca", "", "", false},
		{"", "", "", "", false},
	} {
		got, err := parseBotToolSource(c.source, c.name)
		if (err == nil) != c.ok || (c.ok && (got.Name != c.wantName || got.Kind != c.wantKind)) {
			t.Errorf("%q --name %q: %+v %v", c.source, c.name, got, err)
		}
	}
	if got, _ := parseBotToolSource(`npx -y "@scope/a b"`, ""); strings.Join(got.Command, "|") != "npx|-y|@scope/a b" {
		t.Errorf("argv: %q", got.Command)
	}
}

func TestBotToolsOnlyTheOwnerChangesThem(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	e.withBetaToken()
	old := ownerMcpServerNames
	ownerMcpServerNames = func(string) []string { return []string{"owner-linear"} }
	t.Cleanup(func() { ownerMcpServerNames = old })
	add := map[string]any{"botId": e.alpha, "source": "npx -y @notionhq/notion-mcp-server", "name": "notion"}
	for _, tok := range []string{"tt_alpha", "tt_beta"} {
		p := map[string]any{"source": "npx x", "callerToolToken": tok}
		if _, err := e.call(t, "bots.tools.add", p); err == nil || err.Code != "forbidden" {
			t.Fatalf("a bot added a tool (%s): %v", tok, err)
		}
	}
	tool := e.mustCall(t, "bots.tools.add", add)["tool"].(map[string]any)
	if tool["name"] != "notion" || tool["remote"] != false || tool["detail"] != "npx -y @notionhq/notion-mcp-server" {
		t.Fatalf("added: %+v", tool)
	}
	if _, err := e.call(t, "bots.tools.add", add); err == nil || err.Code != "already_exists" {
		t.Fatalf("a second notion: %v", err)
	}
	// The bot's own chat lists its own; another bot's chat can't.
	list := e.mustCall(t, "bots.tools.list", map[string]any{"callerToolToken": "tt_alpha"})
	if own := list["own"].([]any); len(own) != 1 || list["hostMcpServers"] != false || len(list["inherited"].([]any)) != 0 {
		t.Fatalf("list: %+v", list)
	}
	if _, err := e.call(t, "bots.tools.list", map[string]any{"botId": e.alpha, "callerToolToken": "tt_beta"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("another bot's tools: %v", err)
	}
	for _, m := range []string{"bots.tools.remove", "bots.tools.connect", "bots.tools.update", "bots.tools.setHostMcpServers", "bots.tools.finishSignIn"} {
		if _, err := e.call(t, m, map[string]any{"name": "notion", "on": true, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
			t.Errorf("%s from the bot: %v", m, err)
		}
	}
	// A look can't even read them.
	e.lookChat(t)
	if _, rpcErr := e.dispatchFull(t, "bots.tools.list", map[string]any{"callerToolToken": "tt_look"}); rpcErr == nil || rpcErr.Code != "read_only_run" {
		t.Fatalf("a look's list: %+v", rpcErr)
	}
	// The owner's servers: off by default, on when the owner says.
	e.mustCall(t, "bots.tools.setHostMcpServers", map[string]any{"botId": e.alpha, "on": true})
	if list := e.mustCall(t, "bots.tools.list", map[string]any{"botId": e.alpha}); list["hostMcpServers"] != true || len(list["inherited"].([]any)) != 1 {
		t.Fatalf("host on: %+v", list)
	}
	// A command not found is a problem.
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": "definitely-not-a-command-4711 serve"})
	if probs := e.mustCall(t, "bots.tools.problems", map[string]any{"botId": e.alpha})["problems"].(map[string]any); probs["definitely-not-a-command-4711"] == nil || probs["definitely-not-a-command-4711"].(map[string]any)["kind"] != "start" {
		t.Fatalf("problems: %+v", probs)
	}
	if out := e.mustCall(t, "bots.tools.remove", map[string]any{"botId": e.alpha, "name": "notion"}); out["removed"] != "notion" {
		t.Fatalf("remove: %+v", out)
	}
	if _, err := e.call(t, "bots.tools.remove", map[string]any{"botId": e.alpha, "name": "notion"}); err == nil || err.Code != "not_found" {
		t.Fatalf("a second remove: %v", err)
	}
}

func TestBotToolsReachTheAgentAtLaunch(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	ctx := context.Background()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(up.Close)
	dir := t.TempDir()
	args, hash0, err := e.srv.botToolsLaunch(ctx, e.alpha, "claude", dir, true)
	if err != nil || strings.Join(args, " ") != "--strict-mcp-config" {
		t.Fatalf("no tools: %q %v", args, err)
	}
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": up.URL + "/mcp", "name": "remote"})
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": "npx -y some-server", "name": "local"})
	if err := e.srv.editToolSecrets(e.alpha, "remote", func(botToolSecret, bool) *botToolSecret {
		return &botToolSecret{AccessToken: "SECRET-AT-4711", RefreshToken: "SECRET-RT-4712"}
	}); err != nil {
		t.Fatal(err)
	}
	args, hash1, err := e.srv.botToolsLaunch(ctx, e.alpha, "claude", dir, true)
	if err != nil || hash1 == hash0 || len(args) != 3 || args[0] != "--mcp-config" || args[2] != "--strict-mcp-config" {
		t.Fatalf("claude args: %q %v", args, err)
	}
	cfg, _ := os.ReadFile(args[1])
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	if json.Unmarshal(cfg, &doc) != nil || doc.MCPServers["local"]["command"] != "npx" || !strings.HasPrefix(doc.MCPServers["remote"]["url"].(string), "http://127.0.0.1:") {
		t.Fatalf("config: %s", cfg)
	}
	if strings.Contains(string(cfg), "SECRET") || strings.Contains(string(cfg), up.URL) {
		t.Fatalf("the config names the sign-in or the tool's own address: %s", cfg)
	}
	if fi, _ := os.Stat(args[1]); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v", fi.Mode())
	}
	// Answers never carry the sign-in, and it lives outside the bot's home.
	for _, m := range []string{"bots.tools.list", "bots.tools.details"} {
		b, _ := json.Marshal(e.mustCall(t, m, map[string]any{"botId": e.alpha, "name": "remote"}))
		if strings.Contains(string(b), "SECRET") {
			t.Fatalf("%s shows the sign-in: %s", m, b)
		}
	}
	if _, home, _, _ := e.srv.botHomeOf(ctx, e.alpha); strings.HasPrefix(e.srv.botToolSecretsPath(e.alpha), home) {
		t.Fatal("tool credentials are in the bot's home")
	}
	// The owner's servers on: no --strict-mcp-config, and the hash moves.
	e.mustCall(t, "bots.tools.setHostMcpServers", map[string]any{"botId": e.alpha, "on": true})
	args, hash2, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", dir, false)
	if hash2 == hash1 || strings.Contains(strings.Join(args, " "), "--strict-mcp-config") {
		t.Fatalf("host on: %q", args)
	}
	// codex: -c options, before app-server.
	cargs, _, _ := e.srv.botToolsLaunch(ctx, e.alpha, "codex", dir, false)
	joined := withLaunchExtra("codex", []string{"-c", `approval_policy="on-request"`, "app-server"}, cargs)
	if joined[len(joined)-1] != "app-server" || !strings.Contains(strings.Join(joined, " "), `mcp_servers.local.command="npx"`) ||
		!strings.Contains(strings.Join(joined, " "), `mcp_servers.local.args=["-y","some-server"]`) || !strings.Contains(strings.Join(joined, " "), "mcp_servers.remote.url=\"http://127.0.0.1:") {
		t.Fatalf("codex args: %q", joined)
	}
	// A chat started before the change is stale; one started after is not.
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.ToolsHash = hash1
	e.m.mu.Unlock()
	if !e.m.botToolsStale(ctx, e.alphaHome, "claude", dir) {
		t.Fatal("a chat with old tools is not stale")
	}
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.ToolsHash = hash2
	e.m.mu.Unlock()
	if e.m.botToolsStale(ctx, e.alphaHome, "claude", dir) {
		t.Fatal("a current chat is stale")
	}
	// Deleting the bot drops its tools and sign-ins.
	e.mustCall(t, "bots.delete", map[string]any{"botId": e.alpha})
	if tools, _ := e.srv.botTools(ctx, e.alpha); len(tools) != 0 {
		t.Fatalf("tools after delete: %+v", tools)
	}
	if _, err := os.Stat(e.srv.botToolSecretsPath(e.alpha)); !os.IsNotExist(err) {
		t.Fatalf("credentials after delete: %v", err)
	}
}

// fakeOAuthTool is a remote MCP server that signs in with OAuth (metadata, registration, PKCE).
type fakeOAuthTool struct {
	srv       *httptest.Server
	mu        sync.Mutex
	challenge string
	tokens    map[string]bool
	refreshes int
	seenAuth  []string
}

func newFakeOAuthTool(t *testing.T) *fakeOAuthTool {
	f := &fakeOAuthTool{tokens: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seenAuth = append(f.seenAuth, r.Header.Get("Authorization"))
		ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+f.srv.URL+`/.well-known/oauth-protected-resource"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": f.srv.URL + "/mcp", "authorization_servers": []string{f.srv.URL}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"registration_endpoint": f.srv.URL + "/register",
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"client_id": "client-1"})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "code-1" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge || r.Form.Get("client_id") != "client-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.tokens["at-1"] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at-1", "refresh_token": "rt-1", "expires_in": 3600})
		case "refresh_token":
			f.refreshes++
			if r.Form.Get("refresh_token") != "rt-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.tokens["at-2"] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at-2", "expires_in": 3600})
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestBotToolSignInAndTheFront(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	ctx := context.Background()
	f := newFakeOAuthTool(t)
	tool := e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": f.srv.URL + "/mcp", "name": "fake"})["tool"].(map[string]any)
	if tool["signIn"] != true || tool["signedIn"] != false {
		t.Fatalf("added: %+v", tool)
	}
	if probs := e.mustCall(t, "bots.tools.problems", map[string]any{"botId": e.alpha})["problems"].(map[string]any); probs["fake"] == nil {
		t.Fatalf("no sign-in problem: %+v", probs)
	}
	out := e.mustCall(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"})
	au, err := url.Parse(out["authorizationUrl"].(string))
	if err != nil || au.Path != "/authorize" || au.Query().Get("code_challenge_method") != "S256" || au.Query().Get("client_id") != "client-1" || au.Query().Get("resource") != f.srv.URL+"/mcp" {
		t.Fatalf("authorization URL: %v %v", out, err)
	}
	f.mu.Lock()
	f.challenge = au.Query().Get("code_challenge")
	f.mu.Unlock()
	// The browser comes back to the front's callback.
	redirect := au.Query().Get("redirect_uri")
	resp, err := http.Get(redirect + "?code=code-1&state=" + url.QueryEscape(au.Query().Get("state")))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("callback: %v %v", resp, err)
	}
	resp.Body.Close()
	if st := e.mustCall(t, "bots.tools.signInStatus", map[string]any{"botId": e.alpha, "name": "fake"}); st["status"] != "done" {
		t.Fatalf("status: %+v", st)
	}
	// A replayed callback is refused.
	replay, err := http.Get(redirect + "?code=code-1&state=" + url.QueryEscape(au.Query().Get("state")))
	if err != nil {
		t.Fatal(err)
	}
	replay.Body.Close()
	if replay.StatusCode != http.StatusBadRequest {
		t.Fatalf("replay: %d", replay.StatusCode)
	}

	// The agent's address for it: the front adds the sign-in; the agent's own Authorization is dropped.
	args, _, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", t.TempDir(), true)
	cfg, _ := os.ReadFile(args[1])
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	_ = json.Unmarshal(cfg, &doc)
	addr := doc.MCPServers["fake"]["url"].(string)
	call := func(target, host string) (frontAnswer, string) {
		req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer agent-made-up")
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return frontAnswer{resp.StatusCode, resp.Header}, string(b)
	}
	if resp, body := call(addr, ""); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"result"`) {
		t.Fatalf("through the front: %d %s", resp.StatusCode, body)
	}
	f.mu.Lock()
	last := f.seenAuth[len(f.seenAuth)-1]
	f.mu.Unlock()
	if last != "Bearer at-1" {
		t.Fatalf("the tool saw %q", last)
	}
	u, _ := url.Parse(addr)
	if resp, _ := call(u.Scheme+"://"+u.Host+"/mcp/not-a-key", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a made-up key: %d", resp.StatusCode)
	}
	if resp, _ := call(addr, "evil.example:80"); resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("another host: %d", resp.StatusCode)
	}
	// A token the tool stopped taking is refreshed once.
	f.mu.Lock()
	delete(f.tokens, "at-1")
	f.mu.Unlock()
	if resp, body := call(addr, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("after refresh: %d %s", resp.StatusCode, body)
	}
	if f.refreshes != 1 || e.srv.botToolSecrets(e.alpha)["fake"].AccessToken != "at-2" {
		t.Fatalf("refreshes %d, secret %+v", f.refreshes, e.srv.botToolSecrets(e.alpha)["fake"].AccessToken)
	}
	// Signed out, the tool's 401 reaches the agent without its sign-in offer.
	f.mu.Lock()
	f.tokens = map[string]bool{}
	f.mu.Unlock()
	_ = e.srv.editToolSecrets(e.alpha, "fake", func(botToolSecret, bool) *botToolSecret { return nil })
	if resp, _ := call(addr, ""); resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != "" {
		t.Fatalf("signed out: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}

	// A sign-in finished on another computer, pasted back; only the owner, only this tool's.
	out = e.mustCall(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"})
	au, _ = url.Parse(out["authorizationUrl"].(string))
	f.mu.Lock()
	f.challenge = au.Query().Get("code_challenge")
	f.mu.Unlock()
	pasted := fmt.Sprintf("%s?code=code-1&state=%s", au.Query().Get("redirect_uri"), au.Query().Get("state"))
	if _, err := e.call(t, "bots.tools.finishSignIn", map[string]any{"botId": e.beta, "name": "fake", "address": pasted}); err == nil {
		t.Fatal("another bot's sign-in finished this one")
	}
	e.mustCall(t, "bots.tools.finishSignIn", map[string]any{"botId": e.alpha, "name": "fake", "address": pasted})
	if e.srv.botToolSecrets(e.alpha)["fake"].AccessToken != "at-1" {
		t.Fatal("the pasted sign-in was not kept")
	}
	// A command's tool doesn't sign in.
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": "npx srv", "name": "local"})
	if _, err := e.call(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "local"}); err == nil || err.Code != "invalid_argument" {
		t.Fatalf("connect a command: %v", err)
	}
	// Removing it forgets its sign-in.
	e.mustCall(t, "bots.tools.remove", map[string]any{"botId": e.alpha, "name": "fake"})
	if _, ok := e.srv.botToolSecrets(e.alpha)["fake"]; ok {
		t.Fatal("a removed tool kept its sign-in")
	}
	if fi, err := os.Stat(e.srv.botToolSecretsPath(e.alpha)); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials mode %v", fi.Mode())
	}
}

type frontAnswer struct {
	StatusCode int
	Header     http.Header
}
