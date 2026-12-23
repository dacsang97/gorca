package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type fakeLivePTYHarness struct {
	mu       sync.Mutex
	sessions map[string]ptyhost.Session
	onWrite  func(string, string)
	// onResize returns the output the program writes for the new grid.
	onResize func(handle string, cols, rows int) []byte
}

func newFakeLivePTYHarness() *fakeLivePTYHarness {
	return &fakeLivePTYHarness{
		sessions: make(map[string]ptyhost.Session),
	}
}

func (f *fakeLivePTYHarness) list(_ context.Context) ([]ptyhost.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ptyhost.Session, 0, len(f.sessions))
	for _, s := range f.sessions {
		out = append(out, s)
	}
	return out, nil
}

func (f *fakeLivePTYHarness) upsert(s ptyhost.Session) {
	f.mu.Lock()
	f.sessions[s.SessionID] = s
	f.mu.Unlock()
}

func (f *fakeLivePTYHarness) remove(handle string) {
	f.mu.Lock()
	delete(f.sessions, handle)
	f.mu.Unlock()
}

func newTestAgentHookEnv(t *testing.T) (*runtimeServer, *fakeLivePTYHarness, string, string) {
	t.Helper()
	s, root := newTestParityServer(t)
	s.catalog.server = s
	s.tabSnapVersion.Store(1)

	ptyHarness := newFakeLivePTYHarness()
	termDir := filepath.Join(root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	s.terminal = &terminals{
		server:               s,
		listSessionsOverride: ptyHarness.list,
		dir:                  termDir,
		inputSessions:        s.inputSessions,
	}
	s.agentHooks = newAgentHookManager(s, root)
	s.agentHooks.listLiveSessions = ptyHarness.list
	s.agentHooks.mu.Lock()
	s.agentHooks.receiverHealthy = true
	s.agentHooks.mu.Unlock()

	wsDir := filepath.Join(t.TempDir(), "workspace")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	addRaw, _ := json.Marshal(map[string]string{"path": wsDir, "kind": "folder"})
	if _, rpcErr := s.dispatchLocal(context.Background(), localrpc.Request{
		ID:     "add-ws",
		Method: "repo.add",
		Params: addRaw,
	}); rpcErr != nil {
		t.Fatalf("repo.add: %v", rpcErr)
	}
	wtOut, rpcErr := s.catalog.worktreeList(context.Background(), nil)
	if rpcErr != nil {
		t.Fatalf("worktreeList: %v", rpcErr)
	}
	wts := wtOut.(worktreeList).Worktrees
	if len(wts) == 0 {
		t.Fatal("expected folder worktree")
	}
	return s, ptyHarness, root, wts[0].ID
}

func registerSimulatedPTY(
	t *testing.T,
	s *runtimeServer,
	ptyHarness *fakeLivePTYHarness,
	handle, incarnationID, tabID, worktreeID, cwd string,
	pid uint32,
) string {
	t.Helper()
	auth, disc, _, gen := s.agentHooks.PrepareChildBinding()
	rec := orcarpc.TerminalInfo{
		Handle:        handle,
		PtyID:         handle,
		IncarnationID: incarnationID,
		PID:           &pid,
		TabID:         tabID,
		LeafID:        tabID,
		Cwd:           cwd,
		WorktreeID:    worktreeID,
		Title:         "Terminal",
		Connected:     true,
	}
	raw, _ := json.Marshal(rec)
	if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, handle+".json"), raw); err != nil {
		t.Fatal(err)
	}
	ptyHarness.upsert(ptyhost.Session{
		SessionID:     handle,
		IncarnationID: incarnationID,
		PID:           &pid,
		CWD:           &cwd,
		IsAlive:       true,
	})
	if auth != "" && disc != "" {
		s.agentHooks.CommitChildBinding(handle, incarnationID, &pid, 0, worktreeID, auth, gen)
	}
	return auth
}

func postHookHTTP(m *agentHookManager, remoteAddr, auth string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, agenthooks.HookHTTPPath, bytes.NewReader(body))
	req.RemoteAddr = remoteAddr
	if auth != "" {
		req.Header.Set(agenthooks.AuthHeader, auth)
	}
	rr := httptest.NewRecorder()
	m.handleHTTP(rr, req)
	return rr
}

func TestAgentHookStartupDoesNotWaitForAdapterRepair(t *testing.T) {
	for _, stop := range []string{"shutdown", "disable"} {
		t.Run(stop, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			manager := newAgentHookManager(nil, t.TempDir())
			manager.enabled = true
			manager.inspectAdapters = nil
			repairing, repaired := make(chan struct{}), make(chan struct{})
			manager.repairAdapters = func(ctx context.Context) error {
				close(repairing)
				<-ctx.Done()
				close(repaired)
				return ctx.Err()
			}

			started := make(chan struct{})
			go func() {
				manager.Start(ctx)
				close(started)
			}()
			t.Cleanup(func() {
				cancel()
				<-started
				manager.Close()
			})
			select {
			case <-repairing:
			case <-ctx.Done():
				t.Fatal("startup did not start adapter repair")
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("startup waited for adapter repair")
			}
			if status := manager.GetStatus(ctx); !status.ReceiverActive {
				t.Fatal("hook receiver was not ready while adapters were repairing")
			}

			if stop == "disable" {
				manager.removeAdapters = func() ([]agenthooks.ProviderStatus, error) {
					select {
					case <-repaired:
					default:
						t.Error("adapter cleanup raced with startup repair")
					}
					return nil, nil
				}
				status, err := manager.SetEnabled(ctx, false)
				if err != nil || status.Enabled {
					t.Fatalf("disable hooks: %+v, %v", status, err)
				}
			} else {
				manager.Close()
			}
			select {
			case <-repaired:
				if ctx.Err() != nil {
					t.Fatal("repair stopped only after the test deadline")
				}
			default:
				t.Fatal("adapter repair had not stopped")
			}
		})
	}
}

