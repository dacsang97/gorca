package orcacli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestPairingOwnerCommands(t *testing.T) {
	for _, tc := range []struct {
		key, method string
		ownerOnly   bool
	}{
		{"pair", "pairing.createOffer", true},
		{"pair devices", "pairing.listDevices", true},
		{"pair revoke", "pairing.revokeDevice", true},
		{"pair endpoints", "pairing.getEndpoints", false},
	} {
		for _, remote := range []bool{false, true} {
			called := false
			tr := &cliTransport{isRemote: remote, callFn: func(_ context.Context, method string, _ any) (json.RawMessage, string, *CLIError) {
				called = true
				if method != tc.method {
					t.Fatalf("%s called %s, want %s", tc.key, method, tc.method)
				}
				return nil, "", nil
			}}
			_, _, err := runtimeCommand(context.Background(), tr, tc.key, tc.method, nil, "", nil)
			if remote && tc.ownerOnly {
				if called || err == nil || err.Code != "forbidden" || !strings.Contains(err.Message, "in a shell on the selected server") {
					t.Fatalf("%s on remote: called=%v, error=%v", tc.key, called, err)
				}
			} else if !called || err != nil {
				t.Fatalf("%s (remote=%v): called=%v, error=%v", tc.key, remote, called, err)
			}
		}
	}
}

func TestRootHelpExitStatus(t *testing.T) {
	var help bytes.Buffer
	if code := PrintHelp(&help, effectiveCommandSpecs(), nil); code != 0 {
		t.Fatalf("PrintHelp returned %d", code)
	}

	for _, tc := range []struct {
		name string
		args []string
		code int
	}{
		{"no arguments", nil, 0},
		{"help flag", []string{"--help"}, 0},
		{"global flag", []string{"--json"}, 0},
		{"explicit help", []string{"help", "--json"}, 0},
		{"unknown flag", []string{"--unknown"}, 1},
		{"unknown flag with help", []string{"--help", "--unknown"}, 1},
		{"unknown flag with help command", []string{"help", "--unknown"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(context.Background(), tc.args, "", strings.NewReader(""), &stdout, &stderr); code != tc.code || !bytes.Equal(stdout.Bytes(), help.Bytes()) || stderr.Len() != 0 {
				t.Fatalf("Run(%q) returned %d (want %d), stdout matches help: %t, stderr: %q", tc.args, code, tc.code, bytes.Equal(stdout.Bytes(), help.Bytes()), stderr.String())
			}
		})
	}
}

func TestFileCommandsResolveCWDPaths(t *testing.T) {
	root := t.TempDir()
	cwd := filepath.Join(root, "sub")
	for _, tc := range []struct {
		command, method, input, want string
		remote, invalid              bool
	}{
		{command: "open", method: "files.open", input: "../notes.md", want: "notes.md"},
		{command: "diff", method: "files.openDiff", input: "../notes.md", want: "notes.md"},
		{command: "open", method: "files.open", input: "./notes.md", want: "sub/notes.md"},
		{command: "open", method: "files.open", input: "notes.md", want: "notes.md"},
		{command: "open", method: "files.open", input: "../../outside.md", invalid: true},
		{command: "open", method: "files.open", input: "..", invalid: true},
		{command: "diff", method: "files.openDiff", input: "../notes.md", want: "../notes.md", remote: true},
	} {
		t.Run(tc.command+"/"+tc.input, func(t *testing.T) {
			key := "file " + tc.command
			specs := effectiveCommandSpecs()
			parsed := NormalizeCommandPositionals(specs, ParseArgs([]string{"file", tc.command, "--worktree", "id:wt", tc.input}, specs))
			method, params, _, err := mapCLICommandToRPC(key, parsed, cwd, strings.NewReader(""))
			if err != nil || method != tc.method {
				t.Fatalf("mapped to %q, error %v", method, err)
			}
			tr := &cliTransport{isRemote: tc.remote, callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
				if tc.remote || tc.input == "notes.md" || method != "worktree.show" || params.(map[string]any)["worktree"] != "id:wt" {
					t.Fatalf("unexpected RPC %s: %v", method, params)
				}
				raw, marshalErr := json.Marshal(map[string]any{"worktree": map[string]string{"path": root}})
				if marshalErr != nil {
					t.Fatal(marshalErr)
				}
				return raw, "", nil
			}}
			p := params.(map[string]any)
			if err := prepareRuntimeParams(context.Background(), tr, key, p, cwd); tc.invalid {
				if err == nil || err.Code != "invalid_argument" {
					t.Fatalf("expected invalid_argument, got %v", err)
				}
			} else if err != nil || p["path"] != tc.want {
				t.Fatalf("path = %q, error = %v; want %q", p["path"], err, tc.want)
			}
		})
	}
}

