package splittree

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// clean fails the test for what a retained view must not do.
func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for what, found := range map[string][]string{
		"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(),
		"static effects": tt.StaticEffects(), "disposed memos": tt.DisposedMemos(),
	} {
		if len(found) > 0 {
			t.Errorf("%s: %v", what, found)
		}
	}
}

// fields shows the layout with a text field in each pane, and counts how often
// each pane was made.
func fields(layout *Layout) (tt *ui.Tester, made map[string]int) {
	made = map[string]int{}
	tt = ui.NewTester(func() {
		Render(layout, RenderCallbacks{
			Palette: theme.Colors,
			OnFocus: func(id string) { layout.FocusedPaneID = id },
			OnZoom:  layout.ToggleZoom,
			OnSplit: func(string, Axis) {},
			RenderLeaf: func(pane Pane) {
				made[pane.ID]++
				ui.TextInput(ui.NewSignal("")).Label("field " + pane.ID).Style(s.Width(s.Fill))
				ui.Text(func() string {
					tab, _ := pane.Tab()
					if pane.Focused() {
						return pane.ID + " focused on " + tab.Title
					}
					return pane.ID + " shows " + tab.Title
				})
			},
		})
	}, 1200, 800)
	return tt, made
}

func TestChangingTheTreeKeepsEveryPane(t *testing.T) {
	layout := NewDefaultLayout()
	a := layout.FocusedPaneID
	b, _ := layout.SplitPane(a, AxisHorizontal, Tab{Kind: TabTerminal, Title: "b"})
	c, _ := layout.SplitPane(b, AxisVertical, Tab{Kind: TabTerminal, Title: "c"})
	tt, made := fields(layout)
	if err := tt.Focus("field " + b); err != nil {
		t.Fatal(err)
	}
	tt.Type("kept")

	var d string
	for _, step := range []struct {
		name   string
		change func()
	}{
		{"split another pane", func() { d, _ = layout.SplitPane(a, AxisVertical, Tab{Kind: TabTerminal, Title: "d"}) }},
		{"split it", func() { layout.SplitPane(b, AxisHorizontal, Tab{Kind: TabTerminal, Title: "e"}) }},
		{"swap", func() { layout.SwapPanes(b, d) }},
		{"move to an edge", func() { layout.movePane(paneDrop{source: b, target: c, zone: paneBottom}) }},
		{"move its neighbor", func() { layout.movePane(paneDrop{source: c, target: a, zone: paneLeft}) }},
		{"zoom", func() { layout.ToggleZoom(b) }},
		{"restore", func() { layout.ToggleZoom(b) }},
		{"close another", func() { layout.ClosePane(a) }},
		{"focus another", func() { layout.FocusedPaneID = c }},
	} {
		step.change()
		layout.Rev.Touch()
		tt.Frame()
		if !tt.Focused("field " + b) {
			t.Errorf("%s: the field lost the focus", step.name)
		}
		if !tt.HasText("kept") && fieldValue(tt, b) != "kept" {
			t.Errorf("%s: the field lost its text", step.name)
		}
		// Every pane shows where the tree has it.
		if layout.ZoomedPaneID == "" {
			for i, pane := range layout.AllPanes() {
				if _, ok := tt.Find("field " + pane.PaneID); !ok {
					t.Errorf("%s: pane %d (%s) does not show", step.name, i, pane.PaneID)
				}
			}
		} else if _, ok := tt.Find("field " + c); ok {
			t.Errorf("%s: a pane shows beside the zoomed one", step.name)
		}
	}
	for id, n := range made {
		if n != 1 {
			t.Errorf("pane %s was made %d times", id, n)
		}
	}
	if !tt.HasText(c + " focused on c") {
		t.Errorf("focus did not reach the pane: %q", tt.Texts())
	}
	clean(t, tt)
}

func fieldValue(tt *ui.Tester, id string) string {
	for _, info := range tt.AccessAll() {
		if info.Name == "field "+id {
			return info.Value
		}
	}
	return ""
}

func TestAnUnrelatedTouchMakesNothing(t *testing.T) {
	layout := NewDefaultLayout()
	a := layout.FocusedPaneID
	b, _ := layout.SplitPane(a, AxisHorizontal, Tab{Kind: TabTerminal, Title: "b"})
	tt, made := fields(layout)
	tt.Frame()

	before := tt.Stats()
	layout.SidebarWidth = 300
	layout.Rev.Touch()
	tt.Frame()
	if after := tt.Stats(); after.Made != before.Made || after.Arranged != before.Arranged || after.Painted != before.Painted {
		t.Errorf("an unrelated touch did work: %+v, then %+v", before, after)
	}

	layout.FindPane(a).Tabs[0].Title = "renamed"
	layout.Rev.Touch()
	tt.Frame()
	if after := tt.Stats(); after.Made != before.Made || !tt.HasText(a+" shows renamed") {
		t.Errorf("a title made %d nodes, texts %q", after.Made-before.Made, tt.Texts())
	}

	layout.FindPane(a).Tabs[0].Agent = "claude"
	layout.Rev.Touch()
	tt.Frame()
	if made[a] != 1 || made[b] != 1 {
		t.Errorf("a new icon remade the panes: %v", made)
	}
	clean(t, tt)
}

func TestPercentFollowsTheModelAndIsSavedClamped(t *testing.T) {
	layout := NewDefaultLayout()
	a := layout.FocusedPaneID
	layout.SplitPane(a, AxisHorizontal, Tab{Kind: TabTerminal, Title: "b"})
	saves := 0
	tt := ui.NewTester(func() {
		Render(layout, RenderCallbacks{Palette: theme.Colors, OnChanged: func() { saves++ }, RenderLeaf: func(pane Pane) {
			ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Label(pane.ID)
		}})
	}, 2001, 400)
	width := func() float32 { r, _ := tt.Find(a); return r.W }

	layout.Root.Percent = 25
	layout.Rev.Touch()
	tt.Frame()
	if width() != 500 {
		t.Fatalf("the split did not follow the model: %v", width())
	}
	tt.Drag(ui.Point{X: 500, Y: 200}, ui.Point{X: 150, Y: 200})
	if layout.Root.Percent != MinSplitPercent || width() != 200 || saves != 1 {
		t.Fatalf("percent %v, width %v, saves %d", layout.Root.Percent, width(), saves)
	}
	// Back to what the model said before the drag.
	layout.Root.Percent = 25
	layout.Rev.Touch()
	tt.Frame()
	if width() != 500 {
		t.Fatalf("the split kept the dragged size: %v", width())
	}
	if err := tt.Focus("Divider"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	if layout.Root.Percent <= 25 || saves != 2 {
		t.Fatalf("arrow key: percent %v, saves %d", layout.Root.Percent, saves)
	}
	clean(t, tt)
}

func TestRevIsNotSaved(t *testing.T) {
	layout := NewDefaultLayout()
	layout.Rev.Touch()
	data, err := json.Marshal(layout)
	if err != nil || strings.Contains(string(data), "Rev") {
		t.Fatalf("saved %s, %v", data, err)
	}
}
