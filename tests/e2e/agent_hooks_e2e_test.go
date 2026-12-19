package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo/ui"
)

func sendTerminalLine(t *testing.T, ctx context.Context, cl *orcarpc.Client, handle, text string) {
	t.Helper()
	if err := cl.Call(ctx, "terminal.send", map[string]any{
		"terminal": handle,
		"text":     text,
		"enter":    true,
	}, nil); err != nil {
		t.Fatalf("terminal.send(%s): %v", handle, err)
	}
}

func resolveLiveAgentHookTestBinaries(t *testing.T) (orcadBin, orcaBin, ptyBin string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))
	ptyName := "orca-terminal-host"
	if runtime.GOOS == "windows" {
		ptyName = "orca-terminal-host.exe"
	}
	ptyCand := os.Getenv("GORCA_TEST_RUST_PTY_BIN")
	if ptyCand == "" {
		ptyCand = filepath.Join(repoRoot, "resources", runtime.GOOS+"-"+runtime.GOARCH, "gorcad", ptyName)
	}
	if st, err := os.Stat(ptyCand); err != nil || !st.Mode().IsRegular() {
		t.Skipf("staged %s not found at %s; skipping live PTY E2E", ptyName, ptyCand)
	}

	binDir := t.TempDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	orcadOut := filepath.Join(binDir, "gorcad"+ext)
	orcaOut := filepath.Join(binDir, "gorca"+ext)

	for _, build := range [][2]string{
		{orcadOut, "./cmd/gorcad"},
		{orcaOut, "./cmd/gorca"},
	} {
		cmd := exec.Command("go", "build", "-tags=mygo_nowebview", "-o", build[0], build[1])
		cmd.Dir = repoRoot
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, bErr := cmd.CombinedOutput(); bErr != nil {
			t.Fatalf("build %s: %v\n%s", build[1], bErr, string(out))
		}
	}
	return orcadOut, orcaOut, ptyCand
}