func TestTerminalCLIResultHandleRecovery(t *testing.T) {
	for _, tc := range []struct {
		name, body, rpcCode, wantError string
	}{
		{name: "valid", body: `{"terminal":{"handle":"term_1"}}`},
		{name: "missing", body: `{"terminal":{}}`, wantError: "invalid_runtime_response"},
		{name: "blank", body: `{"terminal":{"handle":"  "}}`, wantError: "invalid_runtime_response"},
		{name: "wrong type", body: `{"terminal":{"handle":12}}`, wantError: "invalid_runtime_response"},
		{name: "stale", rpcCode: "terminal_not_found", wantError: "terminal_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			key := "create"
			var rpcErr *CLIError
			if tc.rpcCode != "" {
				key = "send"
				rpcErr = rpcErrToCLIError(&orcarpc.RPCError{Code: tc.rpcCode, Message: "Terminal not found"}, "rt")
			}
			code := finishCLIResult(&out, &stderr, []string{"terminal", key}, "terminal."+key, "rt", json.RawMessage(tc.body), rpcErr, true, false)
			var resp orcarpc.Response
			if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
				t.Fatalf("invalid output: %s (%v)", out.String(), err)
			}
			if tc.wantError == "" {
				if code != 0 || !resp.OK || !strings.Contains(string(resp.Result), "term_1") {
					t.Fatalf("valid terminal handle lost (exit %d): %s", code, out.String())
				}
				return
			}
			if code == 0 || resp.OK || resp.Error == nil || resp.Error.Code != tc.wantError ||
				!strings.Contains(resp.Error.Message, "terminal list") || !strings.Contains(resp.Error.Message, "same host") {
				t.Fatalf("missing actionable terminal error (exit %d): %s", code, out.String())
			}
		})
	}
}

