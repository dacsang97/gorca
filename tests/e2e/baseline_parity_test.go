package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func resolveTestRuntimeBinaries(t *testing.T) (orcadBin, orcaBin, ptyBin, watcherBin string) {
	t.Helper()
	orcadBin = strings.TrimSpace(os.Getenv("GORCA_TEST_GO_ORCAD_BIN"))
	orcaBin = strings.TrimSpace(os.Getenv("GORCA_TEST_ORCA_CLI_BIN"))
	ptyBin = strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_PTY_BIN"))
	watcherBin = strings.TrimSpace(os.Getenv("GORCA_TEST_RUST_WATCHER_BIN"))
	if orcadBin == "" || ptyBin == "" {
		t.Skip("set GORCA_TEST_GO_ORCAD_BIN and GORCA_TEST_RUST_PTY_BIN for baseline parity E2E")
	}
	if orcaBin == "" {
		ext := ""
		if runtime.GOOS == "windows" {
			ext = ".exe"
		}
		built := filepath.Join(makeShortTempDir(t, "gp5-cli-"), "gorca"+ext)
		cmd := exec.Command("go", "build", "-o", built, "./cmd/gorca")
		cmd.Dir = filepath.Join("..", "..")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		orcad.HideConsoleWindow(cmd)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build cmd/gorca: %v\n%s", err, string(out))
		}
		orcaBin = built
	}
	return orcadBin, orcaBin, ptyBin, watcherBin
}

func dialWSFromPairingOffer(t *testing.T, ctx context.Context, pairingURL string) *orcarpc.WSClient {
	t.Helper()
	u, err := url.Parse(pairingURL)
	if err != nil {
		t.Fatalf("parse pairingURL: %v", err)
	}
	rawJSON, err := base64.RawURLEncoding.DecodeString(u.Query().Get("code"))
	if err != nil {
		t.Fatalf("decode pairing code: %v", err)
	}
	var payload struct {
		Endpoint     string `json:"endpoint"`
		DeviceToken  string `json:"deviceToken"`
		Token        string `json:"token"`
		PublicKeyB64 string `json:"publicKeyB64"`
		Key          string `json:"key"`
	}
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		t.Fatalf("unmarshal pairing code: %v", err)
	}
	tok := payload.DeviceToken
	if tok == "" {
		tok = payload.Token
	}
	pub := payload.PublicKeyB64
	if pub == "" {
		pub = payload.Key
	}
	pin, err := orcarpc.DecodeBase64Key32(pub)
	if err != nil {
		t.Fatalf("decode host key: %v", err)
	}
	ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:         payload.Endpoint,
		DeviceToken:      tok,
		PinnedDesktopPub: pin,
	})
	if err := ws.Connect(ctx); err != nil {
		t.Fatalf("WSClient.Connect(%s): %v", payload.Endpoint, err)
	}
	// Promote one-time pairing ticket to durable device token so reconnect across restarts works identically to paired clients!
	_ = ws.Call(ctx, "pairing.exchangeTicket", map[string]any{"deviceToken": tok}, nil)
	return ws
}

func TestAll23OrcadFlagsWebClientRootAndStopReclaim(t *testing.T) {
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp5-fl-")
	emptyOrca := filepath.Join(base, "empty-orca")
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", emptyOrca)
	t.Setenv("ORCA_USER_DATA_PATH", emptyOrca)

	// 1. Help & all 5 preflight/load-check flags exit 0
	for _, args := range [][]string{
		{"--help"},
		{"-h"},
		{"--orcad-smoke-load-check"},
		{"--orcad-structured-provider-load-check"},
		{"--orcad-startup-preflight"},
		{"--orcad-native-preflight", "--pty-host", ptyBin},
	} {
		cmd := exec.CommandContext(ctx, orcadBin, args...)
		orcad.HideConsoleWindow(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("orcad %v failed: %v\n%s", args, err, string(out))
		}
	}

	// 2. Conflicting flags exit 78 (`ExitCodeConfiguration`)
	for _, badArgs := range [][]string{
		{"-data-dir", filepath.Join(base, "bad1"), "--allow-public", "--refuse-public"},
		{"-data-dir", filepath.Join(base, "bad2"), "--no-pairing", "--mobile-pairing"},
		{"-data-dir", filepath.Join(base, "bad3"), "--no-pairing", "--grant-desktop-control"},
		{"-data-dir", filepath.Join(base, "bad4"), "--recipe-json"},
	} {
		cmd := exec.CommandContext(ctx, orcadBin, badArgs...)
		orcad.HideConsoleWindow(cmd)
		err := cmd.Run()
		if exitErr, ok := errors.AsType[*exec.ExitError](err); !ok || exitErr.ExitCode() != orcad.ExitCodeConfiguration {
			t.Fatalf("expected exit %d for %v, got %v", orcad.ExitCodeConfiguration, badArgs, err)
		}
	}

	// 3. `--web-client-root` + `--project-root` + `--json` + `--windows-breakaway-launch` + `--complete-managed-stop`
	webRoot := filepath.Join(base, "web")
	projDir := filepath.Join(base, "proj")
	candDir := filepath.Join(base, "cand")
	_ = os.MkdirAll(webRoot, 0o755)
	_ = os.MkdirAll(projDir, 0o755)
	_ = os.WriteFile(filepath.Join(webRoot, "index.html"), []byte("<html>gorca-web-ok</html>"), 0o644)
	runGitIn(t, ctx, projDir, "init")

	cmd, ready, _, waitCh := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
		"--json",
		"--no-pairing",
		"--project-root", projDir,
		"--web-client-root", webRoot,
		"--windows-breakaway-launch",
	)

	// Verify static HTTP asset is served on the exact bound WebSocket HTTP port
	httpURL := strings.Replace(ready.Endpoint, "ws://", "http://", 1) + "/index.html"
	resp, err := http.Get(httpURL)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("GET %s: %v", httpURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "gorca-web-ok") {
		_ = cmd.Process.Kill()
		t.Fatalf("unexpected static web response: %s", string(body))
	}

	// Verify `--reclaim-stale-lock` refuses with exit 78 while live `orcad` holds the lock!
	reclaimLive := exec.CommandContext(ctx, orcadBin, "-data-dir", candDir, "--reclaim-stale-lock")
	orcad.HideConsoleWindow(reclaimLive)
	if rErr := reclaimLive.Run(); rErr == nil {
		_ = cmd.Process.Kill()
		t.Fatal("expected --reclaim-stale-lock to fail while live orcad holds lock")
	}

	// Graceful stop via `--complete-managed-stop`!
	stopCmd := exec.CommandContext(ctx, orcadBin, "-data-dir", candDir, "--complete-managed-stop")
	orcad.HideConsoleWindow(stopCmd)
	if out, sErr := stopCmd.CombinedOutput(); sErr != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("--complete-managed-stop failed: %v\n%s", sErr, string(out))
	}
	select {
	case <-waitCh:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("orcad did not exit after --complete-managed-stop")
	}

	// Verify `--orcad-profile-state-preflight` & `--reclaim-stale-lock` succeed once stopped!
	for _, postArgs := range [][]string{
		{"-data-dir", candDir, "--orcad-profile-state-preflight"},
		{"-data-dir", candDir, "--reclaim-stale-lock"},
	} {
		c2 := exec.CommandContext(ctx, orcadBin, postArgs...)
		orcad.HideConsoleWindow(c2)
		if out, pErr := c2.CombinedOutput(); pErr != nil {
			t.Fatalf("post-stop %v failed: %v\n%s", postArgs, pErr, string(out))
		}
	}
}