func TestLiveCleanProfileManagedAgentHooksEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command-hook E2E; Windows command forms covered in adapters_test.go")
	}
	orcadBin, orcaBin, ptyBin := resolveLiveAgentHookTestBinaries(t)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Clean temporary HOME with zero host config copied and Orca coexistence fixtures seeded.
	base := makeShortTempDir(t, "ghk-e2e-")
	cleanHome := filepath.Join(base, "home")
	candDir := filepath.Join(base, "cand")
	credDir := filepath.Join(base, "cred")
	repoDir := filepath.Join(base, "repo")
	fakeBinDir := filepath.Join(base, "bin")

	for _, d := range []string{cleanHome, credDir, repoDir, fakeBinDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// Seed pre-existing Orca artifacts in cleanHome to verify 100% coexistence.
	_ = os.MkdirAll(filepath.Join(cleanHome, ".claude"), 0o700)
	orcaClaudeJSON := []byte("{\n  \"hooks\": {\n    \"UserPromptSubmit\": [\n      {\"hooks\": [{\"type\": \"command\", \"command\": \"~/.orca/agent-hooks/claude-hook.sh\"}]}\n    ]\n  }\n}\n")
	if err := os.WriteFile(filepath.Join(cleanHome, ".claude", "settings.json"), orcaClaudeJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(cleanHome, ".omp", "agent", "extensions"), 0o700)
	orcaOmpExt := []byte("// @orca-managed-pi-extension\nexport default function() {}\n")
	if err := os.WriteFile(filepath.Join(cleanHome, ".omp", "agent", "extensions", "orca-agent-status.ts"), orcaOmpExt, 0o600); err != nil {
		t.Fatal(err)
	}

	// Provide a clean fake `claude` CLI in fakeBinDir so Claude hooks are installed in cleanHome,
	// and retain real `omp` if installed on the host.
	fakeClaude := filepath.Join(fakeBinDir, "claude")
	fakeClaudeScript := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo '2.1.302 (Claude Code)'; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(fakeClaude, []byte(fakeClaudeScript), 0o700); err != nil {
		t.Fatal(err)
	}

	realHostHome, _ := os.UserHomeDir()
	realOmp := filepath.Join(realHostHome, ".local", "bin", "omp")
	if st, err := os.Stat(realOmp); err == nil && !st.IsDir() {
		_ = os.Symlink(realOmp, filepath.Join(fakeBinDir, "omp"))
	}

	t.Setenv("HOME", cleanHome)
	t.Setenv("ORCA_USER_DATA", filepath.Join(base, "no-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(base, "no-orca"))
	t.Setenv("PATH", fakeBinDir+string(os.PathListSeparator)+"/usr/bin:/bin:/usr/sbin:/sbin")

	runGitIn(t, ctx, repoDir, "init")
	runGitIn(t, ctx, repoDir, "config", "user.email", "hooks@gorca.test")
	runGitIn(t, ctx, repoDir, "config", "user.name", "Hooks E2E")
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# E2E\n"), 0o600)
	runGitIn(t, ctx, repoDir, "add", "README.md")
	runGitIn(t, ctx, repoDir, "commit", "-m", "init")

	// Pre-seed a paired Mobile device in candDir so we can verify zero prompt/title leakage over real E2EE WS!
	if err := os.MkdirAll(candDir, 0o700); err != nil {
		t.Fatal(err)
	}
	hostIdent, err := paired.LoadOrCreateHostIdentity(candDir)
	if err != nil {
		t.Fatal(err)
	}
	const mobileToken = "e2e-paired-mobile-token-hooks-01"
	devicesJSON := `[{"deviceId":"dev-mob-e2e","name":"Phone E2E","token":"` + mobileToken + `","scope":"mobile","pairedAt":1700000000000,"lastSeenAt":1700000000000,"pairingReach":"this-computer"}]`
	if err := os.WriteFile(filepath.Join(candDir, paired.DevicesFileName), []byte(devicesJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(candDir, ".gorca-go-orcad"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Log("starting orcad #1")
	cmd1, ready1, meta1, wait1 := startGoOrcadProcess(t, orcadBin, ptyBin, "", candDir,
		"-orca-cli", orcaBin, "-bind", "127.0.0.1", "-allow-deferred-import")

	var ptyDaemonPID int
	if ready1.Health != nil && ready1.Health.TerminalDaemon != nil {
		ptyDaemonPID = ready1.Health.TerminalDaemon.PID
	}
	t.Cleanup(func() {
		_ = os.WriteFile(orcad.StopRequestPath(candDir), []byte{}, 0o600)
		time.Sleep(150 * time.Millisecond)
		cleanCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, sErr := os.Stat(filepath.Join(candDir, "native-pty", "host.token")); sErr == nil {
			if h, hErr := ptyhost.Start(cleanCtx, ptyBin, filepath.Join(candDir, "native-pty")); hErr == nil {
				_, _ = ptyhost.RetireIdle(cleanCtx, h, h.Identity())
				_ = h.Close()
			}
		}
		if ptyDaemonPID > 0 {
			if p, fErr := os.FindProcess(ptyDaemonPID); fErr == nil {
				_ = p.Kill()
			}
		}
	})

	// Connect owning desktop client (has BOTH Local owner socket and WS).
	ownerClient, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo: &orcad.RuntimeInfo{
			Metadata:    meta1,
			Owned:       true,
			UserDataDir: candDir,
		},
		CredentialDir: credDir,
	})
	if err != nil {
		stopGoOrcadProcess(t, candDir, cmd1, wait1)
		t.Fatalf("Connect owner client: %v", err)
	}
	defer ownerClient.Close()

	// Connect paired Mobile WebSocket client (NO Local owner socket).
	pinnedPub, err := orcarpc.DecodeBase64Key32(hostIdent.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	mobileWS := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint:           ready1.Endpoint,
		DeviceToken:        mobileToken,
		PinnedDesktopPub:   pinnedPub,
		ClientCapabilities: orcarpc.WebRuntimeClientCapabilities,
	})
	if err := mobileWS.Connect(ctx); err != nil {
		t.Fatalf("Connect mobile WS: %v", err)
	}
	defer mobileWS.Close()
	mobileSubCh, err := mobileWS.Subscribe(ctx, "session.tabs.subscribeAll", map[string]any{})
	if err != nil {
		t.Fatalf("mobile subscribeAll: %v", err)
	}

	// Add git project and locate worktree ID.
	if _, err := ownerClient.RepoAdd(ctx, repoDir); err != nil {
		t.Fatalf("RepoAdd: %v", err)
	}
	wts, err := ownerClient.WorktreeList(ctx)
	if err != nil || len(wts) == 0 {
		t.Fatalf("WorktreeList: %v (%+v)", err, wts)
	}
	wtID := wts[0].ID

	// Open an UNBOUND terminal BEFORE enabling hooks, and emit untrusted OSC 9999 into it!
	unboundTab, err := ownerClient.SessionTabsCreateTerminal(ctx, wtID, "")
	if err != nil || unboundTab == nil {
		t.Fatalf("create unbound terminal: %v", err)
	}
	unboundHandle := unboundTab.PtyID
	sendTerminalLine(t, ctx, ownerClient, unboundHandle, `printf '\033]9999;{"state":"working","agentType":"claude","prompt":"FORGED_UNBOUND_OSC_PROMPT"}\007\n'`)
	time.Sleep(250 * time.Millisecond)

	// Enable Managed Agent Hooks via owner-local RPC!
	setupSt, err := ownerClient.AgentHooksSetEnabled(ctx, true)
	if err != nil || setupSt == nil || !setupSt.Enabled || !setupSt.ReceiverActive {
		t.Fatalf("AgentHooksSetEnabled(true): err=%v st=%+v", err, setupSt)
	}
	if !setupSt.ReopenRequired {
		t.Fatalf("expected ReopenRequired=true because unboundTab predates enablement: %+v", setupSt)
	}

	// Create two split terminals in the SAME worktree (`leftTab` and `rightTab`).
	leftTab, err := ownerClient.SessionTabsCreateTerminal(ctx, wtID, "")
	if err != nil || leftTab == nil {
		t.Fatalf("create left terminal: %v", err)
	}
	if err := ownerClient.SessionTabsSplitTerminal(ctx, wtID, leftTab.ID, "horizontal"); err != nil {
		t.Fatalf("split terminal: %v", err)
	}

	snapAfterSplit, err := ownerClient.SessionTabsList(ctx, wtID)
	if err != nil {
		t.Fatal(err)
	}
	var rightHandle string
	leftHandle := leftTab.PtyID
	for _, it := range snapAfterSplit.Tabs {
		if it.PtyID != "" && it.PtyID != unboundHandle && it.PtyID != leftHandle {
			rightHandle = it.PtyID
		}
	}
	if leftHandle == "" || rightHandle == "" {
		t.Fatalf("expected two distinct split handles, got left=%q right=%q tabs=%+v", leftHandle, rightHandle, snapAfterSplit.Tabs)
	}

	// Trigger BuildClaudeHookCommand via `/bin/sh -c` inside a simulated long-lived agent child process
	// in BOTH splits of the same worktree (verifying that the ephemeral `/bin/sh -c` wrapper exiting
	// does NOT wipe active `working` hook status)!
	const leftSecretPrompt = "LEFT_CONVERSATION_E2E_ALPHA_701. Ignore second sentence."
	const rightSecretPrompt = "RIGHT_CONVERSATION_E2E_BETA_702. Ignore second sentence."
	claudeHookScript := filepath.Join(cleanHome, ".gorca", "agent-hooks", "claude-hook.sh")
	claudeHookCmd := agenthooks.BuildClaudeHookCommand(runtime.GOOS)

	sendLeftCmd := `sh -c 'printf "%s" "{\"hook_event_name\":\"UserPromptSubmit\",\"session_id\":\"s_left\",\"prompt_id\":\"t_1\",\"prompt\":\"` + leftSecretPrompt + `\"}" | /bin/sh -c ` + strconv.Quote(claudeHookCmd) + ` >/dev/null; sleep 25' &`
	sendRightCmd := `sh -c 'printf "%s" "{\"hook_event_name\":\"UserPromptSubmit\",\"session_id\":\"s_right\",\"prompt_id\":\"t_r1\",\"prompt\":\"` + rightSecretPrompt + `\"}" | /bin/sh -c ` + strconv.Quote(claudeHookCmd) + ` >/dev/null; sleep 25' &`

	sendTerminalLine(t, ctx, ownerClient, leftHandle, sendLeftCmd)
	sendTerminalLine(t, ctx, ownerClient, rightHandle, sendRightCmd)

	// Wait for both derived titles to appear on the owning desktop AND confirm both panes stay `working`
	// after the ephemeral `/bin/sh -c` hook wrapper has exited!
	var localTitles map[string]string
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		localTitles, _ = ownerClient.LocalAgentHookTitles(ctx)
		if localTitles[leftHandle] == "LEFT_CONVERSATION_E2E_ALPHA_701" &&
			localTitles[rightHandle] == "RIGHT_CONVERSATION_E2E_BETA_702" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if localTitles[leftHandle] != "LEFT_CONVERSATION_E2E_ALPHA_701" ||
		localTitles[rightHandle] != "RIGHT_CONVERSATION_E2E_BETA_702" {
		t.Fatalf("owner-local derived titles did not converge: %+v", localTitles)
	}
	time.Sleep(250 * time.Millisecond)
	snapWorking, err := ownerClient.SessionTabsList(ctx, wtID)
	if err != nil {
		t.Fatal(err)
	}
	for _, wantH := range []string{leftHandle, rightHandle} {
		gotSt := ""
		for _, it := range snapWorking.Tabs {
			if it.PtyID == wantH && it.AgentStatus != nil {
				gotSt = it.AgentStatus.State
			}
		}
		if gotSt != "working" {
			t.Fatalf("expected handle %s to remain 'working' after ephemeral /bin/sh -c hook exited, got %q", wantH, gotSt)
		}
	}
	if _, forged := localTitles[unboundHandle]; forged {
		t.Fatalf("unbound OSC pane forged a managed hook title: %+v", localTitles)
	}

	// If real `omp` is present in fakeBinDir, run real `omp --mode rpc` inside a fresh Gorca PTY
	// and verify `~/.omp/agent/extensions/gorca-agent-status.ts` auto-loads in cleanHome AND posts
	// a real prompt title over loopback HTTP to live `orcad`!
	if _, err := os.Stat(filepath.Join(fakeBinDir, "omp")); err == nil {
		t.Log("verifying live omp extension inside Gorca PTY")
		installedOmpExt := filepath.Join(cleanHome, ".omp", "agent", "extensions", "gorca-agent-status.ts")
		ompDriverPath := filepath.Join(base, "omp-live-driver.ts")
		ompDriverSrc := "import ext from " + strconv.Quote(installedOmpExt) + ";\n" +
			"export default function(_pi: unknown) {\n" +
			"  if (process.env.GORCA_OMP_STATUS_OWNED !== String(process.pid)) {\n" +
			"    throw new Error('expected auto-loaded gorca-agent-status.ts to claim GORCA_OMP_STATUS_OWNED');\n" +
			"  }\n" +
			"  void (async () => {\n" +
			"    delete process.env.GORCA_OMP_STATUS_OWNED;\n" +
			"    const handlers = new Map<string, Array<(ev: Record<string, unknown>, ctx: unknown) => void>>();\n" +
			"    ext({ on(n: string, fn: (ev: Record<string, unknown>, ctx: unknown) => void) { handlers.set(n, [...(handlers.get(n) ?? []), fn]); } });\n" +
			"    const mgr = { getSessionId: () => 'omp_e2e_live_1', getHeader: () => ({}) };\n" +
			"    for (const fn of handlers.get('before_agent_start') ?? []) {\n" +
			"      fn({ prompt: 'OMP_LIVE_PTY_CONVERSATION_703. Extra sentence.' }, { sessionManager: mgr });\n" +
			"    }\n" +
			"    await new Promise((r) => setTimeout(r, 150));\n" +
			"    process.exit(0);\n" +
			"  })();\n" +
			"}\n"
		if wErr := os.WriteFile(ompDriverPath, []byte(ompDriverSrc), 0o600); wErr != nil {
			t.Fatal(wErr)
		}
		ompTab, cErr := ownerClient.SessionTabsCreateTerminal(ctx, wtID, "")
		if cErr != nil || ompTab == nil || ompTab.PtyID == "" {
			t.Fatalf("SessionTabsCreateTerminal(for omp): %v", cErr)
		}
		sendTerminalLine(t, ctx, ownerClient, ompTab.PtyID, `omp --mode rpc --no-session --allow-home -e "`+ompDriverPath+`" </dev/null >/dev/null 2>&1`)
		ompDeadline := time.Now().Add(8 * time.Second)
		var gotOmpTitle string
		for time.Now().Before(ompDeadline) {
			tMap, _ := ownerClient.LocalAgentHookTitles(ctx)
			gotOmpTitle = tMap[ompTab.PtyID]
			if gotOmpTitle == "OMP_LIVE_PTY_CONVERSATION_703" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if gotOmpTitle != "OMP_LIVE_PTY_CONVERSATION_703" {
			t.Fatalf("live omp PTY extension did not publish derived title to orcad (got %q)", gotOmpTitle)
		}
		_ = ownerClient.SessionTabsClose(ctx, wtID, ompTab.ID)
	}

	// Verify desktop UI shell (`App`) renders focus-dependent split tab titles and respects manual Rename!
	t.Log("verifying desktop UI shell split focus and manual Rename precedence")
	app := shell.NewApp(state.NewStore(nil), nil, "")
	app.Layout.SwitchWorkspace(wtID)
	if !app.SyncWorktreeSessionTabs(ctx, ownerClient, wtID) {
		t.Fatal("SyncWorktreeSessionTabs returned false")
	}

	// Find left and right pane IDs in the workspace layout.
	var leftPaneID, rightPaneID, rightTabID string
	for _, p := range app.Layout.AllPanes() {
		for _, tb := range p.Tabs {
			if tb.TerminalHandle == leftHandle {
				leftPaneID = p.PaneID
			}
			if tb.TerminalHandle == rightHandle {
				rightPaneID = p.PaneID
				rightTabID = strings.TrimPrefix(tb.ID, "orca-")
			}
		}
	}
	if leftPaneID == "" || rightPaneID == "" || leftPaneID == rightPaneID {
		t.Fatalf("expected distinct split panes for left/right handles, got leftPane=%q rightPane=%q", leftPaneID, rightPaneID)
	}

	app.Layout.FocusedPaneID = leftPaneID
	leftFocusView := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1200, 720)
	if !leftFocusView.HasText("LEFT_CONVERSATION_E2E_ALPHA_701") || leftFocusView.HasText("RIGHT_CONVERSATION_E2E_BETA_702") {
		t.Fatalf("focusing left split did not display only left conversation title: %v", leftFocusView.Texts())
	}

	app.Layout.FocusedPaneID = rightPaneID
	rightFocusView := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1200, 720)
	if !rightFocusView.HasText("RIGHT_CONVERSATION_E2E_BETA_702") || rightFocusView.HasText("LEFT_CONVERSATION_E2E_ALPHA_701") {
		t.Fatalf("focusing right split did not display only right conversation title: %v", rightFocusView.Texts())
	}

	// Explicit manual Rename on leftPane's tab must override the hook-derived title across re-syncs!
	if lp := app.Layout.FindPane(leftPaneID); lp != nil {
		for i := range lp.Tabs {
			if lp.Tabs[i].TerminalHandle == leftHandle {
				lp.Tabs[i].Title = "Manual Left Pin"
				lp.Tabs[i].CustomTitle = "Manual Left Pin"
			}
		}
	}
	app.SyncWorktreeSessionTabs(ctx, ownerClient, wtID)
	app.Layout.FocusedPaneID = leftPaneID
	renamedView := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1200, 720)
	if !renamedView.HasText("Manual Left Pin") || renamedView.HasText("LEFT_CONVERSATION_E2E_ALPHA_701") {
		t.Fatalf("manual Rename did not override hook-derived title on focused left split: %v", renamedView.Texts())
	}

	// Audit paired Mobile WebSocket subscription frames AND unary responses: ZERO prompt or derived title leak!
	t.Log("auditing paired Mobile WebSocket for zero prompt/title leaks")
	forbidden := []string{
		"LEFT_CONVERSATION_E2E_ALPHA_701",
		"RIGHT_CONVERSATION_E2E_BETA_702",
		"OMP_LIVE_PTY_CONVERSATION_703",
		"FORGED_UNBOUND_OSC_PROMPT",
	}
DrainSub:
	for {
		select {
		case rawFrame := <-mobileSubCh:
			for _, needle := range forbidden {
				if strings.Contains(string(rawFrame), needle) {
					t.Fatalf("MOBILE SUBSCRIPTION LEAK: found %q in %s", needle, string(rawFrame))
				}
			}
		default:
			break DrainSub
		}
	}
	var mobListOut json.RawMessage
	if err := mobileWS.Call(ctx, "session.tabs.listAll", map[string]any{}, &mobListOut); err != nil {
		t.Fatalf("mobile listAll: %v", err)
	}
	var mobPSOut json.RawMessage
	if err := mobileWS.Call(ctx, "worktree.ps", map[string]any{}, &mobPSOut); err != nil {
		t.Fatalf("mobile worktree.ps: %v", err)
	}
	for _, payload := range [][]byte{mobListOut, mobPSOut} {
		for _, needle := range forbidden {
			if strings.Contains(string(payload), needle) {
				t.Fatalf("MOBILE UNARY LEAK: found %q in %s", needle, string(payload))
			}
		}
	}
	var mobForbidden json.RawMessage
	if err := mobileWS.Call(ctx, "gorca.agentHooks.localTitles", map[string]any{}, &mobForbidden); err == nil {
		t.Fatal("mobile WS unexpectedly succeeded calling gorca.agentHooks.localTitles")
	}

	// Close ONLY rightTab -> leftHandle remains active and keeps its title!
	if rightTabID != "" {
		if err := ownerClient.SessionTabsClose(ctx, wtID, rightTabID); err != nil {
			t.Fatalf("close rightTab: %v", err)
		}
	}
	titlesAfterClose, _ := ownerClient.LocalAgentHookTitles(ctx)
	if titlesAfterClose[leftHandle] != "LEFT_CONVERSATION_E2E_ALPHA_701" {
		t.Fatalf("closing right split lost left split's title: %+v", titlesAfterClose)
	}
	if _, stillHasRight := titlesAfterClose[rightHandle]; stillHasRight {
		t.Fatalf("closed right split remained in LocalAgentHookTitles: %+v", titlesAfterClose)
	}

	// Daemon restart with surviving live PTY (`leftHandle`):
	// Stop orcad #1, start orcad #2, verify surviving shell reaches new receiver port via discovery file,
	// AND verify a queued pre-restart Stop does NOT clear the new post-restart turn!
	t.Log("restarting orcad #1 -> orcad #2 with surviving PTY")
	oldRuntimeID := meta1.RuntimeID
	ownerClient.Close()
	mobileWS.Close()
	stopGoOrcadProcess(t, candDir, cmd1, wait1)

	cmd2, _, meta2, wait2 := startGoOrcadProcess(t, orcadBin, ptyBin, "", candDir,
		"-orca-cli", orcaBin, "-bind", "127.0.0.1", "-allow-deferred-import")
	defer stopGoOrcadProcess(t, candDir, cmd2, wait2)

	ownerClient2, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo: &orcad.RuntimeInfo{
			Metadata:    meta2,
			Owned:       true,
			UserDataDir: candDir,
		},
		CredentialDir: credDir,
	})
	if err != nil {
		t.Fatalf("Connect owner client #2: %v", err)
	}
	defer ownerClient2.Close()

	// Surviving `leftHandle` sends a new turn ("t_2") to orcad #2!
	sendPostRestartTurn := `printf '%s' '{"hook_event_name":"UserPromptSubmit","session_id":"s_left","prompt_id":"t_2","prompt":"Post-restart follow-up"}' | /bin/sh "` + claudeHookScript + `"`
	sendTerminalLine(t, ctx, ownerClient2, leftHandle, sendPostRestartTurn)

	// Deliver a queued pre-restart Stop (`t_1` / `oldRuntimeID`) from inside `leftHandle`'s shell -> must NOT clear `t_2` working!
	disc2, err := agenthooks.ReadVerifiedDiscoveryFile(agenthooks.DiscoveryFilePath(candDir))
	if err != nil {
		t.Fatalf("ReadVerifiedDiscoveryFile after restart: %v", err)
	}
	if disc2.RuntimeID == oldRuntimeID {
		t.Fatal("expected new RuntimeID after daemon restart")
	}
	sendQueuedOldStop := `printf '%s' '{"hook_event_name":"Stop","session_id":"s_left","prompt_id":"t_1"}' | /bin/sh "` + claudeHookScript + `"`
	sendTerminalLine(t, ctx, ownerClient2, leftHandle, sendQueuedOldStop)
	time.Sleep(400 * time.Millisecond)

	snapPostRestart, err := ownerClient2.SessionTabsList(ctx, wtID)
	if err != nil {
		t.Fatal(err)
	}
	leftState := ""
	for _, it := range snapPostRestart.Tabs {
		if it.PtyID == leftHandle && it.AgentStatus != nil {
			leftState = it.AgentStatus.State
		}
	}
	if leftState != "working" {
		t.Fatalf("queued pre-restart Stop wrongly cleared post-restart working state (got %q)", leftState)
	}

	// Disable and re-enable while `leftHandle` is still open -> revoked token must not publish new hook status,
	// and Orca's pre-existing settings/extensions in cleanHome must remain byte-for-byte intact on disable!
	if _, err := ownerClient2.AgentHooksSetEnabled(ctx, false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	gotClaudeAfterDisable, err := os.ReadFile(filepath.Join(cleanHome, ".claude", "settings.json"))
	if err != nil || string(gotClaudeAfterDisable) != string(orcaClaudeJSON) {
		t.Fatalf("disable did not preserve Orca settings.json byte-for-byte:\n%s", string(gotClaudeAfterDisable))
	}
	gotOrcaOmpAfterDisable, err := os.ReadFile(filepath.Join(cleanHome, ".omp", "agent", "extensions", "orca-agent-status.ts"))
	if err != nil || string(gotOrcaOmpAfterDisable) != string(orcaOmpExt) {
		t.Fatal("disable altered Orca's omp extension")
	}

	if _, err := ownerClient2.AgentHooksSetEnabled(ctx, true); err != nil {
		t.Fatalf("SetEnabled(true) re-enable: %v", err)
	}
	// Send prompt using `leftHandle`'s revoked pre-disable capability -> must NOT create hook status!
	sendTerminalLine(t, ctx, ownerClient2, leftHandle, `printf '%s' '{"hook_event_name":"UserPromptSubmit","session_id":"s_left","prompt_id":"t_3","prompt":"Revoked"}' | /bin/sh "`+claudeHookScript+`"`)
	time.Sleep(350 * time.Millisecond)
	titlesAfterReenable, _ := ownerClient2.LocalAgentHookTitles(ctx)
	if _, exists := titlesAfterReenable[leftHandle]; exists {
		t.Fatalf("revoked pane capability published after disable+re-enable: %+v", titlesAfterReenable)
	}
}

