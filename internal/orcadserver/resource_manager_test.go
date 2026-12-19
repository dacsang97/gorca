package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestResourceManagerOrphanExcludesOwnedTerminals(t *testing.T) {
	standalone := ptyhost.Session{IncarnationID: "current"}
	if !resourceOrphan(standalone, orcarpc.TerminalInfo{}) {
		t.Fatal("standalone terminal should be available for cleanup")
	}
	if resourceOrphan(standalone, orcarpc.TerminalInfo{WorktreeID: "worktree"}) ||
		resourceOrphan(standalone, orcarpc.TerminalInfo{LaunchAgent: "claude"}) ||
		resourceOrphan(ptyhost.Session{}, orcarpc.TerminalInfo{}) {
		t.Fatal("workspace, agent, or unfenced terminal was offered for cleanup")
	}
	standalone.AgentSessionOwners = []json.RawMessage{json.RawMessage(`{"id":"agent"}`)}
	if resourceOrphan(standalone, orcarpc.TerminalInfo{}) {
		t.Fatal("detached agent terminal was offered for cleanup")
	}
}

func TestResourceManagerEndProtectsOwnershipAndIncarnation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host := newFakeLivePTYHarness()
	s, root := newTestParityServer(t)
	client, _ := newTerminalProtocolFixture(t, ctx, host)
	s.terminal = &terminals{server: s, dir: filepath.Join(root, "terminals"), host: client, listSessionsOverride: host.list}
	for _, id := range []string{"term_orphan", "term_replaced", "term_agent"} {
		host.upsert(ptyhost.Session{SessionID: id, IncarnationID: "live", IsAlive: true})
		rec := orcarpc.TerminalInfo{Handle: id, IncarnationID: "live"}
		if id == "term_agent" {
			rec.LaunchAgent = "claude"
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(s.terminal.dir, id+".json"), mustJSON(rec)); err != nil {
			t.Fatal(err)
		}
	}
	req := localrpc.Request{Method: "gorca.resources.end", Params: mustJSON(orcarpc.EndResourcePTYs{
		OrphansOnly: true, PTYs: []orcarpc.ResourcePTYIdentity{
			{ID: "term_orphan", Incarnation: "live"},
			{ID: "term_replaced", Incarnation: "old"},
			{ID: "term_agent", Incarnation: "live"},
		},
	})}
	if _, err := s.dispatch(ctx, nil, req); err == nil {
		t.Fatal("resource actions must not be reachable on the shared dispatch route")
	}
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	left, _ := host.list(ctx)
	if len(left) != 2 || left[0].SessionID == "term_orphan" || left[1].SessionID == "term_orphan" {
		t.Fatalf("orphan cleanup removed the wrong PTYs: %+v", left)
	}
	req.Params = mustJSON(orcarpc.EndResourcePTYs{All: true})
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	if left, _ := host.list(ctx); len(left) != 0 {
		t.Fatalf("kill all left live PTYs: %+v", left)
	}
}

