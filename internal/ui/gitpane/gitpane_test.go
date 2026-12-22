package gitpane

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestGitDiffSaveKeepsModifiedSideBOM(t *testing.T) {
	const bom = "\ufeff"
	for _, prefix := range []string{"", bom} {
		st := NewDiffReviewState("wt", "local", "file.txt", false, &orcarpc.GitDiffResult{
			OriginalContent: bom + "old",
			ModifiedContent: prefix + "new",
		}, nil)
		if st.Diff.Old.Line(0) != "old" || st.Diff.New.Line(0) != "new" {
			t.Fatal("BOM must not occupy an editor column on either diff side")
		}

		var saved []string
		tester := ui.NewTester(func() {
			RenderDiffReview(st, DiffCallbacks{
				Palette:       theme.Colors,
				OnSaveNewSide: func(_, _, content string) { saved = append(saved, content) },
			})
		}, 900, 600)
		for _, text := range []string{"edited first line", ""} {
			st.Diff.New.Set(text)
			tester.Frame()
			if err := tester.Click("Save New"); err != nil {
				t.Fatal(err)
			}
		}
		if want := []string{prefix + "edited first line", ""}; !slices.Equal(saved, want) {
			t.Fatalf("save payloads = %q, want %q", saved, want)
		}
	}
}

func TestGitDiffReviewTextBinaryAndInlineComments(t *testing.T) {
	res := &orcarpc.GitDiffResult{
		Kind:            "text",
		OriginalContent: "line 1\nline 2\nline 3\n",
		ModifiedContent: "line 1\nline 2 changed\nline 3\n",
	}
	comments := []ReviewComment{
		NewReviewComment("wt-1", "main.go", "unstaged", 1, "Check error handling"),
	}
	st := NewDiffReviewState("wt-1", "local", "main.go", false, res, comments)
	if st.IsBinary || st.Diff.Old == nil || st.Diff.New == nil {
		t.Fatalf("expected valid text diff buffers")
	}
	if len(st.Diff.Annotations) != 1 || st.Diff.Annotations[0].Line != 1 {
		t.Fatalf("expected 1 inline annotation on 0-based line 1, got %+v", st.Diff.Annotations)
	}

	tester := ui.NewTester(func() {
		RenderDiffReview(st, DiffCallbacks{Palette: theme.Colors})
	}, 900, 600)
	tester.Frame()

	// Switch to Unified mode and re-render
	st.Diff.Layout = editor.DiffUnified
	st.Diff.Refresh()
	tester.Frame()

	// Binary / tooLargeForConnection guard
	st.ApplyDiffResult(&orcarpc.GitDiffResult{Kind: "binary", TooLargeForConnection: true, SizeBytes: 9_000_000})
	if !st.IsBinary || !st.TooLargeForConnection {
		t.Fatalf("expected binary tooLargeForConnection guard")
	}
	tester.Frame()
}

func TestChangesStatusDoesNotReportCleanUntilLoaded(t *testing.T) {
	const wtID = "wt-1"
	data := ui.NewSignalFunc(PanelData{WorktreeID: wtID}, nil)
	st := NewPanelState()
	var retried string
	tester := ui.NewTester(func() {
		RenderPanel(st, data.Get, PanelCallbacks{
			Palette:   theme.Colors,
			OnRefresh: func(id string) { retried = id },
		})
	}, 320, 430)

	check := func(label string) {
		t.Helper()
		tester.Frame()
		if !tester.HasText(label) {
			t.Fatalf("Changes did not show %q", label)
		}
		if label != "Working tree clean" && tester.HasText("Working tree clean") {
			t.Fatal("Changes reported clean without a valid result")
		}
	}
	check("Loading Git status…")
	data.Set(PanelData{WorktreeID: wtID, StatusError: "Workspace is not a Git worktree"})
	check("Could not load Git status")
	if !tester.HasText(data.Peek().StatusError) {
		t.Fatal("Changes did not explain why Git status failed")
	}
	if err := tester.Click("Retry"); err != nil || retried != wtID {
		t.Fatalf("retry worktree = %q, click error = %v", retried, err)
	}
	data.Set(PanelData{WorktreeID: wtID, Status: &orcarpc.GitStatusResult{Entries: []orcarpc.GitStatusEntry{}}})
	check("Working tree clean")
}

