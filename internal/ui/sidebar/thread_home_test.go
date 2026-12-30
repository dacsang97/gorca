package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
)

func TestThreadHomeHiddenFromProjectAndFolderRows(t *testing.T) {
	m := MachineCatalog{Spaces: []state.Worktree{
		{ID: "folder:profile", Name: "Home", Path: `/data/profiles/default/threads/home`, IsPinned: true},
		{ID: "folder:remote", Name: "Home", Path: `C:\data\profiles\default\threads\home`},
		{ID: "folder:mine", Name: "Home", Path: `/data/threads/home`},
	}}
	for _, group := range []string{"", "None", "Status"} {
		s := NewState()
		s.WorkspaceGroup = group
		rows, shown, total := s.workspaceRows(&m, "", projectFilter{})
		var visible []string
		for _, row := range rows {
			if row.worktree.ID != "" {
				visible = append(visible, row.worktree.ID)
			}
		}
		if len(visible) != 1 || visible[0] != "folder:mine" || shown != 1 || total != 1 {
			t.Fatalf("group %q: visible %v, counts %d/%d", group, visible, shown, total)
		}
	}
}
