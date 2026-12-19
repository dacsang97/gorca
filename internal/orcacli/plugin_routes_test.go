package orcacli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func parseAndRoutePluginTest(t *testing.T, command string, args ...string) (string, ParsedArgs, map[string]any) {
	t.Helper()
	t.Setenv("ORCA_WORKTREE_ID", "")
	specs := effectiveCommandSpecs()
	argv := append(strings.Fields(command), args...)
	parsed := NormalizeCommandPositionals(specs, ParseArgs(argv, specs))
	params := flagsToCamelParams(parsed, t.TempDir(), nil)
	method, ok := pluginRoute(command, parsed, params)
	if !ok {
		t.Fatalf("pluginRoute(%q) did not handle route", command)
	}
	return method, parsed, params
}

func TestPluginRoutesMatchReferenceRuntimeHandlers(t *testing.T) {
	tests := []struct {
		name, command, method string
		args                  []string
		params                map[string]any
	}{
		{name: "MCP list", command: "mcp list", method: "mcpServers.list", params: map[string]any{}},
		{name: "skills installed", command: "skills installed", method: "skills.discover", params: map[string]any{}},
		{name: "skills share", command: "skills share", method: "skills.share", args: []string{"--skill", "one", "--skill", "two", "--bundle-name", "Example Bundle", "--release-notes", "note"}, params: map[string]any{"skillSelectors": []string{"one", "two"}, "bundleName": "Example Bundle", "releaseNotes": "note"}},
		{name: "plugin list", command: "plugin list", method: "plugins.list", params: map[string]any{}},
		{name: "plugin logs", command: "plugin logs", method: "plugins.getLogs", args: []string{"acme.notes"}, params: map[string]any{"pluginKey": "acme.notes"}},
		{name: "plugin restart", command: "plugin restart", method: "plugins.restart", args: []string{"acme.notes"}, params: map[string]any{"pluginKey": "acme.notes"}},
		{name: "plugin enable", command: "plugin enable", method: "plugins.setEnabled", args: []string{"acme.notes", "--approve", "fingerprint"}, params: map[string]any{"pluginKey": "acme.notes", "enabled": true, "approvalFingerprint": "fingerprint"}},
		{name: "plugin disable", command: "plugin disable", method: "plugins.setEnabled", args: []string{"acme.notes"}, params: map[string]any{"pluginKey": "acme.notes", "enabled": false}},
		{name: "plugin system on", command: "plugin system on", method: "plugins.setSystemEnabled", params: map[string]any{"enabled": true}},
		{name: "plugin system off", command: "plugin system off", method: "plugins.setSystemEnabled", params: map[string]any{"enabled": false}},
		{name: "dev load", command: "plugin dev load", method: "plugins.devLoad", args: []string{"./plugins/notes", "--approve", "fingerprint"}, params: map[string]any{"path": "./plugins/notes", "approvalFingerprint": "fingerprint"}},
		{name: "dev reload folder", command: "plugin dev reload", method: "plugins.devLoad", args: []string{"--dir", "./plugins/notes"}, params: map[string]any{"path": "./plugins/notes"}},
		{name: "dev reload all", command: "plugin dev reload", method: "plugins.refresh", params: map[string]any{}},
		{name: "dev inspect", command: "plugin dev inspect", method: "plugins.devInspect", args: []string{"acme.notes"}, params: map[string]any{"pluginKey": "acme.notes"}},
		{name: "dev unload", command: "plugin dev unload", method: "plugins.devUnload", args: []string{"acme.notes"}, params: map[string]any{"pluginTarget": "acme.notes"}},
		{name: "dev emit", command: "plugin dev emit", method: "plugins.devEmit", args: []string{"acme.notes", "saved", "--data", `{"id":1}`}, params: map[string]any{"pluginTarget": "acme.notes", "event": "saved", "payloadJSON": `{"id":1}`}},
		{name: "dev hook", command: "plugin dev hook", method: "plugins.devHook", args: []string{"acme.notes", "before-save"}, params: map[string]any{"pluginTarget": "acme.notes", "event": "before-save"}},
		{name: "dev request", command: "plugin dev request", method: "plugins.devRequest", args: []string{"acme.notes", "search", "--data", `{"query":"a"}`, "--panel", "main", "--timeout-ms", "5000"}, params: map[string]any{"pluginTarget": "acme.notes", "name": "search", "inputJSON": `{"query":"a"}`, "panel": "main", "timeoutMs": 5000}},
		{name: "catalog list", command: "plugin catalog list", method: "plugins.catalogList", params: map[string]any{}},
		{name: "catalog add", command: "plugin catalog add", method: "plugins.catalogAdd", args: []string{"owner/catalog", "--ref", "main", "--approve", "fingerprint"}, params: map[string]any{"input": "owner/catalog", "ref": "main", "approvalFingerprint": "fingerprint"}},
		{name: "catalog remove", command: "plugin catalog rm", method: "plugins.catalogRemove", args: []string{"community"}, params: map[string]any{"catalog": "community"}},
		{name: "plugin install", command: "plugin install", method: "plugins.install", args: []string{"acme.notes", "--catalog", "community", "--approve", "fingerprint"}, params: map[string]any{"sourceInput": "acme.notes", "catalog": "community", "approvalFingerprint": "fingerprint"}},
		{name: "plugin update", command: "plugin update", method: "plugins.update", args: []string{"acme.notes", "--approve", "fingerprint"}, params: map[string]any{"pluginKey": "acme.notes", "approvalFingerprint": "fingerprint"}},
		{name: "plugin update all", command: "plugin update", method: "plugins.update", args: []string{"--all"}, params: map[string]any{"all": true}},
		{name: "plugin uninstall", command: "plugin uninstall", method: "plugins.uninstall", args: []string{"acme.notes"}, params: map[string]any{"pluginKey": "acme.notes"}},
		{name: "plugin open panel", command: "plugin open", method: "plugins.open", args: []string{"acme.notes", "--panel", "main"}, params: map[string]any{"pluginKey": "acme.notes", "panelId": "main"}},
		{name: "plugin open editor", command: "plugin open", method: "plugins.open", args: []string{"acme.notes", "--editor", "src/editor.tsx"}, params: map[string]any{"pluginKey": "acme.notes", "filePath": "src/editor.tsx"}},
		{name: "plugin panel shot", command: "plugin shot", method: "plugins.shot", args: []string{"acme.notes", "--panel", "main", "--theme", "dark", "--width", "480", "--act", `[]`}, params: map[string]any{"pluginKey": "acme.notes", "panelId": "main", "colorScheme": "dark", "width": "480", "actsJSON": `[]`}},
		{name: "plugin editor shot", command: "plugin shot", method: "plugins.shotEditor", args: []string{"acme.notes", "--editor", "src/editor.tsx", "--in-place"}, params: map[string]any{"pluginKey": "acme.notes", "filePath": "src/editor.tsx", "inPlace": true}},
		{name: "plugin status bar shot", command: "plugin shot", method: "plugins.shotChrome", args: []string{"acme.notes", "--status-bar", "--theme", "light"}, params: map[string]any{"pluginKey": "acme.notes", "colorScheme": "light", "region": "status-bar"}},
		{name: "plugin scenario shot", command: "plugin shot", method: "plugins.shotReplay", args: []string{"acme.notes", "--scenario", "empty"}, params: map[string]any{"pluginKey": "acme.notes", "scenario": "empty"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			method, _, params := parseAndRoutePluginTest(t, tc.command, tc.args...)
			if method != tc.method {
				t.Fatalf("method = %q, want %q", method, tc.method)
			}
			if !reflect.DeepEqual(params, tc.params) {
				got, _ := json.Marshal(params)
				want, _ := json.Marshal(tc.params)
				t.Fatalf("params = %s, want %s", got, want)
			}
		})
	}
}

