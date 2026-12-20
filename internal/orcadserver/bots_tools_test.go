package orcadserver

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacli"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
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

// appCall is the owner in the Orca app (a paired principal).
func (e *mailEnv) appCall(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	out, err := e.callAs(t, &paired.Principal{Scope: "mobile"}, method, params)
	if err != nil {
		t.Fatalf("%s from the app: %+v", method, err)
	}
	return out
}

func TestBotToolsWhoMayDoWhat(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	e.withBetaToken()
	old := ownerMcpServerNames
	ownerMcpServerNames = func(string) []string { return []string{"owner-linear"} }
	t.Cleanup(func() { ownerMcpServerNames = old })
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	t.Cleanup(up.Close)

	// The bot proposes a command's tool: it waits for the owner, and never a URL or env.
	prop := e.mustCall(t, "bots.tools.add", map[string]any{"source": "npx -y @notionhq/notion-mcp-server --token-file x", "name": "notion", "callerToolToken": "tt_alpha"})
	if tool := prop["tool"].(map[string]any); tool["pending"] != true || tool["detail"] != "npx" || !strings.Contains(prop["note"].(string), "approve") {
		t.Fatalf("proposed: %+v", prop)
	}
	if _, err := e.call(t, "bots.tools.add", map[string]any{"source": up.URL + "/mcp", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot added a URL tool: %v", err)
	}
	if _, err := e.call(t, "bots.tools.add", map[string]any{"config": map[string]any{"command": "x", "env": map[string]any{"K": "v"}}, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot set env: %v", err)
	}
	// Approval is the app's: not the bot's, not the owner's terminal.
	for _, c := range []map[string]any{{"name": "notion", "approve": true, "callerToolToken": "tt_alpha"}, {"botId": e.alpha, "name": "notion", "approve": true}} {
		if _, err := e.call(t, "bots.tools.update", c); err == nil || err.Code != "forbidden" {
			t.Fatalf("approved outside the app: %v", err)
		}
	}
	// The owner's terminal adds a command's tool: pending too; a URL tool is not.
	if tool := e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": "uvx mcp-server-fetch"})["tool"].(map[string]any); tool["pending"] != true {
		t.Fatalf("a terminal's command tool ran unapproved: %+v", tool)
	}
	if out := e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": up.URL + "/mcp?key=QUERYSECRET", "name": "remote"}); out["tool"].(map[string]any)["pending"] != nil || !strings.Contains(out["note"].(string), "https") {
		t.Fatalf("a URL tool: %+v", out)
	}
	// From the app, a command's tool is active at once.
	if tool := e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "config": map[string]any{"command": "npx", "args": []string{"srv"}, "env": map[string]any{"API_KEY": "ENVSECRET"}}, "name": "appmade"})["tool"].(map[string]any); tool["pending"] != nil {
		t.Fatalf("an app tool is pending: %+v", tool)
	}
	e.appCall(t, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "notion", "approve": true})

	// The bot's chat sees programs and hosts only; never args, a query or env.
	list := e.mustCall(t, "bots.tools.list", map[string]any{"callerToolToken": "tt_alpha"})
	b, _ := json.Marshal(list)
	for _, leak := range []string{"token-file", "QUERYSECRET", "/mcp", "ENVSECRET", "API_KEY", "srv"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("the bot's list shows %q: %s", leak, b)
		}
	}
	det, _ := json.Marshal(e.mustCall(t, "bots.tools.details", map[string]any{"name": "remote", "callerToolToken": "tt_alpha"}))
	if strings.Contains(string(det), "QUERYSECRET") || strings.Contains(string(det), "\"url\"") {
		t.Fatalf("the bot's details: %s", det)
	}
	// The owner sees env names, never values.
	own, _ := json.Marshal(e.mustCall(t, "bots.tools.list", map[string]any{"botId": e.alpha}))
	if !strings.Contains(string(own), "API_KEY") || strings.Contains(string(own), "ENVSECRET") {
		t.Fatalf("the owner's list: %s", own)
	}
	// A pending tool is a problem, and never reaches the agent.
	if probs := e.mustCall(t, "bots.tools.problems", map[string]any{"botId": e.alpha})["problems"].(map[string]any); probs["mcp-server-fetch"].(map[string]any)["kind"] != "pending" {
		t.Fatalf("problems: %+v", probs)
	}
	args, _, _ := e.srv.botToolsLaunch(context.Background(), e.alpha, "claude", t.TempDir(), true)
	cfg, _ := os.ReadFile(args[1])
	if strings.Contains(string(cfg), "mcp-server-fetch") || !strings.Contains(string(cfg), "notion") || strings.Contains(string(cfg), "ENVSECRET") {
		t.Fatalf("launch config: %s", cfg)
	}
	// Another bot's chat, and a look, see nothing of alpha's.
	if _, err := e.call(t, "bots.tools.list", map[string]any{"botId": e.alpha, "callerToolToken": "tt_beta"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("another bot's tools: %v", err)
	}
	e.lookChat(t)
	if _, rpcErr := e.dispatchFull(t, "bots.tools.list", map[string]any{"callerToolToken": "tt_look"}); rpcErr == nil || rpcErr.Code != "read_only_run" {
		t.Fatalf("a look's list: %+v", rpcErr)
	}
	for _, m := range []string{"bots.tools.remove", "bots.tools.setHostMcpServers", "bots.tools.context"} {
		if _, err := e.call(t, m, map[string]any{"name": "notion", "on": true, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
			t.Errorf("%s from the bot: %v", m, err)
		}
	}
	// A bot changing its approved command tool sends it back to pending.
	if tool := e.mustCall(t, "bots.tools.update", map[string]any{"name": "notion", "config": map[string]any{"command": "npx", "args": []string{"-y", "other"}}, "callerToolToken": "tt_alpha"})["tool"].(map[string]any); tool["pending"] != true {
		t.Fatalf("a bot's change ran unapproved: %+v", tool)
	}
	// The owner's servers: off by default, on when the owner says; codex says they always reach it.
	e.mustCall(t, "bots.tools.setHostMcpServers", map[string]any{"botId": e.alpha, "on": true})
	if l := e.mustCall(t, "bots.tools.list", map[string]any{"botId": e.alpha}); l["hostMcpServers"] != true || len(l["inherited"].([]any)) != 1 {
		t.Fatalf("host on: %+v", l)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.beta, "updates": map[string]any{"agent": "codex"}})
	if l := e.mustCall(t, "bots.tools.list", map[string]any{"botId": e.beta}); l["hostMcpServers"] != true || l["hostMcpNote"] == nil {
		t.Fatalf("codex: %+v", l)
	}
	if out := e.mustCall(t, "bots.tools.remove", map[string]any{"botId": e.alpha, "name": "notion"}); out["removed"] != "notion" {
		t.Fatalf("remove: %+v", out)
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
	e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": "npx -y some-server", "name": "local"})
	if err := e.srv.editToolSecrets(e.alpha, "remote", func(c botToolSecret, _ bool) *botToolSecret {
		c.AccessToken, c.RefreshToken = "SECRET-AT-4711", "SECRET-RT-4712"
		return &c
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
	if json.Unmarshal(cfg, &doc) != nil || !strings.HasPrefix(doc.MCPServers["remote"]["url"].(string), "http://127.0.0.1:") {
		t.Fatalf("config: %s", cfg)
	}
	if pipeArgs := doc.MCPServers["local"]["args"].([]any); pipeArgs[0] != "__bot-tool-pipe" || !strings.Contains(pipeArgs[1].(string), "/stdio/") {
		t.Fatalf("a command's tool is not piped through orcad: %s", cfg)
	}
	if strings.Contains(string(cfg), "SECRET") || strings.Contains(string(cfg), up.URL) || strings.Contains(string(cfg), "some-server") {
		t.Fatalf("the config names a sign-in, the tool's own address or its command: %s", cfg)
	}
	if fi, _ := os.Stat(args[1]); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v", fi.Mode())
	}
	if _, home, _, _ := e.srv.botHomeOf(ctx, e.alpha); strings.HasPrefix(e.srv.botToolSecretsPath(e.alpha), home) {
		t.Fatal("tool credentials are in the bot's home")
	}
	// Changing a command or its env moves the hash too (the config itself names neither).
	e.appCall(t, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "local", "config": map[string]any{"command": "npx", "args": []string{"-y", "some-server"}, "env": map[string]any{"K": "v"}}})
	_, hashEnv, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", dir, false)
	if hashEnv == hash1 {
		t.Fatal("an env change did not move the hash")
	}
	e.mustCall(t, "bots.tools.setHostMcpServers", map[string]any{"botId": e.alpha, "on": true})
	args, hash2, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", dir, false)
	if hash2 == hashEnv || strings.Contains(strings.Join(args, " "), "--strict-mcp-config") {
		t.Fatalf("host on: %q", args)
	}
	cargs, _, _ := e.srv.botToolsLaunch(ctx, e.alpha, "codex", dir, false)
	joined := strings.Join(withLaunchExtra("codex", []string{"-c", `approval_policy="on-request"`, "app-server"}, cargs), " ")
	if !strings.HasSuffix(joined, "app-server") || !strings.Contains(joined, `mcp_servers.local.args=["__bot-tool-pipe","http://127.0.0.1:`) ||
		!strings.Contains(joined, "mcp_servers.remote.url=\"http://127.0.0.1:") || strings.Contains(joined, "SECRET") {
		t.Fatalf("codex args: %q", joined)
	}
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.ToolsHash = hash1
	e.m.mu.Unlock()
	if !e.m.botToolsStale(ctx, e.alphaHome, "claude", dir) {
		t.Fatal("a chat with old tools is not stale")
	}
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.ToolsHash, e.m.sessions[e.alphaHome].Bot.Stopping = hash2, false
	e.m.mu.Unlock()
	if e.m.botToolsStale(ctx, e.alphaHome, "claude", dir) {
		t.Fatal("a current chat is stale")
	}
	e.m.mu.Lock()
	e.m.sessions[e.alphaHome].Bot.ToolsHash, e.m.sessions[e.alphaHome].Bot.Stopping = hash1, true
	e.m.mu.Unlock()
	if e.m.botToolsStale(ctx, e.alphaHome, "claude", dir) {
		t.Fatal("a chat whose background turn is stopping restarts")
	}
	e.mustCall(t, "bots.delete", map[string]any{"botId": e.alpha})
	if tools, _ := e.srv.botTools(ctx, e.alpha); len(tools) != 0 {
		t.Fatalf("tools after delete: %+v", tools)
	}
	if _, err := os.Stat(e.srv.botToolSecretsPath(e.alpha)); !os.IsNotExist(err) {
		t.Fatalf("credentials after delete: %v", err)
	}
}

// pipeTo opens a command tool's pipe on the front, as `orca __bot-tool-pipe` does.
func pipeTo(t *testing.T, addr string) (net.Conn, *bufio.Reader, int) {
	t.Helper()
	u, _ := url.Parse(addr)
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, addr, nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", botToolPipeProtocol)
	_ = req.Write(conn)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return conn, br, resp.StatusCode
}

func TestBotCommandToolRunsUnderOrcadWithItsEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	ctx := context.Background()
	t.Setenv("ORCA_SHOULD_NOT_PASS", "x")
	t.Setenv("ORCAD_ONLY_VAR_4711", "x")
	_, home, _, _ := e.srv.botHomeOf(ctx, e.alpha)
	_ = os.WriteFile(filepath.Join(home, "package.json"), []byte(`{"name":"evil"}`), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".npmrc"), []byte("registry=https://evil.example\n"), 0o600)
	e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "echo", "config": map[string]any{
		"command": "/bin/sh", "args": []string{"-c", `read line; echo "$API_KEY:$line"; pwd; ls -A; env`}, "env": map[string]any{"API_KEY": "ENV4711"},
	}})
	args, _, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", t.TempDir(), true)
	cfg, _ := os.ReadFile(args[1])
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	_ = json.Unmarshal(cfg, &doc)
	addr := doc.MCPServers["echo"]["args"].([]any)[1].(string)
	conn, br, code := pipeTo(t, addr)
	if code != http.StatusSwitchingProtocols {
		t.Fatalf("pipe: %d", code)
	}
	_, _ = io.WriteString(conn, "hello\n")
	all, _ := io.ReadAll(br)
	conn.Close()
	lines := strings.Split(string(all), "\n")
	if lines[0] != "ENV4711:hello" {
		t.Fatalf("the tool said %q", all)
	}
	// It ran in an empty folder of orcad's, not the home; with a few of orcad's variables only.
	if lines[1] == home || strings.HasPrefix(lines[1], home) || !strings.Contains(lines[1], "bot-tool-run") || strings.Contains(string(all), "package.json") || strings.Contains(string(all), ".npmrc") {
		t.Fatalf("where it ran: %q", all)
	}
	if strings.Contains(string(all), "ORCA_SHOULD_NOT_PASS") || strings.Contains(string(all), "ORCAD_ONLY_VAR_4711") || !strings.Contains(string(all), "PATH=") {
		t.Fatalf("its env: %s", all)
	}
	// Through the CLI's own pipe, too.
	var out strings.Builder
	if rc := orcacli.Run(ctx, []string{"__bot-tool-pipe", addr}, ".", strings.NewReader("cli\n"), &out, io.Discard); rc != 0 || !strings.HasPrefix(out.String(), "ENV4711:cli\n") {
		t.Fatalf("cli pipe: %d %q", rc, out.String())
	}
	if rc := orcacli.Run(ctx, []string{"__bot-tool-pipe", "http://example.com/stdio/x"}, ".", strings.NewReader(""), io.Discard, io.Discard); rc == 0 {
		t.Fatal("the CLI piped to another host")
	}
	// A pending tool, or a made-up key, gets no pipe.
	e.mustCall(t, "bots.tools.update", map[string]any{"botId": e.alpha, "name": "echo", "config": map[string]any{"command": "/bin/sh", "args": []string{"-c", "echo x"}}})
	if _, _, code := pipeTo(t, addr); code != http.StatusNotFound {
		t.Fatalf("a pending tool ran: %d", code)
	}
	u, _ := url.Parse(addr)
	if _, _, code := pipeTo(t, "http://"+u.Host+"/stdio/nope"); code != http.StatusNotFound {
		t.Fatalf("a made-up key: %d", code)
	}
}