func TestAgentHookEnvScrubbingAndOptInInjection(t *testing.T) {
	t.Setenv("ORCA_TERMINAL_HANDLE", "term_parent")
	t.Setenv("ORCA_AGENT_HOOK_TOKEN", "orca_parent_tok")
	t.Setenv(agenthooks.EnvHookAuth, "ghk_parent_secret")
	t.Setenv(agenthooks.EnvHookDiscovery, "/tmp/parent-discovery.json")
	t.Setenv(agenthooks.EnvPiOwnerPID, "9999")
	t.Setenv(agenthooks.EnvOmpOwnerPID, "8888")

	ScrubInheritedOrcaEnv()
	for _, k := range []string{
		"ORCA_TERMINAL_HANDLE",
		"ORCA_AGENT_HOOK_TOKEN",
		agenthooks.EnvHookAuth,
		agenthooks.EnvHookDiscovery,
		agenthooks.EnvPiOwnerPID,
		agenthooks.EnvOmpOwnerPID,
	} {
		if got := os.Getenv(k); got != "" {
			t.Fatalf("ScrubInheritedOrcaEnv failed to clear %s=%q", k, got)
		}
	}

	// Disabled hooks: no hook capability env is injected into child PTYs, even if passed in ExtraEnv!
	envDisabled, toDelete := BuildChildProcessEnv(ChildEnvParams{
		UserDataRoot:   "/tmp/prof",
		TerminalHandle: "term_child1",
		WorktreeID:     "wt_1",
		ExtraEnv: map[string]string{
			agenthooks.EnvHookAuth:   "ghk_spoofed_extra",
			agenthooks.EnvPiOwnerPID: "1234",
			"USER_CUSTOM_VAR":        "keep_me",
		},
	})
	if _, has := envDisabled[agenthooks.EnvHookAuth]; has {
		t.Fatal("disabled hooks injected EnvHookAuth")
	}
	if _, has := envDisabled[agenthooks.EnvPiOwnerPID]; has {
		t.Fatal("BuildChildProcessEnv failed to scrub inherited hook var from ExtraEnv")
	}
	if envDisabled["USER_CUSTOM_VAR"] != "keep_me" {
		t.Fatal("BuildChildProcessEnv dropped unrelated ExtraEnv var")
	}
	foundScrub := false
	for _, k := range toDelete {
		if k == agenthooks.EnvHookAuth {
			foundScrub = true
			break
		}
	}
	if !foundScrub {
		t.Fatal("BuildChildProcessEnv did not mark EnvHookAuth for deletion in ptyhost")
	}

	// Enabled hooks: injects pane-scoped capability without KEY/TOKEN/SECRET/PASSWORD substrings.
	envEnabled, _ := BuildChildProcessEnv(ChildEnvParams{
		UserDataRoot:      "/tmp/prof",
		TerminalHandle:    "term_child2",
		WorktreeID:        "wt_1",
		HookAuth:          "ghk_fresh",
		HookDiscoveryPath: "/tmp/prof/agent-hooks/receiver.json",
		HookHelperPath:    "/tmp/prof/cli/bin/orca",
	})
	if envEnabled[agenthooks.EnvHookAuth] != "ghk_fresh" ||
		envEnabled[agenthooks.EnvHookDiscovery] != "/tmp/prof/agent-hooks/receiver.json" ||
		envEnabled[agenthooks.EnvHookHelper] != "/tmp/prof/cli/bin/orca" {
		t.Fatalf("unexpected enabled child env: %+v", envEnabled)
	}
}

func TestAgentHookDiscoveryFileVerificationAndBounds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "priv")
	if err := orcad.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	discPath := filepath.Join(dir, "receiver.json")
	pid := os.Getpid()
	startMS, ok := orcad.ProcessStartTimeMS(pid)
	if !ok {
		startMS = 1
	}
	valid := agenthooks.DiscoveryRecord{
		Version:        agenthooks.ProtocolVersion,
		URL:            "http://127.0.0.1:43123/v1/hook",
		ProfileRoot:    dir,
		InstallationID: "inst_1",
		RuntimeID:      "rt_1",
		PID:            pid,
		StartedAtMS:    startMS,
	}
	raw, _ := json.Marshal(valid)
	if err := orcad.WritePrivateFileAtomic(discPath, raw); err != nil {
		t.Fatal(err)
	}
	got, err := agenthooks.ReadVerifiedDiscoveryFile(discPath)
	if err != nil || got.URL != valid.URL {
		t.Fatalf("expected valid discovery file to pass: %v", err)
	}

	// Reject non-loopback URL.
	badHost := valid
	badHost.URL = "http://10.0.0.5:43123/v1/hook"
	rawBad, _ := json.Marshal(badHost)
	_ = orcad.WritePrivateFileAtomic(discPath, rawBad)
	if _, err := agenthooks.ReadVerifiedDiscoveryFile(discPath); err == nil {
		t.Fatal("accepted non-loopback discovery URL")
	}

	// Reject insecure POSIX permissions and symlinks.
	_ = orcad.WritePrivateFileAtomic(discPath, raw)
	if runtime.GOOS != "windows" {
		if err := os.Chmod(discPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := agenthooks.ReadVerifiedDiscoveryFile(discPath); err == nil {
			t.Fatal("accepted world-readable discovery file")
		}
		_ = os.Chmod(discPath, 0o600)
		symPath := filepath.Join(dir, "link.json")
		if err := os.Symlink(discPath, symPath); err == nil {
			if _, err := agenthooks.ReadVerifiedDiscoveryFile(symPath); err == nil {
				t.Fatal("accepted symlinked discovery file")
			}
		}
	}

	// Unicode byte-safe truncation and title derivation.
	multi := strings.Repeat("Tiếng Việt 🚀 ", 60)
	trunc := agenthooks.TruncateUTF8(multi, 77)
	if !utf8.ValidString(trunc) || len(trunc) > 77 {
		t.Fatalf("TruncateUTF8 produced invalid or oversize UTF-8 (len=%d)", len(trunc))
	}
	title := agenthooks.DeriveConversationTitle("  Sửa lỗi   terminal hook cho Codex!\nDòng thứ hai không lấy. ")
	if title != "Sửa lỗi terminal hook cho Codex" {
		t.Fatalf("unexpected derived title: %q", title)
	}
}

