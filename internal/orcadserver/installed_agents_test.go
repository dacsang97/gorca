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
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

func TestChatAgentOverrideExpandsHome(t *testing.T) {
	home := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	} else {
		t.Setenv("HOME", home)
	}
	dir := filepath.Join(home, "bin")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "custom claude.exe")
	if err := os.WriteFile(path, nil, 0o700); err != nil {
		t.Fatal(err)
	}

	m := &agentSessionManager{server: &runtimeServer{}}
	for _, override := range []string{"~/bin/custom claude.exe", `~\bin/custom claude.exe`} {
		t.Setenv("GORCA_CLAUDE_BIN", override)
		if got, ok := m.resolveAgentBinary("claude"); !ok || got != path {
			t.Errorf("resolveAgentBinary with %q = (%q, %v), want (%q, true)", override, got, ok, path)
		}
	}
}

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

func TestAntigravityAgentInventoryAndLaunch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise the POSIX desktop launcher's home-directory fallback")
	}
	home := filepath.Join(t.TempDir(), "user home")
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "agy")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'selected agy'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GORCA_ANTIGRAVITY_BIN", "")

	const agent = "antigravity"
	s := &runtimeServer{}
	reply, rpcErr := s.dispatchLocal(t.Context(), localrpc.Request{Method: "preflight.installedAgents"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	var inventory struct {
		Agents []struct {
			ID, Name, Path       string
			Installed, Available bool
		}
	}
	if err := json.Unmarshal(mustJSON(reply), &inventory); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, entry := range inventory.Agents {
		if entry.ID == agent {
			found = entry.Name == "Antigravity" && entry.Path == fake && entry.Installed && entry.Available
		}
	}
	if !found {
		t.Fatalf("desktop inventory did not offer Antigravity from %q: %s", fake, mustJSON(reply))
	}

	for _, scope := range []string{"mobile", "runtime"} {
		t.Run(scope, func(t *testing.T) {
			principal := &paired.Principal{Scope: scope, DeviceID: "inventory-client"}
			for _, method := range []string{"preflight.detectAgents", "preflight.refreshAgents"} {
				if rpcErr := authorizeCallerForMethod(principal, method); rpcErr != nil {
					t.Fatal(rpcErr)
				}
				reply, rpcErr := s.dispatch(t.Context(), principal, localrpc.Request{Method: method})
				if rpcErr != nil {
					t.Fatal(rpcErr)
				}
				var result struct{ Agents []string }
				target := any(&result)
				if method == "preflight.detectAgents" {
					target = &result.Agents
				}
				if err := json.Unmarshal(mustJSON(reply), target); err != nil {
					t.Fatalf("%s: %v", method, err)
				}
				if !slices.Contains(result.Agents, agent) {
					t.Errorf("%s did not offer Antigravity: %v", method, result.Agents)
				}
			}
		})
	}

	command, _, env := detectedAgentCommand(agent, "", nil)
	cmd := exec.Command("/bin/sh", "-c", command)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "selected agy" {
		t.Fatalf("Antigravity invocation: %q (%v)", out, err)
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
