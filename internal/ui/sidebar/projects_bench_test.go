package sidebar

import (
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
)

func buildBenchSidebarSnapshot(version uint64, projects, worktreesPerProject int) state.Snapshot {
	projs := make([]state.Project, 0, projects)
	wts := make([]state.Worktree, 0, projects*worktreesPerProject)
	for p := range projects {
		pid := fmt.Sprintf("proj-%d", p)
		wtIDs := make([]string, 0, worktreesPerProject)
		for w := range worktreesPerProject {
			wid := fmt.Sprintf("wt-%d-%d", p, w)
			wtIDs = append(wtIDs, wid)
			wts = append(wts, state.Worktree{
				ID:     wid,
				RepoID: pid,
				Name:   fmt.Sprintf("space-%d-%d", p, w),
			})
		}
		projs = append(projs, state.Project{
			ID:          pid,
			Name:        fmt.Sprintf("project-%d", p),
			WorktreeIDs: wtIDs,
		})
	}
	return state.Snapshot{
		Version:   version,
		Projects:  projs,
		Worktrees: wts,
	}
}

func TestCachedProjectRowsInvalidatesOnVersionOrHostFilter(t *testing.T) {
	s := NewState()
	snap := buildBenchSidebarSnapshot(1, 4, 2)
	r1 := s.cachedProjectRows(snap)
	r2 := s.cachedProjectRows(snap)
	if len(r1) == 0 || &r1[0] != &r2[0] {
		t.Fatalf("expected cachedProjectRows to reuse slice for unchanged version/filter")
	}
	snap.HostFilter = "wsl"
	r3 := s.cachedProjectRows(snap)
	if len(r3) > 0 && &r3[0] == &r1[0] {
		t.Fatalf("expected cachedProjectRows to rebuild when HostFilter changes")
	}
}

func BenchmarkCachedProjectRows(b *testing.B) {
	s := NewState()
	snap := buildBenchSidebarSnapshot(10, 12, 4)
	_ = s.cachedProjectRows(snap)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = s.cachedProjectRows(snap)
	}
}
