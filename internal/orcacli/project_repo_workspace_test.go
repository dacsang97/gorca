package orcacli

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func parseRepoProjectWorkspaceArgs(args ...string) ParsedArgs {
	specs := effectiveCommandSpecs()
	return NormalizeCommandPositionals(specs, ParseArgs(args, specs))
}

func TestWorkspaceCleanupTimeoutKeepsHost(t *testing.T) {
	for _, tc := range []struct {
		name, environment, want string
		remote                  bool
	}{
		{name: "local", want: "workspace cleanup report --environment=local"},
		{name: "saved", environment: "studio", remote: true, want: "workspace cleanup report '--environment=studio'"},
		{name: "flag-like name", environment: "--studio.west", remote: true, want: "workspace cleanup report '--environment=--studio.west'"},
		{name: "direct pairing", remote: true, want: "using the same pairing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := &cliTransport{environmentID: tc.environment, isRemote: tc.remote, callFn: func(_ context.Context, method string, _ any) (json.RawMessage, string, *CLIError) {
				if method != "workspaceCleanup.runNow" {
					t.Fatalf("unexpected RPC: %s", method)
				}
				return nil, "host", newCLIError("runtime_timeout", "deadline", nil)
			}}
			_, _, _, _, err := dispatchWorkspaceCleanup(context.Background(), tr, "workspace cleanup run")
			if err == nil || err.Code != "runtime_timeout" || !strings.Contains(err.Message, tc.want) {
				t.Fatalf("timeout should advise %q, got %#v", tc.want, err)
			}
		})
	}
}

func TestProjectSetupDeleteForceIsOnlySentWhenRequested(t *testing.T) {
	for _, tc := range []struct {
		name      string
		args      []string
		wantForce bool
	}{
		{name: "default", args: []string{"project", "setup-delete", "--setup", "setup-1"}},
		{name: "forced", args: []string{"project", "setup-delete", "--setup", "setup-1", "--force"}, wantForce: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed := parseRepoProjectWorkspaceArgs(tc.args...)
			var gotMethod string
			var gotParams map[string]any
			tr := &cliTransport{
				runtimeID: "runtime-1",
				callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
					gotMethod = method
					gotParams = params.(map[string]any)
					return json.RawMessage(`{"result":{"setup":{"id":"setup-1"}}}`), "runtime-1", nil
				},
			}

			handled, method, _, _, callErr := dispatchRepoProjectWorkspaceCommand(context.Background(), tr, "project setup-delete", parsed, t.TempDir())
			if callErr != nil || !handled || method != "projectHostSetup.delete" || gotMethod != method {
				t.Fatalf("dispatch = handled:%t method:%q call:%q error:%v", handled, method, gotMethod, callErr)
			}
			if gotParams["setupId"] != "setup-1" {
				t.Fatalf("setupId = %#v", gotParams["setupId"])
			}
			force, hasForce := gotParams["force"]
			if hasForce != tc.wantForce || (tc.wantForce && force != true) {
				t.Fatalf("force parameter = %#v, present:%t; want present:%t", force, hasForce, tc.wantForce)
			}
		})
	}
}

