package orcadserver

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
)

func TestInstalledAgentRunsDetectedExecutableWithSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise the POSIX desktop launcher")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("GORCA_OPENCODE_BIN", "")
	fake := filepath.Join(dir, "OpenCode $CLI")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'selected opencode'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GORCA_OPENCODE_BIN", fake)
	matches := func(entry map[string]any) bool { return entry["id"] == "opencode" && entry["path"] == fake }
	if slices.ContainsFunc(detectAgentExecutables(), matches) {
		t.Fatal("inventory offered a non-executable override")
	}
	if err := os.Chmod(fake, 0o700); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(detectAgentExecutables(), matches) {
		t.Fatal("inventory did not offer the executable override")
	}
	command, _, env := detectedAgentCommand("opencode", "", nil)
	cmd := exec.Command("/bin/sh", "-c", command)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "selected opencode" {
		t.Fatalf("agent invocation: %q (%v)", out, err)
	}
}

func TestLandingPreflightToolStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses executable POSIX fixtures")
	}
	s := &runtimeServer{}
	for _, tc := range []struct {
		name, ghExit  string
		installed     bool
		authenticated bool
	}{
		{name: "missing"},
		{name: "unauthenticated", ghExit: "1", installed: true},
		{name: "authenticated", ghExit: "0", installed: true, authenticated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PATH", dir)
			if tc.installed {
				for bin, script := range map[string]string{
					"git": "#!/bin/sh\nexit 0\n",
					"gh":  "#!/bin/sh\n[ \"$1 $2\" = 'auth status' ] || exit 2\nexit " + tc.ghExit + "\n",
				} {
					if err := os.WriteFile(filepath.Join(dir, bin), []byte(script), 0o700); err != nil {
						t.Fatal(err)
					}
				}
			}
			out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "preflight.check"})
			if rpcErr != nil {
				t.Fatal(rpcErr)
			}
			var status struct {
				Git *struct{ Installed bool }
				GH  *struct{ Installed, Authenticated bool }
			}
			if err := json.Unmarshal(mustJSON(out), &status); err != nil {
				t.Fatal(err)
			}
			if status.Git == nil || status.Git.Installed != tc.installed ||
				status.GH == nil || status.GH.Installed != tc.installed || status.GH.Authenticated != tc.authenticated {
				t.Fatalf("Landing cannot consume tool status: %s", mustJSON(out))
			}
		})
	}
}

func TestSleepRefusesUnverifiedTerminalTeardown(t *testing.T) {
	s := &runtimeServer{}
	for _, method := range []string{"terminal.sleep", "worktree.sleep"} {
		_, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{
			Method: method,
			Params: mustJSON(map[string]string{"worktree": "id:repo::/workspace"}),
		})
		if rpcErr == nil || rpcErr.Code != "terminal_liveness_unavailable" {
			t.Fatalf("%s falsely accepted sleep: %v", method, rpcErr)
		}
	}
}
