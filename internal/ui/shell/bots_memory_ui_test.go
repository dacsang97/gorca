package shell

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestMemoryAndSoulPanelsHistoryUndoAndTidyUp(t *testing.T) {
	s := phase7BotsState()
	s.Tab = bots.TabSettings
	d := s.Details["b1"]
	d.SetHomeFile("SOUL.md", "# Alpha\n\nKeeps releases moving.")
	d.SetHomeFile("MEMORY.md", "# Memory\n\n- 2026-12-01: Owner prefers short answers.\n")
	d.TidyUp = &bots.TidyUpView{
		On: true, Every: "night", At: "03:00",
		Last: &bots.TidyUpSummary{At: 1000, Moved: 2, Merged: 1, Skipped: []string{"old rule (owner's)"}, RowID: "row_t"},
	}
	d.Skills = &bots.SkillScan{
		Projects: []bots.SkillProjectView{{RepoID: "r1", Name: "web", Status: "local", Skills: []bots.SkillInfo{{Name: "Deploy", Description: "Ship safely."}}}},
		Own: &bots.OwnSkillsView{
			SkillsDir: "/tmp/bots/alpha/skills",
			Skills:    []bots.SkillInfo{{Name: "Release Helper", Description: "Check readiness.", Folder: "release"}},
			Skipped:   []string{"unsafe"},
		},
	}
	var calls []string
	cb := bots.Callbacks{
		Palette:            theme.Dark,
		OnMemoryHistory:    func(_ bots.Bot) { calls = append(calls, "history") },
		OnMemoryEdit:       func(_ bots.Bot, fact, text string) { calls = append(calls, "edit:"+text) },
		OnMemoryForget:     func(_ bots.Bot, fact string) { calls = append(calls, "forget:"+fact) },
		OnMemoryUndo:       func(_ bots.Bot, rowID string) { calls = append(calls, "undo:"+rowID) },
		OnMemoryAutoUnfold: func(_ bots.Bot, on bool) { calls = append(calls, "autounfold") },
		OnSetTidyUp:        func(_ bots.Bot, on bool, every, at string) { calls = append(calls, "tidy:"+every+":"+at) },
		OnTidyUpNow:        func(_ bots.Bot) { calls = append(calls, "tidynow") },
		OnTidyUpUndo:       func(_ bots.Bot, rowID string) { calls = append(calls, "tidyundo:"+rowID) },
		OnSaveHomeFile:     func(_ bots.Bot, file, text string) { calls = append(calls, "save:"+file+":"+text) },
		OnLoadSkillScan:    func(_ bots.Bot) { calls = append(calls, "scan") },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 9000)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"SOUL", "Preview", "Keeps releases moving.", "MEMORY.md", "What it knows", "History",
		"Owner prefers short answers.", "Add fact", "Forget", "Nightly tidy-up", "Tidy now",
		"Last tidy-up · 2 moved · 1 merged · 1 skipped", "Skipped: old rule (owner's)", "Undo tidy-up",
		"Auto-unfold changes", "Skills not loaded: unsafe", "Release Helper", "Deploy", "Rescan skills",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("settings memory/skills missing %q:\n%s", want, all)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("render fired callbacks: %v", calls)
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click(%s): %v", label, err)
		}
		tester.Frame()
	}
	click("Tidy now")
	click("Weekly")
	click("Undo tidy-up")
	click("Forget")
	click("Rescan skills")
	// Add fact reads the draft only on click.
	s.MemoryAddDraft = "Release day is Thursday."
	tester.Frame()
	click("Add fact")
	// Toggle auto-unfold.
	click("Toggle auto-unfold")
	// History tab then undo a row.
	click("History")
	if s.MemoryTab != "history" {
		t.Fatal("History did not switch the memory tab")
	}
	d.MemoryHistory = []bots.MemoryRow{{ID: "h1", At: 1000, ByKind: "bot", Undoable: true, Removed: []string{"old fact"}, Added: []string{"new fact"}}}
	tester.Frame()
	if got := strings.Join(tester.Texts(), "\n"); strings.Contains(got, "old fact") {
		t.Fatal("history unfolded with auto-unfold off")
	}
	click("Show changes")
	if got := strings.Join(tester.Texts(), "\n"); !strings.Contains(got, "old fact") || !strings.Contains(got, "new fact") {
		t.Fatalf("history rows not drawn:\n%s", got)
	}
	click("Undo")
	// File changed on disk notice and resolve.
	click("What it knows")
	soul := d.HomeFile("SOUL.md")
	soul.Conflict = true
	tester.Frame()
	if got := strings.Join(tester.Texts(), "\n"); !strings.Contains(got, "SOUL.md changed on disk.") || !strings.Contains(got, "Use theirs") || !strings.Contains(got, "Keep mine") {
		t.Fatalf("file changed notice not drawn:\n%s", got)
	}
	click("Use theirs")
	if soul.Conflict {
		t.Fatal("Use theirs left the conflict set")
	}
	// Editing and saving SOUL.md goes through OnSaveHomeFile only on click.
	d.HomeBufs["SOUL.md"].Set("# Alpha\n\nUpdated soul.")
	tester.Frame()
	click("Save SOUL.md")
	want := []string{"history", "tidynow", "tidy:week:03:00", "tidyundo:row_t", "forget:2026-12-01: Owner prefers short answers.", "scan", "edit:Release day is Thursday.", "autounfold", "undo:h1", "save:SOUL.md:# Alpha\n\nUpdated soul."}
	for _, w := range want {
		found := false
		for _, g := range calls {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing callback %q; got %v", w, calls)
		}
	}
}
