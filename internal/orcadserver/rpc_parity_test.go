package orcadserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func newTestParityServer(t *testing.T) (*runtimeServer, string) {
	t.Helper()
	tmp := t.TempDir()
	candRoot := filepath.Join(tmp, "gorca-cand")
	t.Setenv("HOME", tmp)
	t.Setenv("APPDATA", tmp)
	t.Setenv("ORCA_USER_DATA", filepath.Join(tmp, "empty-orca"))
	t.Setenv("ORCA_USER_DATA_PATH", filepath.Join(tmp, "empty-orca"))

	root, err := candidateRoot(candRoot, "")
	if err != nil {
		t.Fatalf("candidateRoot: %v", err)
	}
	cat, err := openCandidateCatalog(context.Background(), root, "", RunOptions{ParallelDevSnapshot: true})
	if err != nil {
		t.Fatalf("openCandidateCatalog: %v", err)
	}
	ident, err := paired.LoadOrCreateHostIdentity(root)
	if err != nil {
		t.Fatalf("LoadOrCreateHostIdentity: %v", err)
	}
	reg, err := paired.LoadDeviceRegistry(root)
	if err != nil {
		t.Fatalf("LoadDeviceRegistry: %v", err)
	}
	termDir := filepath.Join(root, "terminals")
	_ = orcad.EnsurePrivateDir(termDir)
	s := &runtimeServer{
		id:            "rt_parity_test",
		root:          root,
		endpoint:      "ws://127.0.0.1:6768",
		boundEndpoint: "ws://127.0.0.1:6768",
		advEndpoint:   "ws://127.0.0.1:6768",
		wsPort:        6768,
		identity:      ident,
		registry:      reg,
		stagedReplies: newStagedReplyStore(),
		streamTokens:  newStreamTokenManager(),
		inputSessions: newInputSessionLedger(termDir),
		clipboard:     newClipboardUploadManager(),
		orchestration: newOrchestrationHub(root),
		catalog:       cat,
	}
	s.portForwards = newPortForwardHub(s)
	s.agentSessions = newAgentSessionManager(s)
	t.Cleanup(func() {
		s.agentSessions.Close()
		_ = s.catalog.Close()
	})
	return s, root
}

