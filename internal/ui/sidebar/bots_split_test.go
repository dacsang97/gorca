package sidebar

import (
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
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
	bots := ui.NewSignal(true)
	cb := Callbacks{
		Palette: theme.Dark, OnPreferencesChanged: func() { saved++ },
		RenderBots: func() { ui.Text("Bots here") }, ShowBots: bots.Get,
	}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, cb)) }, 300, 600)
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
	bots.Set(false)
	tester.Frame()
	if !tester.HasText("Example Project") {
		t.Fatal(tester.Texts())
	}
	bots.Set(true)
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
		Palette: theme.Dark, BotHomes: rx.Const(map[string]bool{"folder:bot": true}),
		Machines: rx.Const([]MachineCatalog{{
			Name: "This computer", Active: true, Agents: agents,
			Spaces: []state.Worktree{{ID: "root"}, {ID: "folder:bot"}},
		}}),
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
		RenderBots: func() {
			ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				for range 30 {
					ui.Text("Bot row").Style(style.Height(28))
				}
			})
		},
	}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, cb)) }, 300, 700)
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
		RenderBots: func() {
			ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				for range 30 {
					ui.Text("Bot row").Style(style.Height(28))
				}
			})
		},
	}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, cb)) }, 300, 900)
	tester.Frame()
	tester.Frame()
	seam, ok := tester.AccessNamed("Resize bots and projects")
	if !ok {
		t.Fatal(tester.Texts())
	}
	if seam.Value != "400" {
		t.Fatalf("Bots section is %spx tall, want the dragged 400px", seam.Value)
	}
}

// The seam follows the pointer, waits for it past a limit, saves when it lets
// go, and a double click returns to the default share.
func TestBotsSeamDragsAndResets(t *testing.T) {
	s := NewState()
	s.BotsHeight = 200
	saved := 0
	cb := Callbacks{
		Palette: theme.Dark, OnPreferencesChanged: func() { saved++ },
		RenderBots: func() {
			ui.ScrollView().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				for range 30 {
					ui.Text("Bot row").Style(style.Height(28))
				}
			})
		},
	}
	tester := newTester(t, func() { Render(s, nil, withSnap(state.Snapshot{}, cb)) }, 300, 900)
	tester.Frame()
	seam, ok := tester.Find("Resize bots and projects")
	if !ok {
		t.Fatal(tester.Texts())
	}
	at := center(seam)
	to := func(dy float32) ui.Point { return ui.Point{X: at.X, Y: at.Y + dy} }
	tester.Press(at, 0)
	tester.MoveTo(to(60))
	if s.BotsHeight != 260 || saved != 0 {
		t.Fatalf("dragged 60 down: height=%v saved=%d", s.BotsHeight, saved)
	}
	tester.MoveTo(to(-400))
	tester.MoveTo(to(-390))
	if s.BotsHeight != botsMinHeight {
		t.Fatalf("dragged above the minimum: %v", s.BotsHeight)
	}
	tester.MoveTo(to(20))
	tester.Release(to(20))
	if s.BotsHeight != 220 || saved != 1 {
		t.Fatalf("released 20 down: height=%v saved=%d", s.BotsHeight, saved)
	}
	seam, _ = tester.Find("Resize bots and projects")
	tester.ClickCount(center(seam), 2)
	tester.Frame()
	if s.BotsHeight != 0 {
		t.Fatalf("a double click left the height at %v", s.BotsHeight)
	}
}

func TestHideBotWorkspacesFiltersBotOwnedSpacesFromProjectsByDefault(t *testing.T) {
	s := NewState()
	if !s.HideBotWorkspaces {
		t.Fatal("expected HideBotWorkspaces to default to true (matching Orca)")
	}
	snap := state.Snapshot{
		Projects: []state.Project{{ID: "repo", Name: "Cozy Sort"}},
		Worktrees: []state.Worktree{
			{ID: "repo::main", RepoID: "repo", Name: "main", Branch: "main", IsMain: true},
			{ID: "repo::bot-child", RepoID: "repo", Name: "bot-child-feature", Branch: "bot-child-feature", BotID: "bot_designer", ParentWorktreeID: "folder:home_designer"},
			{ID: "repo::human-feat", RepoID: "repo", Name: "human-feature", Branch: "human-feature"},
		},
	}
	cb := Callbacks{
		Palette:    theme.Dark,
		BotHomes:   rx.Const(map[string]bool{"folder:home_designer": true}),
		RenderBots: func() { ui.Text("Bots section") },
		ShowBots:   rx.Const(true),
	}
	tester := newTester(t, func() { Render(s, nil, withSnap(snap, cb)) }, 320, 700)
	tester.Frame()

	// By default (HideBotWorkspaces == true), bot-child-feature is hidden from Projects while human-feature and main stay visible!
	if tester.HasText("bot-child-feature") {
		t.Fatalf("expected bot-owned worktree hidden from Projects by default, got texts: %v", tester.Texts())
	}
	if !tester.HasText("human-feature") || !tester.HasText("Cozy Sort") {
		t.Fatalf("expected human worktree and project visible, got texts: %v", tester.Texts())
	}

	// Turning HideBotWorkspaces off reveals bot-child-feature in Projects!
	s.HideBotWorkspaces = false
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("bot-child-feature") {
		t.Fatalf("expected bot-owned worktree visible in Projects when HideBotWorkspaces=false, got texts: %v", tester.Texts())
	}
}
