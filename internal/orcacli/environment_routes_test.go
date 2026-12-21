package orcacli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestEnvironmentRouteMapsRPCCommands(t *testing.T) {
	tests := []struct {
		name   string
		key    string
		parsed ParsedArgs
		params map[string]any
		method string
		want   map[string]any
	}{
		{
			name:   "managed server selector",
			key:    "environment status",
			parsed: parsedFlags("environment", "build-box"),
			params: map[string]any{"environment": "build-box"},
			method: "managedServer.status",
			want:   map[string]any{"selector": "build-box"},
		},
		{
			name:   "managed server update confirmation",
			key:    "environment update",
			parsed: parsedFlags("environment", "build-box", "force", "true", "yes", "true"),
			params: map[string]any{"environment": "build-box", "force": true, "yes": true},
			method: "managedServer.update",
			want:   map[string]any{"selector": "build-box", "force": true, "endInProcessTerminals": true},
		},
		{
			name:   "host name read",
			key:    "host name",
			parsed: ParsedArgs{},
			params: map[string]any{},
			method: "status.get",
			want:   map[string]any{},
		},
		{
			name:   "host name write",
			key:    "host name",
			parsed: parsedFlags("name", "Build Box"),
			params: map[string]any{"name": "Build Box"},
			method: "settings.update",
			want:   map[string]any{"machineName": "Build Box"},
		},
		{
			name:   "host removal strips selector prefix",
			key:    "host rm",
			parsed: parsedFlags("host", "ssh:ssh-123"),
			params: map[string]any{"host": "ssh:ssh-123"},
			method: "ssh.removeTarget",
			want:   map[string]any{"targetId": "ssh-123"},
		},
		{
			name:   "port scan",
			key:    "ports",
			parsed: ParsedArgs{},
			params: map[string]any{"all": true, "worktree": "id:wt"},
			method: "workspacePorts.scanHost",
			want:   map[string]any{"all": true, "worktree": "id:wt"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			method, handled := environmentRoute(tc.key, tc.parsed, tc.params)
			if !handled || method != tc.method {
				t.Fatalf("route = (%q, %t), want (%q, true)", method, handled, tc.method)
			}
			if !reflect.DeepEqual(tc.params, tc.want) {
				t.Fatalf("params = %#v, want %#v", tc.params, tc.want)
			}
		})
	}
}

func TestEnvironmentRouteLeavesLocalCommandsForLocalHandling(t *testing.T) {
	for _, key := range []string{"environment add", "environment list", "environment show", "environment rm", "host list", "profile state exports", "profile state rollback"} {
		t.Run(key, func(t *testing.T) {
			if !isLocalEnvironmentCommand(key) {
				t.Fatalf("%q should be local", key)
			}
			if method, handled := environmentRoute(key, ParsedArgs{}, map[string]any{}); handled || method != "" {
				t.Fatalf("local command routed to %q", method)
			}
		})
	}
	for _, key := range []string{"environment status", "host name", "host rm", "ports"} {
		if isLocalEnvironmentCommand(key) {
			t.Errorf("%q unexpectedly treated as a local-only command", key)
		}
	}
}

func TestValidateEnvironmentCommandRequiresSelectorsAndConfirmation(t *testing.T) {
	for _, tc := range []struct {
		key    string
		parsed ParsedArgs
		want   string
	}{
		{key: "environment status", parsed: ParsedArgs{}, want: "Missing required --environment"},
		{key: "environment stop", parsed: parsedFlags("environment", "build-box"), want: "--yes"},
		{key: "environment forget", parsed: parsedFlags("environment", "build-box"), want: "--yes"},
		{key: "environment recover", parsed: parsedFlags("environment", "build-box", "accept-changed-state", "true"), want: "--accept-changed-state --yes"},
		{key: "host rm", parsed: parsedFlags("host", "local"), want: "ssh:<target-id>"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			err := validateEnvironmentCommand(tc.key, tc.parsed)
			if err == nil || !strings.Contains(err.Message, tc.want) {
				t.Fatalf("error = %v, want message containing %q", err, tc.want)
			}
		})
	}
	if err := validateEnvironmentCommand("environment stop", parsedFlags("environment", "build-box", "yes", "true")); err != nil {
		t.Fatalf("confirmed stop rejected: %v", err)
	}
	if err := validateEnvironmentCommand("environment status", parsedFlags("environment", `"LoCaL"`)); err == nil || !strings.Contains(err.Message, "this machine's own Orca") {
		t.Fatalf("local selector was not refused: %v", err)
	}
}

