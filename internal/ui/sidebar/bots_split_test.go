package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotsHeightStaysBetweenItsMinimumAndWhatProjectsCanGiveUp(t *testing.T) {
	for _, tc := range []struct{ want, bots, projects, got float32 }{
		{20, 200, 400, botsMinHeight}, // dragged up past the header and one row
		{300, 200, 400, 300},          // inside the room
		{900, 200, 400, 480},          // Projects keeps its three rows
		{900, 200, 0, botsMinHeight},  // a short column: the minimum wins
		{9000, 3000, 5000, botsMaxStoredHeight},
	} {
		if got := clampBotsHeight(tc.want, tc.bots, tc.projects); got != tc.got {
			t.Errorf("clampBotsHeight(%v, %v, %v) = %v, want %v", tc.want, tc.bots, tc.projects, got, tc.got)
		}
	}
}

func TestProjectsFoldsOnlyWhileBotsShow(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{
		Projects:  []state.Project{{ID: "repo", Name: "Example Project"}},
		Worktrees: []state.Worktree{{ID: "root", RepoID: "repo", IsMain: true, Branch: "main"}},
	}
	saved := 0
	cb := Callbacks{
		Palette: theme.Dark, OnPreferencesChanged: func() { saved++ },
		RenderBots: func(c *ui.Context) { ui.Text(c, "Bots here") },
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, snap, nil, false, cb) }, 300, 600)
	tester.Frame()
	if !tester.HasText("Bots here") || !tester.HasText("Example Project") {
		t.Fatal(tester.Texts())
	}
	if err := tester.Click("Collapse Projects"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.Frame()
	if !s.ProjectsFolded || saved != 1 || tester.HasText("Example Project") || !tester.HasText("Bots here") {
		t.Fatalf("folded=%v saved=%d %v", s.ProjectsFolded, saved, tester.Texts())
	}
	// With no Bots section the saved fold does not apply, so the list always comes back.
	cb.RenderBots = nil
	tester.Frame()
	if !tester.HasText("Example Project") {
		t.Fatal(tester.Texts())
	}
	cb.RenderBots = func(c *ui.Context) { ui.Text(c, "Bots here") }
	tester.Frame()
	if err := tester.Click("Expand Projects"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.Frame()
	if s.ProjectsFolded || !tester.HasText("Example Project") {
		t.Fatal(tester.Texts())
	}
}

func TestActivityLeavesBotChatsToBots(t *testing.T) {
	s := NewState()
	s.ShowIdleAgents = true
	agents := []*state.AgentItem{
		{SessionID: "home", WorktreeID: "folder:bot", Name: "Bot home chat"},
		{SessionID: "work", WorktreeID: "root", Name: "Project agent"},
	}
	cb := Callbacks{
		Palette: theme.Dark, BotHomes: map[string]bool{"folder:bot": true},
		Machines: []MachineCatalog{{
			Name: "This computer", Active: true, Agents: agents,
			Spaces: []state.Worktree{{ID: "root"}, {ID: "folder:bot"}},
		}},
	}
	got := s.activitySnapshot(state.Snapshot{}, cb).Agents
	if len(got) != 1 || got[0].SessionID != "work" {
		t.Fatalf("activity agents: %+v", got)
	}
}

// The focused seam moves a step per arrow key, as Orca's does, and the new height is saved.
func TestBotsSeamMovesWithArrowKeys(t *testing.T) {
	s := NewState()
	snap := state.Snapshot{
		Projects:  []state.Project{{ID: "repo", Name: "Example Project"}},
		Worktrees: []state.Worktree{{ID: "root", RepoID: "repo", IsMain: true, Branch: "main"}},
	}
	saved := 0
	cb := Callbacks{
		Palette: theme.Dark, OnPreferencesChanged: func() { saved++ },
		// Like the Bots section: a list that scrolls in whatever height the split gives it.
		RenderBots: func(c *ui.Context) {
			ui.Scroll(c.Key("bots")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				for range 30 {
					ui.Text(c, "Bot row").Height(28)
				}
			})
		},
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, snap, nil, false, cb) }, 300, 700)
	tester.Frame()
	if err := tester.Click("Resize bots and projects"); err != nil {
		t.Fatal(err, tester.Texts())
	}
	tester.Frame()
	start := s.BotsHeight
	tester.Key(0, ui.KeyUp)
	tester.Frame()
	up := s.BotsHeight
	if up == 0 || saved == 0 {
		t.Fatalf("Up did not resize: start=%v up=%v saved=%d", start, up, saved)
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if s.BotsHeight != up+botsKeyStep {
		t.Fatalf("Down moved %v → %v, want a %d step", up, s.BotsHeight, botsKeyStep)
	}
}

// The Projects list grows into what Bots leaves; it must not claim the whole column as its own
// basis, or flex shrink squeezes Bots below the height the seam was dragged to.
func TestBotsSectionReachesItsDraggedHeight(t *testing.T) {
	s := NewState()
	s.BotsHeight = 400
	snap := state.Snapshot{
		Projects:  []state.Project{{ID: "repo", Name: "Example Project"}},
		Worktrees: []state.Worktree{{ID: "root", RepoID: "repo", IsMain: true, Branch: "main"}},
	}
	cb := Callbacks{
		Palette: theme.Dark,
		RenderBots: func(c *ui.Context) {
			ui.Scroll(c.Key("bots")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				for range 30 {
					ui.Text(c, "Bot row").Height(28)
				}
			})
		},
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, snap, nil, false, cb) }, 300, 900)
	tester.Frame()
	tester.Frame()
	seam, ok := tester.Access("Resize bots and projects")
	if !ok {
		t.Fatal(tester.Texts())
	}
	if seam.Value != "400" {
		t.Fatalf("Bots section is %spx tall, want the dragged 400px", seam.Value)
	}
}