func TestUnknownHelpTopicDoesNotPrintRootManual(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), []string{"help", "nonexistent-topic"}, t.TempDir(), strings.NewReader(""), &stdout, &stderr)
	want := "Unknown command: nonexistent-topic\nNext step: Run `" + InvokedCLICommandName() + " --help` to list available commands.\n"
	if code != 1 || stdout.String() != want {
		t.Fatalf("unknown help topic: exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}

func TestWorktreeHelpExplainsCreateAndRemovalOptions(t *testing.T) {
	for command, want := range map[string][]string{
		"create": {"--repo <selector>", "--base-branch <ref>"},
		"rm":     {"--worktree <selector>", "--force Remove even if", "--delete-branch Also attempt to delete the local branch, even if it is unmerged"},
	} {
		t.Run(command, func(t *testing.T) {
			var out bytes.Buffer
			if code := PrintHelp(&out, effectiveCommandSpecs(), []string{"worktree", command}); code != 0 {
				t.Fatalf("help exited %d", code)
			}
			for _, text := range want {
				if !strings.Contains(out.String(), text) {
					t.Errorf("help missing %q", text)
				}
			}
		})
	}
}

func TestBrowserEvalResult(t *testing.T) {
	for _, tc := range []struct {
		name, value, want string
	}{
		{"object", `{"count":9007199254740993}`, `{"count":9007199254740993}`},
		{"array", `[false,{"a":1}]`, `[false,{"a":1}]`},
		{"string", `"hello"`, "hello"},
		{"boolean", `false`, "false"},
		{"null", `null`, "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			raw := json.RawMessage(`{"result":` + tc.value + `}`)
			if code := writeCLIResult(&out, "browser.eval", "rt", raw, false); code != 0 || out.String() != tc.want+"\n" {
				t.Fatalf("text: exit %d, output %q; want %q", code, out.String(), tc.want+"\n")
			}
			out.Reset()
			code := writeCLIResult(&out, "browser.eval", "rt", raw, true)
			var envelope struct {
				OK     bool
				Result struct{ Result json.RawMessage }
			}
			if err := json.Unmarshal(out.Bytes(), &envelope); err != nil || code != 0 || !envelope.OK || !json.Valid(envelope.Result.Result) {
				t.Fatalf("JSON envelope: exit %d, output %q, error %v", code, out.String(), err)
			}
		})
	}
}

func TestBrowserTabCloseResult(t *testing.T) {
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"closed":false}`, 1},
		{`{"closed":true}`, 0},
		{`{"ok":true}`, 0},
	} {
		t.Run(tc.body, func(t *testing.T) {
			for _, jsonOut := range []bool{false, true} {
				var out bytes.Buffer
				if got := writeCLIResult(&out, "browser.tabClose", "rt", json.RawMessage(tc.body), jsonOut); got != tc.code {
					t.Fatalf("exit = %d, want %d", got, tc.code)
				}
				if jsonOut {
					var envelope struct {
						Result json.RawMessage `json:"result"`
					}
					var compact bytes.Buffer
					if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
						t.Fatalf("invalid JSON envelope: %v", err)
					}
					if err := json.Compact(&compact, envelope.Result); err != nil || compact.String() != tc.body {
						t.Fatalf("unexpected JSON envelope: %s (%v)", out.String(), err)
					}
				} else if strings.Contains(out.String(), "No tab closed:") != (tc.code == 1) {
					t.Fatalf("unexpected output: %s", out.String())
				}
			}
		})
	}
}

func TestBrowserProfileDeleteCLI(t *testing.T) {
	specs := getCommandSpecs()
	command := []string{"tab", "profile", "delete"}
	if _, _, _, err := mapCLICommandToRPC(strings.Join(command, " "), ParseArgs(command, specs), ".", nil); err == nil || !strings.Contains(err.Error(), "Missing required --profile") {
		t.Fatalf("missing profile: got %v", err)
	}

	t.Setenv("ORCA_WORKTREE_ID", "unrelated-worktree")
	for _, tc := range []struct {
		name, profile, body string
		code                int
	}{
		{"refused", "default", `{"deleted":false,"profileId":"default"}`, 1},
		{"deleted", "isolated", `{"deleted":true,"profileId":"isolated"}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed := ParseArgs(append([]string{"tab", "profile", "delete"}, "--profile", tc.profile), specs)
			method, params, _, err := mapCLICommandToRPC(strings.Join(parsed.CommandPath, " "), parsed, ".", nil)
			if err != nil {
				t.Fatal(err)
			}
			encoded, marshalErr := json.Marshal(params)
			if method != "browser.profileDelete" || marshalErr != nil || string(encoded) != `{"profileId":"`+tc.profile+`"}` {
				t.Fatalf("unexpected request: %s %s (%v)", method, encoded, marshalErr)
			}

			for _, jsonOut := range []bool{false, true} {
				var out bytes.Buffer
				if got := writeCLIResult(&out, method, "rt", json.RawMessage(tc.body), jsonOut); got != tc.code {
					t.Fatalf("json=%t: exit = %d, want %d", jsonOut, got, tc.code)
				}
				result := out.Bytes()
				if jsonOut {
					var envelope struct {
						OK     bool            `json:"ok"`
						Result json.RawMessage `json:"result"`
					}
					if err := json.Unmarshal(result, &envelope); err != nil || !envelope.OK {
						t.Fatalf("invalid success envelope: %s (%v)", result, err)
					}
					result = envelope.Result
				}
				var compact bytes.Buffer
				if err := json.Compact(&compact, result); err != nil || compact.String() != tc.body {
					t.Fatalf("json=%t: unexpected result: %s (%v)", jsonOut, result, err)
				}
			}
		})
	}
}