func TestLocalEnvironmentCommandsReadAndRemoveSavedEntries(t *testing.T) {
	root := t.TempDir()
	writeTestEnvironmentCatalog(t, root)

	var out strings.Builder
	code, err, handled := runLocalEnvironmentCommand(context.Background(), "environment list", ParsedArgs{}, root, true, &out)
	if !handled || err != nil || code != 0 {
		t.Fatalf("list: handled=%t code=%d err=%v", handled, code, err)
	}
	var listResponse struct {
		OK     bool `json:"ok"`
		Result struct {
			Environments []orcarpc.SavedRemoteSummary `json:"environments"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(out.String()), &listResponse) != nil || !listResponse.OK || len(listResponse.Result.Environments) != 1 || listResponse.Result.Environments[0].Name != "Build Box" {
		t.Fatalf("unexpected list output: %s", out.String())
	}
	if strings.Contains(out.String(), "secret-device-token") || strings.Contains(out.String(), "publicKeyB64") {
		t.Fatalf("local environment output leaked credentials: %s", out.String())
	}

	out.Reset()
	parsed := parsedFlags("environment", "Build Box")
	code, err, handled = runLocalEnvironmentCommand(context.Background(), "environment show", parsed, root, false, &out)
	if !handled || err != nil || code != 0 || !strings.Contains(out.String(), "name: Build Box") {
		t.Fatalf("show: handled=%t code=%d err=%v output=%s", handled, code, err, out.String())
	}

	out.Reset()
	code, err, handled = runLocalEnvironmentCommand(context.Background(), "environment rm", parsed, root, true, &out)
	if !handled || err != nil || code != 0 {
		t.Fatalf("rm: handled=%t code=%d err=%v", handled, code, err)
	}
	catalog, readErr := readEnvironmentCatalog(root)
	if readErr != nil || len(catalog.Summaries()) != 0 {
		t.Fatalf("removed environment remains: summaries=%+v err=%v", catalog.Summaries(), readErr)
	}
}

func TestLocalHostListCombinesRuntimeAndSavedEnvironments(t *testing.T) {
	root := t.TempDir()
	writeTestEnvironmentCatalog(t, root)
	called := []string{}
	tr := &cliTransport{runtimeID: "local-runtime", callFn: func(_ context.Context, method string, _ any) (json.RawMessage, string, *CLIError) {
		called = append(called, method)
		switch method {
		case "ssh.listTargets":
			return json.RawMessage(`{"targets":[{"id":"ssh-1","label":"Build SSH","connected":false}]}`), "", nil
		case "status.get":
			return json.RawMessage(`{"runtimeId":"local-runtime","machineName":"Dev Laptop","hostPlatform":"darwin"}`), "local-runtime", nil
		default:
			return nil, "", newCLIError("method_not_found", method, nil)
		}
	}}
	raw, runtimeID, err := localHostList(context.Background(), tr, root)
	if err != nil || runtimeID != "local-runtime" {
		t.Fatalf("host list: runtime=%q err=%v", runtimeID, err)
	}
	var result struct {
		Hosts []localHostEntry `json:"hosts"`
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Hosts) != 3 {
		t.Fatalf("unexpected host result: %s", raw)
	}
	if result.Hosts[0].Kind != "local" || result.Hosts[0].MachineName != "Dev Laptop" || result.Hosts[0].Platform != "darwin" {
		t.Fatalf("local host missing status: %+v", result.Hosts[0])
	}
	if result.Hosts[1].Selector != "--host ssh:ssh-1" || result.Hosts[1].Connected == nil || *result.Hosts[1].Connected {
		t.Fatalf("SSH target missing selector/status: %+v", result.Hosts[1])
	}
	if result.Hosts[2].Selector != `--environment "Build Box"` || result.Hosts[2].Platform != "win32" || !reflect.DeepEqual(called, []string{"ssh.listTargets", "status.get"}) {
		t.Fatalf("saved environment or calls differ: hosts=%+v calls=%v", result.Hosts, called)
	}
}

func TestHostNameCommandUpdatesThenReadsStatus(t *testing.T) {
	called := []string{}
	tr := &cliTransport{callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
		called = append(called, method)
		if method == "settings.update" {
			if !reflect.DeepEqual(params, map[string]any{"machineName": "Build Box"}) {
				t.Errorf("settings.update params = %#v", params)
			}
			return json.RawMessage(`{"ok":true}`), "runtime-1", nil
		}
		return json.RawMessage(`{"runtimeId":"runtime-1","machineName":"Build Box","hostPlatform":"linux"}`), "runtime-1", nil
	}}
	var out strings.Builder
	code, err, handled := runEnvironmentRuntimeCommand(context.Background(), tr, "host name", parsedFlags("name", "Build Box"), t.TempDir(), false, &out)
	if !handled || err != nil || code != 0 || out.String() != "Build Box (linux)\n" || !reflect.DeepEqual(called, []string{"settings.update", "status.get"}) {
		t.Fatalf("host name: handled=%t code=%d err=%v calls=%v output=%q", handled, code, err, called, out.String())
	}
}

func TestProfileStateCommandsFailClearlyWithoutMutating(t *testing.T) {
	for _, key := range []string{"profile state exports", "profile state rollback"} {
		code, err, handled := runLocalEnvironmentCommand(context.Background(), key, ParsedArgs{}, t.TempDir(), true, io.Discard)
		if !handled || code != 1 || err == nil || err.Code != "unsupported_operation" {
			t.Fatalf("%s: handled=%t code=%d err=%v", key, handled, code, err)
		}
	}
}

func TestEnvironmentNameLocalIsReserved(t *testing.T) {
	for _, name := range []string{"local", " Local ", `"LOCAL"`} {
		code, err, handled := runLocalEnvironmentCommand(context.Background(), "environment add", parsedFlags("name", name), t.TempDir(), false, io.Discard)
		if !handled || code != 1 || err == nil || !strings.Contains(err.Message, "`local` is reserved") {
			t.Fatalf("name %q: handled=%t code=%d err=%v", name, handled, code, err)
		}
	}
}

func parsedFlags(values ...string) ParsedArgs {
	parsed := ParsedArgs{Flags: make(map[string]FlagValue)}
	for i := 0; i+1 < len(values); i += 2 {
		parsed.Flags[values[i]] = FlagValue{Str: values[i+1]}
	}
	return parsed
}

func writeTestEnvironmentCatalog(t *testing.T, root string) {
	t.Helper()
	entry := map[string]any{
		"id":                  "environment-1",
		"name":                "Build Box",
		"hostPlatform":        "win32",
		"createdAt":           1,
		"preferredEndpointId": "ws-1",
		"endpoints": []map[string]any{{
			"id":           "ws-1",
			"kind":         "websocket",
			"endpoint":     "wss://build-box.example:4455",
			"deviceToken":  "secret-device-token",
			"publicKeyB64": base64.StdEncoding.EncodeToString(make([]byte, 32)),
		}},
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "environments": []any{entry}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "orca-environments.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
