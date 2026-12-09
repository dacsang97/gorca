package orcadserver

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func newTestDeveloperMCP(t *testing.T, nsDev bool) *developerMCPService {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := newDeveloperMCPService(ctx, &runtimeServer{id: "rt-test"}, t.TempDir(), nsDev)
	t.Cleanup(func() {
		cancel()
		d.close()
	})
	return d
}

func boolPtr(v bool) *bool { return &v }

func (d *developerMCPService) setTestToken(token string) {
	d.cfg.MCPToken = token
	d.tokenValue.Store(&token)
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestDeveloperMCPDefaultPortsDifferByBuild(t *testing.T) {
	prod := newTestDeveloperMCP(t, false).status()
	dev := newTestDeveloperMCP(t, true).status()
	if prod.MCPPort != DeveloperMCPProductionPort || prod.Build != "production" {
		t.Fatalf("production status = %+v", prod)
	}
	if dev.MCPPort != DeveloperMCPDevPort || dev.Build != "development" {
		t.Fatalf("development status = %+v", dev)
	}
}

func TestDeveloperMCPConfigurePersistsAndCreatesToken(t *testing.T) {
	d := newTestDeveloperMCP(t, false)
	port := freeLoopbackPort(t)
	if err := d.configure(orcarpc.DeveloperPatch{DeveloperMode: boolPtr(true), MCPEnabled: boolPtr(true), MCPPort: &port}); err != nil {
		t.Fatal(err)
	}
	st := d.status()
	if !strings.HasPrefix(st.MCPToken, "gorca_mcp_") || !st.MCPListening || st.MCPPort != port {
		t.Fatalf("status after enable = %+v", st)
	}
	if st.MCPLocalURL != "http://127.0.0.1:"+strconv.Itoa(port)+"/mcp" {
		t.Fatalf("local URL = %q", st.MCPLocalURL)
	}
	raw, err := os.ReadFile(filepath.Join(d.root, developerConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	var saved developerConfig
	if err := json.Unmarshal(raw, &saved); err != nil || saved.MCPToken != st.MCPToken || saved.MCPPort != port {
		t.Fatalf("saved config = %s (%v)", raw, err)
	}
	reloaded := newDeveloperMCPService(context.Background(), &runtimeServer{}, d.root, false)
	if reloaded.cfg != saved {
		t.Fatalf("reloaded config = %+v, want %+v", reloaded.cfg, saved)
	}

	old := st.MCPToken
	if err := d.configure(orcarpc.DeveloperPatch{RotateToken: true}); err != nil {
		t.Fatal(err)
	}
	if st := d.status(); st.MCPToken == old || !st.MCPListening {
		t.Fatalf("rotated status = %+v", st)
	}

	if err := d.configure(orcarpc.DeveloperPatch{DeveloperMode: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	if st := d.status(); st.MCPListening {
		t.Fatal("turning Developer Mode off must stop the MCP server")
	}
}

func TestDeveloperMCPPortValidationAndDefault(t *testing.T) {
	d := newTestDeveloperMCP(t, true)
	bad := 80
	if err := d.configure(orcarpc.DeveloperPatch{MCPPort: &bad}); err == nil {
		t.Fatal("expected privileged port to be rejected")
	}
	def := DeveloperMCPDevPort
	if err := d.configure(orcarpc.DeveloperPatch{MCPPort: &def}); err != nil {
		t.Fatal(err)
	}
	if d.cfg.MCPPort != 0 {
		t.Fatalf("default port should be stored as 0, got %d", d.cfg.MCPPort)
	}
}

func TestDeveloperMCPReportsBusyPortWithoutMovingOn(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	d := newTestDeveloperMCP(t, false)
	if err := d.configure(orcarpc.DeveloperPatch{DeveloperMode: boolPtr(true), MCPEnabled: boolPtr(true), MCPPort: &port}); err != nil {
		t.Fatal(err)
	}
	st := d.status()
	if st.MCPListening || !strings.Contains(st.MCPError, "in use") || st.MCPPort != port {
		t.Fatalf("status with busy port = %+v", st)
	}
	_ = busy.Close()
	d.reconcile()
	if st := d.status(); !st.MCPListening || st.MCPError != "" {
		t.Fatalf("status after port freed = %+v", st)
	}
}

func TestDeveloperMCPTailnetNeedsEmbeddedNode(t *testing.T) {
	d := newTestDeveloperMCP(t, false)
	port := freeLoopbackPort(t)
	if err := d.configure(orcarpc.DeveloperPatch{DeveloperMode: boolPtr(true), MCPEnabled: boolPtr(true), MCPTailnet: boolPtr(true), MCPPort: &port}); err != nil {
		t.Fatal(err)
	}
	st := d.status()
	if st.MCPTailnetURL != "" || !strings.Contains(st.MCPTailnetError, "Embedded Tailscale") {
		t.Fatalf("tailnet status without a node = %+v", st)
	}
}

func mcpPost(t *testing.T, h http.Handler, host, token, body string, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", strings.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDeveloperMCPHandlerGuards(t *testing.T) {
	d := newTestDeveloperMCP(t, false)
	d.setTestToken("secret-token")
	h := d.handler(false)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	cases := []struct {
		name   string
		host   string
		token  string
		header map[string]string
		want   int
	}{
		{"no token", "127.0.0.1:6820", "", nil, http.StatusUnauthorized},
		{"wrong token", "127.0.0.1:6820", "nope", nil, http.StatusUnauthorized},
		{"browser origin", "127.0.0.1:6820", "secret-token", map[string]string{"Origin": "https://evil.example"}, http.StatusForbidden},
		{"rebound host", "evil.example:6820", "secret-token", nil, http.StatusForbidden},
		{"ok", "localhost:6820", "secret-token", nil, http.StatusOK},
	}
	for _, tc := range cases {
		if rec := mcpPost(t, h, tc.host, tc.token, ping, tc.header); rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d (%s)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	// The tailnet listener has no loopback Host to check, only the token.
	if rec := mcpPost(t, d.handler(true), "100.64.0.1:6820", "secret-token", ping, nil); rec.Code != http.StatusOK {
		t.Errorf("tailnet ping status %d", rec.Code)
	}
	get := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:6820/mcp", nil)
	get.Header.Set("Authorization", "Bearer secret-token")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, get)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET status %d", rec.Code)
	}
}

func mcpCall(t *testing.T, h http.Handler, body string) map[string]any {
	t.Helper()
	rec := mcpPost(t, h, "127.0.0.1:6820", "tok", body, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDeveloperMCPProtocol(t *testing.T) {
	d := newTestDeveloperMCP(t, true)
	d.setTestToken("tok")
	h := d.handler(false)

	init := mcpCall(t, h, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	result := init["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize = %v", init)
	}
	unknown := mcpCall(t, h, `{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if unknown["result"].(map[string]any)["protocolVersion"] != developerMCPProtocolVersions[0] {
		t.Fatalf("unknown version answer = %v", unknown)
	}

	if rec := mcpPost(t, h, "127.0.0.1:6820", "tok", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("notification status %d", rec.Code)
	}

	list := mcpCall(t, h, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	tools := list["result"].(map[string]any)["tools"].([]any)
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"gorca_status", "gorca_list_logs", "gorca_read_log", "gorca_rpc"} {
		if !names[want] {
			t.Errorf("tools/list is missing %s", want)
		}
	}

	if err := os.WriteFile(filepath.Join(d.root, orcad.OrcadLogFile), []byte(`{"ts":"2026-12-09T10:00:00Z","type":"orcad_diag","category":"rpc_error"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := mcpCall(t, h, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"gorca_read_log","arguments":{"name":"orcad","contains":"RPC_ERROR"}}}`)
	text := read["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "returned=1") || !strings.Contains(text, `"category":"rpc_error"`) {
		t.Fatalf("read_log text = %q", text)
	}

	status := mcpCall(t, h, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"gorca_status"}}`)
	statusText := status["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(statusText, `"build": "development"`) || strings.Contains(statusText, "tok") {
		t.Fatalf("status text = %s", statusText)
	}

	denied := mcpCall(t, h, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"gorca_rpc","arguments":{"method":"terminal.send"}}}`)
	if denied["result"].(map[string]any)["isError"] != true {
		t.Fatalf("mutating RPC must be refused: %v", denied)
	}

	missing := mcpCall(t, h, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nope"}}`)
	if missing["error"] == nil {
		t.Fatalf("unknown tool must be a protocol error: %v", missing)
	}
	batch := mcpCall(t, h, `[{"jsonrpc":"2.0","id":8,"method":"ping"}]`)
	if batch["error"] == nil {
		t.Fatalf("batch must be refused: %v", batch)
	}
}

func TestDeveloperMCPOverRealListener(t *testing.T) {
	d := newTestDeveloperMCP(t, false)
	port := freeLoopbackPort(t)
	if err := d.configure(orcarpc.DeveloperPatch{DeveloperMode: boolPtr(true), MCPEnabled: boolPtr(true), MCPPort: &port}); err != nil {
		t.Fatal(err)
	}
	st := d.status()
	req, _ := http.NewRequest(http.MethodPost, st.MCPLocalURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Authorization", "Bearer "+st.MCPToken)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "gorca_read_log") {
		t.Fatalf("live tools/list = %d %s", resp.StatusCode, body)
	}
}

func writeTestLog(t *testing.T, root, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadDeveloperLogFiltersAndCursor(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	writeTestLog(t, root, orcad.OrcadLogFile, strings.Join([]string{
		`{"ts":"2026-12-09T10:00:00Z","category":"lifecycle","event":"start"}`,
		`{"ts":"2026-12-09T11:30:00Z","category":"rpc_error","method":"terminal.create"}`,
		`not json, inherits the previous time`,
		`{"ts":"2026-12-09T11:55:00Z","category":"rpc_error","method":"repo.add"}`,
		`{"ts":"2026-12-09T11:56:00Z","category":"lifecy`, // unfinished line
	}, "\n"))

	out, err := readDeveloperLog(root, developerReadLogArgs{Since: "1h"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `"event":"start"`) || !strings.Contains(out, "inherits") || strings.Contains(out, "lifecy\n") {
		t.Fatalf("since filter output:\n%s", out)
	}
	if !strings.Contains(out, "returned=3") {
		t.Fatalf("since filter count:\n%s", out)
	}

	out, err = readDeveloperLog(root, developerReadLogArgs{Regex: `"method":"repo\.`, Lines: 5}, now)
	if err != nil || !strings.Contains(out, "returned=1") || !strings.Contains(out, "repo.add") {
		t.Fatalf("regex output (%v):\n%s", err, out)
	}

	out, err = readDeveloperLog(root, developerReadLogArgs{Lines: 1}, now)
	if err != nil || !strings.Contains(out, "returned=1") || !strings.Contains(out, "older matching lines omitted") {
		t.Fatalf("lines cap output (%v):\n%s", err, out)
	}

	// The cursor stops before the unfinished line, so the next read picks it up whole.
	cursor := cursorOf(t, out)
	appendTestLog(t, root, orcad.OrcadLogFile, `cle"}`+"\n"+`{"ts":"2026-12-09T11:57:00Z","category":"new"}`+"\n")
	out, err = readDeveloperLog(root, developerReadLogArgs{Cursor: cursor}, now)
	if err != nil || !strings.Contains(out, "returned=2") || !strings.Contains(out, `"category":"lifecycle"}`) || strings.Contains(out, "repo.add") {
		t.Fatalf("cursor output (%v):\n%s", err, out)
	}

	for _, bad := range []string{"12", "x:-5", "x:abc"} {
		if _, err := readDeveloperLog(root, developerReadLogArgs{Cursor: bad}, now); err == nil {
			t.Fatalf("cursor %q must be refused", bad)
		}
	}

	// A rollover replaces the file: even once it grows past the old offset,
	// the old cursor reads the new file from its start, not from the offset.
	cursor = cursorOf(t, out)
	if err := os.Rename(filepath.Join(root, orcad.OrcadLogFile), filepath.Join(root, orcad.OrcadLogFile+".1")); err != nil {
		t.Fatal(err)
	}
	writeTestLog(t, root, orcad.OrcadLogFile, strings.Repeat(`{"ts":"2026-12-09T11:58:00Z","category":"after-rotation"}`+"\n", 20))
	out, err = readDeveloperLog(root, developerReadLogArgs{Cursor: cursor, Lines: 100}, now)
	if err != nil || !strings.Contains(out, "rolled over") || !strings.Contains(out, "returned=20") {
		t.Fatalf("rotated cursor output (%v):\n%s", err, out)
	}

	if _, err := readDeveloperLog(root, developerReadLogArgs{Name: "desktop"}, now); err == nil || !strings.Contains(err.Error(), "not been written") {
		t.Fatalf("missing desktop log error = %v", err)
	}
	if _, err := readDeveloperLog(root, developerReadLogArgs{Name: "../../etc/passwd"}, now); err == nil {
		t.Fatal("unknown log names must be refused")
	}
}

func cursorOf(t *testing.T, out string) string {
	t.Helper()
	_, rest, ok := strings.Cut(out, "cursor=")
	if !ok {
		t.Fatalf("no cursor in %q", out)
	}
	field, _, _ := strings.Cut(rest, "\n")
	return field
}

func appendTestLog(t *testing.T, root, name, body string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(root, name), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
}