func TestDevProfileAddsProjectsWithoutImportingInstalledOrca(t *testing.T) {
	ctx := context.Background()
	source := t.TempDir()
	t.Setenv("ORCA_USER_DATA_PATH", source)
	t.Setenv("ORCA_USER_DATA", source)
	if err := os.WriteFile(filepath.Join(source, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	params, err := json.Marshal(map[string]string{"path": project, "kind": "folder"})
	if err != nil {
		t.Fatal(err)
	}

	// A packaged profile copies the installed Orca on first launch without asking.
	opts := RunOptions{AllowDeferredImport: true}
	standalone, err := openCandidateCatalog(ctx, filepath.Join(t.TempDir(), "profile"), "", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = standalone.Close() })
	if standalone.currentStore() == nil || !standalone.state.importedFromOrca {
		t.Fatal("standalone profile should import the installed Orca on first launch")
	}

	// A dev profile starts empty and never imports the installed Orca.
	root := filepath.Join(t.TempDir(), "profile")
	opts.InitEmptyDevProfile = true
	dev, err := openCandidateCatalog(ctx, root, "", opts)
	if err != nil {
		t.Fatal(err)
	}
	if dev.state.importedFromOrca {
		t.Fatal("dev profile imported the installed Orca")
	}
	if _, rpcErr := dev.repoAdd(ctx, params); rpcErr != nil {
		_ = dev.Close()
		t.Fatalf("add project to dev profile: %v", rpcErr)
	}
	_ = dev.Close()
	restarted, err := openCandidateCatalog(ctx, root, "", opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if repos := restarted.currentRepos(); len(repos) != 1 || repos[0].Path != project {
		t.Fatalf("dev project did not survive a restart: %+v", repos)
	}
}

func TestAll1220ShippedRPCMethodsHaveDeterministicHandlersAndPermissions(t *testing.T) {
	if len(baselineRPCCatalog) != 1245 {
		t.Fatalf("baselineRPCCatalog count = %d, want 1245", len(baselineRPCCatalog))
	}
	s, _ := newTestParityServer(t)
	ctx := context.Background()

	runtimeNoGrants := paired.Principal{DeviceID: "dev_rt", Scope: "runtime"}
	runtimeDesktop := paired.Principal{DeviceID: "dev_dc", Scope: "runtime", Grants: []string{"desktop-control"}}
	// Phase 8: bots.* is door-gated for paired desktops by the host access switch grant.
	runtimeBotsHost := paired.Principal{DeviceID: "dev_bots", Scope: "runtime", Grants: []string{BotHostAccessGrant}}
	mobilePrincipal := paired.Principal{DeviceID: "dev_mob", Scope: "mobile"}

	for method, spec := range baselineRPCCatalog {
		// 1. Permission boundary parity across runtime, desktop-control, pairing-admin, and mobile callers
		switch spec.Permission {
		case permPairingAdmin:
			if err := authorizeCallerForMethod(&runtimeDesktop, method); err == nil {
				t.Fatalf("pairing-admin method %s unexpectedly allowed ungranted paired runtime caller", method)
			}
		case "desktop-control":
			if err := authorizeCallerForMethod(&runtimeNoGrants, method); err == nil {
				t.Fatalf("desktop-control method %s unexpectedly allowed ungranted runtime caller", method)
			}
			if err := authorizeCallerForMethod(&runtimeDesktop, method); err != nil {
				t.Fatalf("desktop-control method %s rejected granted runtime caller: %v", method, err)
			}
		case "host-admin", "workspace":
			if strings.HasPrefix(method, "bots.") {
				if err := authorizeCallerForMethod(&runtimeNoGrants, method); err == nil {
					t.Fatalf("bots method %s unexpectedly allowed ungranted paired runtime caller", method)
				}
				if err := authorizeCallerForMethod(&runtimeBotsHost, method); err != nil {
					t.Fatalf("bots method %s rejected granted paired runtime caller: %v", method, err)
				}
			} else if err := authorizeCallerForMethod(&runtimeNoGrants, method); err != nil {
				t.Fatalf("%s method %s rejected paired runtime caller: %v", spec.Permission, method, err)
			}
		}
		if spec.MobileAllow || method == "ui.setWorkspaceNotificationMuted" || method == "agentSession.subscribeAvailability" {
			if err := authorizeCallerForMethod(&mobilePrincipal, method); err != nil {
				t.Fatalf("mobileAllow=true method %s rejected mobile caller: %v", method, err)
			}
		} else {
			if err := authorizeCallerForMethod(&mobilePrincipal, method); err == nil {
				t.Fatalf("mobileAllow=false method %s unexpectedly allowed mobile caller", method)
			}
		}

		// 2. Dispatch every single one of the 1,220 methods over owner local dispatch -> ZERO `method_not_found`,
		// but for the connectors and Orca-cloud features GOrca deliberately does not have (botsRemovedMethod).
		_, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
			ID:     "chk_" + method,
			Method: method,
			Params: json.RawMessage(`{}`),
		})
		removed := botsRemovedMethod(method)
		if rpcErr != nil && rpcErr.Code == "method_not_found" && !removed {
			t.Fatalf("shipped RPC method %q returned method_not_found!", method)
		}
		if removed && (rpcErr == nil || rpcErr.Code != "method_not_found") {
			t.Fatalf("removed RPC method %q must be method_not_found, got %v", method, rpcErr)
		}
	}
}