func TestRejectExplicitlyEmptyCLIInputs(t *testing.T) {
	specs := getCommandSpecs()
	for _, tc := range []struct {
		command []string
		flag    string
		value   string
		method  string
	}{
		{[]string{"terminal", "create"}, "command", "echo hello", "terminal.create"},
		{[]string{"terminal", "create"}, "shell", "powershell", "terminal.create"},
		{[]string{"terminal", "create"}, "worktree", "workspace-1", "terminal.create"},
		{[]string{"terminal", "split"}, "command", "echo hello", "terminal.split"},
		{[]string{"open-url", "--url", "https://example.com"}, "worktree", "workspace-1", "browser.openUrl"},
		{[]string{"terminal", "send", "--enter"}, "text", "echo hello", "terminal.send"},
		{[]string{"browser", "tab", "close"}, "index", "1", "browser.tabClose"},
		{[]string{"jira", "assignee", "clear", "ORCA-1"}, "site", "example.atlassian.net", "jira.updateIssue"},
		{[]string{"linear", "create"}, "workspace", "example", "linear.issueCreate"},
		{[]string{"emulator", "kill"}, "device", "device-1", "emulator.kill"},
		{[]string{"emulator", "kill"}, "emulator", "device-1", "emulator.kill"},
		{[]string{"emulator", "kill"}, "worktree", "workspace-1", "emulator.kill"},
	} {
		flagSets := [][]string{nil, {"--" + tc.flag, tc.value}, {"--" + tc.flag, ""}, {"--" + tc.flag + "="}}
		if tc.flag != "text" && tc.flag != "index" {
			flagSets = append(flagSets, []string{"--" + tc.flag, " \t "})
		}
		for _, flags := range flagSets {
			argv := append(append([]string(nil), tc.command...), flags...)
			parsed := NormalizeCommandPositionals(specs, ParseArgs(argv, specs))
			method, _, _, err := mapCLICommandToRPC(strings.Join(parsed.CommandPath, " "), parsed, ".", nil)
			if len(flags) > 0 && (len(flags) == 1 || strings.TrimSpace(flags[1]) == "") {
				if err == nil || !strings.Contains(err.Error(), "--"+tc.flag+" must not be empty") || method != "" {
					t.Errorf("%q: got method %q, error %v; want empty flag error", argv, method, err)
				}
			} else if err != nil || method != tc.method {
				t.Errorf("%q: got method %q, error %v; want %q", argv, method, err, tc.method)
			}
		}
	}
}