func TestAgentHookIsolationPrivacyAndUntrustedOSCFallback(t *testing.T) {
	t.Setenv("ORCA_MOBILE_PUSH_MODE", "disabled")
	s, ptyHarness, root, wtID := newTestAgentHookEnv(t)
	s.mobileNotifications = newMobileNotifications(s)
	ctx := context.Background()

	// Enable managed hooks via owner-local RPC.
	enableRaw, _ := json.Marshal(map[string]any{"enabled": true})
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "en-1",
		Method: "gorca.agentHooks.setEnabled",
		Params: enableRaw,
	}); rpcErr != nil {
		t.Fatalf("setEnabled(true): %v", rpcErr)
	}

	// Spawn two panes in the exact same cwd and worktree, plus a third unbound pane.
	sharedCwd := filepath.Join(t.TempDir(), "same-cwd")
	_ = os.MkdirAll(sharedCwd, 0o700)
	auth1 := registerSimulatedPTY(t, s, ptyHarness, "term_pane1", "inc_1", "tab_1", wtID, sharedCwd, 1001)
	auth2 := registerSimulatedPTY(t, s, ptyHarness, "term_pane2", "inc_2", "tab_2", wtID, sharedCwd, 1002)

	// Unbound pane (created without hook binding) fed untrusted OSC 9999 containing a fake prompt.
	unboundPID := uint32(1003)
	unboundRec := orcarpc.TerminalInfo{
		Handle: "term_unbound", PtyID: "term_unbound", IncarnationID: "inc_3",
		PID: &unboundPID, TabID: "tab_3", LeafID: "tab_3", Cwd: sharedCwd, WorktreeID: wtID, Title: "Terminal", Connected: true,
	}
	unboundRaw, _ := json.Marshal(unboundRec)
	_ = orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, "term_unbound.json"), unboundRaw)
	ptyHarness.upsert(ptyhost.Session{
		SessionID:     "term_unbound",
		IncarnationID: "inc_3",
		PID:           &unboundPID,
		CWD:           &sharedCwd,
		IsAlive:       true,
		AgentStatus:   `{"state":"working","agentType":"claude","prompt":"FAKE_OSC_PROMPT_SHOULD_NEVER_LEAK"}`,
	})

	// Verify neither raw auth secret nor prompt ever appears on disk in bindings/.
	secretPrompt1 := "DISTINCTIVE_SECRET_PROMPT_ONE_88412. Extra details."
	secretPrompt2 := "DISTINCTIVE_SECRET_PROMPT_TWO_99523. Second pane."

	// Pane 1 starts working BEFORE prompt arrives (e.g. Claude PreToolUse before UserPromptSubmit),
	// then late prompt arrives while state remains "working" -> must still bump snapshot version and set local title!
	evWorking, _ := json.Marshal(agenthooks.EventRequest{
		Version:   1,
		Provider:  agenthooks.ProviderClaude,
		Kind:      agenthooks.KindWorking,
		SessionID: "sess_c1",
		TurnID:    "prompt_1",
		ToolName:  "Bash",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:50100", auth1, evWorking); rr.Code != http.StatusOK {
		t.Fatalf("pane1 working status=%d", rr.Code)
	}
	verBeforePrompt := s.tabSnapVersion.Load()

	evLatePrompt, _ := json.Marshal(agenthooks.EventRequest{
		Version:     1,
		Provider:    agenthooks.ProviderClaude,
		Kind:        agenthooks.KindPromptStart,
		SessionID:   "sess_c1",
		TurnID:      "prompt_1",
		TitleSource: secretPrompt1,
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:50100", auth1, evLatePrompt); rr.Code != http.StatusOK {
		t.Fatalf("pane1 late prompt status=%d", rr.Code)
	}
	// Wait briefly for async broadcastSessionTabsUpdated goroutine.
	for range 50 {
		if s.tabSnapVersion.Load() > verBeforePrompt {
			break
		}
	}

	// Pane 2 receives an OMP prompt_start, then turn_end -> "done".
	evPane2Start, _ := json.Marshal(agenthooks.EventRequest{
		Version:     1,
		Provider:    agenthooks.ProviderOmp,
		Kind:        agenthooks.KindPromptStart,
		SessionID:   "sess_omp_2",
		Seq:         1,
		RunGen:      1,
		TitleSource: secretPrompt2,
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:50101", auth2, evPane2Start); rr.Code != http.StatusOK {
		t.Fatalf("pane2 start status=%d", rr.Code)
	}
	// The turn-end reply arrives raw; it is published normalized (Orca's multiline rules).
	evPane2End, _ := json.Marshal(agenthooks.EventRequest{
		Version:              1,
		Provider:             agenthooks.ProviderOmp,
		Kind:                 agenthooks.KindTurnEnd,
		SessionID:            "sess_omp_2",
		Seq:                  2,
		RunGen:               1,
		LastAssistantMessage: "  DISTINCTIVE_REPLY_PANE_TWO_51234\r\n\r\n\r\n\r\nSecond paragraph.  ",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:50101", auth2, evPane2End); rr.Code != http.StatusOK {
		t.Fatalf("pane2 end status=%d", rr.Code)
	}

	// Verify persisted binding file never stores raw capability or raw prompt!
	bindBytes, err := os.ReadFile(filepath.Join(root, "agent-hooks", "bindings", "term_pane1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bindBytes), auth1) || strings.Contains(string(bindBytes), "Extra details") {
		t.Fatalf("persisted binding leaked raw auth or full prompt: %s", string(bindBytes))
	}

	// Owner-local projection MUST contain exact handle-isolated derived titles for pane1 & pane2, and NONE for unbound OSC pane!
	titlesOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "lt-1",
		Method: "gorca.agentHooks.localTitles",
	})
	if rpcErr != nil {
		t.Fatalf("localTitles: %v", rpcErr)
	}
	titles := titlesOut.(map[string]any)["titles"].(map[string]string)
	if titles["term_pane1"] != "DISTINCTIVE_SECRET_PROMPT_ONE_88412" {
		t.Fatalf("pane1 title mismatch: %+v", titles)
	}
	if titles["term_pane2"] != "DISTINCTIVE_SECRET_PROMPT_TWO_99523" {
		t.Fatalf("pane2 title mismatch: %+v", titles)
	}
	if _, leakedOSC := titles["term_unbound"]; leakedOSC {
		t.Fatalf("untrusted OSC forged a managed hook title: %+v", titles)
	}

	// Audit ALL shared/paired/mobile projections: NONE may contain a prompt, a derived title, or
	// untrusted OSC text, while shared status distinguishes pane1 ("working") and pane2
	// ("done"). Like Orca, the reply that ended pane2's turn IS shared: on worktree.ps agent
	// rows and on the done tab status, and never on pane1's working status.
	const pane2Reply = "DISTINCTIVE_REPLY_PANE_TWO_51234\n\nSecond paragraph."
	forbidden := []string{
		"DISTINCTIVE_SECRET_PROMPT_ONE_88412",
		"DISTINCTIVE_SECRET_PROMPT_TWO_99523",
		"FAKE_OSC_PROMPT_SHOULD_NEVER_LEAK",
	}
	pairedDesktop := paired.Principal{DeviceID: "dev_peer", Scope: "runtime", Grants: []string{"pairing-admin", "desktop-control"}}
	mobileClient := paired.Principal{DeviceID: "dev_phone", Scope: "mobile"}

	for _, principal := range []paired.Principal{pairedDesktop, mobileClient} {
		// Paired/mobile clients MUST be forbidden from calling owner-local hook methods.
		reqBytes, _ := json.Marshal(localrpc.Request{
			ID:     "forbid-1",
			Method: "gorca.agentHooks.localTitles",
		})
		respBytes, err := s.servePaired(paired.WithPrincipal(ctx, principal), nil, reqBytes)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(respBytes), `"forbidden"`) {
			t.Fatalf("expected forbidden for principal %s calling localTitles, got %s", principal.Scope, string(respBytes))
		}

		// Audit session.tabs.list, session.tabs.listAll, worktree.ps, terminal.list, terminal.agentStatus.
		wtParam, _ := json.Marshal(map[string]string{"worktree": "id:" + wtID})
		termParam, _ := json.Marshal(map[string]string{"terminal": "term_pane1"})
		checks := []localrpc.Request{
			{ID: "c1", Method: "session.tabs.list", Params: wtParam},
			{ID: "c2", Method: "session.tabs.listAll", Params: []byte(`{}`)},
			{ID: "c3", Method: "worktree.ps", Params: []byte(`{}`)},
			{ID: "c4", Method: "terminal.list", Params: []byte(`{}`)},
			{ID: "c5", Method: "terminal.agentStatus", Params: termParam},
		}
		replyIn := map[string]bool{}
		for _, chk := range checks {
			rawReq, _ := json.Marshal(chk)
			outBytes, sErr := s.servePaired(paired.WithPrincipal(ctx, principal), nil, rawReq)
			if sErr != nil {
				t.Fatal(sErr)
			}
			for _, needle := range forbidden {
				if strings.Contains(string(outBytes), needle) {
					t.Fatalf("LEAK in %s for %s: found %q in %s", chk.Method, principal.Scope, needle, string(outBytes))
				}
			}
			replyIn[chk.Method] = strings.Contains(string(outBytes), "DISTINCTIVE_REPLY_PANE_TWO_51234")
			if replyIn[chk.Method] {
				want, _ := json.Marshal(pane2Reply)
				if !strings.Contains(string(outBytes), string(want)) {
					t.Fatalf("%s for %s shares the reply un-normalized: %s", chk.Method, principal.Scope, string(outBytes))
				}
			}
		}
		for _, method := range []string{"worktree.ps", "session.tabs.list", "session.tabs.listAll"} {
			if !replyIn[method] {
				t.Fatalf("%s for %s should carry pane2's finished-turn reply", method, principal.Scope)
			}
		}
		if replyIn["terminal.agentStatus"] || replyIn["terminal.list"] {
			t.Fatalf("pane1's working status or the terminal list carried another pane's reply for %s", principal.Scope)
		}
	}

	// Confirm shared snapshot AND streaming subscription update payloads (`session.tabs.subscribe` / `subscribeAll`)
	// expose accurate per-handle hook status while excluding every prompt and derived title!
	var capturedFrames [][]byte
	var framesMu sync.Mutex
	capture := func(b []byte) {
		framesMu.Lock()
		capturedFrames = append(capturedFrames, append([]byte(nil), b...))
		framesMu.Unlock()
	}
	s.tabSubsMu.Lock()
	s.tabSubs = append(s.tabSubs,
		&sessionTabSubscriber{sendOverride: capture, reqID: "sub-wt", subID: "s1", worktree: wtID, all: false},
		&sessionTabSubscriber{sendOverride: capture, reqID: "sub-all", subID: "s2", all: true},
	)
	s.tabSubsMu.Unlock()
	s.broadcastSessionTabsUpdated(wtID)

	framesMu.Lock()
	// One frame per subscriber at least: a broadcast the hook events above
	// started in their own goroutines can still land here, and its frames must
	// be just as clean.
	if len(capturedFrames) < 2 {
		t.Fatalf("expected a subscription update frame per subscriber, got %d", len(capturedFrames))
	}
	for _, frame := range capturedFrames {
		for _, needle := range forbidden {
			if strings.Contains(string(frame), needle) {
				t.Fatalf("LEAK in subscription update frame: found %q in %s", needle, string(frame))
			}
		}
	}
	framesMu.Unlock()

	// Agent alerts carry what Orca's buildNotificationOptions words them from: the workspace
	// labels, the agent and its state in the title, and the finished turn's reply (whitespace
	// collapsed, 180 characters) as the body. They never carry a prompt, a derived title, or
	// untrusted OSC text; pane1 is still working, so it has no alert.
	alerts := s.mobileNotifications.missed(0, nil)
	repoLabel, worktreeLabel := s.notificationWorkspaceLabels(wtID, "unused")
	if len(alerts) != 1 || alerts[0].WorktreeID != wtID ||
		alerts[0].Title != repoLabel+" / "+worktreeLabel+" - OMP finished" ||
		alerts[0].Body != "DISTINCTIVE_REPLY_PANE_TWO_51234 Second paragraph." {
		t.Fatalf("agent alerts = %+v", alerts)
	}
	for _, needle := range forbidden {
		if strings.Contains(alerts[0].Title+alerts[0].Body, needle) {
			t.Fatalf("LEAK in agent alert: found %q in %+v", needle, alerts[0])
		}
	}

	snap := s.catalog.savedTabsSnapshot(wtID)
	statusByHandle := map[string]string{}
	for _, tab := range snap.Tabs {
		if tab.AgentStatus != nil {
			statusByHandle[tab.PtyID] = tab.AgentStatus.State
		}
	}
	if statusByHandle["term_pane1"] != "working" || statusByHandle["term_pane2"] != "done" {
		t.Fatalf("expected isolated hook statuses working/done, got %+v", statusByHandle)
	}
}

func TestTerminalAgentHandoff(t *testing.T) {
	// The real ~/.claude and ~/.codex stay untouched while this runs.
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	s, ptys, _, wtID := newTestAgentHookEnv(t)
	ctx := t.Context()
	if _, err := s.agentHooks.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	const handle = "term_handoff"
	shellPID := uint32(os.Getpid())
	auth := registerSimulatedPTY(t, s, ptys, handle, "inc_handoff", "tab_handoff", wtID, t.TempDir(), shellPID)
	send := func(provider, kind, session, turn, title string) {
		t.Helper()
		ev := agenthooks.EventRequest{
			Version: 1, Provider: provider, Kind: kind, SessionID: session, TurnID: turn, TitleSource: title,
		}
		if code := s.agentHooks.IngestEvent(ctx, auth, ev); code != http.StatusOK {
			t.Fatalf("%s %s hook: HTTP %d", provider, kind, code)
		}
	}
	check := func(agent, state, title string) {
		t.Helper()
		snap := s.catalog.savedTabsSnapshot(wtID)
		for _, tab := range snap.Tabs {
			if tab.Terminal != handle {
				continue
			}
			if st := tab.AgentStatus; (agent == "" && st != nil) ||
				(agent != "" && (st == nil || st.AgentType != agent || st.State != state)) {
				t.Fatalf("agent status = %+v, want %q %q", st, agent, state)
			}
			if got := s.agentHooks.LocalTitles(ctx)[handle]; got != title {
				t.Fatalf("local title = %q, want %q", got, title)
			}
			return
		}
		t.Fatal("terminal missing from snapshot")
	}
	send("codex", agenthooks.KindPromptStart, "codex-session", "codex-turn", "Original task")
	check("codex", "working", "Original task")

	sess, _ := ptys.list(ctx)
	pane := sess[0]
	pane.FgPgid = int32(shellPID)
	pane.LastTitle = "Codex working"
	pane.AgentStatus = `{"agentType":"codex","state":"working"}`
	ptys.upsert(pane)
	check("", "", "") // Codex didn't send SessionEnd or a usable process ID.

	pane.LastTitle = "✳ Review the migration"
	if runtime.GOOS == "darwin" {
		// A new foreground process can take over before Claude's hooks report.
		cmd := exec.CommandContext(ctx, "/bin/sleep", "30")
		cmd.Args[0] = "claude"
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		})
		pane.FgPgid = int32(cmd.Process.Pid)
		ptys.upsert(pane)
		check("claude", "done", "") // Neither the previous hook nor its OSC may win.
	}

	pane.FgPgid, pane.AgentStatus = 0, ""
	ptys.upsert(pane)
	send("claude", agenthooks.KindSessionStart, "claude-session", "", "")
	check("claude", "done", "")
	send("claude", agenthooks.KindPromptStart, "claude-session", "claude-turn", "Review the migration")
	check("claude", "working", "Review the migration")
	send("claude", agenthooks.KindTurnEnd, "claude-session", "claude-turn", "")
	check("claude", "done", "Review the migration")
}