func TestPluginRoutePreparationMatchesReferenceParameterContracts(t *testing.T) {
	cwd := t.TempDir()
	pluginDir := filepath.Join(cwd, "dev-plugin")
	if err := os.Mkdir(pluginDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "orca-plugin.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORCA_CLI_CWD", "")
	tr := &cliTransport{}

	tests := []struct {
		name, command string
		args          []string
		want          map[string]any
	}{
		{name: "dev emit parses payload and plugin target", command: "plugin dev emit", args: []string{"acme.notes", "saved", "--data", `{"id":1}`}, want: map[string]any{"pluginKey": "acme.notes", "event": "saved", "payload": map[string]any{"id": float64(1)}}},
		{name: "dev unload prefers local folder", command: "plugin dev unload", args: []string{"dev-plugin"}, want: map[string]any{"path": filepath.Join(cwd, "dev-plugin")}},
		{name: "install local plugin folder", command: "plugin install", args: []string{"dev-plugin"}, want: map[string]any{"source": map[string]any{"kind": "local-path", "path": filepath.Join(cwd, "dev-plugin")}}},
		{name: "install catalog plugin", command: "plugin install", args: []string{"acme.notes", "--catalog", "community"}, want: map[string]any{"source": map[string]any{"kind": "catalog", "pluginKey": "acme.notes", "catalog": "community"}}},
		{name: "install git ref", command: "plugin install", args: []string{"acme/notes", "--ref", "main"}, want: map[string]any{"source": map[string]any{"kind": "git", "input": "acme/notes#main"}}},
		{name: "skills installed adds cwd", command: "skills installed", want: map[string]any{"cwd": cwd}},
		{name: "skills share normalizes name", command: "skills share", args: []string{"--skill", "orchestration", "--bundle-name", "Équipe.Foo"}, want: map[string]any{"skillSelectors": []string{"orchestration"}, "bundleName": "equipe.foo", "releaseNotes": "", "target": map[string]any{"cwd": cwd}}},
		{name: "plugin open resolves editor path", command: "plugin open", args: []string{"acme.notes", "--editor", "src/editor.tsx"}, want: map[string]any{"pluginKey": "acme.notes", "filePath": filepath.Join(cwd, "src/editor.tsx")}},
		{name: "plugin shot normalizes RPC payload", command: "plugin shot", args: []string{"acme.notes", "--panel", "main", "--theme", "dark", "--width", "480", "--act", `[]`}, want: map[string]any{"pluginKey": "acme.notes", "panelId": "main", "colorScheme": "dark", "width": 480, "acts": []any{}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, _, params := parseAndRoutePluginTest(t, tc.command, tc.args...)
			if err := preparePluginRouteParams(context.Background(), tr, tc.command, params, cwd); err != nil {
				t.Fatalf("prepare route params: %v", err)
			}
			if !reflect.DeepEqual(params, tc.want) {
				got, _ := json.Marshal(params)
				want, _ := json.Marshal(tc.want)
				t.Fatalf("params = %s, want %s", got, want)
			}
		})
	}
}