func TestResourceManagerWorktreeCleanupPreservesDirtyCheckouts(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	ctx := t.Context()
	s, _ := newTestParityServer(t)
	host := newFakeLivePTYHarness()
	s.terminal = &terminals{listSessionsOverride: host.list}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if _, stderr, err := runGitCommand(ctx, dir, 5*time.Second, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
	}
	git("init")
	git("-c", "user.email=test@example.invalid", "-c", "user.name=Test", "commit", "--allow-empty", "-m", "initial")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	call := spaceRPCCaller(t, s)
	repo := call("repo.add", map[string]string{"path": dir}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	linked := call("worktree.create", orcarpc.WorktreeCreateParams{
		Repo: "id:" + repo.ID, Name: "merged-cleanup",
	}).(map[string]any)["worktree"].(orcarpc.WorktreeInfo)
	out, rpcErr := s.dispatchLocal(ctx, localrpc.Request{Method: "gorca.resources.worktrees"})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if !slices.ContainsFunc(out.([]orcarpc.ResourceWorktree), func(row orcarpc.ResourceWorktree) bool {
		return row.ID == linked.ID && row.Reason == "Merged"
	}) {
		t.Fatalf("missing merged candidate: %+v", out)
	}
	dirty := filepath.Join(linked.Path, "keep.txt")
	if err := os.WriteFile(dirty, []byte("unsaved in Git"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := localrpc.Request{Method: "gorca.resources.removeWorktree", Params: mustJSON(map[string]string{"id": linked.ID})}
	if _, err := s.dispatchLocal(ctx, req); err == nil {
		t.Fatal("removed a dirty worktree")
	}
	if err := os.Remove(dirty); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dispatchLocal(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linked.Path); !os.IsNotExist(err) {
		t.Fatalf("merged checkout still exists: %v", err)
	}
}

func TestResourceManagerAttributesDisjointProcessTrees(t *testing.T) {
	table := resourceProcessTable{
		10:  {rssKiB: 4096, cpuAvailable: true}, // desktop
		20:  {parent: 10, rssKiB: 2048, cpuPercent: 10, cpuAvailable: true},
		30:  {parent: 20, rssKiB: 128, cpuPercent: 15, cpuAvailable: true},
		31:  {rssKiB: 256, cpuPercent: 20, cpuAvailable: true}, // retained host
		40:  {parent: 41, rssKiB: 1024, cpuPercent: 80, cpuAvailable: true},
		41:  {parent: 40, rssKiB: 2048, cpuPercent: 35, cpuAvailable: true}, // cycle
		42:  {parent: 41, rssKiB: 512, cpuAvailable: true},                  // nested PTY, genuinely 0% CPU
		50:  {parent: 31, rssKiB: 16, start: 2, cpuAvailable: true},
		51:  {parent: 50, rssKiB: 32, start: 1, cpuAvailable: true}, // older than recycled parent
		103: {parent: 1, rssKiB: 4096},
	}
	outer, inner, retained := uint32(40), uint32(42), uint32(50)
	out := table.usage([]orcarpc.ResourcePTY{{PID: &outer}, {PID: &inner}, {PID: &outer}, {PID: &retained}},
		20, 10, map[uint32]struct{}{30: {}, 31: {}})
	if row := out.PTYs[0]; row.RSSKiB != 3072 || row.CPUPercent == nil || *row.CPUPercent != 115 {
		t.Errorf("outer PTY should count the cycle once without the nested PTY: %+v", row)
	}
	if row := out.PTYs[1]; row.RSSKiB != 512 || row.CPUPercent == nil || *row.CPUPercent != 0 {
		t.Errorf("nested PTY should retain its independent, measured idle usage: %+v", row)
	}
	if row := out.PTYs[2]; row.RSSKiB != 0 || row.CPUPercent != nil {
		t.Errorf("duplicate PTY PID should not repeat usage: %+v", row)
	}
	if row := out.PTYs[3]; row.RSSKiB != 16 {
		t.Errorf("PTY should not count a child predating its PID: %+v", row)
	}
	if out.DaemonRSSKiB != 2048 || len(out.Processes) != 4 {
		t.Fatalf("expected Orcad compatibility RSS and two distinct PTY hosts: %+v", out)
	}
	for i, want := range []struct {
		title string
		rss   uint64
		cpu   float64
	}{
		{"PTY Host · PID 30", 128, 15}, {"PTY Host · PID 31", 256, 20},
	} {
		row := out.Processes[2+i]
		if row.Title != want.title || row.RSSKiB != want.rss || row.CPUPercent == nil || *row.CPUPercent != want.cpu {
			t.Errorf("host row %d does not isolate the identified worker: %+v", i, row)
		}
	}
}

func TestResourceManagerCPUUsesIntervalAndRejectsReusedPID(t *testing.T) {
	before := resourceCounterSample{clock: 400, cores: 2, processes: resourceProcessTable{
		10: {start: 1, cpuTicks: 15},
		20: {start: 2, cpuTicks: 10},
		21: {start: 3, cpuTicks: 3},
	}}
	after := resourceCounterSample{clock: 450, cores: 2, processes: resourceProcessTable{
		10: {start: 1, cpuTicks: 18},
		20: {start: 2, cpuTicks: 35, rssKiB: 24},
		21: {start: 4, cpuTicks: 5, rssKiB: 12, parent: 20},
	}}
	table := resourceCounterDelta(before, after)
	pid := uint32(20)
	out := table.usage([]orcarpc.ResourcePTY{{PID: &pid}}, 10, 0, nil)
	if cpu := out.Processes[0].CPUPercent; cpu == nil || *cpu != 12 {
		t.Errorf("Orcad CPU = %v, want 12%% over the sampled interval", cpu)
	}
	if row := out.PTYs[0]; row.CPUPercent != nil || row.RSSKiB != 36 {
		t.Errorf("reused child PID should leave PTY CPU unavailable without losing RSS: %+v", row)
	}
}

func TestResourceManagerAgentIdentityUsesEvidence(t *testing.T) {
	var terminals terminals
	rec := orcarpc.TerminalInfo{LaunchAgent: "OMP"}
	if got := terminals.resourceAgent(ptyhost.Session{ForegroundProcess: "pi"}, rec); got != "omp" {
		t.Errorf("Pi foreground with an explicit OMP launch = %q, want omp", got)
	}
	if got := terminals.resourceAgent(ptyhost.Session{ForegroundProcess: "codex"}, rec); got != "codex" {
		t.Errorf("new foreground overrides old launch = %q, want codex", got)
	}
	if got := terminals.resourceAgent(ptyhost.Session{AtPrompt: true}, rec); got != "" {
		t.Errorf("returned shell prompt still shows agent %q", got)
	}
	if got := terminals.resourceAgent(ptyhost.Session{
		LastTitle:          "claude",
		AgentSessionOwners: []json.RawMessage{json.RawMessage(`{"id":"automation"}`)},
	}, orcarpc.TerminalInfo{}); got != "" {
		t.Errorf("guessed an agent %q from a title or opaque owner", got)
	}
}