func TestProfileCLILauncherDecoyPathZshAndWindowsRetiredRotation(t *testing.T) {
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp5-sh-")
	decoyDir := filepath.Join(base, "decoy-bin")
	candDir := filepath.Join(base, "cand")
	candDir2 := filepath.Join(base, "cand-foreign")
	repoDir := filepath.Join(base, "repo")
	emptyOrca := filepath.Join(base, "empty-orca")
	_ = os.MkdirAll(decoyDir, 0o755)
	_ = os.MkdirAll(repoDir, 0o755)
	runGitIn(t, ctx, repoDir, "init")

	decoyMarker := filepath.Join(base, "decoy-was-invoked.txt")
	if runtime.GOOS == "windows" {
		decoyScript := fmt.Sprintf("@echo off\r\necho invoked > \"%s\"\r\nexit /b 99\r\n", decoyMarker)
		if err := os.WriteFile(filepath.Join(decoyDir, "orca.cmd"), []byte(decoyScript), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(decoyDir, "orca.bat"), []byte(decoyScript), 0o755); err != nil {
			t.Fatal(err)
		}
	} else {
		decoyScript := fmt.Sprintf("#!/bin/sh\necho invoked > %q\nexit 99\n", decoyMarker)
		if err := os.WriteFile(filepath.Join(decoyDir, "gorca"), []byte(decoyScript), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Prepend decoy directory FIRST on PATH before starting Go `orcad`!
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", decoyDir+string(os.PathListSeparator)+origPath)
	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", emptyOrca)
	t.Setenv("ORCA_USER_DATA_PATH", emptyOrca)

	cmd, ready, meta, waitCh := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
	)
	defer stopGoOrcadProcess(t, candDir, cmd, waitCh)

	localCli, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	var addRepoRes map[string]any
	if err := localCli.Call(ctx, "repo.add", map[string]any{"path": repoDir}, &addRepoRes); err != nil {
		t.Fatalf("repo.add: %v", err)
	}
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := localCli.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v (%#v)", err, wtList)
	}
	wtID := wtList.Worktrees[0].ID

	// Spawn a real shell PTY (`powershell.exe` on Windows, `/bin/zsh` on macOS) and run bare `orca` AND `ORCA_CLI_COMMAND`!
	statusOutFile := filepath.Join(base, "pty-status.json")
	cmdOutFile := filepath.Join(base, "pty-orch.json")
	doneFile := filepath.Join(base, "pty-done.txt")

	shellOverride := "/bin/zsh"
	if runtime.GOOS == "windows" {
		shellOverride = "powershell.exe"
	} else if _, err := os.Stat(shellOverride); err != nil {
		shellOverride = "/bin/sh"
	}

	var createTermRes struct {
		Terminal orcarpc.TerminalInfo `json:"terminal"`
	}
	if err := localCli.Call(ctx, "terminal.create", map[string]any{
		"worktree": wtID,
		"shell":    shellOverride,
		"cols":     120,
		"rows":     30,
	}, &createTermRes); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	termHandle := createTermRes.Terminal.Handle

	var shellLine string
	if runtime.GOOS == "windows" {
		shellLine = fmt.Sprintf(
			"gorca status --json | Out-File -Encoding utf8 '%s'; & $env:ORCA_CLI_COMMAND orchestration run create --title P5ShellRun --json | Out-File -Encoding utf8 '%s'; 'ok' | Out-File -Encoding ascii '%s'\r",
			statusOutFile, cmdOutFile, doneFile,
		)
	} else {
		shellLine = fmt.Sprintf(
			"gorca status --json > %q && \"$ORCA_CLI_COMMAND\" orchestration run create --title P5ShellRun --json > %q && echo ok > %q\r",
			statusOutFile, cmdOutFile, doneFile,
		)
	}
	time.Sleep(400 * time.Millisecond)
	if err := localCli.Call(ctx, "terminal.send", map[string]any{
		"terminal": termHandle,
		"text":     shellLine,
	}, nil); err != nil {
		t.Fatalf("terminal.send: %v", err)
	}

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if _, sErr := os.Stat(doneFile); sErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(decoyMarker); err == nil {
		t.Fatal("DECOY legacy orca on PATH was invoked instead of profile-scoped native Go launcher!")
	}
	rawStatusBytes, err := os.ReadFile(statusOutFile)
	if err != nil {
		t.Fatalf("pty did not produce %s: %v", statusOutFile, err)
	}
	rawStatusBytes = bytes.TrimPrefix(rawStatusBytes, []byte{0xEF, 0xBB, 0xBF})
	var parsedStatus struct {
		OK     bool `json:"ok"`
		Result struct {
			Runtime struct {
				Reachable bool   `json:"reachable"`
				RuntimeID string `json:"runtimeId"`
			} `json:"runtime"`
			Caller struct {
				Kind     string `json:"kind"`
				Terminal string `json:"terminal"`
			} `json:"caller"`
		} `json:"result"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(rawStatusBytes), &parsedStatus); err != nil {
		t.Fatalf("unmarshal pty status (%q): %v", string(rawStatusBytes), err)
	}
	if !parsedStatus.OK || !parsedStatus.Result.Runtime.Reachable || parsedStatus.Result.Runtime.RuntimeID != ready.RuntimeID {
		t.Fatalf("unexpected pty status payload: %s", string(rawStatusBytes))
	}
	if parsedStatus.Result.Caller.Kind != "terminal" || parsedStatus.Result.Caller.Terminal != termHandle {
		t.Fatalf("expected caller terminal %s, got %+v", termHandle, parsedStatus.Result.Caller)
	}

	// Verify `ORCA_RUNTIME_SOURCE_ID` mismatch refusal when pointing CLI at a foreign runtime!
	_ = candDir2
	mismatchCmd := exec.CommandContext(ctx, orcaBin, "repo", "list", "--json")
	orcad.HideConsoleWindow(mismatchCmd)
	mismatchCmd.Env = append(os.Environ(),
		"ORCA_USER_DATA_PATH="+candDir,
		"ORCA_RUNTIME_SOURCE_ID=inst_foreign_other_profile",
		"ORCA_RUNTIME_SOURCE_INCARNATION=rt_stale_incarnation",
		"ORCA_RUNTIME_SOURCE_PROFILE_PATH="+candDir,
	)
	mOut, mErr := mismatchCmd.CombinedOutput()
	if mErr == nil || !strings.Contains(string(mOut), "runtime_source_mismatch") {
		t.Fatalf("expected runtime_source_mismatch error, got err=%v out=%s", mErr, string(mOut))
	}

	// Windows locked-image `.retired` rotation check while a REAL running `.exe` process is mapped in memory!
	if runtime.GOOS == "windows" {
		holdSrcDir := filepath.Join(base, "hold-src")
		_ = os.MkdirAll(holdSrcDir, 0o755)
		_ = os.WriteFile(filepath.Join(holdSrcDir, "go.mod"), []byte("module holdexe\n\ngo 1.23\n"), 0o644)
		_ = os.WriteFile(filepath.Join(holdSrcDir, "main.go"), []byte("package main\nimport (\"fmt\"; \"os\")\nfunc main() { fmt.Println(\"mapped\"); var b [1]byte; _, _ = os.Stdin.Read(b[:]) }\n"), 0o644)
		launcherExe := filepath.Join(candDir, "cli", "gorca-bin", "gorca.exe")
		bCmd := exec.CommandContext(ctx, "go", "build", "-o", launcherExe, ".")
		bCmd.Dir = holdSrcDir
		bCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		orcad.HideConsoleWindow(bCmd)
		if out, err := bCmd.CombinedOutput(); err != nil {
			t.Fatalf("build holdexe: %v\n%s", err, string(out))
		}

		runningChild := exec.CommandContext(ctx, launcherExe)
		orcad.HideConsoleWindow(runningChild)
		stdinHold, _ := runningChild.StdinPipe()
		stdoutHold, _ := runningChild.StdoutPipe()
		if sErr := runningChild.Start(); sErr != nil {
			t.Fatalf("start running launcherExe: %v", sErr)
		}
		defer func() {
			_ = stdinHold.Close()
			_ = runningChild.Process.Kill()
			_ = runningChild.Wait()
		}()
		readyBuf := make([]byte, 6)
		_, _ = io.ReadFull(stdoutHold, readyBuf)

		// Now `cand\cli\bin\orca.exe` is genuinely mapped & running in Windows kernel; rotate in real `orcaBin`!
		if _, rotErr := orcadserver.PrepareProfileCLILauncher(candDir, orcaBin); rotErr != nil {
			t.Fatalf("PrepareProfileCLILauncher locked rotation failed: %v", rotErr)
		}
		entries, _ := os.ReadDir(filepath.Join(candDir, "cli", "gorca-bin"))
		sawRetired := false
		for _, ent := range entries {
			if strings.HasSuffix(ent.Name(), ".retired") {
				sawRetired = true
			}
		}
		if !sawRetired {
			t.Fatal("expected .retired rotated executable alongside replaced orca.exe on Windows")
		}
	}
}

const mockClaudeProviderSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	// 1. Wait for initial user turn
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.Contains(line, "\"type\":\"user\"") {
			break
		}
	}

	// 2. Invoke ORCA_CLI_COMMAND status --json using inherited ORCA_AGENT_SESSION_TOOL_TOKEN!
	cliBin := os.Getenv("ORCA_CLI_COMMAND")
	toolCheck := "cli-missing"
	if cliBin != "" {
		out, err := exec.Command(cliBin, "status", "--json").CombinedOutput()
		if err == nil && strings.Contains(string(out), "\"agent-session\"") {
			toolCheck = "tool-cli-ok"
		} else {
			toolCheck = fmt.Sprintf("tool-cli-err:%v:%s", err, string(out))
		}
	}

	emit(map[string]any{"type": "system", "subtype": "init", "session_id": "claude_sdk_p5"})
	emit(map[string]any{
		"type": "stream_event",
		"event": map[string]any{
			"type": "content_block_delta",
			"delta": map[string]any{"type": "text_delta", "text": "Step1(" + toolCheck + ") "},
		},
	})

	// 3. Emit stdio permission control_request and BLOCK across Go orcad kill + restart!
	emit(map[string]any{
		"type":       "control_request",
		"request_id": "req_bash_restart_1",
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "Bash",
			"input":     map[string]any{"command": "echo safe"},
		},
	})

	approved := false
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "req_bash_restart_1") && strings.Contains(line, "\"allow\"") {
			approved = true
			break
		}
	}
	if !approved {
		os.Exit(2)
	}

	// 4. Emit AskUserQuestion control_request and wait for user answer!
	emit(map[string]any{
		"type":       "control_request",
		"request_id": "req_question_1",
		"request": map[string]any{
			"subtype":   "can_use_tool",
			"tool_name": "AskUserQuestion",
			"input": map[string]any{
				"questions": []map[string]any{
					{"question": "Deploy target?", "options": []map[string]any{{"label": "win"}, {"label": "mac"}}},
				},
			},
		},
	})

	answered := ""
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "req_question_1") {
			answered = line
			break
		}
	}

	ansTag := "answered"
	if strings.Contains(answered, "win") {
		ansTag = "win"
	}
	emit(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": "Step1(" + toolCheck + ") Step2(" + ansTag + ")"},
			},
		},
	})
	emit(map[string]any{
		"type":       "result",
		"subtype":    "success",
		"session_id": "claude_sdk_p5",
	})
}
`

func requireUpdateBusy(t *testing.T, ctx context.Context, owner *orcarpc.LocalClient, reason string) {
	t.Helper()
	var rpcErr *orcarpc.RPCError
	err := owner.Call(ctx, "gorca.update.restartIfIdle", nil, nil)
	if !errors.As(err, &rpcErr) || rpcErr.Code != "update_busy" || !strings.Contains(rpcErr.Message, reason) {
		t.Fatalf("expected Orcad to defer its update, got %v", err)
	}
}

func TestStructuredAgentMidApprovalRestartRecoveryToolCLIAndRewind(t *testing.T) {
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp5-ag-")
	candDir := filepath.Join(base, "cand")
	repoDir := filepath.Join(base, "repo")
	emptyOrca := filepath.Join(base, "empty-orca")
	_ = os.MkdirAll(repoDir, 0o755)
	runGitIn(t, ctx, repoDir, "init")

	// Compile pure-Go mock Claude SDK stream-json binary
	provSrcDir := filepath.Join(base, "prov-src")
	_ = os.MkdirAll(provSrcDir, 0o755)
	_ = os.WriteFile(filepath.Join(provSrcDir, "go.mod"), []byte("module mockclaude\n\ngo 1.23\n"), 0o644)
	_ = os.WriteFile(filepath.Join(provSrcDir, "main.go"), []byte(mockClaudeProviderSource), 0o644)
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	mockClaudeBin := filepath.Join(base, "mock-claude"+ext)
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", mockClaudeBin, ".")
	buildCmd.Dir = provSrcDir
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	orcad.HideConsoleWindow(buildCmd)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build mock-claude: %v\n%s", err, string(out))
	}

	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", emptyOrca)
	t.Setenv("ORCA_USER_DATA_PATH", emptyOrca)
	t.Setenv("GORCA_CLAUDE_BIN", mockClaudeBin)

	// 1. Start Go `orcad #1`
	cmd1, ready1, meta1, waitCh1 := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
	)
	local1, err := orcarpc.NewLocalClientFromMetadata(meta1)
	if err != nil {
		_ = cmd1.Process.Kill()
		t.Fatal(err)
	}
	_ = local1.Call(ctx, "repo.add", map[string]any{"path": repoDir}, nil)
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := local1.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		_ = cmd1.Process.Kill()
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID

	offer, err := local1.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "runtime",
		Address: "127.0.0.1",
		Reach:   "this-computer",
	})
	if err != nil || !offer.Available {
		_ = cmd1.Process.Kill()
		t.Fatalf("CreatePairingOffer: %v (%+v)", err, offer)
	}

	ws1 := dialWSFromPairingOffer(t, ctx, offer.PairingURL)
	defer ws1.Close()

	var createSess struct {
		SessionID string `json:"sessionId"`
	}
	if err := ws1.Call(ctx, "agentSession.create", map[string]any{
		"worktree": wtID,
		"agent":    "claude",
		"title":    "RestartTest",
	}, &createSess); err != nil || createSess.SessionID == "" {
		_ = cmd1.Process.Kill()
		t.Fatalf("agentSession.create: %v (%+v)", err, createSess)
	}
	sid := createSess.SessionID

	sub1, err := ws1.Subscribe(ctx, "agentSession.subscribe", map[string]any{"sessionId": sid})
	if err != nil {
		_ = cmd1.Process.Kill()
		t.Fatalf("agentSession.subscribe #1: %v", err)
	}

	if err := ws1.Call(ctx, "agentSession.send", map[string]any{
		"envelope": map[string]any{
			"sessionId":         sid,
			"clientOperationId": "op_send_1",
		},
		"message": map[string]any{
			"clientMessageId": "msg_1",
			"body":            "Run check and ask",
		},
	}, nil); err != nil {
		_ = cmd1.Process.Kill()
		t.Fatalf("agentSession.send: %v", err)
	}

	// Wait until `req_bash_restart_1` approval arrives on `sub1`!
	sawApprovalOn1 := false
	waitApproveDeadline := time.After(15 * time.Second)
	for !sawApprovalOn1 {
		select {
		case ev := <-sub1:
			if strings.Contains(string(ev), "req_bash_restart_1") {
				sawApprovalOn1 = true
			}
		case <-waitApproveDeadline:
			_ = cmd1.Process.Kill()
			t.Fatal("timed out waiting for req_bash_restart_1 approval before restart")
		}
	}
	requireUpdateBusy(t, ctx, local1, "agent")
	ws1.Close()

	// 2. HARD-KILL Go `orcad #1` mid-turn while provider is paused waiting for approval!
	_ = cmd1.Process.Kill()
	<-waitCh1

	// 3. Boot Go `orcad #2` on the SAME candidate profile (pinning the same port so our paired URL reconnects cleanly)!
	uPort, _ := url.Parse(ready1.Endpoint)
	_, portStr, _ := strings.Cut(uPort.Host, ":")
	cmd2, ready2, _, waitCh2 := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
		"--port", portStr,
	)
	defer stopGoOrcadProcess(t, candDir, cmd2, waitCh2)
	if ready2.RuntimeID == ready1.RuntimeID {
		t.Fatal("expected fresh runtimeId after restart")
	}

	ws2 := dialWSFromPairingOffer(t, ctx, offer.PairingURL)
	defer ws2.Close()

	sub2, err := ws2.Subscribe(ctx, "agentSession.subscribe", map[string]any{"sessionId": sid})
	if err != nil {
		t.Fatalf("agentSession.subscribe #2 after restart: %v", err)
	}

	// First event on `sub2` is the recovered snapshot: must contain `Step1(tool-cli-ok)` AND pending `req_bash_restart_1`!
	select {
	case snapEv := <-sub2:
		s := string(snapEv)
		if !strings.Contains(s, "Step1(tool-cli-ok)") {
			t.Fatalf("recovered snapshot missing Step1(tool-cli-ok) (agent -> ORCA_CLI_COMMAND failed!): %s", s)
		}
		if !strings.Contains(s, "req_bash_restart_1") {
			t.Fatalf("recovered snapshot missing pending approval req_bash_restart_1: %s", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for recovered snapshot on orcad #2")
	}

	// 4. Approve `req_bash_restart_1` on `orcad #2` -> delivered to surviving detached relay worker!
	if err := ws2.Call(ctx, "agentSession.respondToApproval", map[string]any{
		"envelope": map[string]any{
			"sessionId":         sid,
			"clientOperationId": "op_approve_1",
		},
		"requestId": "req_bash_restart_1",
		"decision":  "allow",
	}, nil); err != nil {
		t.Fatalf("respondToApproval after restart: %v", err)
	}

	// Wait for `req_question_1` (`AskUserQuestion`)!
	sawQuestion := false
	qDeadline := time.After(15 * time.Second)
	for !sawQuestion {
		select {
		case ev := <-sub2:
			if strings.Contains(string(ev), "req_question_1") {
				sawQuestion = true
			}
		case <-qDeadline:
			t.Fatal("timed out waiting for req_question_1 after approval")
		}
	}

	// 5. Answer `req_question_1` and wait for turn completion (`Step2(win)` & `status: "idle"`)!
	if err := ws2.Call(ctx, "agentSession.respondToQuestion", map[string]any{
		"envelope": map[string]any{
			"sessionId":         sid,
			"clientOperationId": "op_ans_1",
		},
		"requestId": "req_question_1",
		"answers":   map[string]string{"Deploy target?": "win"},
	}, nil); err != nil {
		t.Fatalf("respondToQuestion: %v", err)
	}

	completed := false
	doneDeadline := time.After(15 * time.Second)
	for !completed {
		select {
		case ev := <-sub2:
			if strings.Contains(string(ev), "Step2(win)") || strings.Contains(string(ev), `"status":"idle"`) {
				var hist struct {
					Items []struct {
						ID   string `json:"id"`
						Kind string `json:"kind"`
						Text string `json:"text"`
					} `json:"items"`
				}
				if ws2.Call(ctx, "agentSession.history", map[string]any{"sessionId": sid}, &hist) == nil {
					for _, it := range hist.Items {
						if strings.Contains(it.Text, "Step2(win)") {
							completed = true
						}
					}
				}
			}
		case <-doneDeadline:
			t.Fatal("timed out waiting for turn completion after respondToQuestion")
		}
	}

	// 6. Verify `agentSession.rewind` (`fork: true`) creates a forked session preserving up to target item!
	var hist struct {
		Items []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"items"`
	}
	if err := ws2.Call(ctx, "agentSession.history", map[string]any{"sessionId": sid}, &hist); err != nil || len(hist.Items) == 0 {
		t.Fatalf("history before rewind: %v", err)
	}
	var rewindOut map[string]any
	if err := ws2.Call(ctx, "agentSession.rewind", map[string]any{
		"envelope": map[string]any{
			"sessionId":         sid,
			"clientOperationId": "op_rewind_1",
		},
		"targetItemId": hist.Items[0].ID,
		"fork":         true,
	}, &rewindOut); err != nil {
		t.Fatalf("agentSession.rewind: %v", err)
	}
	rawRewind, _ := json.Marshal(rewindOut)
	if !strings.Contains(string(rawRewind), "forkedSessionId") {
		t.Fatalf("expected forkedSessionId in rewind response: %s", string(rawRewind))
	}
}

func TestStockNodeBaselineOracleComparison(t *testing.T) {
	stockOrcadJS := strings.TrimSpace(os.Getenv("GORCA_TEST_STOCK_ORCAD_JS"))
	nodeBin := strings.TrimSpace(os.Getenv("GORCA_TEST_NODE_BIN"))
	if stockOrcadJS == "" || nodeBin == "" {
		t.Skip("set GORCA_TEST_STOCK_ORCAD_JS and GORCA_TEST_NODE_BIN for live Stock Node oracle comparison")
	}
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp5-or-")
	nodeUserData := filepath.Join(base, "node-orca")
	candDir := filepath.Join(base, "cand-gorca")
	_ = os.MkdirAll(nodeUserData, 0o700)

	// Start Stock Node `orcad.js`
	nodeCmd := exec.CommandContext(ctx, nodeBin, stockOrcadJS, "--bind", "127.0.0.1", "--no-pairing", "--json")
	nodeCmd.Env = append(os.Environ(),
		"ELECTRON_RUN_AS_NODE=1",
		"ORCA_USER_DATA_PATH="+nodeUserData,
		"ORCA_USER_DATA="+nodeUserData,
	)
	orcad.HideConsoleWindow(nodeCmd)
	nodeStdout, _ := nodeCmd.StdoutPipe()
	if err := nodeCmd.Start(); err != nil {
		t.Fatalf("start stock node orcad.js: %v", err)
	}
	defer func() { _ = nodeCmd.Process.Kill(); _ = nodeCmd.Wait() }()

	nodeReadyDeadline := time.Now().Add(20 * time.Second)
	var nodeMeta *orcad.RuntimeMetadata
	go func() { _, _ = io.Copy(io.Discard, nodeStdout) }()
	for time.Now().Before(nodeReadyDeadline) {
		if m, err := orcad.ReadRuntimeMetadata(nodeUserData); err == nil && m.RuntimeID != "" {
			nodeMeta = m
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if nodeMeta == nil {
		t.Fatal("stock node orcad.js did not publish runtime.json")
	}
	nodeCli, err := orcarpc.NewLocalClientFromMetadata(nodeMeta)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "empty"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "empty"))
	extraGoArgs := []string{
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
		"--no-pairing",
	}
	for _, candMW := range []string{
		filepath.Join(filepath.Dir(stockOrcadJS), "out", "mobile-web"),
		filepath.Join(filepath.Dir(stockOrcadJS), "mobile-web"),
		filepath.Join(filepath.Dir(stockOrcadJS), "..", "mobile-web"),
	} {
		if st, err := os.Stat(filepath.Join(candMW, "manifest.json")); err == nil && st.Mode().IsRegular() {
			extraGoArgs = append(extraGoArgs, "--web-client-root", candMW)
			break
		}
	}
	goCmd, _, goMeta, goWait := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		extraGoArgs...,
	)
	defer stopGoOrcadProcess(t, candDir, goCmd, goWait)
	goCli, err := orcarpc.NewLocalClientFromMetadata(goMeta)
	if err != nil {
		t.Fatal(err)
	}

	// Compare live baseline vs candidate error codes & headless contracts!
	for _, tc := range []struct {
		method string
		params any
	}{
		{"status.get", nil},
		{"desktop.openWindowInBackground", nil},
		{"updater.getStatus", nil},
		{"updater.check", nil},
		{"plugins.list", nil},
		{"plugins.catalogList", nil},
		{"managedServer.status", nil},
		{"managedServer.status", map[string]any{"selector": "env_1"}},
		{"runtimeEnvironment.wakeRecipeVm", map[string]any{"environment": "env_1"}},
		{"browser.extensionList", nil},
		{"browser.goto", map[string]any{"url": "https://example.com"}},
		{"computer.capabilities", nil},
		{"computer.click", map[string]any{"app": "Finder", "x": 10, "y": 10}},
		{"mobileWeb.bundle.manifest", nil},
	} {
		var baseRes, candRes json.RawMessage
		baseErr := nodeCli.Call(ctx, tc.method, tc.params, &baseRes)
		candErr := goCli.Call(ctx, tc.method, tc.params, &candRes)
		if (baseErr == nil) != (candErr == nil) {
			t.Fatalf("oracle mismatch on %s: stock err=%v (%s) vs go err=%v (%s)", tc.method, baseErr, string(baseRes), candErr, string(candRes))
		}
		if baseErr != nil && candErr != nil {
			baseRPC, baseOK := errors.AsType[*orcarpc.RPCError](baseErr)
			candRPC, candOK := errors.AsType[*orcarpc.RPCError](candErr)
			if baseOK && candOK && baseRPC.Code != candRPC.Code {
				t.Fatalf("oracle error code mismatch on %s: stock=%s (%s) vs go=%s (%s)", tc.method, baseRPC.Code, baseRPC.Message, candRPC.Code, candRPC.Message)
			}
		}
	}
}

const mockCodexAppServerSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
)

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	initCount := 0
	turnNum := 0
	for sc.Scan() {
		var msg map[string]any
		if json.Unmarshal([]byte(sc.Text()), &msg) != nil {
			continue
		}
		method, _ := msg["method"].(string)
		id := msg["id"]
		switch method {
		case "initialize":
			initCount++
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"serverInfo": map[string]any{"name": "mock-codex"}}})
		case "initialized":
			// notification
		case "thread/start":
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"thread": map[string]any{"id": "thr_real_codex_42"}}})
		case "turn/start":
			turnNum++
			params, _ := msg["params"].(map[string]any)
			tid, _ := params["threadId"].(string)
			emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"turn": map[string]any{"id": fmt.Sprintf("turn_%d", turnNum)}}})
			if turnNum == 1 {
				// Request command approval from Orca before finishing turn 1!
				emit(map[string]any{
					"jsonrpc": "2.0",
					"id":      "srv_req_1",
					"method":  "item/commandExecution/requestApproval",
					"params": map[string]any{
						"command": "git status",
						"reason":  "Inspect workspace",
					},
				})
			} else {
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/agentMessage/delta",
					"params":  map[string]any{"delta": fmt.Sprintf("Turn2(thread=%s,inits=%d)", tid, initCount)},
				})
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params":  map[string]any{"turnId": fmt.Sprintf("turn_%d", turnNum)},
				})
			}
		default:
			// Response to server-initiated approval request!
			if fmt.Sprint(id) == "srv_req_1" {
				res, _ := msg["result"].(map[string]any)
				dec, _ := res["decision"].(string)
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/agentMessage/delta",
					"params":  map[string]any{"delta": fmt.Sprintf("Turn1Approved(%s,inits=%d)", dec, initCount)},
				})
				emit(map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params":  map[string]any{"turnId": "turn_1"},
				})
			}
		}
	}
}
`

func TestCodexAppServerMultiTurnApprovalAndPairedEnvelopeSecurity(t *testing.T) {
	orcadBin, orcaBin, ptyBin, watcherBin := resolveTestRuntimeBinaries(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp5-cx-")
	candDir := filepath.Join(base, "cand")
	repoDir := filepath.Join(base, "repo")
	mockSrcDir := filepath.Join(base, "mock-codex")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(mockSrcDir, 0o755)
	runGitIn(t, ctx, repoDir, "init")

	mockExe := filepath.Join(mockSrcDir, "mock-codex")
	if runtime.GOOS == "windows" {
		mockExe += ".exe"
	}
	_ = os.WriteFile(filepath.Join(mockSrcDir, "go.mod"), []byte("module mockcodex\n\ngo 1.23\n"), 0o644)
	_ = os.WriteFile(filepath.Join(mockSrcDir, "main.go"), []byte(mockCodexAppServerSource), 0o644)
	bCmd := exec.CommandContext(ctx, "go", "build", "-o", mockExe, ".")
	bCmd.Dir = mockSrcDir
	bCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	orcad.HideConsoleWindow(bCmd)
	if out, err := bCmd.CombinedOutput(); err != nil {
		t.Fatalf("build mock-codex: %v\n%s", err, string(out))
	}

	t.Setenv("HOME", base)
	t.Setenv("APPDATA", base)
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "empty"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "empty"))

	cmd, _, meta, waitCh := startGoOrcadProcess(
		t, orcadBin, ptyBin, watcherBin, candDir,
		"-orca-cli", orcaBin,
		"--bind", "127.0.0.1",
	)
	defer stopGoOrcadProcess(t, candDir, cmd, waitCh)

	localCli, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	_ = localCli.Call(ctx, "repo.add", map[string]any{"path": repoDir}, nil)
	var wtList struct {
		Worktrees []orcarpc.WorktreeInfo `json:"worktrees"`
	}
	if err := localCli.Call(ctx, "worktree.list", map[string]any{}, &wtList); err != nil || len(wtList.Worktrees) == 0 {
		t.Fatalf("worktree.list: %v", err)
	}
	wtID := wtList.Worktrees[0].ID
	if err := localCli.Call(ctx, "settings.update", map[string]any{
		"agentCommandByAgent": map[string]string{"codex": mockExe},
	}, nil); err != nil {
		t.Fatalf("settings.update: %v", err)
	}

	offer, err := localCli.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "runtime",
		Address: "127.0.0.1",
		Reach:   "this-computer",
	})
	if err != nil || !offer.Available {
		t.Fatalf("CreatePairingOffer: %v (%+v)", err, offer)
	}
	ws := dialWSFromPairingOffer(t, ctx, offer.PairingURL)
	defer ws.Close()

	// 1. Verify paired WebSocket forbids agentSession.toolCaller AND mobile WebSocket is blocked from non-mobileAllow streaming RPCs!
	if err := ws.Call(ctx, "agentSession.toolCaller", map[string]any{"token": "any"}, nil); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("expected forbidden for paired WebSocket agentSession.toolCaller, got %v", err)
	}

	mobOffer, err := localCli.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope:   "mobile",
		Address: "127.0.0.1",
		Reach:   "this-computer",
	})
	if err != nil || !mobOffer.Available {
		t.Fatalf("CreatePairingOffer mobile: %v", err)
	}
	wsMob := dialWSFromPairingOffer(t, ctx, mobOffer.PairingURL)
	defer wsMob.Close()
	if subErr := wsMob.Call(ctx, "layout.subscribe", map[string]any{}, nil); subErr == nil || !strings.Contains(subErr.Error(), "forbidden") {
		t.Fatalf("expected forbidden for mobile caller on layout.subscribe, got %v", subErr)
	}

	// 2. Create Codex structured session & run Turn 1 (approval) + Turn 2 (queued/follow-up verifying threadId=thr_real_codex_42 & inits=1)!
	var created struct {
		SessionID string `json:"sessionId"`
	}
	if err := ws.Call(ctx, "agentSession.create", map[string]any{
		"worktree": wtID,
		"agent":    "codex",
		"title":    "CodexAppServerE2E",
	}, &created); err != nil {
		t.Fatalf("agentSession.create codex: %v", err)
	}
	sid := created.SessionID

	sub, err := ws.Subscribe(ctx, "agentSession.subscribe", map[string]any{"sessionId": sid})
	if err != nil {
		t.Fatalf("agentSession.subscribe: %v", err)
	}

	if err := ws.Call(ctx, "agentSession.send", map[string]any{
		"envelope": map[string]any{"sessionId": sid, "clientOperationId": "cx_send_1"},
		"body":     "Inspect repo via codex",
	}, nil); err != nil {
		t.Fatalf("codex send 1: %v", err)
	}

	var approvalReqID string
	waitApp := time.After(12 * time.Second)
	for approvalReqID == "" {
		select {
		case raw, ok := <-sub:
			if !ok {
				t.Fatal("codex stream closed before approval")
			}
			var ev struct {
				Item *struct {
					Kind      string `json:"kind"`
					RequestID string `json:"requestId"`
				} `json:"item"`
			}
			if json.Unmarshal(raw, &ev) == nil && ev.Item != nil && ev.Item.Kind == "approval" {
				approvalReqID = ev.Item.RequestID
			}
		case <-waitApp:
			t.Fatal("timed out waiting for codex item/commandExecution/requestApproval")
		}
	}

	// Queue Turn 2 WHILE Turn 1 is waiting on approval -> must auto-drain after Turn 1 completes!
	if err := ws.Call(ctx, "agentSession.send", map[string]any{
		"envelope": map[string]any{"sessionId": sid, "clientOperationId": "cx_send_2"},
		"body":     "Follow up turn 2",
	}, nil); err != nil {
		t.Fatalf("codex queued send 2: %v", err)
	}

	// Approve Turn 1!
	if err := ws.Call(ctx, "agentSession.respondToApproval", map[string]any{
		"envelope":  map[string]any{"sessionId": sid, "clientOperationId": "cx_app_1"},
		"requestId": approvalReqID,
		"decision":  "allow",
	}, nil); err != nil {
		t.Fatalf("codex respondToApproval: %v", err)
	}

	// Wait for BOTH Turn1Approved(accept,inits=1) AND Turn2(thread=thr_real_codex_42,inits=1)!
	sawTurn1 := false
	sawTurn2 := false
	waitDone := time.After(15 * time.Second)
	for !sawTurn1 || !sawTurn2 {
		select {
		case <-sub:
			var hist struct {
				Items []struct {
					Text string `json:"text"`
				} `json:"items"`
			}
			if ws.Call(ctx, "agentSession.history", map[string]any{"sessionId": sid}, &hist) == nil {
				for _, it := range hist.Items {
					if strings.Contains(it.Text, "Turn1Approved(accept,inits=1)") {
						sawTurn1 = true
					}
					if strings.Contains(it.Text, "Turn2(thread=thr_real_codex_42,inits=1)") {
						sawTurn2 = true
					}
				}
			}
		case <-waitDone:
			t.Fatalf("timed out waiting for Codex multi-turn completion (sawTurn1=%v sawTurn2=%v)", sawTurn1, sawTurn2)
		}
	}

	// 3. Verify fail-closed ORCA_AGENT_SESSION_TOOL_TOKEN CLI behavior when invalid/revoked!
	badTokCmd := exec.CommandContext(ctx, orcaBin, "repo", "list", "--json")
	orcad.HideConsoleWindow(badTokCmd)
	var cleanEnv []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "ORCA_RUNTIME_SOURCE_") || strings.HasPrefix(kv, "ORCA_USER_DATA") {
			continue
		}
		cleanEnv = append(cleanEnv, kv)
	}
	badTokCmd.Env = append(cleanEnv,
		"ORCA_USER_DATA_PATH="+candDir,
		"ORCA_AGENT_SESSION_TOOL_TOKEN=tt_revoked_or_unknown",
	)
	badOut, badErr := badTokCmd.CombinedOutput()
	if badErr == nil || !strings.Contains(string(badOut), "session_tool_caller_ended") {
		t.Fatalf("expected fail-closed session_tool_caller_ended for invalid ORCA_AGENT_SESSION_TOOL_TOKEN, got err=%v out=%s", badErr, string(badOut))
	}
}