func TestAgentHookAuthRejectionReplayOrderingRestartAndDisable(t *testing.T) {
	s, ptyHarness, root, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)

	cwd := t.TempDir()
	auth := registerSimulatedPTY(t, s, ptyHarness, "term_fenced", "inc_live", "tab_f", wtID, cwd, 2001)

	// 1. Unauthorized token, non-loopback IP, wrong version, unknown provider, and oversized body fail closed.
	validBody, _ := json.Marshal(agenthooks.EventRequest{
		Version:     1,
		Provider:    agenthooks.ProviderCodex,
		Kind:        agenthooks.KindPromptStart,
		SessionID:   "sess_1",
		TurnID:      "turn_1",
		TitleSource: "First Codex Task",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", "ghk_wrong", validBody); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on bad token, got %d", rr.Code)
	}
	if rr := postHookHTTP(s.agentHooks, "192.168.1.40:51000", auth, validBody); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-loopback remote addr, got %d", rr.Code)
	}
	badProvider, _ := json.Marshal(agenthooks.EventRequest{Version: 1, Provider: "unknown", Kind: agenthooks.KindWorking})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, badProvider); rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unlisted provider, got %d", rr.Code)
	}
	oversize := bytes.Repeat([]byte("a"), agenthooks.MaxRequestBodyBytes+128)
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, oversize); rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized request, got %d", rr.Code)
	}

	// 2. Replay & out-of-order Stop fence: Turn 1 starts, Turn 2 starts, then late Turn 1 Stop arrives -> MUST NOT clear Turn 2!
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, validBody); rr.Code != http.StatusOK {
		t.Fatalf("turn_1 start failed: %d", rr.Code)
	}
	turn2Start, _ := json.Marshal(agenthooks.EventRequest{
		Version:     1,
		Provider:    agenthooks.ProviderCodex,
		Kind:        agenthooks.KindPromptStart,
		SessionID:   "sess_1",
		TurnID:      "turn_2",
		TitleSource: "Second Codex Task Should Not Overwrite First Title",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, turn2Start); rr.Code != http.StatusOK {
		t.Fatalf("turn_2 start failed: %d", rr.Code)
	}
	lateTurn1Stop, _ := json.Marshal(agenthooks.EventRequest{
		Version:   1,
		Provider:  agenthooks.ProviderCodex,
		Kind:      agenthooks.KindTurnEnd,
		SessionID: "sess_1",
		TurnID:    "turn_1",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, lateTurn1Stop); rr.Code != http.StatusAccepted {
		t.Fatalf("expected late turn_1 stop to be fenced (202), got %d", rr.Code)
	}

	sessSnap, _ := ptyHarness.list(ctx)
	det := s.agentHooks.LookupStatus(sessSnap[0])
	if det == nil || det.State != "working" {
		t.Fatalf("late turn_1 Stop wrongly cleared turn_2 working state: %+v", det)
	}
	if titles := s.agentHooks.LocalTitles(ctx); titles["term_fenced"] != "First Codex Task" {
		t.Fatalf("follow-up turn overwrote sticky first derived title: %+v", titles)
	}

	// 2b. Delayed async UserPromptSubmit landing AFTER synchronous Stop for the same prompt_id
	// must derive FirstDerivedTitle without reopening the ended turn into stuck "working"!
	authFast := registerSimulatedPTY(t, s, ptyHarness, "term_async_claude", "inc_fast", "tab_fast", wtID, cwd, 2099)
	fastStopFirst, _ := json.Marshal(agenthooks.EventRequest{
		Version:   1,
		Provider:  agenthooks.ProviderClaude,
		Kind:      agenthooks.KindTurnEnd,
		SessionID: "sess_fast",
		TurnID:    "prompt_fast_1",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", authFast, fastStopFirst); rr.Code != http.StatusOK {
		t.Fatalf("fast Stop failed: %d", rr.Code)
	}
	delayedAsyncPrompt, _ := json.Marshal(agenthooks.EventRequest{
		Version:     1,
		Provider:    agenthooks.ProviderClaude,
		Kind:        agenthooks.KindPromptStart,
		SessionID:   "sess_fast",
		TurnID:      "prompt_fast_1",
		TitleSource: "Fast Reply Prompt Title",
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", authFast, delayedAsyncPrompt); rr.Code != http.StatusOK {
		t.Fatalf("delayed async prompt failed: %d", rr.Code)
	}
	if titles := s.agentHooks.LocalTitles(ctx); titles["term_async_claude"] != "Fast Reply Prompt Title" {
		t.Fatalf("delayed async prompt did not populate derived title: %+v", titles)
	}
	pid2099 := uint32(2099)
	if detFast := s.agentHooks.LookupStatus(ptyhost.Session{SessionID: "term_async_claude", IncarnationID: "inc_fast", PID: &pid2099, IsAlive: true}); detFast == nil || detFast.State != "done" {
		t.Fatalf("delayed async UserPromptSubmit reopened ended turn into %+v (want done)", detFast)
	}

	// 3. Daemon restart contract:
	// Case A: Live incarnation + intact replay fence recovers across daemon restart,
	// AND a queued pre-restart Stop delivered after a post-restart prompt does NOT clear the new turn!
	oldRuntimeID := s.id
	s.id = "rt_restarted_daemon"
	restarted := newAgentHookManager(s, root)
	restarted.listLiveSessions = ptyHarness.list
	restarted.mu.Lock()
	restarted.receiverHealthy = true
	restarted.startedAtMS = 2000
	restarted.mu.Unlock()
	restarted.recoverBindings(ctx)
	s.agentHooks = restarted

	postRestartPrompt, _ := json.Marshal(agenthooks.EventRequest{
		Version:         1,
		Provider:        agenthooks.ProviderCodex,
		Kind:            agenthooks.KindPromptStart,
		SessionID:       "sess_1",
		TurnID:          "turn_3",
		TargetRuntimeID: s.id,
		HookStartedAtMS: 2050,
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, postRestartPrompt); rr.Code != http.StatusOK {
		t.Fatalf("post-restart prompt failed on recovered binding: %d", rr.Code)
	}

	queuedPreRestartStop, _ := json.Marshal(agenthooks.EventRequest{
		Version:         1,
		Provider:        agenthooks.ProviderCodex,
		Kind:            agenthooks.KindTurnEnd,
		SessionID:       "sess_1",
		TargetRuntimeID: s.id, // even after reading new receiver.json, HookStartedAtMS < restarted.startedAtMS!
		HookStartedAtMS: 1500,
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, queuedPreRestartStop); rr.Code != http.StatusAccepted {
		t.Fatalf("queued pre-restart Stop was not fenced: %d", rr.Code)
	}
	_ = oldRuntimeID
	var fencedSess ptyhost.Session
	sessSnap, _ = ptyHarness.list(ctx)
	for _, item := range sessSnap {
		if item.SessionID == "term_fenced" {
			fencedSess = item
		}
	}
	if det := s.agentHooks.LookupStatus(fencedSess); det == nil || det.State != "working" {
		t.Fatalf("queued pre-restart Stop cleared post-restart turn: %+v", det)
	}

	// Case B: Unfenced binding (agent omitted sessionId/turnId) MUST be revoked across daemon restart!
	authUnfenced := registerSimulatedPTY(t, s, ptyHarness, "term_unfenced", "inc_unf", "tab_u", wtID, cwd, 2002)
	unfencedEvent, _ := json.Marshal(agenthooks.EventRequest{
		Version:  1,
		Provider: agenthooks.ProviderClaude,
		Kind:     agenthooks.KindPromptStart,
		// No SessionID and no TurnID -> FenceComplete = false!
	})
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", authUnfenced, unfencedEvent); rr.Code != http.StatusOK {
		t.Fatalf("unfenced live event failed: %d", rr.Code)
	}

	// Case C: Stale incarnation & cross-profile bindings MUST be revoked across restart!
	authStaleInc := registerSimulatedPTY(t, s, ptyHarness, "term_staleinc", "inc_old", "tab_s", wtID, cwd, 2003)
	pid2003 := uint32(2003)
	ptyHarness.upsert(ptyhost.Session{SessionID: "term_staleinc", IncarnationID: "inc_new", PID: &pid2003, CWD: &cwd, IsAlive: true})

	restarted2 := newAgentHookManager(s, root)
	restarted2.listLiveSessions = ptyHarness.list
	restarted2.mu.Lock()
	restarted2.receiverHealthy = true
	restarted2.mu.Unlock()
	restarted2.recoverBindings(ctx)
	s.agentHooks = restarted2

	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", authUnfenced, unfencedEvent); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected unfenced binding to be revoked on restart (401), got %d", rr.Code)
	}
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", authStaleInc, validBody); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected stale-incarnation binding to be revoked on restart (401), got %d", rr.Code)
	}

	// 4. Disable revokes live bindings BEFORE disk cleanup; re-enable rejects pre-disable token!
	cleanupSawLiveBindings := false
	s.agentHooks.removeAdapters = func() ([]agenthooks.ProviderStatus, error) {
		s.agentHooks.mu.Lock()
		cleanupSawLiveBindings = len(s.agentHooks.byHandle) > 0
		s.agentHooks.mu.Unlock()
		return nil, nil
	}
	if _, err := s.agentHooks.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if cleanupSawLiveBindings {
		t.Fatal("SetEnabled(false) ran adapter disk cleanup before revoking live bindings")
	}
	if _, err := s.agentHooks.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	if rr := postHookHTTP(s.agentHooks, "127.0.0.1:51000", auth, postRestartPrompt); rr.Code != http.StatusUnauthorized {
		t.Fatalf("re-enable accepted revoked pre-disable token: %d", rr.Code)
	}
}