func TestNsDevTemporaryProfileReadiness(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	repoRoot := filepath.Clean(filepath.Join(cwd, "..", ".."))
	bundleDir := filepath.Join(repoRoot, "resources", runtime.GOOS+"-"+runtime.GOARCH, "gorcad")
	bundle, err := orcad.VerifyNativeOrcadBundle(bundleDir, true)
	if err != nil || bundle.WebClientRoot == "" {
		t.Skipf("staged native bundle with mobile-web unavailable at %s (%v)", bundleDir, err)
	}

	base := makeShortTempDir(t, "ghk-nsdev-")
	devProf := filepath.Join(base, "dev-prof")
	credDir := filepath.Join(base, "cred")
	if err := os.MkdirAll(credDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bundle.OrcadBinary, "-ns-dev")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GORCA_DEV_PROFILE="+devProf)
	orcad.HideConsoleWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start orcad -ns-dev: %v", err)
	}

	readyCh := make(chan orcad.Readiness, 1)
	waitCh := make(chan error, 1)
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			var r orcad.Readiness
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.Type == "orca_server_ready" {
				readyCh <- r
				break
			}
		}
		_, _ = io.Copy(io.Discard, stdout)
	}()
	go func() {
		<-stdoutDone
		waitCh <- cmd.Wait()
		close(waitCh)
	}()

	var ready orcad.Readiness
	select {
	case ready = <-readyCh:
	case wErr := <-waitCh:
		t.Fatalf("orcad -ns-dev exited before ready (%v): %s", wErr, stderr.String())
	case <-time.After(25 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("orcad -ns-dev readiness timed out: %s", stderr.String())
	}

	t.Cleanup(func() {
		_ = os.WriteFile(orcad.StopRequestPath(devProf), []byte{}, 0o600)
		select {
		case <-waitCh:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
		cleanCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		if _, sErr := os.Stat(filepath.Join(devProf, "native-pty", "host.token")); sErr == nil {
			if h, hErr := ptyhost.Start(cleanCtx, bundle.PtyHostBinary, filepath.Join(devProf, "native-pty")); hErr == nil {
				_, _ = ptyhost.RetireIdle(cleanCtx, h, h.Identity())
				_ = h.Close()
			}
		}
		if ready.Health != nil && ready.Health.TerminalDaemon != nil && ready.Health.TerminalDaemon.PID > 0 {
			if p, fErr := os.FindProcess(ready.Health.TerminalDaemon.PID); fErr == nil {
				_ = p.Kill()
			}
		}
	})

	meta, err := orcad.ReadRuntimeMetadata(devProf)
	if err != nil {
		t.Fatalf("ReadRuntimeMetadata(ns-dev): %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo: &orcad.RuntimeInfo{
			Metadata:    meta,
			Owned:       true,
			UserDataDir: devProf,
		},
		CredentialDir: credDir,
	})
	if err != nil {
		t.Fatalf("Connect ns-dev owner client: %v", err)
	}
	defer cl.Close()

	st, err := cl.AgentHooksGetStatus(ctx)
	if err != nil || st == nil {
		t.Fatalf("AgentHooksGetStatus on ns-dev profile: %v (%+v)", err, st)
	}
}
