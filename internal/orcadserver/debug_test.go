package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func newDebugTestServer(t *testing.T, developerMode bool) *runtimeServer {
	t.Helper()
	root := t.TempDir()
	d := newDeveloperSettings(root, false)
	if err := d.setDeveloperMode(developerMode); err != nil {
		t.Fatal(err)
	}
	writeTestLog(t, root, orcad.OrcadLogFile, `{"ts":"2026-12-09T11:30:00Z","category":"rpc_error","method":"terminal.create"}`+"\n")
	return &runtimeServer{id: "rt-test", root: root, developer: d}
}

func callDebug(s *runtimeServer, principal *paired.Principal, method string, params any) (any, *orcarpc.RPCError) {
	raw, _ := json.Marshal(params)
	return s.dispatch(context.Background(), principal, localrpc.Request{ID: "t", Method: method, Params: raw})
}

func TestDeveloperModePersistsAndDropsLegacyMCPFields(t *testing.T) {
	root := t.TempDir()
	legacy := `{"developerMode":true,"mcpEnabled":true,"mcpPort":7000,"mcpToken":"gorca_mcp_old"}`
	if err := os.WriteFile(filepath.Join(root, developerConfigFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	d := newDeveloperSettings(root, true)
	if !d.enabled() || d.build() != "development" {
		t.Fatalf("legacy config not read: enabled=%v build=%s", d.enabled(), d.build())
	}
	if err := d.setDeveloperMode(false); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, developerConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "mcp") || newDeveloperSettings(root, true).enabled() {
		t.Fatalf("saved config = %s", raw)
	}
}

func TestDebugRequiresDeveloperMode(t *testing.T) {
	s := newDebugTestServer(t, false)
	for _, method := range []string{"gorca.debug.status", "gorca.debug.listLogs", "gorca.debug.readLog", "gorca.debug.rpc"} {
		if _, rpcErr := callDebug(s, nil, method, map[string]any{"method": "status.get"}); rpcErr == nil || rpcErr.Code != "developer_mode_required" {
			t.Fatalf("%s with Developer Mode off: %v", method, rpcErr)
		}
	}
}

func TestDebugReadsLogsForOwnerAndPairedDesktop(t *testing.T) {
	s := newDebugTestServer(t, true)
	desktop := &paired.Principal{Scope: "runtime", DeviceID: "desktop-1"}
	for _, principal := range []*paired.Principal{nil, desktop} {
		out, rpcErr := callDebug(s, principal, "gorca.debug.readLog", map[string]any{"contains": "terminal.create"})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		if text := out.(map[string]any)["text"].(string); !strings.Contains(text, "returned=1") {
			t.Fatalf("read log text = %q", text)
		}
	}
	st, rpcErr := callDebug(s, desktop, "gorca.debug.status", nil)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if _, leaked := st.(map[string]any)["tailnet"]; leaked {
		t.Fatal("paired callers must not receive the owner's Tailscale details")
	}
}

func TestDebugIsRefusedToPhones(t *testing.T) {
	phone := &paired.Principal{Scope: "mobile", DeviceID: "phone-1"}
	for _, method := range []string{"gorca.debug.status", "gorca.debug.readLog", "gorca.debug.rpc"} {
		if rpcErr := authorizeCallerForMethod(phone, method); rpcErr == nil || rpcErr.Code != "forbidden" {
			t.Fatalf("%s for a phone: %v", method, rpcErr)
		}
	}
	if permissionForMethod("gorca.debug.rpc") != permHostAdmin {
		t.Fatal("debug methods must need host-admin")
	}
}

func TestDebugRPCAllowsOnlyReadOnlyMethodsAndKeepsCallerPermissions(t *testing.T) {
	s := newDebugTestServer(t, true)
	if _, rpcErr := callDebug(s, nil, "gorca.debug.rpc", map[string]any{"method": "terminal.send"}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("a state-changing method was not refused: %v", rpcErr)
	}
	// gorca.tailnet.status is owner-only; a paired desktop must not reach it through debug.
	desktop := &paired.Principal{Scope: "runtime", DeviceID: "desktop-1"}
	if _, rpcErr := callDebug(s, desktop, "gorca.debug.rpc", map[string]any{"method": "gorca.tailnet.status"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("debug rpc widened a paired client's permissions: %v", rpcErr)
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