func TestChangesRowActionsAreKeyboardReachableAndKeepTheirSlots(t *testing.T) {
	const wtID = "wt-1"
	data := ui.NewSignalFunc(PanelData{WorktreeID: wtID, Status: &orcarpc.GitStatusResult{Entries: []orcarpc.GitStatusEntry{
		{Path: "working.go", Area: "unstaged", Status: "modified"},
		{Path: "index.go", Area: "staged", Status: "modified"},
	}}}, nil)
	st := NewPanelState()
	var actions []string
	record := func(action string) func(string, string) {
		return func(wt, path string) { actions = append(actions, action+" "+wt+" "+path) }
	}
	tester := ui.NewTester(func() {
		RenderPanel(st, data.Get, PanelCallbacks{
			Palette: theme.Colors,
			OnOpenDiff: func(wt, path string, staged bool) {
				action := "open"
				if staged {
					action = "open staged"
				}
				actions = append(actions, action+" "+wt+" "+path)
			},
			OnStage:   record("stage"),
			OnDiscard: record("discard"),
			OnUnstage: record("unstage"),
		})
	}, 300, 440)
	tester.Frame()

	bounds := func(label string) ui.Rect {
		t.Helper()
		info, found := tester.AccessByRole(ui.RoleButton, label)
		if !found {
			t.Fatalf("%q is unavailable without hovering", label)
		}
		return info.Bounds
	}
	open := bounds("Open diff for working.go")
	stage := bounds("Stage working.go")
	discard := bounds("Discard working.go")
	index := bounds("Open staged diff for index.go")
	unstage := bounds("Unstage index.go")
	if open.H < theme.ControlMD || stage.W < theme.ControlXS || stage.H != open.H ||
		discard.W != stage.W || discard.H != stage.H || unstage.X != stage.X || index.W != open.W ||
		open.X+open.W > stage.X || stage.X+stage.W > discard.X {
		t.Fatalf("changes row targets overlap, are undersized or shift between stages: %v %v %v / %v %v",
			open, stage, discard, index, unstage)
	}

	for i := 0; i < 12 && !tester.Focused("Open diff for working.go"); i++ {
		tester.Key(0, ui.KeyTab)
	}
	for i, label := range []string{
		"Open diff for working.go", "Stage working.go", "Discard working.go", "Open staged diff for index.go", "Unstage index.go",
	} {
		if i > 0 {
			tester.Key(0, ui.KeyTab)
		}
		if !tester.Focused(label) {
			t.Fatalf("Tab did not reach %q", label)
		}
		tester.Key(0, ui.KeyEnter)
	}
	want := []string{"open wt-1 working.go", "stage wt-1 working.go", "discard wt-1 working.go", "open staged wt-1 index.go", "unstage wt-1 index.go"}
	if !slices.Equal(actions, want) {
		t.Fatalf("keyboard actions = %v, want %v", actions, want)
	}

	tester.MoveTo(ui.Point{X: open.X + 6, Y: open.Y + 6})
	if hovered := bounds("Open diff for working.go"); hovered != open {
		t.Fatalf("hover changed the diff target from %v to %v", open, hovered)
	}
	tester.ClickAt(ui.Point{X: discard.X + 2, Y: discard.Y + 2})
	if !slices.Equal(actions[len(want):], []string{"discard wt-1 working.go"}) {
		t.Fatalf("the edge of the discard slot did not activate only discard: %v", actions)
	}
}

func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u, o, st := tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects(); len(u)+len(o)+len(st) > 0 {
		t.Errorf("untracked=%v owned=%v static=%v", u, o, st)
	}
}

func TestStatusRefreshRemakesOnlyTheRowsItChanges(t *testing.T) {
	status := func(second string) PanelData {
		return PanelData{WorktreeID: "wt", Branches: []string{"main"}, Status: &orcarpc.GitStatusResult{Branch: "main", Entries: []orcarpc.GitStatusEntry{
			{Path: "a.go", Area: "unstaged", Status: "modified"},
			{Path: "b.go", Area: "unstaged", Status: second},
			{Path: "c.go", Area: "unstaged", Status: "modified"},
		}}}
	}
	data := ui.NewSignalFunc(status("modified"), nil)
	tt := ui.NewTester(func() { RenderPanel(NewPanelState(), data.Get, PanelCallbacks{Palette: theme.Colors}) }, 320, 430)
	tt.Frame()
	made := func(d PanelData) int {
		before := tt.Stats().Made
		data.Set(d)
		tt.Frame()
		return tt.Stats().Made - before
	}
	if n := made(status("modified")); n != 0 {
		t.Fatalf("an equal status made %d elements", n)
	}
	one := made(status("deleted"))
	if one == 0 || !tt.HasText("D") {
		t.Fatalf("a changed file kept its old mark: made=%d %v", one, tt.Texts())
	}
	all := made(PanelData{WorktreeID: "other", Status: status("modified").Status})
	if one*2 > all {
		t.Fatalf("one changed file made %d elements, all three %d", one, all)
	}
	clean(t, tt)
}

func TestCommentsAreAddedAndDeletedInPlace(t *testing.T) {
	st := NewDiffReviewState("wt", "local", "a.go", false, &orcarpc.GitDiffResult{OriginalContent: "a\n", ModifiedContent: "b\n"}, nil)
	var saved [][]ReviewComment
	tt := ui.NewTester(func() {
		RenderDiffReview(st, DiffCallbacks{Palette: theme.Colors, OnSaveComments: func(_ string, all []ReviewComment) { saved = append(saved, all) }})
	}, 900, 600)
	tt.Frame()
	st.Diff.OnGutterButton(editor.DiffLineRange{Side: editor.DiffNew, Start: 0})
	tt.Advance(time.Second)
	if err := tt.Click("Review comment"); err != nil {
		t.Fatal(err)
	}
	tt.Type("check this")
	if err := tt.Click("Save Comment"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(saved) != 1 || len(saved[0]) != 1 || !tt.HasText("check this") {
		t.Fatalf("comment not shown: saved=%v texts=%v", saved, tt.Texts())
	}
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if len(saved) != 2 || len(saved[1]) != 0 || tt.HasText("check this") {
		t.Fatalf("comment not deleted: saved=%v texts=%v", saved, tt.Texts())
	}
	clean(t, tt)
}
