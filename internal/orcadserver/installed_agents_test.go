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
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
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

// The launcher's picks reach the agent as whole arguments, whatever they hold.
func TestPickedAgentCommandPassesPicksAsArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exercise the POSIX desktop launcher")
	}
	prompt := "fix `it`; echo $HOME 'now' \\ \"q\"\nsecond line"
	dataRoot := filepath.Join(t.TempDir(), "data root")
	fastSettings := filepath.Join(dataRoot, "agent-launch", "claude-fast-mode.json")
	for _, tc := range []struct {
		agent, env string
		picks      agentLaunchPicks
		want       []string
	}{
		{
			agent: "claude", env: "GORCA_CLAUDE_BIN",
			picks: agentLaunchPicks{Model: "opus[1m]", Effort: "high", FastMode: true, Prompt: prompt},
			want:  []string{"--model", "opus[1m]", "--effort", "high", "--settings", fastSettings, "--", prompt},
		},
		{
			agent: "codex", env: "GORCA_CODEX_BIN",
			picks: agentLaunchPicks{Model: "gpt-5.6-sol", Effort: "xhigh", FastMode: true, Prompt: prompt},
			want:  []string{"--model", "gpt-5.6-sol", "-c", "model_reasoning_effort=xhigh", "-c", "service_tier=fast", "--", prompt},
		},
		{
			agent: "antigravity", env: "GORCA_ANTIGRAVITY_BIN",
			picks: agentLaunchPicks{Model: "gemini pro", Effort: "low", FastMode: true, Prompt: prompt},
			want:  []string{"--model", "gemini pro", "--effort", "low", "--prompt-interactive", prompt},
		},
		{
			agent: "omp", env: "GORCA_OMP_BIN",
			picks: agentLaunchPicks{Model: "anthropic/claude-opus-4-6", Effort: "minimal"},
			want:  []string{"--model", "anthropic/claude-opus-4-6", "--thinking", "minimal"},
		},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), terminalAgentBinaryName(tc.agent))
			if err := os.WriteFile(fake, []byte("#!/bin/sh\nfor arg in \"$@\"; do printf '%s\\0' \"$arg\"; done\n"), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(tc.env, fake)
			command, shell, env, rpcErr := pickedAgentCommand(tc.agent, tc.picks, "", nil, dataRoot)
			if rpcErr != nil || shell != "" {
				t.Fatalf("pickedAgentCommand: shell=%q err=%v", shell, rpcErr)
			}
			cmd := exec.Command("/bin/sh", "-c", command)
			cmd.Env = os.Environ()
			for k, v := range env {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s: %v", command, err)
			}
			got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%s\n got %q\nwant %q", command, got, tc.want)
			}
		})
	}

	if raw, err := os.ReadFile(fastSettings); err != nil || strings.TrimSpace(string(raw)) != `{"fastMode":true}` {
		t.Fatalf("fast mode settings file: %q (%v)", raw, err)
	}
	// An agent with no prompt argument is not started with the prompt dropped.
	if _, _, _, rpcErr := pickedAgentCommand("aider", agentLaunchPicks{Prompt: "hello"}, "", nil, dataRoot); rpcErr == nil {
		t.Fatal("aider was started with a prompt it cannot take")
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

// A CLI on a PATH only the user's shell sets up is installed all the same,
// and one installed while the daemon runs shows up on a refresh.
func TestAgentDetectionReadsTheLoginShellPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows processes inherit the user's PATH")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GORCA_AMP_BIN", "")
	shellBin := filepath.Join(t.TempDir(), "version manager", "bin")
	if err := os.MkdirAll(shellBin, 0o700); err != nil {
		t.Fatal(err)
	}
	shellPath := ""
	loginShellEnv.mu.Lock()
	loginShellEnv.read = func() map[string]string {
		if shellPath == "" {
			return nil
		}
		return map[string]string{"PATH": shellPath}
	}
	loginShellEnv.mu.Unlock()
	t.Cleanup(func() {
		loginShellEnv.mu.Lock()
		loginShellEnv.read, loginShellEnv.env, loginShellEnv.readAt = nil, nil, time.Time{}
		loginShellEnv.mu.Unlock()
	})

	s := &runtimeServer{}
	refresh := func() (agents []string, source, failure string) {
		t.Helper()
		reply, rpcErr := s.dispatchLocal(t.Context(), localrpc.Request{Method: "preflight.refreshAgents"})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		var result struct {
			Agents            []string
			PathSource        string
			PathFailureReason string
			ShellHydrationOk  bool
		}
		if err := json.Unmarshal(mustJSON(reply), &result); err != nil {
			t.Fatal(err)
		}
		if result.ShellHydrationOk != (result.PathFailureReason == "none") {
			t.Fatalf("refresh disagrees with itself: %s", mustJSON(reply))
		}
		return result.Agents, result.PathSource, result.PathFailureReason
	}

	if agents, source, failure := refresh(); slices.Contains(agents, "amp") || source != "sync_seed_only" || failure != "spawn_error" {
		t.Fatalf("a shell that did not answer: agents %v, source %q, failure %q", agents, source, failure)
	}
	shellPath = t.TempDir()
	if agents, source, _ := refresh(); slices.Contains(agents, "amp") || source != "shell_hydrate" {
		t.Fatalf("before the install: agents %v, source %q", agents, source)
	}
	// The installer puts the CLI in its own directory and adds that to the shell's PATH.
	fake := filepath.Join(shellBin, "amp")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'selected amp'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	shellPath = "relative/bin" + string(os.PathListSeparator) + shellBin
	if agents, _, _ := refresh(); !slices.Contains(agents, "amp") {
		t.Fatalf("refresh did not find the CLI on the shell's PATH: %v", agents)
	}
	matches := func(entry map[string]any) bool { return entry["id"] == "amp" && entry["path"] == fake }
	if !slices.ContainsFunc(detectAgentExecutables(), matches) {
		t.Fatalf("the inventory does not offer the CLI from %q: %v", fake, detectAgentExecutables())
	}
	command, _, env := detectedAgentCommand("amp", "", nil)
	cmd := exec.Command("/bin/sh", "-c", command)
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "selected amp" {
		t.Fatalf("a terminal tab does not start the detected CLI: %q (%v)", out, err)
	}
}