func TestAgentHookMobileNotifications(t *testing.T) {
	t.Setenv("ORCA_MOBILE_PUSH_MODE", "disabled")
	s, ptys, root, worktreeID := newTestAgentHookEnv(t)
	s.mobileNotifications = newMobileNotifications(s)
	ctx := context.Background()
	if _, err := s.agentHooks.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	n := s.mobileNotifications
	check := func(t *testing.T, m *agentHookManager, auth string, ev agenthooks.EventRequest, code int, state, paneKey string) {
		t.Helper()
		ev.Version = agenthooks.ProtocolVersion
		body, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		// Bypass the sink's short delivery cooldown so it cannot mask a
		// duplicate produced by the hook ingress.
		n.mu.Lock()
		clear(n.last)
		since := n.seq
		n.mu.Unlock()
		if rr := postHookHTTP(m, "127.0.0.1:51000", auth, body); rr.Code != code {
			t.Fatalf("%s: got HTTP %d, want %d", ev.Kind, rr.Code, code)
		}
		alerts := n.missed(since, nil)
		if state == "" {
			if len(alerts) != 0 {
				t.Fatalf("%s: unexpected alerts: %+v", ev.Kind, alerts)
			}
		} else if len(alerts) != 1 || alerts[0].AgentState != state ||
			alerts[0].WorktreeID != worktreeID || alerts[0].PaneKey != paneKey {
			t.Fatalf("%s: got alerts %+v, want one %s alert for %q in %q", ev.Kind, alerts, state, paneKey, worktreeID)
		}
	}

	t.Run("fenced turn routes to split leaf", func(t *testing.T) {
		const handle, tab, leaf = "term_alerts", "parent-tab", "06962552-759a-4f6f-8544-6f1078323ec4"
		auth := registerSimulatedPTY(t, s, ptys, handle, "inc_alerts", tab, worktreeID, t.TempDir(), 2101)
		rec, ok := s.terminal.readTerminalTabRecord(handle)
		if !ok {
			t.Fatal("missing terminal identity")
		}
		rec.LeafID = leaf
		raw, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, handle+".json"), raw); err != nil {
			t.Fatal(err)
		}

		send := func(kind, turn string, timestamp int64, status int, alert string) {
			t.Helper()
			check(t, s.agentHooks, auth, agenthooks.EventRequest{
				Provider: agenthooks.ProviderCodex, Kind: kind, SessionID: "codex_alerts",
				TurnID: turn, HookStartedAtMS: timestamp,
			}, status, alert, tab+":"+leaf)
		}
		check(t, s.agentHooks, "ghk_wrong", agenthooks.EventRequest{
			Provider: agenthooks.ProviderCodex, Kind: agenthooks.KindWaiting,
			SessionID: "codex_alerts", TurnID: "turn-1",
		}, http.StatusUnauthorized, "", "")
		send(agenthooks.KindSessionStart, "", 100, http.StatusOK, "")
		send(agenthooks.KindTurnEnd, "", 110, http.StatusOK, "")
		send(agenthooks.KindPromptStart, "turn-1", 200, http.StatusOK, "")
		send(agenthooks.KindWorking, "turn-1", 210, http.StatusOK, "")
		send(agenthooks.KindWaiting, "turn-1", 220, http.StatusOK, "needs-input")
		send(agenthooks.KindWaiting, "turn-1", 220, http.StatusOK, "")
		send(agenthooks.KindBlocked, "turn-1", 230, http.StatusOK, "")
		send(agenthooks.KindWorking, "turn-1", 240, http.StatusOK, "")
		send(agenthooks.KindWaiting, "turn-1", 220, http.StatusOK, "")
		send(agenthooks.KindPromptStart, "turn-2", 300, http.StatusOK, "")
		send(agenthooks.KindTurnEnd, "", 250, http.StatusAccepted, "")
		send(agenthooks.KindTurnEnd, "turn-1", 250, http.StatusAccepted, "")
		send(agenthooks.KindSessionEnd, "turn-1", 260, http.StatusAccepted, "")
		send(agenthooks.KindTurnEnd, "turn-2", 310, http.StatusOK, "finished")
		send(agenthooks.KindTurnEnd, "turn-2", 310, http.StatusOK, "")
		send(agenthooks.KindWaiting, "turn-2", 305, http.StatusOK, "")
		send(agenthooks.KindSessionEnd, "turn-2", 315, http.StatusOK, "")
	})

	t.Run("fast Claude completion survives late prompt and replay", func(t *testing.T) {
		auth := registerSimulatedPTY(t, s, ptys, "term_fast_alert", "inc_fast_alert", "", worktreeID, t.TempDir(), 2102)
		ev := agenthooks.EventRequest{Provider: agenthooks.ProviderClaude, SessionID: "claude_alerts"}
		ev.Kind = agenthooks.KindSessionStart
		check(t, s.agentHooks, auth, ev, http.StatusOK, "", "")
		ev.Kind, ev.TurnID = agenthooks.KindTurnEnd, "fast-prompt"
		check(t, s.agentHooks, auth, ev, http.StatusOK, "finished", "")
		ev.Kind = agenthooks.KindPromptStart
		check(t, s.agentHooks, auth, ev, http.StatusOK, "", "")
		restored := newAgentHookManager(s, root)
		restored.listLiveSessions = ptys.list
		restored.recoverBindings(ctx)
		ev.Kind = agenthooks.KindTurnEnd
		check(t, restored, auth, ev, http.StatusOK, "", "")
	})

	t.Run("Claude failure is an alert diagnostic, not a reply", func(t *testing.T) {
		const handle, inc = "term_claude_failure", "inc_claude_failure"
		auth := registerSimulatedPTY(t, s, ptys, handle, inc, "", worktreeID, t.TempDir(), 2104)
		start := agenthooks.EventRequest{Provider: agenthooks.ProviderClaude, Kind: agenthooks.KindPromptStart, SessionID: "claude_failure", TurnID: "prompt-1"}
		check(t, s.agentHooks, auth, start, http.StatusOK, "", "")
		failure := agenthooks.NormalizeClaudePayload([]byte(`{"hook_event_name":"StopFailure","session_id":"claude_failure","prompt_id":"prompt-1","error_details":"Claude API is unavailable."}`), "", 0)
		if failure == nil {
			t.Fatal("missing Claude failure event")
		}
		n.mu.Lock()
		since := n.seq
		n.mu.Unlock()
		check(t, s.agentHooks, auth, *failure, http.StatusOK, "finished", "")
		alerts := n.missed(since, nil)
		if len(alerts) != 1 || alerts[0].Body != "Claude API is unavailable." || !strings.Contains(alerts[0].Title, "failed") {
			t.Fatalf("expected failure alert with diagnostic, got %+v", alerts)
		}
		reply, _, endedAt := s.agentHooks.automationTurnReceipt(handle, inc, 0)
		if endedAt == 0 || reply != "" {
			t.Fatalf("automation receipt: got reply %q, ended at %d; want an ended turn with no reply", reply, endedAt)
		}
	})

	t.Run("ordered Omp approval outside task", func(t *testing.T) {
		auth := registerSimulatedPTY(t, s, ptys, "term_omp_alert", "inc_omp_alert", "", worktreeID, t.TempDir(), 2103)
		send := func(kind string, seq, run uint64, status int, alert string) {
			t.Helper()
			check(t, s.agentHooks, auth, agenthooks.EventRequest{
				Provider: agenthooks.ProviderOmp, Kind: kind, SessionID: "omp_alerts", Seq: seq, RunGen: run,
			}, status, alert, "")
		}
		send(agenthooks.KindSessionStart, 1, 0, http.StatusOK, "")
		send(agenthooks.KindBlocked, 2, 0, http.StatusOK, "needs-input")
		send(agenthooks.KindBlocked, 2, 0, http.StatusAccepted, "")
		send(agenthooks.KindTurnEnd, 3, 0, http.StatusOK, "")
		send(agenthooks.KindPromptStart, 4, 1, http.StatusOK, "")
		send(agenthooks.KindTurnEnd, 5, 1, http.StatusOK, "finished")
		send(agenthooks.KindBlocked, 6, 1, http.StatusOK, "needs-input")
		send(agenthooks.KindTurnEnd, 7, 1, http.StatusOK, "")
		send(agenthooks.KindPromptStart, 8, 2, http.StatusOK, "")
		send(agenthooks.KindTurnEnd, 9, 1, http.StatusAccepted, "")
		send(agenthooks.KindTurnEnd, 10, 2, http.StatusOK, "finished")
		send(agenthooks.KindPromptStart, 11, 3, http.StatusOK, "")
		send(agenthooks.KindSessionEnd, 12, 3, http.StatusOK, "")
		send(agenthooks.KindTurnEnd, 13, 3, http.StatusOK, "")
	})
}

