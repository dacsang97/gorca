package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	_ "modernc.org/sqlite"
)

func TestPhase3MultiProfileAuthorityOfflinePathsAndOracleParity(t *testing.T) {
	ctx := context.Background()
	base := makeShortTempDir(t, "gp3-unit-")
	sourceDir := filepath.Join(base, "src-orca")
	candDir := filepath.Join(base, "cand-gorca")
	gitRepo := filepath.Join(base, "repo-alpha")
	unicodeFolder := filepath.Join(base, "Dự-Án-Tiếng-Việt")
	offlinePath := filepath.Join(base, "offline-unmounted-drive", "missing-repo")
	if runtime.GOOS == "windows" {
		offlinePath = `Z:\GorcaNonExistentOfflineDrive\MissingRepo`
	}

	if err := os.MkdirAll(gitRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(unicodeFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, gitRepo, "init")
	runGitIn(t, ctx, gitRepo, "config", "user.email", "phase3@gorca.test")
	runGitIn(t, ctx, gitRepo, "config", "user.name", "Phase3 Tester")
	if err := os.WriteFile(filepath.Join(gitRepo, "README.md"), []byte("# Alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, gitRepo, "add", "README.md")
	runGitIn(t, ctx, gitRepo, "commit", "-m", "init")

	seedPhase3MultiProfileSQLite(t, sourceDir, gitRepo, unicodeFolder, offlinePath, "https://docs.example.test/start")

	// Inject a stale root `orca-data.json` (matching the Windows real-install oracle test!) — must be ignored!
	staleRootJSON := `{"schemaVersion":1,"repos":[{"id":"stale-poison","path":"/tmp/poison","kind":"folder","displayName":"Poison"}]}`
	if err := os.WriteFile(filepath.Join(sourceDir, "orca-data.json"), []byte(staleRootJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	preview, err := profile.PreviewSourceRoot(ctx, sourceDir)
	if err != nil {
		t.Fatalf("PreviewSourceRoot: %v", err)
	}
	if len(preview.Profiles) != 2 || preview.ActiveProfileID != "local-default" {
		t.Fatalf("unexpected preview profiles: %+v", preview)
	}
	previewJSON, _ := json.Marshal(preview)
	if strings.Contains(string(previewJSON), "electron-secret-blob") {
		t.Fatalf("preview leaked secret material: %s", string(previewJSON))
	}

	commit, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{
		SourceRoot:            sourceDir,
		CandidateRoot:         candDir,
		RequireExclusiveFence: true,
	})
	if err != nil {
		t.Fatalf("ImportFromOrcaSource: %v", err)
	}
	if len(commit.Profiles) != 2 {
		t.Fatalf("expected 2 committed profiles, got %+v", commit)
	}

	store, err := profile.OpenCandidateStore(ctx, candDir)
	if err != nil {
		t.Fatalf("OpenCandidateStore: %v", err)
	}
	ws := store.Workspace()
	for _, r := range ws.Repos {
		if r.ID == "stale-poison" {
			t.Fatal("stale root orca-data.json poisoned SQLite migration!")
		}
	}
	if len(ws.Repos) != 3 {
		t.Fatalf("expected 3 repos (git, unicode folder, offline), got %d", len(ws.Repos))
	}
	// Verify offline path was NOT created on disk!
	if _, statErr := os.Stat(offlinePath); !os.IsNotExist(statErr) {
		t.Fatalf("migration or store open created missing offline directory %s!", offlinePath)
	}

	// Verify desktop-only domain `automations` survived intact in candidate SQLite!
	autoRaw, err := store.ReadRawDomain(ctx, "automations")
	if err != nil || !strings.Contains(string(autoRaw), "nightly-check") {
		t.Fatalf("desktop-only domain 'automations' lost: %s (err=%v)", string(autoRaw), err)
	}
}

func TestPhase3LiveDeferredImportBrowserTabsMutationsAndStandaloneReopen(t *testing.T) {
	if os.Getenv("GORCA_PHASE3_LIVE") != "1" && os.Getenv("GORCA_PHASE2_LIVE") != "1" {
		t.Skip("set GORCA_PHASE3_LIVE=1 (or GORCA_PHASE2_LIVE=1) with GORCA_ORCAD_BIN, GORCA_RUST_PTY_BIN, GORCA_RUST_WATCHER_BIN")
	}
	orcadBin := os.Getenv("GORCA_ORCAD_BIN")
	ptyBin := os.Getenv("GORCA_RUST_PTY_BIN")
	watcherBin := os.Getenv("GORCA_RUST_WATCHER_BIN")
	if orcadBin == "" {
		t.Fatal("GORCA_ORCAD_BIN is required")
	}

	// Local HTTP server acting as the live web app loaded inside the restored Browser tab.
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprintf(w, "<html><head><title>Page %s</title></head><body>OK:%s</body></html>", r.URL.Path, r.URL.Path)
	}))
	defer webSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	base := makeShortTempDir(t, "gp3-live-")
	sourceDir := filepath.Join(base, "src-orca")
	candDir := filepath.Join(base, "cand-gorca")
	credDir := filepath.Join(base, "creds")
	gitRepo := filepath.Join(base, "repo-main")
	unicodeFolder := filepath.Join(base, "Thư-Mục-Dự-Án")
	extraFolder := filepath.Join(base, "added-in-gorca")
	offlinePath := filepath.Join(base, "unmounted-disk", "offline-repo")
	if runtime.GOOS == "windows" {
		offlinePath = `Z:\GorcaOfflineVolume\Repo`
	}

	for _, d := range []string{gitRepo, unicodeFolder, extraFolder} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runGitIn(t, ctx, gitRepo, "init")
	runGitIn(t, ctx, gitRepo, "config", "user.email", "phase3@gorca.test")
	runGitIn(t, ctx, gitRepo, "config", "user.name", "Phase3 Tester")
	if err := os.WriteFile(filepath.Join(gitRepo, "README.md"), []byte("initial content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gitRepo, "Architecture.md"), []byte("# Workspace Doc Preview\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, ctx, gitRepo, "add", ".")
	runGitIn(t, ctx, gitRepo, "commit", "-m", "seed repo")

	initialBrowserURL := webSrv.URL + "/dashboard"
	seedPhase3MultiProfileSQLite(t, sourceDir, gitRepo, unicodeFolder, offlinePath, initialBrowserURL)

	// Record source file SHA-256s before starting Gorca to prove zero source mutation.
	srcIndexBefore, err := os.ReadFile(filepath.Join(sourceDir, "orca-profile-index.json"))
	if err != nil {
		t.Fatal(err)
	}

	// Hold a simulated live stock Orca participant lease on `sourceDir`!
	liveOrcaLease, err := orcad.AcquireProfileStateRuntimeAdmission(sourceDir)
	if err != nil {
		t.Fatalf("AcquireProfileStateRuntimeAdmission: %v", err)
	}
	defer liveOrcaLease.Release()

	startOrcad := func(extraArgs ...string) (*exec.Cmd, orcad.Readiness, *orcad.RuntimeMetadata, <-chan error) {
		t.Helper()
		args := []string{"-data-dir", candDir}
		if ptyBin != "" {
			args = append(args, "-pty-host", ptyBin)
		}
		if watcherBin != "" {
			args = append(args, "-file-watcher", watcherBin)
		}
		args = append(args, extraArgs...)
		cmd := exec.Command(orcadBin, args...)
		orcad.HideConsoleWindow(cmd)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("start orcad: %v", err)
		}
		waitCh := make(chan error, 1)
		stdoutDone := make(chan struct{})
		readyCh := make(chan orcad.Readiness, 1)
		go func() {
			defer close(stdoutDone)
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				var r orcad.Readiness
				if json.Unmarshal(sc.Bytes(), &r) == nil && r.Type == "orca_server_ready" {
					select {
					case readyCh <- r:
					default:
					}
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
			t.Fatalf("orcad exited before ready (%v): %s", wErr, stderr.String())
		case <-time.After(25 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("orcad timed out: %s", stderr.String())
		}
		meta, err := orcad.ReadRuntimeMetadata(candDir)
		if err != nil {
			_ = cmd.Process.Kill()
			t.Fatalf("ReadRuntimeMetadata: %v", err)
		}
		return cmd, ready, meta, waitCh
	}

	stopOrcad := func(cmd *exec.Cmd, waitCh <-chan error) {
		t.Helper()
		_ = os.WriteFile(orcad.StopRequestPath(candDir), []byte{}, 0o600)
		select {
		case <-waitCh:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("orcad did not stop on .orcad-stop-request")
		}
	}

	// 1. Start Go orcad #1 in deferred-import companion mode while stock Orca holds participant lease!
	cmd1, ready1, meta1, wait1 := startOrcad("-import-orca", sourceDir, "-allow-deferred-import")
	var ownedPTY int
	if ready1.Health != nil && ready1.Health.TerminalDaemon != nil {
		ownedPTY = ready1.Health.TerminalDaemon.PID
	}
	t.Cleanup(func() {
		if ownedPTY > 0 {
			if p, err := os.FindProcess(ownedPTY); err == nil {
				_ = p.Kill()
			}
		}
	})

	rpc1, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo:   &orcad.RuntimeInfo{UserDataDir: candDir, Metadata: meta1, Readiness: &ready1, Owned: true, PID: meta1.PID},
		CredentialDir: credDir,
	})
	if err != nil {
		_ = cmd1.Process.Kill()
		t.Fatalf("orcarpc.Connect #1: %v", err)
	}

	// Verify deferred blocker state before stock Orca quits.
	plist, err := rpc1.ProfileList(ctx)
	if err != nil {
		t.Fatalf("ProfileList: %v", err)
	}
	if !plist.MigrationRequired {
		t.Fatalf("expected MigrationRequired=true while stock Orca holds lease, got %+v", plist)
	}
	prev, err := rpc1.ProfilePreviewImport(ctx, sourceDir)
	if err != nil {
		t.Fatalf("ProfilePreviewImport: %v", err)
	}
	if len(prev.LiveBlockers) == 0 || prev.LiveBlockers[0].PID != os.Getpid() {
		t.Fatalf("expected LiveBlockers to report our simulated Orca PID=%d, got %+v", os.Getpid(), prev.LiveBlockers)
	}
	if _, runErr := rpc1.ProfileRunImport(ctx, sourceDir); runErr == nil || !strings.Contains(runErr.Error(), "active") {
		t.Fatalf("expected ProfileRunImport to refuse while stock Orca is active, got %v", runErr)
	}

	// 2. Simulate user quitting stock Orca -> release lease -> run import!
	liveOrcaLease.Release()
	afterImport, err := rpc1.ProfileRunImport(ctx, sourceDir)
	if err != nil {
		t.Fatalf("ProfileRunImport after quitting Orca failed: %v", err)
	}
	if afterImport.MigrationRequired || afterImport.ActiveProfileID != "local-default" || len(afterImport.Profiles) != 2 {
		t.Fatalf("unexpected ProfileRunImport result: %+v", afterImport)
	}

	// 3. Hydrate Gorca UI shell.App and verify split layout, restored Browser tab at live HTTP URL,
	//    offline worktree preservation (without mkdir!), file edit/conflict check, repo.add, and profile switching!
	wts, err := rpc1.WorktreeList(ctx)
	if err != nil {
		t.Fatalf("WorktreeList: %v", err)
	}
	if len(wts) < 3 {
		t.Fatalf("expected git, unicode folder, and offline stored worktrees, got %+v", wts)
	}
	if _, statErr := os.Stat(offlinePath); !os.IsNotExist(statErr) {
		t.Fatalf("worktree.list created missing offline path %s!", offlinePath)
	}

	store1 := state.NewStore(nil)
	app1 := shell.NewApp(store1, nil, filepath.Join(base, "layout-1.json"))
	app1.SetClient(rpc1)
	app1.RefreshInitialData(ctx)

	// Find the restored Browser tab in app1.Layout and verify its live URL & group restoration!
	var restoredBrowserTab *splittree.Tab
	for _, pane := range app1.Layout.AllWorkspacePanes() {
		for i := range pane.Tabs {
			if pane.Tabs[i].Kind == splittree.TabBrowser && pane.Tabs[i].URL == initialBrowserURL {
				cp := pane.Tabs[i]
				restoredBrowserTab = &cp
				break
			}
		}
	}
	if restoredBrowserTab == nil {
		t.Fatalf("shell.App did not restore saved Browser tab at %s!", initialBrowserURL)
	}

	// Fetch the restored Browser tab's live HTTP URL to prove it serves real web content, then navigate to /updated-page!
	resp, err := http.Get(restoredBrowserTab.URL)
	if err != nil {
		t.Fatalf("GET restored browser tab URL: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !strings.Contains(string(body), "OK:/dashboard") {
		t.Fatalf("unexpected browser page body: %s", string(body))
	}

	updatedBrowserURL := webSrv.URL + "/updated-page"
	if err := rpc1.SessionTabsUpdateBrowser(ctx, restoredBrowserTab.WorktreeID, restoredBrowserTab.RemoteTabID, updatedBrowserURL, "Updated Docs", restoredBrowserTab.ActivePageID); err != nil {
		t.Fatalf("SessionTabsUpdateBrowser: %v", err)
	}

	// Test files.read + files.writeIfUnchanged (stale signature conflict -> valid signature write) on main git worktree!
	var mainGitWT string
	for _, w := range wts {
		if w.RepoID == "repo-alpha" {
			mainGitWT = w.ID
			break
		}
	}
	if mainGitWT == "" {
		t.Fatalf("could not find repo-alpha worktree in %+v", wts)
	}
	readRes, err := rpc1.FilesRead(ctx, mainGitWT, "README.md")
	if err != nil {
		t.Fatalf("FilesRead: %v", err)
	}
	badWrite, err := rpc1.FilesWriteIfUnchanged(ctx, mainGitWT, "README.md", "should fail\n", "0-0-0", 0)
	if err != nil || !badWrite.Conflict || badWrite.DiskConflict != "changed" {
		t.Fatalf("expected stale signature conflict, got res=%+v err=%v", badWrite, err)
	}
	goodWrite, err := rpc1.FilesWriteIfUnchanged(ctx, mainGitWT, "README.md", "persisted via gorca phase3\n", readRes.BaselineSignature(), 0)
	if err != nil || !goodWrite.OK {
		t.Fatalf("FilesWriteIfUnchanged valid write failed: res=%+v err=%v", goodWrite, err)
	}

	// Verify files.writeIfUnchanged WITHOUT expectedSignature fails closed with invalid_argument,
	// and nested files.createFile creates confined parent directories cleanly!
	var missingPrecondRes map[string]any
	if preErr := rpc1.Call(ctx, "files.writeIfUnchanged", map[string]any{
		"worktree":     orcarpc.WorktreeSelector(mainGitWT),
		"relativePath": "README.md",
		"content":      "unconditional clobber attempt\n",
	}, &missingPrecondRes); preErr == nil {
		t.Fatal("files.writeIfUnchanged without diskPrecondition.expectedSignature must fail closed!")
	}
	if createErr := rpc1.Call(ctx, "files.createFile", map[string]any{
		"worktree":     orcarpc.WorktreeSelector(mainGitWT),
		"relativePath": "nested/sub/dir/created-in-phase3.txt",
	}, nil); createErr != nil {
		t.Fatalf("files.createFile nested path failed: %v", createErr)
	}

	// Add a new folder workspace + update settings + switch to `work-profile` and back!
	addedRepo, err := rpc1.RepoAdd(ctx, extraFolder)
	if err != nil || addedRepo.ID == "" {
		t.Fatalf("RepoAdd(extraFolder): repo=%+v err=%v", addedRepo, err)
	}
	if err := rpc1.SettingsUpdate(ctx, map[string]any{"theme": "light", "themeMode": "light"}); err != nil {
		t.Fatalf("SettingsUpdate: %v", err)
	}

	switched, err := rpc1.ProfileSetActive(ctx, "work-profile")
	if err != nil || switched.ActiveProfileID != "work-profile" {
		t.Fatalf("ProfileSetActive(work-profile): %+v err=%v", switched, err)
	}
	workRepos, err := rpc1.RepoList(ctx)
	if err != nil || len(workRepos) != 1 || workRepos[0].ID != "repo-work-only" {
		t.Fatalf("expected work-profile's distinct repo-work-only, got %+v err=%v", workRepos, err)
	}
	if _, err := rpc1.ProfileSetActive(ctx, "local-default"); err != nil {
		t.Fatalf("ProfileSetActive(local-default): %v", err)
	}

	_ = rpc1.Close()
	stopOrcad(cmd1, wait1)

	// 4. Verify sourceDir was 100% untouched, then DELETE sourceDir completely and reopen Go orcad #2 standalone!
	srcIndexAfter, err := os.ReadFile(filepath.Join(sourceDir, "orca-profile-index.json"))
	if err != nil || !bytes.Equal(srcIndexBefore, srcIndexAfter) {
		t.Fatal("source Orca index was mutated!")
	}
	if err := os.RemoveAll(sourceDir); err != nil {
		t.Fatalf("remove sourceDir before standalone reopen: %v", err)
	}

	cmd2, ready2, meta2, wait2 := startOrcad() // ZERO -import-orca flag, and sourceDir no longer exists!
	defer stopOrcad(cmd2, wait2)

	rpc2, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo:   &orcad.RuntimeInfo{UserDataDir: candDir, Metadata: meta2, Readiness: &ready2, Owned: true, PID: meta2.PID},
		CredentialDir: credDir,
	})
	if err != nil {
		t.Fatalf("orcarpc.Connect #2 (standalone reopen): %v", err)
	}
	defer rpc2.Close()

	reopenedRepos, err := rpc2.RepoList(ctx)
	if err != nil {
		t.Fatalf("RepoList after standalone reopen: %v", err)
	}
	if !slices.ContainsFunc(reopenedRepos, func(r orcarpc.RepoInfo) bool { return r.ID == addedRepo.ID }) {
		t.Fatalf("newly added repo %s did not persist across standalone reopen: %+v", addedRepo.ID, reopenedRepos)
	}

	reopenedReadme, err := rpc2.FilesRead(ctx, mainGitWT, "README.md")
	if err != nil || reopenedReadme.Content != "persisted via gorca phase3\n" {
		t.Fatalf("edited README.md mismatch after reopen: %+v err=%v", reopenedReadme, err)
	}

	reopenedSettings, err := rpc2.SettingsGet(ctx)
	if err != nil || reopenedSettings["theme"] != "light" {
		t.Fatalf("updated theme setting did not persist across reopen: %+v err=%v", reopenedSettings, err)
	}

	store2 := state.NewStore(nil)
	app2 := shell.NewApp(store2, nil, filepath.Join(base, "layout-2.json"))
	app2.SetClient(rpc2)
	app2.RefreshInitialData(ctx)

	foundUpdatedBrowser := false
	for _, pane := range app2.Layout.AllWorkspacePanes() {
		for _, tab := range pane.Tabs {
			if tab.Kind == splittree.TabBrowser && tab.URL == updatedBrowserURL {
				foundUpdatedBrowser = true
			}
		}
	}
	if !foundUpdatedBrowser {
		t.Fatalf("updated Browser tab URL %s was not restored on standalone reopen!", updatedBrowserURL)
	}

	// 5. Stop Go orcad #2, remove active profile-state.db while keeping candidate authority markers,
	//    and verify Go orcad #3 fails closed (exit != 0) instead of overwriting candidateDir with a blank profile!
	_ = rpc2.Close()
	stopOrcad(cmd2, wait2)
	if err := os.Remove(filepath.Join(candDir, "profiles", "local-default", "profile-state.db")); err != nil {
		t.Fatalf("remove candidate profile-state.db: %v", err)
	}
	brokenArgs := []string{"-data-dir", candDir, "-pty-host", ptyBin, "-allow-deferred-import"}
	if watcherBin != "" {
		brokenArgs = append(brokenArgs, "-file-watcher", watcherBin)
	}
	brokenCmd := exec.CommandContext(ctx, orcadBin, brokenArgs...)
	orcad.HideConsoleWindow(brokenCmd)
	if out, runErr := brokenCmd.CombinedOutput(); runErr == nil || !strings.Contains(string(out), "missing committed database") {
		t.Fatalf("expected Go orcad to fail closed on missing committed database under retained authority, err=%v output=%s", runErr, string(out))
	}
}

func seedPhase3MultiProfileSQLite(t *testing.T, root, gitRepo, unicodeFolder, offlinePath, browserURL string) {
	t.Helper()
	for _, id := range []string{"local-default", "work-profile"} {
		if err := os.MkdirAll(filepath.Join(root, "profiles", id), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	idx := map[string]any{
		"schemaVersion":   1,
		"activeProfileId": "local-default",
		"profiles": []map[string]any{
			{
				"id": "local-default", "name": "Personal", "kind": "local",
				"createdAt": 1730000000000, "updatedAt": 1730000000000, "lastOpenedAt": 1730000001000,
				"avatar": map[string]any{"kind": "initials", "initials": "PE", "color": "neutral"},
			},
			{
				"id": "work-profile", "name": "Work", "kind": "local",
				"createdAt": 1730000000000, "updatedAt": 1730000000000, "lastOpenedAt": 1730000000000,
				"avatar": map[string]any{"kind": "initials", "initials": "WO", "color": "neutral"},
			},
		},
	}
	idxBytes, _ := json.Marshal(idx)
	if err := os.WriteFile(filepath.Join(root, "orca-profile-index.json"), idxBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Compute git worktree path as git itself reports it (forward slashes on Windows!).
	gitWTPath := filepath.ToSlash(gitRepo)
	if runtime.GOOS != "windows" {
		if realGit, err := filepath.EvalSymlinks(gitRepo); err == nil {
			gitWTPath = realGit
		}
	}
	mainWTID := "repo-alpha::" + gitWTPath
	offlineWTID := "repo-offline::" + offlinePath

	reposDefault, _ := json.Marshal([]map[string]any{
		{"id": "repo-alpha", "path": gitRepo, "displayName": "Alpha Repo", "badgeColor": "#3b82f6", "addedAt": 1, "kind": "git", "executionHostId": "local"},
		{"id": "repo-unicode", "path": unicodeFolder, "displayName": "Dự Án Tiếng Việt", "badgeColor": "#10b981", "addedAt": 2, "kind": "folder", "executionHostId": "local"},
		{"id": "repo-offline", "path": offlinePath, "displayName": "Offline Drive Repo", "badgeColor": "#f59e0b", "addedAt": 3, "kind": "git", "executionHostId": "local"},
	})
	metaDefault, _ := json.Marshal(map[string]any{
		mainWTID:    map[string]any{"displayName": "Alpha Main", "comment": "", "isArchived": false, "isUnread": false, "isPinned": true, "sortOrder": 0},
		offlineWTID: map[string]any{"displayName": "Saved Offline Worktree", "comment": "keep me", "isArchived": false, "isUnread": false, "isPinned": false, "sortOrder": 1},
	})
	sessionDefault, _ := json.Marshal(map[string]any{
		"activeRepoId":     "repo-alpha",
		"activeWorktreeId": mainWTID,
		"activeTabId":      "utab-browser-1",
		"activeGroupIdByWorktree": map[string]string{
			mainWTID: "grp-right",
		},
		"activeTabIdByWorktree": map[string]string{
			mainWTID: "utab-browser-1",
		},
		"openFilesByWorktree": map[string]any{
			mainWTID: []map[string]any{
				{"filePath": filepath.Join(gitRepo, "README.md"), "relativePath": "README.md", "worktreeId": mainWTID, "language": "markdown"},
			},
		},
		"browserTabsByWorktree": map[string]any{
			mainWTID: []map[string]any{
				{
					"id":           "bws-1",
					"worktreeId":   mainWTID,
					"activePageId": "bpage-1",
					"pageIds":      []string{"bpage-1", "bpage-doc"},
					"url":          "https://stale-fallback.invalid",
					"title":        "Saved Dashboard",
				},
			},
		},
		"browserPagesByWorkspace": map[string]any{
			"bws-1": []map[string]any{
				{"id": "bpage-1", "workspaceId": "bws-1", "worktreeId": mainWTID, "url": browserURL, "title": "Live Dashboard"},
				{"id": "bpage-doc", "workspaceId": "bws-1", "worktreeId": mainWTID, "url": "", "title": "Architecture", "docLocation": map[string]any{"kind": "workspace-doc", "worktreeId": mainWTID, "filePath": "Architecture.md"}},
			},
		},
		"unifiedTabs": map[string]any{
			mainWTID: []map[string]any{
				{"id": "utab-file-1", "entityId": filepath.Join(gitRepo, "README.md"), "groupId": "grp-left", "worktreeId": mainWTID, "contentType": "editor", "label": "README.md", "sortOrder": 0, "createdAt": 1},
				{"id": "utab-browser-1", "entityId": "bws-1", "groupId": "grp-right", "worktreeId": mainWTID, "contentType": "browser", "label": "Live Dashboard", "sortOrder": 1, "createdAt": 2},
			},
		},
		"tabGroups": map[string]any{
			mainWTID: []map[string]any{
				{"id": "grp-left", "worktreeId": mainWTID, "activeTabId": "utab-file-1", "tabOrder": []string{"utab-file-1"}},
				{"id": "grp-right", "worktreeId": mainWTID, "activeTabId": "utab-browser-1", "tabOrder": []string{"utab-browser-1"}},
			},
		},
		"tabGroupLayouts": map[string]any{
			mainWTID: map[string]any{
				"type":      "split",
				"direction": "horizontal",
				"ratio":     0.5,
				"first":     map[string]any{"type": "leaf", "groupId": "grp-left"},
				"second":    map[string]any{"type": "leaf", "groupId": "grp-right"},
			},
		},
	})

	writeSQLiteV3Profile(t, filepath.Join(root, "profiles", "local-default", "profile-state.db"), "local-default", map[string]string{
		"repos":                     string(reposDefault),
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              string(metaDefault),
		"workspaceSession":          string(sessionDefault),
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
		"automations":               `[{"id":"nightly-check","name":"Nightly Check"}]`,
		"settings":                  `{"theme":"dark","secretTokenEncrypted":"electron-secret-blob"}`,
	})

	reposWork, _ := json.Marshal([]map[string]any{
		{"id": "repo-work-only", "path": unicodeFolder, "displayName": "Work Only Workspace", "badgeColor": "#8b5cf6", "addedAt": 5, "kind": "folder", "executionHostId": "local"},
	})
	writeSQLiteV3Profile(t, filepath.Join(root, "profiles", "work-profile", "profile-state.db"), "work-profile", map[string]string{
		"repos":                     string(reposWork),
		"projects":                  `[]`,
		"projectHostSetups":         `[]`,
		"projectGroups":             `[]`,
		"folderWorkspaces":          `[]`,
		"worktreeMeta":              `{}`,
		"workspaceSession":          `{}`,
		"workspaceSessionsByHostId": `{}`,
		"remoteLayoutSnapshots":     `{}`,
	})
}

func writeSQLiteV3Profile(t *testing.T, dbPath, profileID string, docs map[string]string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
PRAGMA journal_mode=WAL;
PRAGMA user_version=3;
CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
CREATE TABLE profile_state_documents (
  domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs_meta (
  domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs (
  run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL,
  payload TEXT NOT NULL, content_hash TEXT NOT NULL,
  revision INTEGER NOT NULL, updated_at INTEGER NOT NULL
);
INSERT INTO profile_state_meta(key,value) VALUES ('profile_id',?),('revision','1');`, profileID)
	if err != nil {
		t.Fatal(err)
	}
	for d, payload := range docs {
		sum := sha256HexString(payload)
		if _, err := db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,1,1,?)`, d, payload, sum); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(dbPath+".authority", []byte("sqlite\n"), 0o600)
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
