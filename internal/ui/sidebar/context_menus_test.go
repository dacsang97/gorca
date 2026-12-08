package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
)

func TestSpaceRemoveKind(t *testing.T) {
	project := state.Project{ID: "repo", Path: "/code/app"}
	cases := []struct {
		name string
		wt   state.Worktree
		want removeKind
	}{
		{"main checkout cannot be removed", state.Worktree{ID: "repo::/code/app", Path: "/code/app", IsMain: true}, removeNone},
		{"git worktree with its own folder", state.Worktree{ID: "repo::/code/app-feat", Path: "/code/app-feat"}, removeWorktree},
		{"space sharing the project path", state.Worktree{ID: "repo::/code/app::2", Path: "/code/app"}, removeWorkspace},
		{"folder workspace", state.Worktree{ID: "folder:abc", Path: "/code/app"}, removeWorkspace},
		{"no id", state.Worktree{}, removeNone},
	}
	for _, tc := range cases {
		if got := spaceRemoveKind(project, tc.wt); got != tc.want {
			t.Errorf("%s: spaceRemoveKind = %v, want %v", tc.name, got, tc.want)
		}
	}
}