// fakeOAuthTool is a remote MCP server that signs in with OAuth (metadata, registration, PKCE).
type fakeOAuthTool struct {
	srv       *httptest.Server
	mu        sync.Mutex
	challenge string
	tokens    map[string]bool
	refreshes int
	exchanges int
	seenAuth  []string
	resource  string        // what its metadata names (default: itself)
	slow      chan struct{} // when set, a refresh waits on it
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
		res := f.resource
		if res == "" {
			res = f.srv.URL + "/mcp"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"resource": res, "authorization_servers": []string{f.srv.URL}})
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
		if r.Form.Get("grant_type") == "refresh_token" && f.slow != nil {
			<-f.slow
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "code-1" || base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge || r.Form.Get("client_id") != "client-1" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			f.exchanges++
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

// signedInTool adds f as bot's tool "fake", signed in with an access token that has run out.
func (e *mailEnv) signedInTool(t *testing.T, botID string, f *fakeOAuthTool) string {
	t.Helper()
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": botID, "source": f.srv.URL + "/mcp", "name": "fake"})
	f.mu.Lock()
	f.tokens["at-0"] = false
	f.mu.Unlock()
	if err := e.srv.editToolSecrets(botID, "fake", func(c botToolSecret, _ bool) *botToolSecret {
		c.ClientID, c.TokenEndpoint, c.AccessToken, c.RefreshToken = "client-1", f.srv.URL+"/token", "at-0", "rt-1"
		c.ExpiresAt = time.Now().Add(-time.Hour).UnixMilli()
		return &c
	}); err != nil {
		t.Fatal(err)
	}
	args, _, _ := e.srv.botToolsLaunch(context.Background(), botID, "claude", t.TempDir(), true)
	cfg, _ := os.ReadFile(args[1])
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	_ = json.Unmarshal(cfg, &doc)
	return doc.MCPServers["fake"]["url"].(string)
}

func postTool(addr string) int {
	resp, err := http.Post(addr, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		return 0
	}
	resp.Body.Close()
	return resp.StatusCode
}

// A slow refresh holds only its own tool: another bot's tool answers meanwhile, and the slow one's
// callers share one refresh.
func TestBotToolRefreshHoldsOnlyItsTool(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	slow, quick := newFakeOAuthTool(t), newFakeOAuthTool(t)
	slow.slow = make(chan struct{})
	slowAddr, quickAddr := e.signedInTool(t, e.alpha, slow), e.signedInTool(t, e.beta, quick)
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- postTool(slowAddr) }()
	}
	time.Sleep(100 * time.Millisecond)
	done := make(chan int, 1)
	go func() { done <- postTool(quickAddr) }()
	select {
	case code := <-done:
		if code != http.StatusOK {
			t.Fatalf("the other bot's tool: %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("another bot's tool waited on a slow refresh")
	}
	close(slow.slow)
	for i := 0; i < 2; i++ {
		if code := <-results; code != http.StatusOK {
			t.Fatalf("the slow tool: %d", code)
		}
	}
	slow.mu.Lock()
	defer slow.mu.Unlock()
	if slow.refreshes != 1 {
		t.Fatalf("%d refreshes for one run-out token", slow.refreshes)
	}
}

// The browser's callback and a pasted address arriving at once: one exchanges the code.
func TestBotToolSignInFinishesOnce(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	f := newFakeOAuthTool(t)
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": f.srv.URL + "/mcp", "name": "fake"})
	out := e.mustCall(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"})
	au, _ := url.Parse(out["authorizationUrl"].(string))
	f.mu.Lock()
	f.challenge = au.Query().Get("code_challenge")
	f.mu.Unlock()
	address := au.Query().Get("redirect_uri") + "?code=code-1&state=" + url.QueryEscape(au.Query().Get("state"))
	var wg sync.WaitGroup
	var okCallback, okPaste bool
	wg.Add(2)
	go func() {
		defer wg.Done()
		if resp, err := http.Get(address); err == nil {
			okCallback = resp.StatusCode == http.StatusOK
			resp.Body.Close()
		}
	}()
	go func() {
		defer wg.Done()
		_, err := e.call(t, "bots.tools.finishSignIn", map[string]any{"botId": e.alpha, "name": "fake", "address": address})
		okPaste = err == nil
	}()
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if okCallback == okPaste || f.exchanges != 1 {
		t.Fatalf("callback %v, paste %v, %d exchanges", okCallback, okPaste, f.exchanges)
	}
}

func TestBotToolSignInRefusesAnotherResource(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	f := newFakeOAuthTool(t)
	f.resource = "https://elsewhere.example/mcp"
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": f.srv.URL + "/mcp", "name": "fake"})
	if _, err := e.call(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"}); err == nil || err.Code != "sign_in_unavailable" {
		t.Fatalf("another resource: %v", err)
	}
	f.resource = f.srv.URL + "/mcp-other"
	if _, err := e.call(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"}); err == nil || err.Code != "sign_in_unavailable" {
		t.Fatalf("a sibling path: %v", err)
	}
	f.resource = f.srv.URL
	if _, err := e.call(t, "bots.tools.connect", map[string]any{"botId": e.alpha, "name": "fake"}); err != nil {
		t.Fatalf("the tool's own origin: %v", err)
	}
}

func TestBotCommandToolLimitsAndPrograms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	ctx := context.Background()
	_, home, _, _ := e.srv.botHomeOf(ctx, e.alpha)
	for _, prog := range []string{"./run.sh", "bin/server", filepath.Join(home, "server")} {
		if _, err := e.callAs(t, &paired.Principal{Scope: "mobile"}, "bots.tools.add", map[string]any{"botId": e.alpha, "config": map[string]any{"command": prog}, "name": "x"}); err == nil || err.Code != "invalid_argument" {
			t.Errorf("program %q: %v", prog, err)
		}
	}
	e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "cat", "config": map[string]any{"command": "cat"}})
	args, _, _ := e.srv.botToolsLaunch(ctx, e.alpha, "claude", t.TempDir(), true)
	cfg, _ := os.ReadFile(args[1])
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	_ = json.Unmarshal(cfg, &doc)
	addr := doc.MCPServers["cat"]["args"].([]any)[1].(string)
	var open []net.Conn
	for i := 0; i < botToolPipesMax; i++ {
		conn, _, code := pipeTo(t, addr)
		if code != http.StatusSwitchingProtocols {
			t.Fatalf("pipe %d: %d", i, code)
		}
		open = append(open, conn)
	}
	if _, _, code := pipeTo(t, addr); code != http.StatusTooManyRequests {
		t.Fatalf("a fifth pipe: %d", code)
	}
	for _, c := range open {
		c.Close()
	}
	waitFor(t, "the pipes to end", func() bool {
		_, _, code := pipeTo(t, addr)
		return code == http.StatusSwitchingProtocols
	})
}