func TestHeadlessRefusalsRunnableDomainsAndCapabilities(t *testing.T) {
	s, root := newTestParityServer(t)
	ctx := context.Background()

	// 1. Exact baseline headless refusals
	out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "1", Method: "desktop.openWindowInBackground"})
	if rpcErr != nil {
		t.Fatalf("desktop.openWindowInBackground failed: %v", rpcErr)
	}
	if m, _ := out.(map[string]any); m["requested"] != false {
		t.Fatalf("desktop.openWindowInBackground = %#v, want requested=false", out)
	}

	for _, tc := range []struct {
		method   string
		wantCode string
		wantSub  string
	}{
		{"plugins.list", "runtime_error", "Plugin service is not available on this runtime"},
		{"plugins.install", "runtime_error", "Plugin installs are not available on this runtime"},
		{"plugins.open", "runtime_error", "Showing plugin panels is only available in the Orca desktop app"},
		{"updater.check", "remote_update_manual_required", "Updates must be installed manually"},
		{"managedServer.status", "runtime_error", "managed_server_unavailable"},
		{"runtimeEnvironment.wakeRecipeVm", "method_not_found", "Unknown method: runtimeEnvironment.wakeRecipeVm"},
		{"desktopBrowserBridge.attach", "runtime_error", "desktop_browser_bridge_not_served"},
		{"browser.extensionList", "browser_unavailable", "Browser extension management"},
		{"browser.goto", "browser_unavailable", "Browser automation is unavailable"},
		{"computer.click", "unsupported_capability", "Computer use isn't available"},
		{"mobileWeb.bundle.manifest", "invalid_argument", "mobile_web_bundle_unavailable"},
	} {
		_, err := s.dispatchLocal(ctx, localrpc.Request{ID: "ref", Method: tc.method, Params: json.RawMessage(`{"selector":"env_1","environment":"env_1"}`)})
		if err == nil || err.Code != tc.wantCode || !strings.Contains(err.Message, tc.wantSub) {
			t.Fatalf("%s: got err=%v, want code=%s containing %q", tc.method, err, tc.wantCode, tc.wantSub)
		}
	}

	// 2. Updater status & computer capabilities return structured headless status objects
	updOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "upd", Method: "updater.getStatus"})
	if rpcErr != nil {
		t.Fatalf("updater.getStatus: %v", rpcErr)
	}
	rawUpd, _ := json.Marshal(updOut)
	if !strings.Contains(string(rawUpd), `"unsupported-headless-serve"`) {
		t.Fatalf("unexpected updater.getStatus: %s", string(rawUpd))
	}

	_, compErr := s.dispatchLocal(ctx, localrpc.Request{ID: "cmp", Method: "computer.capabilities"})
	if compErr == nil || compErr.Code != "unsupported_capability" {
		t.Fatalf("unexpected computer.capabilities err: %v", compErr)
	}

	// 3. Clipboard chunked upload returns raw string path
	startOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "cb1",
		Method: "clipboard.startImageUpload",
		Params: json.RawMessage(`{"byteLength":4,"mimeType":"image/png","fileName":"clip.png"}`),
	})
	if rpcErr != nil {
		t.Fatalf("clipboard.startImageUpload: %v", rpcErr)
	}
	upID := startOut.(map[string]any)["uploadId"].(string)
	b64 := base64.StdEncoding.EncodeToString([]byte("PNG!"))
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "cb2",
		Method: "clipboard.appendImageUploadChunk",
		Params: json.RawMessage(`{"uploadId":"` + upID + `","dataBase64":"` + b64 + `"}`),
	}); rpcErr != nil {
		t.Fatalf("clipboard.appendImageUploadChunk: %v", rpcErr)
	}
	commitOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "cb3",
		Method: "clipboard.commitImageUpload",
		Params: json.RawMessage(`{"uploadId":"` + upID + `"}`),
	})
	if rpcErr != nil {
		t.Fatalf("clipboard.commitImageUpload: %v", rpcErr)
	}
	savedClipPath, ok := commitOut.(string)
	if !ok || savedClipPath == "" {
		t.Fatalf("clipboard.commitImageUpload must return plain string path, got %T (%#v)", commitOut, commitOut)
	}
	defer os.Remove(savedClipPath)

	// 4. SSH targets, Settings, Automations & Orchestration durability in candidate SQLite / state
	addSSH, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "ssh1",
		Method: "ssh.addTarget",
		Params: json.RawMessage(`{"target":{"label":"devbox","host":"10.0.0.5","port":22,"username":"alice"}}`),
	})
	if rpcErr != nil {
		t.Fatalf("ssh.addTarget: %v", rpcErr)
	}
	targetID := addSSH.(map[string]any)["target"].(orcarpc.SSHTarget).ID
	listSSH, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "ssh2", Method: "ssh.listEditableTargets"})
	if rpcErr != nil || len(listSSH.(map[string]any)["targets"].([]orcarpc.SSHTarget)) != 1 {
		t.Fatalf("ssh.listEditableTargets: %#v err=%v", listSSH, rpcErr)
	}
	if _, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "ssh3", Method: "ssh.removeTarget", Params: json.RawMessage(`{"targetId":"` + targetID + `"}`)}); rpcErr != nil {
		t.Fatalf("ssh.removeTarget: %v", rpcErr)
	}

	// 5. Advertised capabilities behavioral check: structured agent session create + attachments + item detail + rewind + runtime source fence
	repoDir := filepath.Join(t.TempDir(), "demo-repo")
	_ = os.MkdirAll(repoDir, 0o755)
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "init")
	_, rpcErr = s.dispatchLocal(ctx, localrpc.Request{ID: "r1", Method: "repo.add", Params: json.RawMessage(`{"path":` + strconvQuote(repoDir) + `}`)})
	if rpcErr != nil {
		t.Fatalf("repo.add: %v", rpcErr)
	}
	wtList, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "w1", Method: "worktree.list"})
	wtID := wtList.(worktreeList).Worktrees[0].ID

	createdSess, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "as1",
		Method: "agentSession.create",
		Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `,"agent":"claude","title":"CapTest"}`),
	})
	if rpcErr != nil {
		t.Fatalf("agentSession.create: %v", rpcErr)
	}
	sessMap := createdSess.(map[string]any)
	sid := sessMap["sessionId"].(string)

	// Attachment upload capability (`agent-session.attachments.v1`)
	attStart, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "at1",
		Method: "agentSessionAttachment.uploadStart",
		Params: json.RawMessage(`{"sessionId":` + strconvQuote(sid) + `,"name":"note.txt","byteLength":5}`),
	})
	if rpcErr != nil {
		t.Fatalf("uploadStart: %v", rpcErr)
	}
	attUpID := attStart.(map[string]any)["uploadId"].(string)
	_, rpcErr = s.dispatchLocal(ctx, localrpc.Request{
		ID:     "at2",
		Method: "agentSessionAttachment.uploadAppend",
		Params: json.RawMessage(`{"uploadId":` + strconvQuote(attUpID) + `,"dataBase64":` + strconvQuote(base64.StdEncoding.EncodeToString([]byte("hello"))) + `}`),
	})
	if rpcErr != nil {
		t.Fatalf("uploadAppend: %v", rpcErr)
	}
	attCommit, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "at3",
		Method: "agentSessionAttachment.uploadCommit",
		Params: json.RawMessage(`{"uploadId":` + strconvQuote(attUpID) + `}`),
	})
	if rpcErr != nil {
		t.Fatalf("uploadCommit: %v", rpcErr)
	}
	attPath := attCommit.(map[string]any)["path"].(string)
	if !strings.HasPrefix(attPath, root) {
		t.Fatalf("attachment path %q outside candidate root %q", attPath, root)
	}

	// RuntimeSourceFence rejection on mismatched sourceId
	_, fenceErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "fence1",
		Method: "repo.list",
		ExpectedRuntimeSource: &localrpc.ExpectedRuntimeSource{
			SourceID:  "inst_wrong_profile",
			RuntimeID: s.id,
		},
	})
	if fenceErr == nil || fenceErr.Code != "runtime_source_mismatch" {
		t.Fatalf("expected runtime_source_mismatch, got %v", fenceErr)
	}
}