// Settings lists every agent the daemon detects with its docs, and offers
// no guide for an agent the daemon cannot find.
func TestEveryDetectedAgentHasAGuide(t *testing.T) {
	guides := make([]string, 0, len(orcarpc.AgentGuides))
	for _, guide := range orcarpc.AgentGuides {
		if guide.DocsURL == "" {
			t.Errorf("%s has no docs page", guide.ID)
		}
		guides = append(guides, guide.ID)
	}
	detected := slices.Clone(terminalAgentIDs[:])
	slices.Sort(guides)
	slices.Sort(detected)
	if !slices.Equal(guides, detected) {
		t.Fatalf("guides %v, detected agents %v", guides, detected)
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
	t.Run("login shell PATH", func(t *testing.T) {
		guiDir := t.TempDir()
		shellDir := t.TempDir()
		t.Setenv("PATH", guiDir)
		if err := os.WriteFile(filepath.Join(shellDir, "gh"), []byte("#!/bin/sh\n[ \"$1 $2\" = 'auth status' ] || exit 2\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		loginShellEnv.mu.Lock()
		loginShellEnv.read = func() map[string]string { return map[string]string{"PATH": shellDir} }
		loginShellEnv.env, loginShellEnv.readAt = nil, time.Time{}
		loginShellEnv.mu.Unlock()
		t.Cleanup(func() {
			loginShellEnv.mu.Lock()
			loginShellEnv.read, loginShellEnv.env, loginShellEnv.readAt = nil, nil, time.Time{}
			loginShellEnv.mu.Unlock()
		})
		out, rpcErr := s.dispatch(t.Context(), nil, localrpc.Request{Method: "preflight.check"})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		var status struct {
			GH *struct{ Installed, Authenticated bool }
		}
		if err := json.Unmarshal(mustJSON(out), &status); err != nil {
			t.Fatal(err)
		}
		if status.GH == nil || !status.GH.Installed || !status.GH.Authenticated {
			t.Fatalf("preflight.check missed gh on login shell PATH: %s", mustJSON(out))
		}
		if got := ghExecutablePath(); got != filepath.Join(shellDir, "gh") {
			t.Fatalf("ghExecutablePath() = %q, want %q", got, filepath.Join(shellDir, "gh"))
		}
	})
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

func TestCodexVitePlusDiscoveryAcrossClients(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix shim")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GORCA_CODEX_BIN", "")
	bin := filepath.Join(home, ".local", "share", "vite-plus", "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(bin, "codex")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := &runtimeServer{}
	if path, ok := (&agentSessionManager{}).resolveAgentBinary("codex"); !ok || path != shim {
		t.Fatalf("chat path %q", path)
	}
	for _, method := range []string{"preflight.detectAgents", "preflight.installedAgents"} {
		reply, rpcErr := s.dispatchLocal(t.Context(), localrpc.Request{Method: method})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		if method == "preflight.detectAgents" {
			if !slices.Contains(reply.([]string), "codex") {
				t.Fatal(reply)
			}
		} else if !strings.Contains(string(mustJSON(reply)), `"id":"codex"`) {
			t.Fatal(reply)
		}
	}
}