func TestCLISpecsParityAndPreDispatch(t *testing.T) {
	refPath := filepath.Join("..", "..", "tests", "e2e", "testdata", "orcad-reference.json")
	rawRef, err := os.ReadFile(refPath)
	if err != nil {
		t.Fatalf("read orcad-reference.json: %v", err)
	}
	var ref struct {
		CLISpecs       []json.RawMessage `json:"cliSpecs"`
		CLIPreDispatch []json.RawMessage `json:"cliPreDispatch"`
		RPC            []struct {
			Name string `json:"name"`
		} `json:"rpc"`
	}
	if err := json.Unmarshal(rawRef, &ref); err != nil {
		t.Fatalf("parse orcad-reference.json: %v", err)
	}
	specs := getCommandSpecs()
	if len(specs) != len(ref.CLISpecs) {
		t.Fatalf("CommandSpecs count mismatch: got %d, want %d", len(specs), len(ref.CLISpecs))
	}

	// Verify every single one of the 454 CommandSpecs parses, validates, prints help, and maps cleanly!
	for _, spec := range specs {
		var helpBuf bytes.Buffer
		argv := append(append([]string(nil), spec.Path...), "--help")
		if code := Run(context.Background(), argv, ".", strings.NewReader(""), &helpBuf, &helpBuf); code != 0 {
			t.Fatalf("help failed for %v: exit=%d out=%s", spec.Path, code, helpBuf.String())
		}
		if helpBuf.Len() == 0 {
			t.Fatalf("empty help output for %v", spec.Path)
		}

		command := spec.Path
		if strings.Join(command, " ") == "tab profile delete" {
			command = append(append([]string(nil), command...), "--profile", "test-profile")
		}
		parsed := NormalizeCommandPositionals(specs, ParseArgs(command, specs))
		if vErr := ValidateCommandAndFlags(specs, parsed); vErr != nil {
			t.Fatalf("ValidateCommandAndFlags failed for %v: %v", spec.Path, vErr)
		}
		key := strings.Join(spec.Path, " ")
		if key == "status" {
			continue
		}
		method, _, localRes, mErr := mapCLICommandToRPC(key, parsed, ".", strings.NewReader(""))
		if mErr != nil {
			t.Fatalf("mapCLICommandToRPC failed for %q: %v", key, mErr)
		}
		if method == "" && localRes == nil {
			t.Fatalf("mapCLICommandToRPC returned empty method and nil localRes for %q", key)
		}
	}

	// Pre-dispatch: --version / -v
	for _, flag := range []string{"--version", "-v"} {
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{flag}, ".", nil, &out, &errBuf); code != 0 {
			t.Fatalf("%s exit=%d stderr=%s", flag, code, errBuf.String())
		}
		if strings.TrimSpace(out.String()) != PinnedCLIVersion {
			t.Fatalf("%s got %q, want %q", flag, strings.TrimSpace(out.String()), PinnedCLIVersion)
		}
	}

	// Pre-dispatch: --orca-administrator-status
	{
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{"--orca-administrator-status"}, ".", nil, &out, &errBuf); code != 0 {
			t.Fatalf("--orca-administrator-status exit=%d", code)
		}
		got := strings.TrimSpace(out.String())
		if got != "elevated" && got != "unelevated" {
			t.Fatalf("unexpected admin status %q", got)
		}
	}

	// Pre-dispatch: agent-teams-tmux -V
	{
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{"agent-teams-tmux", "-V"}, ".", nil, &out, &errBuf); code != 0 {
			t.Fatalf("agent-teams-tmux -V exit=%d", code)
		}
		if strings.TrimSpace(out.String()) != "tmux 3.4" {
			t.Fatalf("unexpected tmux version %q", out.String())
		}
	}

	// Pre-dispatch: claude-teams --help
	{
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{"claude-teams", "--help"}, ".", nil, &out, &errBuf); code != 0 {
			t.Fatalf("claude-teams --help exit=%d", code)
		}
		if !strings.Contains(out.String(), "claude-teams") {
			t.Fatalf("expected claude-teams help, got %q", out.String())
		}
	}

	// Offline `status --json` vs human `status`
	tmpProfile := t.TempDir()
	t.Setenv("GORCA_PROFILE", tmpProfile)
	{
		var out, errBuf bytes.Buffer
		if code := Run(context.Background(), []string{"status", "--json"}, ".", nil, &out, &errBuf); code != 0 {
			t.Fatalf("offline status --json should exit 0, got %d (%s)", code, errBuf.String())
		}
		var env struct {
			OK     bool `json:"ok"`
			Result struct {
				Runtime struct {
					Reachable bool   `json:"reachable"`
					State     string `json:"state"`
				} `json:"runtime"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &env); err != nil || !env.OK || env.Result.Runtime.Reachable || env.Result.Runtime.State != "not_running" {
			t.Fatalf("unexpected offline status JSON: %s (err=%v)", out.String(), err)
		}

		out.Reset()
		errBuf.Reset()
		if code := Run(context.Background(), []string{"status"}, ".", nil, &out, &errBuf); code != 1 {
			t.Fatalf("offline human status should exit 1, got %d", code)
		}
	}

	// Exit codes (0, 1, 2 for plugin_invalid, 3 for approval_required / approval_stale) & concise orchestration error formatting
	if got := CLIExitCode(newCLIError("plugin_invalid", "bad manifest", nil), []string{"plugin", "install"}); got != 2 {
		t.Fatalf("plugin_invalid exit code = %d, want 2", got)
	}
	if got := CLIExitCode(newCLIError("approval_required", "needs consent", nil), []string{"plugin", "install"}); got != 3 {
		t.Fatalf("approval_required exit code = %d, want 3", got)
	}
	if got := CLIExitCode(newCLIError("approval_stale", "stale fingerprint", nil), []string{"plugin", "consent"}); got != 3 {
		t.Fatalf("approval_stale exit code = %d, want 3", got)
	}
	{
		var out, errBuf bytes.Buffer
		ReportCLIError(&out, &errBuf, newCLIError("invalid_argument", "worker missing\ndetail line", nil), true, []string{"orchestration", "worker", "show"}, false)
		if !strings.Contains(out.String(), `"ok":false`) || !strings.Contains(errBuf.String(), "error: invalid_argument: worker missing") {
			t.Fatalf("unexpected concise orchestration error output: stdout=%q stderr=%q", out.String(), errBuf.String())
		}
	}

	// Reject `--<bool-flag>=<value>` on non-global boolean flags and whitespace-only numeric flags!
	{
		parsedBoolEq := NormalizeCommandPositionals(specs, ParseArgs([]string{"terminal", "send", "--enter=true", "--text", "hi"}, specs))
		vErr := ValidateCommandAndFlags(specs, parsedBoolEq)
		if vErr == nil || !strings.Contains(vErr.Message, "--enter does not take a value.") {
			t.Fatalf("expected --enter=true rejection, got %v", vErr)
		}

		parsedSpaceNum := NormalizeCommandPositionals(specs, ParseArgs([]string{"mouse", "click", "--x", "   ", "--y", "10"}, specs))
		vErrNum := ValidateCommandAndFlags(specs, parsedSpaceNum)
		if vErrNum == nil || vErrNum.Code != "invalid_argument" {
			t.Fatalf("expected whitespace numeric flag rejection, got %v", vErrNum)
		}

		_, _, _, botLinkErr := mapCLICommandToRPC("bot items link", ParsedArgs{
			CommandPath: []string{"bot", "items", "link"},
			Flags:       map[string]FlagValue{"session": {Str: "term_123"}},
		}, ".", nil)
		if botLinkErr == nil || botLinkErr.Code != "invalid_argument" {
			t.Fatalf("expected term_ handle rejection in bot items link, got %v", botLinkErr)
		}
	}
}

func TestCookieSetRejectsAssignedSwitches(t *testing.T) {
	specs := getCommandSpecs()
	for _, flag := range []string{"secure", "httpOnly"} {
		bare := "--" + flag
		args := []string{"cookie", "set", "--name", "session", "--value", "value"}
		if err := ValidateCommandAndFlags(specs, ParseArgs(append(args, bare), specs)); err != nil {
			t.Fatalf("%s should be accepted: %v", bare, err)
		}
		for _, suffix := range [][]string{{bare + "=false"}, {bare + "=false", bare}} {
			err := ValidateCommandAndFlags(specs, ParseArgs(append(args, suffix...), specs))
			if err == nil || err.Message != bare+" does not take a value." {
				t.Fatalf("%v: expected boolean assignment rejection, got %v", suffix, err)
			}
		}
	}
}

func TestCLIRejectsBlankSelectorsAndConditions(t *testing.T) {
	specs := getCommandSpecs()
	for _, tc := range []struct {
		command string
		flags   []string
	}{
		{"get", []string{"element", "selector"}},
		{"snapshot", []string{"selector"}},
		{"wait", []string{"selector", "text", "url", "load", "fn", "state"}},
		{"computer click", []string{"window-id", "window-index"}},
		{"computer wait", []string{"window-id", "window-index"}},
		{"computer type-text", []string{"element-index"}},
		{"gmail draft", []string{"attach"}},
		{"bot reply", []string{"choice"}},
		{"bot tools add", []string{"name"}},
		{"bot tools connect", []string{"finish"}},
		{"webhooks calls", []string{"call"}},
		{"agent launch", []string{"prompt"}},
		{"orchestration worker-start", []string{"repo", "base-branch", "task", "deps", "run"}},
		{"repo add", []string{"kind"}},
		{"project setup-create", []string{"kind"}},
		{"project setup-existing-folder", []string{"kind"}},
		{"project setup-update", []string{"kind"}},
		{"mcp exec", []string{"workspace"}},
		{"mcp env", []string{"workspace"}},
		{"mcp connect", []string{"workspace"}},
		{"worktree create", []string{"base-branch"}},
		{"orchestration ask", []string{"question"}},
		{"orchestration check", []string{"run", "ack", "types", "terminal"}},
		{"calendar list", []string{"calendar"}},
		{"calendar get", []string{"calendar"}},
		{"linear create", []string{"estimate"}},
		{"linear save-issue", []string{"estimate"}},
		{"orchestration send", []string{"item", "run", "thread-id", "file"}},
		{"orchestration task-create", []string{"deps", "parent", "run"}},
		{"orchestration task-list", []string{"run", "status"}},
		{"orchestration task-update", []string{"id", "run"}},
		{"calendar create", []string{"title", "start", "end", "duration", "tz"}},
		{"calendar update", []string{"title", "start", "end", "duration", "tz"}},
	} {
		command := strings.Fields(tc.command)
		if err := ValidateCommandAndFlags(specs, ParseArgs(command, specs)); err != nil {
			t.Errorf("%s without flags: %v", tc.command, err)
		}
		for _, flag := range tc.flags {
			arg := "--" + flag
			for _, args := range [][]string{{arg}, {arg, ""}, {arg + "="}, {arg, " \t "}} {
				argv := append(append([]string(nil), command...), args...)
				err := ValidateCommandAndFlags(specs, ParseArgs(argv, specs))
				if err == nil || err.Code != "invalid_argument" || !strings.Contains(err.Message, arg) {
					t.Errorf("%q: expected an error naming %s, got %v", argv, arg, err)
				}
			}
			argv := append(append([]string(nil), command...), arg, "value")
			if err := ValidateCommandAndFlags(specs, ParseArgs(argv, specs)); err != nil {
				t.Errorf("%q: %v", argv, err)
			}
		}
	}
}

func TestCLIRejectsBlankRepeatedValues(t *testing.T) {
	specs := getCommandSpecs()
	for _, tc := range []struct {
		command string
		flag    string
	}{
		{"orchestration send", "--file"},
		{"gmail draft", "--attach"},
		{"bot reply", "--choice"},
		{"bot item link", "--ref"},
		{"bot item add", "--link"},
		{"jira label add", "--label"},
		{"jira label set", "--label"},
		{"linear label add", "--label"},
		{"linear create", "--label"},
	} {
		for _, values := range [][]string{{"a", ""}, {" \t", "b"}, {"a", " ", "b"}, {"a", "b"}} {
			argv := strings.Fields(tc.command)
			invalid := false
			for _, value := range values {
				argv = append(argv, tc.flag, value)
				invalid = invalid || strings.TrimSpace(value) == ""
			}
			err := ValidateCommandAndFlags(specs, ParseArgs(argv, specs))
			if invalid {
				if err == nil || err.Code != "invalid_argument" || !strings.Contains(err.Message, tc.flag) {
					t.Errorf("%q: expected invalid_argument for %s, got %v", argv, tc.flag, err)
				}
			} else if err != nil {
				t.Errorf("%q: %v", argv, err)
			}
		}
	}
}

func TestBrowserMouseButtonValidation(t *testing.T) {
	specs := getCommandSpecs()
	for _, action := range []string{"click", "down", "up"} {
		for _, tc := range []struct {
			flags   []string
			invalid bool
		}{
			{nil, false},
			{[]string{"--button", "right"}, false},
			{[]string{"--button="}, true},
			{[]string{"--button", ""}, true},
			{[]string{"--button"}, true},
			{[]string{"--button", "invalid"}, true},
		} {
			argv := append([]string{"mouse", action}, tc.flags...)
			parsed := NormalizeCommandPositionals(specs, ParseArgs(argv, specs))
			err := ValidateCommandAndFlags(specs, parsed)
			if tc.invalid {
				if err == nil || err.Code != "invalid_argument" || !strings.Contains(err.Message, "--button") {
					t.Errorf("%q: expected invalid --button error, got %v", argv, err)
				}
			} else if err != nil {
				t.Errorf("%q: unexpected error: %v", argv, err)
			}
		}
	}
}

func TestAgentContextRunsOffline(t *testing.T) {
	t.Setenv("GORCA_PROFILE", t.TempDir())
	var out, stderr bytes.Buffer
	if code := Run(t.Context(), []string{"agent-context", "--json"}, ".", nil, &out, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var schema struct {
		SchemaVersion, CommandCount int
		Commands                    []struct {
			Command     string
			Path, Flags []string
		}
	}
	if json.Unmarshal(out.Bytes(), &schema) != nil || schema.SchemaVersion != 1 || schema.CommandCount != len(schema.Commands) {
		t.Fatal("invalid agent-context schema")
	}
	visible := map[string]bool{}
	for _, spec := range effectiveCommandSpecs() {
		if !spec.Hidden {
			visible[strings.Join(spec.Path, " ")] = true
		}
	}
	seen := map[string]bool{}
	for _, spec := range schema.Commands {
		if !visible[spec.Command] || seen[spec.Command] || spec.Command != strings.Join(spec.Path, " ") {
			t.Errorf("invalid command %q", spec.Command)
		}
		seen[spec.Command] = true
	}
	if !seen["project setups"] || !seen["worktree current"] {
		t.Fatal("missing project discovery")
	}
}

func TestTerminalCloseScope(t *testing.T) {
	t.Setenv("ORCA_WORKTREE_ID", "ambient")
	specs := effectiveCommandSpecs()
	for _, tc := range []struct{ args, method string }{
		{"--all", ""}, {"--all --worktree id:example --tab", ""}, {"--worktree id:example", ""}, {"--all --worktree id:example", "terminal.closeAll"}, {"--terminal term_example --tab", "terminal.closeTab"},
	} {
		parsed := ParseArgs(strings.Fields("terminal close "+tc.args), specs)
		method, _, _, err := mapCLICommandToRPC("terminal close", parsed, ".", nil)
		if method != tc.method || (err == nil) != (tc.method != "") {
			t.Fatalf("%s: %s %v", tc.args, method, err)
		}
	}
}

func TestAgentWaitExitStatus(t *testing.T) {
	for _, tc := range []struct {
		status string
		code   int
	}{{"done", 0}, {"timed_out", 2}, {"unproven", 1}, {"refused", 1}, {"fenced", 1}} {
		raw, _ := json.Marshal(map[string]string{"status": tc.status})
		var out bytes.Buffer
		if got := writeCLIResult(&out, "agent.wait", "runtime", raw, true); got != tc.code {
			t.Errorf("%s exit %d, want %d", tc.status, got, tc.code)
		}
	}
}

func TestOrchestrationPlacementOnAServer(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		params    map[string]any
		remote    bool
		code      string
	}{
		{"exact workspace", "orchestration worker-start", map[string]any{"on": "pc", "worktree": "id:wt"}, false, ""},
		{"current workspace", "orchestration worker-start", map[string]any{"on": "pc", "worktree": "current"}, false, "invalid_argument"},
		{"start through another Orca", "orchestration worker-start", map[string]any{"worktree": "id:wt"}, true, "mailbox_is_local"},
		{"mail through another Orca", "orchestration send", map[string]any{"to": "bot:Beta"}, true, "mailbox_is_local"},
		{"reading another Orca", "orchestration worker-list", map[string]any{}, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := prepareRuntimeParams(context.Background(), &cliTransport{isRemote: tc.remote}, tc.key, tc.params, t.TempDir())
			if (err == nil) != (tc.code == "") || err != nil && err.Code != tc.code {
				t.Fatalf("got %v, want %q", err, tc.code)
			}
		})
	}
}