func TestProjectSetupUpdateDispatchUsesSetupHostAndResolvesPath(t *testing.T) {
	parsed := parseRepoProjectWorkspaceArgs("project", "setup-update", "--setup", "setup-1", "--display-name", "Renamed", "--path", "./project")
	cwd := filepath.Join(t.TempDir(), "caller")
	var methods []string
	tr := &cliTransport{
		runtimeID: "runtime-1",
		callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
			methods = append(methods, method)
			switch method {
			case "projectHostSetup.list":
				return json.RawMessage(`{"setups":[{"id":"setup-1","hostId":"local"}]}`), "runtime-1", nil
			case "projectHostSetup.update":
				got := params.(map[string]any)
				if got["setupId"] != "setup-1" || got["hostId"] != nil {
					t.Fatalf("update selectors = %#v", got)
				}
				updates, ok := got["updates"].(map[string]any)
				if !ok || updates["displayName"] != "Renamed" || updates["path"] != filepath.Join(cwd, "project") {
					t.Fatalf("update fields = %#v", got["updates"])
				}
				return json.RawMessage(`{"result":{"setup":{"id":"setup-1"}}}`), "runtime-1", nil
			default:
				t.Fatalf("unexpected RPC %q", method)
				return nil, "runtime-1", nil
			}
		},
	}

	handled, method, _, _, callErr := dispatchRepoProjectWorkspaceCommand(context.Background(), tr, "project setup-update", parsed, cwd)
	if callErr != nil || !handled || method != "projectHostSetup.update" {
		t.Fatalf("dispatch = handled:%t method:%q error:%v", handled, method, callErr)
	}
	if !reflect.DeepEqual(methods, []string{"projectHostSetup.list", "projectHostSetup.update"}) {
		t.Fatalf("RPC sequence = %#v", methods)
	}
}

func TestWorktreeRoutesDispatchExpectedSelectorsAndMutations(t *testing.T) {
	for _, tc := range []struct {
		name       string
		args       []string
		key        string
		wantMethod string
		wantParams map[string]any
	}{
		{
			name: "show includes folder workspaces",
			args: []string{"worktree", "show", "--worktree", "folder:ws-1"}, key: "worktree show",
			wantMethod: "worktree.show",
			wantParams: map[string]any{"worktree": "folder:ws-1", "matchFolderWorkspaces": true},
		},
		{
			name: "set allows clearing comment",
			args: []string{"worktree", "set", "--worktree", "id:wt-1", "--comment", ""}, key: "worktree set",
			wantMethod: "worktree.set",
			wantParams: map[string]any{"worktree": "id:wt-1", "comment": ""},
		},
		{
			name: "remove passes explicit destructive flags",
			args: []string{"worktree", "rm", "--worktree", "id:wt-1", "--force", "--delete-branch"}, key: "worktree rm",
			wantMethod: "worktree.rm",
			wantParams: map[string]any{"worktree": "id:wt-1", "force": true, "deleteBranch": true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed := parseRepoProjectWorkspaceArgs(tc.args...)
			tr := &cliTransport{
				runtimeID: "runtime-1",
				callFn: func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
					if method != tc.wantMethod {
						t.Fatalf("method = %q, want %q", method, tc.wantMethod)
					}
					if got := params.(map[string]any); !reflect.DeepEqual(got, tc.wantParams) {
						t.Fatalf("params = %#v, want %#v", got, tc.wantParams)
					}
					return json.RawMessage(`{}`), "runtime-1", nil
				},
			}

			handled, method, _, _, callErr := dispatchRepoProjectWorkspaceCommand(context.Background(), tr, tc.key, parsed, t.TempDir())
			if callErr != nil || !handled || method != tc.wantMethod {
				t.Fatalf("dispatch = handled:%t method:%q error:%v", handled, method, callErr)
			}
		})
	}
}

func TestWorktreeRemoveRejectsCurrentAndActiveSelectors(t *testing.T) {
	for _, selector := range []string{"current", "active"} {
		t.Run(selector, func(t *testing.T) {
			parsed := parseRepoProjectWorkspaceArgs("worktree", "rm", "--worktree", selector)
			called := false
			tr := &cliTransport{callFn: func(context.Context, string, any) (json.RawMessage, string, *CLIError) {
				called = true
				return nil, "", nil
			}}
			handled, _, _, _, callErr := dispatchRepoProjectWorkspaceCommand(context.Background(), tr, "worktree rm", parsed, ".")
			if !handled || callErr == nil || callErr.Code != "invalid_argument" || called {
				t.Fatalf("dispatch = handled:%t error:%v RPC called:%t", handled, callErr, called)
			}
		})
	}
}