func TestSidecarSQLiteImportHydrationAndRollback(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("APPDATA", tmp)
	srcRoot := filepath.Join(tmp, "orca-src")
	candRoot := filepath.Join(tmp, "gorca-cand")
	if err := os.MkdirAll(srcRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create `agent-session-domain.db` + `terminal-history/term_imported.txt` in source root
	asDB, err := sql.Open("sqlite", filepath.Join(srcRoot, "agent-session-domain.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = asDB.Exec(`
		CREATE TABLE agent_session_records(session_id TEXT PRIMARY KEY, record_json TEXT NOT NULL);
		INSERT INTO agent_session_records(session_id, record_json) VALUES ('as_legacy_1', '{"agent":"claude","title":"Imported Claude Chat","location":{"workspaceId":"wt_demo"}}');
		CREATE TABLE journal_items(session_id TEXT NOT NULL, item_id TEXT NOT NULL, wire_json TEXT NOT NULL);
		INSERT INTO journal_items(session_id, item_id, wire_json) VALUES ('as_legacy_1', 'it_1', '{"id":"it_1","kind":"assistant","text":"Hello from imported Orca session!"}');
	`)
	_ = asDB.Close()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(srcRoot, "terminal-history"), 0o700)
	_ = os.WriteFile(filepath.Join(srcRoot, "terminal-history", "term_legacy_1.txt"), []byte("imported terminal scrollback line\n"), 0o600)

	// Seed host identity on source so ConfirmCutover rotates & seals rollback bundle
	origIdent, err := paired.LoadOrCreateHostIdentity(srcRoot)
	if err != nil {
		t.Fatal(err)
	}

	// Run candidate server boot / catalog import with ConfirmCutover=true
	root, err := candidateRoot(candRoot, srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := openCandidateCatalog(ctx, root, srcRoot, RunOptions{ConfirmCutover: true})
	if err != nil {
		t.Fatalf("openCandidateCatalog import: %v", err)
	}
	ident, _ := paired.LoadOrCreateHostIdentity(root)
	reg, _ := paired.LoadDeviceRegistry(root)
	s := &runtimeServer{
		id:            "rt_imp",
		root:          root,
		identity:      ident,
		registry:      reg,
		clipboard:     newClipboardUploadManager(),
		orchestration: newOrchestrationHub(root),
		catalog:       cat,
	}
	s.agentSessions = newAgentSessionManager(s)
	t.Cleanup(func() {
		s.agentSessions.Close()
		_ = s.catalog.Close()
	})

	// Verify imported structured session + journal item hydrated cleanly!
	histOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{ID: "h1", Method: "agentSession.history", Params: json.RawMessage(`{}`)})
	if rpcErr != nil {
		t.Fatalf("agentSession.history: %v", rpcErr)
	}
	rawHist, _ := json.Marshal(histOut)
	if !strings.Contains(string(rawHist), "Imported Claude Chat") {
		t.Fatalf("expected imported session in history, got %s", string(rawHist))
	}

	// Verify imported terminal-history scrollback is readable via `session.readTerminalScrollback`!
	sbOut, rpcErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "sb1",
		Method: "session.readTerminalScrollback",
		Params: json.RawMessage(`{"ptyId":"term_legacy_1"}`),
	})
	if rpcErr != nil {
		t.Fatalf("readTerminalScrollback: %v", rpcErr)
	}
	if !strings.Contains(sbOut.(map[string]any)["content"].(string), "imported terminal scrollback line") {
		t.Fatalf("unexpected scrollback output: %#v", sbOut)
	}

	// Verify RollbackSourceCutover restores source host identity cleanly!
	if err := profile.RollbackSourceCutover(ctx, root, srcRoot); err != nil {
		t.Fatalf("RollbackSourceCutover: %v", err)
	}
	restoredIdent, err := paired.LoadOrCreateHostIdentity(srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	if restoredIdent.PublicKeyB64 != origIdent.PublicKeyB64 {
		t.Fatalf("restored source public key %q != original %q", restoredIdent.PublicKeyB64, origIdent.PublicKeyB64)
	}
}

func TestAdversarialSecurityAndDurabilityRegressions(t *testing.T) {
	s, root := newTestParityServer(t)
	ctx := context.Background()

	repoDir := filepath.Join(t.TempDir(), "adv-repo")
	_ = os.MkdirAll(repoDir, 0o755)
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "init")
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "config", "user.email", "adv@example.com")
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "config", "user.name", "Adv")
	_ = os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("line one\nline two\n"), 0o644)
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "add", "hello.txt")
	_, _, _ = runGitCommand(ctx, repoDir, 5e9, "commit", "-m", "initial commit")

	if _, err := s.dispatchLocal(ctx, localrpc.Request{ID: "r1", Method: "repo.add", Params: json.RawMessage(`{"path":` + strconvQuote(repoDir) + `}`)}); err != nil {
		t.Fatalf("repo.add: %v", err)
	}
	wtList, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "w1", Method: "worktree.list"})
	wtID := wtList.(worktreeList).Worktrees[0].ID

	// 1. Path traversal / unsafe identifier rejections
	if _, err := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "trav1",
		Method: "agentSession.create",
		Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `,"sessionId":"../escaped","agent":"claude"}`),
	}); err == nil || err.Code != "invalid_argument" {
		t.Fatalf("expected invalid_argument for ../ sessionId, got %v", err)
	}
	if _, err := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "trav2",
		Method: "agentSession.delete",
		Params: json.RawMessage(`{"sessionId":"../escaped"}`),
	}); err == nil || err.Code != "invalid_argument" {
		t.Fatalf("expected invalid_argument for ../ delete sessionId, got %v", err)
	}
	if _, err := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "trav3",
		Method: "terminal.rename",
		Params: json.RawMessage(`{"terminal":"../outside","title":"bad"}`),
	}); err == nil || err.Code != "terminal_not_found" {
		t.Fatalf("expected terminal_not_found for ../ handle, got %v", err)
	}
	sbTrav, sbErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "trav4",
		Method: "session.readTerminalScrollback",
		Params: json.RawMessage(`{"ptyId":"a.b"}`),
	})
	if sbErr != nil || sbTrav.(map[string]any)["exists"] != false {
		t.Fatalf("expected exists=false for dotted scrollback ptyId, got %#v err=%v", sbTrav, sbErr)
	}

	// 2. Empty ExpectedRuntimeSource rejected with bad_request
	if _, err := s.dispatchLocal(ctx, localrpc.Request{
		ID:                    "f_empty",
		Method:                "repo.list",
		ExpectedRuntimeSource: &localrpc.ExpectedRuntimeSource{},
	}); err == nil || err.Code != "bad_request" {
		t.Fatalf("expected bad_request for empty ExpectedRuntimeSource, got %v", err)
	}

	// 3. Nested secret redaction across settings.get, settings.getAgentLaunch, mcpServers.list, bots.list
	_, _ = s.dispatchLocal(ctx, localrpc.Request{
		ID:     "set1",
		Method: "settings.update",
		Params: json.RawMessage(`{"theme":"dark","openAiApiKey":"sk-secret-123","nested":{"apiToken":"tok-abc","env":{"ANTHROPIC_API_KEY":"sk-ant-999"},"safeLabel":"visible"}}`),
	})
	getSet, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "set2", Method: "settings.get"})
	rawSet, _ := json.Marshal(getSet)
	if strings.Contains(string(rawSet), "sk-secret-123") || strings.Contains(string(rawSet), "tok-abc") || strings.Contains(string(rawSet), "sk-ant-999") {
		t.Fatalf("settings.get leaked secret value: %s", string(rawSet))
	}
	if !strings.Contains(string(rawSet), `"visible"`) || !strings.Contains(string(rawSet), `"dark"`) {
		t.Fatalf("settings.get dropped public fields: %s", string(rawSet))
	}

	_, _ = s.dispatchLocal(ctx, localrpc.Request{
		ID:     "mcp1",
		Method: "mcpServers.add",
		Params: json.RawMessage(`{"name":"demo-mcp","command":"npx","env":{"GITHUB_TOKEN":"ghp_secret_777"}}`),
	})
	mcpList, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "mcp2", Method: "mcpServers.list"})
	rawMCP, _ := json.Marshal(mcpList)
	if strings.Contains(string(rawMCP), "ghp_secret_777") {
		t.Fatalf("mcpServers.list leaked env secret: %s", string(rawMCP))
	}

	_, _ = s.dispatchLocal(ctx, localrpc.Request{
		ID:     "bot1",
		Method: "bots.create",
		Params: json.RawMessage(`{"name":"helper-bot","discordBotToken":"disc_secret_888"}`),
	})
	botList, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "bot2", Method: "bots.list"})
	rawBot, _ := json.Marshal(botList)
	if strings.Contains(string(rawBot), "disc_secret_888") {
		t.Fatalf("bots.list leaked bot token: %s", string(rawBot))
	}

	// 4. Git flag-injection & ext:: remote rejection + real git.blame
	for _, bad := range []struct {
		method string
		params string
	}{
		{"git.createBranch", `{"worktree":` + strconvQuote(wtID) + `,"branch":"--orphan"}`},
		{"git.cherryPick", `{"worktree":` + strconvQuote(wtID) + `,"commit":"--quit"}`},
		{"repo.addRemote", `{"repo":` + strconvQuote(repoDir) + `,"name":"origin","url":"ext::sh -c touch%20pwn"}`},
		{"repo.clone", `{"url":"--upload-pack=evil","path":` + strconvQuote(filepath.Join(t.TempDir(), "dst")) + `}`},
	} {
		if _, err := s.dispatchLocal(ctx, localrpc.Request{ID: "gitbad", Method: bad.method, Params: json.RawMessage(bad.params)}); err == nil || err.Code != "invalid_argument" {
			t.Fatalf("%s failed to reject unsafe git arg (%s): %v", bad.method, bad.params, err)
		}
	}
	blameOut, blameErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "bl1",
		Method: "git.blame",
		Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `,"path":"hello.txt"}`),
	})
	if blameErr != nil {
		t.Fatalf("git.blame failed: %v", blameErr)
	}
	rawBlame, _ := json.Marshal(blameOut)
	if !strings.Contains(string(rawBlame), `"Adv"`) || !strings.Contains(string(rawBlame), `"lineNumber":2`) {
		t.Fatalf("expected real per-line git blame, got %s", string(rawBlame))
	}

	// 5. Staged files.saveBegin / saveChunk / saveCommit writes inside worktree root
	saveBeginOut, sbErr2 := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "fs1",
		Method: "files.saveBegin",
		Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `,"path":"sub/saved.txt"}`),
	})
	if sbErr2 != nil {
		t.Fatalf("files.saveBegin: %v", sbErr2)
	}
	saveID := saveBeginOut.(map[string]any)["saveId"].(string)
	_, _ = s.dispatchLocal(ctx, localrpc.Request{
		ID:     "fs2",
		Method: "files.saveChunk",
		Params: json.RawMessage(`{"saveId":` + strconvQuote(saveID) + `,"content":"staged content!"}`),
	})
	if _, err := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "fs3",
		Method: "files.saveCommit",
		Params: json.RawMessage(`{"saveId":` + strconvQuote(saveID) + `}`),
	}); err != nil {
		t.Fatalf("files.saveCommit: %v", err)
	}
	gotSaved, err := os.ReadFile(filepath.Join(repoDir, "sub", "saved.txt"))
	if err != nil || string(gotSaved) != "staged content!" {
		t.Fatalf("expected staged file content, got %q err=%v", string(gotSaved), err)
	}

	// 6. AgentSession ToolToken: WebSocket principal forbidden, local CLI allowed, persisted across reload, revoked on delete, and worktree.ps + restartImpact status
	created, _ := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "as_sec",
		Method: "agentSession.create",
		Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `,"agent":"claude","title":"SecTest"}`),
	})
	sid := created.(map[string]any)["sessionId"].(string)

	s.agentSessions.mu.Lock()
	rec := s.agentSessions.sessions[sid]
	rec.Status = "running"
	rec.ToolToken = "tt_persisted_123"
	s.agentSessions.toolTokens[rec.ToolToken] = map[string]string{
		"ORCA_AGENT_SESSION_ID": sid,
		"ORCA_WORKSPACE_ID":     wtID,
	}
	s.agentSessions.saveSessionLocked(rec)
	s.agentSessions.mu.Unlock()

	psOut, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "ps1", Method: "worktree.ps", Params: json.RawMessage(`{"worktree":` + strconvQuote(wtID) + `}`)})
	rawPS, _ := json.Marshal(psOut)
	if !strings.Contains(string(rawPS), `"status":"working"`) {
		t.Fatalf("expected worktree.ps status=working for running session, got %s", string(rawPS))
	}
	impOut, _ := s.dispatchLocal(ctx, localrpc.Request{ID: "imp1", Method: "updater.restartImpact"})
	if impOut.(map[string]any)["activeAgentTurns"].(int) != 1 {
		t.Fatalf("expected activeAgentTurns=1, got %#v", impOut)
	}

	wsPrincipal := &paired.Principal{DeviceID: "dev_rt", Scope: "runtime"}
	if _, wsErr, _ := s.agentSessions.dispatch(ctx, wsPrincipal, localrpc.Request{
		ID:     "tc_ws",
		Method: "agentSession.toolCaller",
		Params: json.RawMessage(`{"token":"tt_persisted_123"}`),
	}); wsErr == nil || wsErr.Code != "forbidden" {
		t.Fatalf("expected forbidden for WebSocket agentSession.toolCaller, got %v", wsErr)
	}

	// Reload manager from disk -> ToolToken still valid locally!
	reloadedMgr := newAgentSessionManager(s)
	s.agentSessions = reloadedMgr
	tcLocal, tcErr, _ := s.agentSessions.dispatch(ctx, nil, localrpc.Request{
		ID:     "tc_loc",
		Method: "agentSession.toolCaller",
		Params: json.RawMessage(`{"token":"tt_persisted_123"}`),
	})
	if tcErr != nil || tcLocal.(map[string]any)["env"].(map[string]string)["ORCA_AGENT_SESSION_ID"] != sid {
		t.Fatalf("expected persisted ToolToken to survive manager reload, got %#v err=%v", tcLocal, tcErr)
	}

	// Delete session -> ToolToken immediately revoked!
	if _, delErr := s.dispatchLocal(ctx, localrpc.Request{
		ID:     "del_as",
		Method: "agentSession.delete",
		Params: json.RawMessage(`{"sessionId":` + strconvQuote(sid) + `}`),
	}); delErr != nil {
		t.Fatalf("agentSession.delete: %v", delErr)
	}
	tcAfterVal, tcAfterErr, _ := s.agentSessions.dispatch(ctx, nil, localrpc.Request{
		ID:     "tc_after",
		Method: "agentSession.toolCaller",
		Params: json.RawMessage(`{"token":"tt_persisted_123"}`),
	})
	if tcAfterErr != nil || len(tcAfterVal.(map[string]any)["env"].(map[string]string)) != 0 {
		t.Fatalf("expected empty/nil env after delete, got %#v err=%v", tcAfterVal, tcAfterErr)
	}
	_ = root
}

func TestTerminalAttachmentUploadKeepsFileNameAndBytes(t *testing.T) {
	srv, root := newTestParityServer(t)
	listener, _, err := localrpc.Listen(root)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const token = "terminal-upload-test"
	go func() { _ = localrpc.Serve(ctx, listener, srv.id, token, srv.dispatchLocal) }()
	client := &orcarpc.Client{Local: orcarpc.NewLocalClient(listener.Addr().String(), token)}

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"ảnh sample.bin", bytes.Repeat([]byte{0, 255, 9}, 70<<10)},
		{"empty.txt", nil},
	} {
		path, err := client.StageTerminalAttachment(ctx, tc.body, tc.name)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
		if !strings.HasSuffix(filepath.Base(path), "-"+tc.name) {
			t.Fatalf("uploaded file name changed: %q", path)
		}
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, tc.body) {
			t.Fatalf("uploaded file size = %d, err = %v; want %d bytes", len(got), err, len(tc.body))
		}
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
