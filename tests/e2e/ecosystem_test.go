package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/gitpane"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
)

// TestEcosystemCompatibilitySuite verifies live end-to-end compatibility between Gorca's
// runtime bridge, patched zero-Electron orcad, and unmodified orca-cli (`ORCA_USER_DATA_PATH`).
// Set GORCA_LIVE_ORCAD=1 to run against ../orca-dacsang97/out/{orcad,cli}.
func TestEcosystemCompatibilitySuite(t *testing.T) {
	if os.Getenv("GORCA_LIVE_ORCAD") != "1" {
		t.Skip("set GORCA_LIVE_ORCAD=1 to execute full ecosystem E2E suite against orcad + orca-cli")
	}

	orcadJS, err := filepath.Abs(filepath.Join("..", "..", "..", "orca-dacsang97", "out", "orcad", "orcad.js"))
	if err != nil {
		t.Fatal(err)
	}
	cliJS, err := filepath.Abs(filepath.Join("..", "..", "..", "orca-dacsang97", "out", "cli", "index.js"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orcadJS); err != nil {
		t.Skipf("orcad.js not built at %s", orcadJS)
	}

	base, err := os.MkdirTemp("/tmp", "gorca-e2e-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })

	profileDir := filepath.Join(base, "p")
	credDir := filepath.Join(base, "c")
	repoDir := filepath.Join(base, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// Seed a temp git repo
	runGit := func(args ...string) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed (%v): %s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	runGit("config", "user.email", "gorca@e2e.local")
	runGit("config", "user.name", "Gorca E2E")
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "sub", "nested.txt"), []byte("nested-hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "hello.txt", "sub/nested.txt")
	runGit("commit", "-m", "initial commit")

	// Also seed a plain non-git project folder to verify folder-mode registration & browsing
	plainDir := filepath.Join(base, "plain-project")
	if err := os.MkdirAll(filepath.Join(plainDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plainDir, "notes.md"), []byte("# Plain Folder\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GORCA_ORCAD_JS", orcadJS)
	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		UserDataDir:    profileDir,
		BindMode:       orcad.BindModeLoopback,
		StartupTimeout: 20 * time.Second,
		Logger:         t.Logf,
	})
	info, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("supervisor start failed: %v", err)
	}
	defer sup.Stop()

	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo:   info,
		CredentialDir: credDir,
		Logger:        t.Logf,
	})
	if err != nil {
		t.Fatalf("orcarpc.Connect failed: %v", err)
	}
	defer cl.Close()

	// 1. Verify Repo + Worktree registration & CLI discovery via ORCA_USER_DATA_PATH
	repo, err := cl.RepoAdd(ctx, repoDir)
	if err != nil {
		t.Fatalf("repo.add failed: %v", err)
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil || len(wts) == 0 {
		t.Fatalf("worktree.list failed: wts=%v err=%v", wts, err)
	}
	wtID := wts[0].ID
	t.Logf("Registered repo=%s worktree=%s label=%q", repo.ID, wtID, wts[0].Label())

	// 1b. Verify FilesReadDir (root + nested subdir) and FilesRead
	rootEntries, err := cl.FilesReadDir(ctx, wtID, "")
	if err != nil {
		t.Fatalf("files.readDir root failed: %v", err)
	}
	var sawHello, sawSubDir bool
	for _, e := range rootEntries {
		if e.Name == "hello.txt" && !e.Directory() {
			sawHello = true
		}
		if e.Name == "sub" && e.Directory() {
			sawSubDir = true
		}
	}
	if !sawHello || !sawSubDir {
		t.Fatalf("files.readDir root missing expected entries (sawHello=%v sawSubDir=%v): %+v", sawHello, sawSubDir, rootEntries)
	}
	subEntries, err := cl.FilesReadDir(ctx, wtID, "sub")
	if err != nil {
		t.Fatalf("files.readDir sub failed: %v", err)
	}
	var sawNested bool
	for _, e := range subEntries {
		if e.Name == "nested.txt" && !e.Directory() {
			sawNested = true
		}
	}
	if !sawNested {
		t.Fatalf("files.readDir sub missing nested.txt: %+v", subEntries)
	}
	fileRes, err := cl.FilesRead(ctx, wtID, "hello.txt")
	if err != nil || !strings.Contains(fileRes.Content, "line1") {
		t.Fatalf("files.read hello.txt failed: res=%+v err=%v", fileRes, err)
	}
	// Verify fixed files.searchPaths (limit<=32 + files[].relativePath) and files.search (files[].matches[])
	foundPaths, err := cl.FilesSearchPaths(ctx, wtID, "hello", 32)
	if err != nil || len(foundPaths) == 0 {
		t.Fatalf("files.searchPaths failed: paths=%v err=%v", foundPaths, err)
	}
	foundMatches, err := cl.FilesSearch(ctx, wtID, "line1", 50)
	if err != nil || len(foundMatches) == 0 {
		t.Fatalf("files.search failed: matches=%+v err=%v", foundMatches, err)
	}
	// Verify fixed files.writeIfUnchanged using exact Orca FNV DiskBaselineSignature
	wres, err := cl.FilesWriteIfUnchanged(ctx, wtID, "hello.txt", "line1\nline2 updated via sig\n", fileRes.BaselineSignature(), 0)
	if err != nil || !wres.Written || wres.Conflict {
		t.Fatalf("files.writeIfUnchanged failed: res=%+v err=%v", wres, err)
	}
	// Verify stale signature triggers real conflict
	conflictRes, err := cl.FilesWriteIfUnchanged(ctx, wtID, "hello.txt", "overwrite attempt\n", fileRes.BaselineSignature(), 0)
	if err != nil || !conflictRes.Conflict {
		t.Fatalf("expected diskConflict on stale signature, got res=%+v err=%v", conflictRes, err)
	}
	// Verify fixed git.status ShortMark + worktree.ps + agentSession.agents
	gst, err := cl.GitStatus(ctx, wtID)
	if err != nil || len(gst.Entries) == 0 || gst.Entries[0].ShortMark() != "M" {
		t.Fatalf("git.status unexpected: st=%+v err=%v", gst, err)
	}
	if _, err := cl.WorktreePS(ctx, ""); err != nil {
		t.Fatalf("worktree.ps failed: %v", err)
	}
	if agents, err := cl.AgentSessionAgents(ctx); err != nil || len(agents) == 0 || agents[0].Key() == "" {
		t.Fatalf("agentSession.agents unexpected: agents=%+v err=%v", agents, err)
	}
	t.Logf("files.readDir + read + searchPaths(%d) + search(%d) + writeIfUnchanged(conflict ok) + git.status + worktree.ps + agents OK", len(foundPaths), len(foundMatches))

	// 1c. Verify plain non-git folder registration & browsing
	plainRepo, err := cl.RepoAdd(ctx, plainDir)
	if err != nil {
		t.Fatalf("repo.add plain folder failed: %v", err)
	}
	allWts, err := cl.WorktreeList(ctx)
	if err != nil {
		t.Fatalf("worktree.list after plain folder add failed: %v", err)
	}
	var plainWtID string
	for _, w := range allWts {
		if w.RepoID == plainRepo.ID || strings.Contains(w.Path, "plain-project") {
			plainWtID = w.ID
			break
		}
	}
	if plainWtID == "" {
		t.Fatalf("plain folder worktree not found in worktree.list: %+v", allWts)
	}
	plainEntries, err := cl.FilesReadDir(ctx, plainWtID, "")
	if err != nil {
		t.Fatalf("files.readDir on plain folder failed: %v", err)
	}
	var sawNotes, sawDocs bool
	for _, e := range plainEntries {
		if e.Name == "notes.md" && !e.Directory() {
			sawNotes = true
		}
		if e.Name == "docs" && e.Directory() {
			sawDocs = true
		}
	}
	if !sawNotes || !sawDocs {
		t.Fatalf("files.readDir plain folder missing entries: %+v", plainEntries)
	}
	t.Logf("plain folder repo.add + files.readDir OK (wt=%s entries=%d)", plainWtID, len(plainEntries))

	// 2. Verify sanitized pairing.listDevices + loopback purity
	devs, err := cl.ListPairedDevices(ctx)
	if err != nil {
		t.Fatalf("pairing.listDevices failed: %v", err)
	}
	for _, d := range devs {
		if d.Reach == "network" {
			t.Fatalf("unexpected reach=network row in loopback mode: %+v", d)
		}
	}

	// 3. Mutate file on disk and verify git.diff returns GitDiffTextResult (originalContent + modifiedContent)
	if err := os.WriteFile(filepath.Join(repoDir, "hello.txt"), []byte("line1\nline2 modified\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diffRes, err := cl.GitDiff(ctx, "id:"+wtID, "hello.txt", false)
	if err != nil {
		t.Fatalf("git.diff failed: %v", err)
	}
	if diffRes.Kind != "text" || !strings.Contains(diffRes.ModifiedContent, "line2 modified") {
		t.Fatalf("unexpected git.diff result: %+v", diffRes)
	}
	t.Logf("git.diff OK: kind=%q origLen=%d modLen=%d", diffRes.Kind, len(diffRes.OriginalContent), len(diffRes.ModifiedContent))

	// 4. Persist inline diff review comment via worktree.set
	comments := []gitpane.ReviewComment{
		gitpane.NewReviewComment(wtID, "hello.txt", "unstaged", 1, "E2E review note from Gorca"),
	}
	if err := cl.WorktreeSetDiffComments(ctx, "id:"+wtID, comments, nil); err != nil {
		t.Fatalf("worktree.set diffComments failed: %v", err)
	}
	t.Logf("worktree.set diffComments persisted cleanly!")

	// 5. Run unmodified orca-cli `status` and `worktree list` against the exact same orcad
	if _, err := os.Stat(cliJS); err == nil {
		for _, cliArgs := range [][]string{{"status"}, {"worktree", "list"}} {
			cmd := exec.CommandContext(ctx, "node", append([]string{cliJS}, cliArgs...)...)
			cmd.Env = append(os.Environ(), "ORCA_USER_DATA_PATH="+profileDir)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("orca-cli %v failed (%v): %s", cliArgs, err, string(out))
			}
			t.Logf("orca-cli %v OK (%d bytes)", cliArgs, len(out))
		}
	}

	// 6. Verify 0 Electron child processes spawned by our orcad PID
	psOut, err := exec.CommandContext(ctx, "ps", "-axo", "pid,ppid,comm").CombinedOutput()
	if err == nil {
		for _, line := range strings.Split(string(psOut), "\n") {
			if strings.Contains(line, "Electron") && strings.Contains(line, string(rune(info.PID))) {
				t.Fatalf("Electron child detected under orcad: %s", line)
			}
		}
	}
}

// TestAttachRunningDesktopOrca verifies attaching to an already-running Orca Desktop / stock orcad
// (including unpatched `.strict()` pairing.createOffer and ws://0.0.0.0:<port> normalization).
// Set GORCA_ATTACH_EXISTING=1 to run read-only checks against the user's live default Orca runtime.
func TestAttachRunningDesktopOrca(t *testing.T) {
	if os.Getenv("GORCA_ATTACH_EXISTING") != "1" {
		t.Skip("set GORCA_ATTACH_EXISTING=1 to verify attaching to an already-running Orca runtime")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sup := orcad.NewSupervisor(orcad.SupervisorOptions{
		BindMode: orcad.BindModeAuto,
		Probe: func(ctx context.Context, meta *orcad.RuntimeMetadata) error {
			tr, ok := meta.FindTransport("unix", "named-pipe")
			if !ok {
				return os.ErrNotExist
			}
			lc := orcarpc.NewLocalClient(tr.Endpoint, meta.AuthToken)
			var st orcarpc.StatusResult
			return lc.Call(ctx, "status.get", map[string]any{}, &st)
		},
		Logger: t.Logf,
	})
	info, err := sup.Start(ctx)
	if err != nil {
		t.Fatalf("sup.Start failed: %v", err)
	}
	if info.Owned {
		defer sup.Stop()
	}
	t.Logf("attached owned=%v pid=%d runtimeId=%s bindHost=%s", info.Owned, info.PID, info.Metadata.RuntimeID, info.BindHost)

	credDir, err := os.MkdirTemp("/tmp", "gorca-attach-cred-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(credDir) })

	cl, err := orcarpc.Connect(ctx, orcarpc.ConnectOptions{
		RuntimeInfo:   info,
		CredentialDir: credDir,
		Logger:        t.Logf,
	})
	if err != nil {
		t.Fatalf("orcarpc.Connect failed: %v", err)
	}
	defer cl.Close()

	st, err := cl.StatusGet(ctx)
	if err != nil {
		t.Fatalf("status.get failed: %v", err)
	}
	repos, err := cl.RepoList(ctx)
	if err != nil {
		t.Fatalf("repo.list failed: %v", err)
	}
	wts, err := cl.WorktreeList(ctx)
	if err != nil {
		t.Fatalf("worktree.list failed: %v", err)
	}
	t.Logf("connected ws=%s runtimeId=%s repos=%d worktrees=%d", cl.WSEndpoint, st.RuntimeID, len(repos), len(wts))
	for _, w := range wts {
		wTerms, _ := cl.TerminalList(ctx, w.ID)
		wTabs, wErr := cl.SessionTabsList(ctx, w.ID)
		tabCount := -1
		if wTabs != nil {
			tabCount = len(wTabs.Tabs)
		}
		t.Logf("  wt id=%s repo=%q label=%q isMain=%v path=%s terms=%d tabs=%d err=%v",
			w.ID, w.RepoName, w.Label(), w.IsMainWorktree, w.Path, len(wTerms), tabCount, wErr)
		if w.Label() == "gchat" || w.Label() == "c67ml-carta2" {
			for j, st := range wTabs.Tabs {
				t.Logf("    [%s] tab[%d]: type=%s id=%s title=%q leafId=%s ptyId=%s",
					w.Label(), j, st.Type, st.ID, st.DisplayTitle(), st.LeafID, st.PtyID)
			}
		}
	}
	if len(wts) > 0 {
		entries, err := cl.FilesReadDir(ctx, wts[0].ID, "")
		if err != nil {
			t.Fatalf("files.readDir(%s) failed: %v", wts[0].ID, err)
		}
		t.Logf("explorer readDir(%q) OK: %d entries", wts[0].Label(), len(entries))
		terms, err := cl.TerminalList(ctx, wts[0].ID)
		if err != nil {
			t.Fatalf("terminal.list(%s) failed: %v", wts[0].ID, err)
		}
		t.Logf("terminal.list(%q) OK: %d terminals", wts[0].Label(), len(terms))
		if len(terms) > 0 {
			mgr := terminalpane.NewManager(cl, terminalpane.ManagerCallbacks{})
			defer mgr.CloseAll()
			sess, err := mgr.EnsureAttached(ctx, terms[0].Handle, wts[0].ID)
			if err != nil {
				t.Fatalf("EnsureAttached(%s) failed: %v", terms[0].Handle, err)
			}
			t.Logf("EnsureAttached(%s) OK: term=%v streamID=%d", terms[0].Handle, sess.Term != nil, sess.Conn.StreamID())
		}
		stabs, err := cl.SessionTabsList(ctx, wts[0].ID)
		if err != nil {
			t.Fatalf("session.tabs.list(%s) failed: %v", wts[0].ID, err)
		}
		t.Logf("session.tabs.list(%q) OK: tabs=%d groups=%d activeTab=%s hasLayout=%v",
			wts[0].Label(), len(stabs.Tabs), len(stabs.TabGroups), stabs.ActiveTabID, stabs.TabGroupLayout != nil)
		for i, st := range stabs.Tabs {
			if i < 10 {
				t.Logf("  tab[%d]: type=%s id=%s title=%q leafId=%s ptyId=%s sessionId=%s file=%s active=%v",
					i, st.Type, st.ID, st.DisplayTitle(), st.LeafID, st.PtyID, st.SessionID, st.RelativePath, st.IsActive)
			}
		}
	}
}