func TestPluginAndMCPLocalCommandsStayOutOfRuntimeRouting(t *testing.T) {
	for _, command := range []string{
		"plugin check", "plugin create", "plugin inspect", "plugin release-entry", "plugin test", "plugin types", "plugin validate", "plugin dev watch",
	} {
		t.Run(command, func(t *testing.T) {
			if !isLocalPluginCommand(command) {
				t.Fatal("local authoring command not classified as local")
			}
			if _, ok := pluginRoute(command, ParsedArgs{CommandPath: strings.Fields(command)}, map[string]any{}); ok {
				t.Fatal("local authoring command routed to RPC")
			}
			code, cliErr, handled := runLocalPluginCommand(command)
			if !handled || code != 1 || cliErr == nil || cliErr.Code != "unsupported" {
				t.Fatalf("local handler = (%d, %v, %t), want explicit unsupported", code, cliErr, handled)
			}
		})
	}
	for _, command := range []string{"mcp connect", "mcp env", "mcp exec"} {
		t.Run(command, func(t *testing.T) {
			if !isLocalMcpCommand(command) {
				t.Fatal("local MCP bridge command not classified as local")
			}
			if _, ok := pluginRoute(command, ParsedArgs{CommandPath: strings.Fields(command)}, map[string]any{}); ok {
				t.Fatal("local MCP bridge command routed to RPC")
			}
			code, cliErr, handled := runLocalMcpCommand(command)
			if !handled || code != 1 || cliErr == nil || cliErr.Code != "unsupported" {
				t.Fatalf("local handler = (%d, %v, %t), want explicit unsupported", code, cliErr, handled)
			}
		})
	}
	for _, command := range []string{"skills list", "skills get", "skills install", "skills update"} {
		t.Run(command, func(t *testing.T) {
			if _, ok := pluginRoute(command, ParsedArgs{CommandPath: strings.Fields(command)}, map[string]any{}); ok {
				t.Fatal("local bundled-skill command routed to RPC")
			}
		})
	}
}