func TestAgentHookSessionSwitchSameProviderClearsFirstDerivedTitle(t *testing.T) {
	s, ptys, _, wtID := newTestAgentHookEnv(t)
	ctx := context.Background()
	_, _ = s.agentHooks.SetEnabled(ctx, true)

	const handle = "term_same_provider_switch"
	auth := registerSimulatedPTY(t, s, ptys, handle, "inc_switch", "tab_switch", wtID, t.TempDir(), 2201)
	send := func(kind, session, turn, title string) {
		t.Helper()
		ev := agenthooks.EventRequest{
			Version:     1,
			Provider:    agenthooks.ProviderClaude,
			Kind:        kind,
			SessionID:   session,
			TurnID:      turn,
			TitleSource: title,
		}
		if code := s.agentHooks.IngestEvent(ctx, auth, ev); code != http.StatusOK {
			t.Fatalf("%s (%s) hook: HTTP %d", kind, session, code)
		}
	}

	send(agenthooks.KindPromptStart, "sess_1", "turn_1", "Old Claude task")
	if got := s.agentHooks.LocalTitles(ctx)[handle]; got != "Old Claude task" {
		t.Fatalf("initial title = %q, want %q", got, "Old Claude task")
	}

	// Same provider starts a new session (e.g. /clear or /new): old derived title must clear.
	send(agenthooks.KindSessionStart, "sess_2", "", "")
	if got := s.agentHooks.LocalTitles(ctx)[handle]; got != "" {
		t.Fatalf("title after same-provider session switch = %q, want empty", got)
	}

	send(agenthooks.KindPromptStart, "sess_2", "turn_2", "New Claude task")
	if got := s.agentHooks.LocalTitles(ctx)[handle]; got != "New Claude task" {
		t.Fatalf("title after new session prompt = %q, want %q", got, "New Claude task")
	}

	send(agenthooks.KindSessionEnd, "sess_2", "", "")
	if got := s.agentHooks.LocalTitles(ctx)[handle]; got != "" {
		t.Fatalf("title after session end = %q, want empty", got)
	}
}