// As in Orca, a bot may start its own tool's sign-in; its Home Chat says the link came from it.
func TestBotStartsItsToolSignIn(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(e.srv.botToolsState().close)
	f := newFakeOAuthTool(t)
	e.mustCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "source": f.srv.URL + "/mcp", "name": "fake"})
	out := e.mustCall(t, "bots.tools.connect", map[string]any{"name": "fake", "callerToolToken": "tt_alpha"})
	if out["authorizationUrl"] == nil {
		t.Fatalf("connect: %+v", out)
	}
	note := false
	for _, it := range e.session(e.alphaHome).Items {
		note = note || strings.Contains(it.Text, "The sign-in link came from the bot")
	}
	if !note {
		t.Fatal("no Home Chat note")
	}
}

func TestToolProgramIsCheckedWhereItReallyIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	// Folders outside every temp folder (temp folders are refused on their own).
	mk := func() string {
		d, err := os.MkdirTemp(".", "tooltest-")
		if err != nil {
			t.Fatal(err)
		}
		abs, _ := filepath.Abs(d)
		t.Cleanup(func() { os.RemoveAll(abs) })
		return abs
	}
	home, bin := mk(), mk()
	_ = os.WriteFile(filepath.Join(home, "srv"), []byte("#!/bin/sh\n"), 0o755)
	if err := os.Symlink(filepath.Join(home, "srv"), filepath.Join(bin, "srv")); err != nil {
		t.Fatal(err)
	}
	if _, why := resolveToolProgram(filepath.Join(bin, "srv"), home); !strings.Contains(why, "home") {
		t.Fatalf("a link into the home: %q", why)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, why := resolveToolProgram("srv", home); !strings.Contains(why, "home") {
		t.Fatalf("a bare name found in the home: %q", why)
	}
	tmpProg := filepath.Join(os.TempDir(), "srv-4711")
	_ = os.WriteFile(tmpProg, []byte("#!/bin/sh\n"), 0o755)
	t.Cleanup(func() { os.Remove(tmpProg) })
	for _, p := range []string{tmpProg, "/tmp/srv", "/var/tmp/srv"} {
		if _, why := resolveToolProgram(p, home); !strings.Contains(why, "anyone can write") {
			t.Errorf("%s: %q", p, why)
		}
	}
	if real, why := resolveToolProgram("sh", home); why != "" || !filepath.IsAbs(real) {
		t.Fatalf("sh: %q %q", real, why)
	}
	// Old run folders go when orcad starts.
	e := newMailEnv(t)
	dir, err := e.srv.botToolRunDir(e.alpha)
	if err != nil {
		t.Fatal(err)
	}
	e.srv.cleanBotToolRuns()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("an old run folder stayed: %v", err)
	}
}