func TestLocalPluginAndMCPCommandsDoNotNeedRuntimeMetadata(t *testing.T) {
	userData := filepath.Join(t.TempDir(), "missing-runtime-metadata")
	t.Setenv("ORCA_USER_DATA_PATH", userData)
	t.Setenv("ORCA_USER_DATA", "")
	for _, argv := range [][]string{
		{"plugin", "inspect", "."},
		{"mcp", "connect", "server", "--agent", "codex"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(context.Background(), argv, t.TempDir(), nil, &stdout, &stderr)
			if code != 1 || !strings.Contains(stderr.String(), "GOrca") || !strings.Contains(stderr.String(), "implement") {
				t.Fatalf("exit = %d, stdout %q, stderr %q; want local unsupported error", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestPluginMCPAndSkillsRoutesCoverReferenceCommandSpecs(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "e2e", "testdata", "orcad-reference.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		CLISpecs []struct {
			Command string   `json:"command"`
			Aliases []string `json:"aliases"`
		} `json:"cliSpecs"`
	}
	if err := json.Unmarshal(data, &reference); err != nil {
		t.Fatalf("decode Orca reference command specs: %v", err)
	}
	if len(reference.CLISpecs) == 0 {
		t.Fatal("Orca reference has no CLI specs")
	}

	for _, spec := range reference.CLISpecs {
		if !strings.HasPrefix(spec.Command, "plugin ") && !strings.HasPrefix(spec.Command, "mcp ") && !strings.HasPrefix(spec.Command, "skills ") {
			continue
		}
		for _, command := range append([]string{spec.Command}, spec.Aliases...) {
			command := command
			t.Run(command, func(t *testing.T) {
				local := isReferenceLocalCommand(command)
				if command == "plugin dev watch" || command == "plugin check" || command == "plugin create" || command == "plugin inspect" || command == "plugin release-entry" || command == "plugin test" || command == "plugin types" || command == "plugin validate" {
					if !isLocalPluginCommand(command) {
						t.Fatalf("reference local plugin command %q is not locally classified", command)
					}
				}
				_, routed := pluginRoute(command, ParsedArgs{CommandPath: strings.Fields(command)}, map[string]any{})
				if local && routed {
					t.Fatalf("reference local command %q was routed to a runtime RPC", command)
				}
				if !local && !routed {
					t.Fatalf("reference runtime command %q has no runtime route", command)
				}
			})
		}
	}
}

func isReferenceLocalCommand(key string) bool {
	if isLocalPluginCommand(key) || isLocalMcpCommand(key) {
		return true
	}
	switch key {
	case "skills get", "skills show", "skills install", "skills list", "skills update":
		return true
	default:
		return false
	}
}
