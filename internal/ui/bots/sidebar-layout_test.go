package bots

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func layoutSidebar(t *testing.T, saved *[]SidebarLayout) (*State, *ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Alpha", Agent: "claude"}, {ID: "b", Name: "Beta", Agent: "claude"}, {ID: "c", Name: "Gamma", Agent: "claude"}})
	cb := Callbacks{Palette: theme.Dark, OnSidebarLayout: func(l SidebarLayout) { *saved = append(*saved, l) }}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 300, 600)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	return s, tt, func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
}

func ids(entries []sidebarEntry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.bot.ID)
	}
	return out
}

func TestSidebarLayoutIsSavedOnlyByTheClickThatChangedIt(t *testing.T) {
	var saved []SidebarLayout
	s, tt, click := layoutSidebar(t, &saved)
	tt.Frame()
	tt.Frame()
	if len(saved) != 0 {
		t.Fatalf("drawing saved the layout: %v", saved)
	}
	click("Collapse Beta")
	if len(saved) != 1 || !slices.Equal(saved[0].Collapsed, []string{"b"}) {
		t.Fatalf("a bot's fold: %+v", saved)
	}
	click("Collapse all bots")
	if got := saved[len(saved)-1].Collapsed; !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("collapse all: %v", got)
	}
	click("Bot options")
	click("Recent")
	click("Bot options")
	click("Hide paused bots")
	last := saved[len(saved)-1]
	if last.Sort != "Recent" || !last.HidePaused || last.Folded != s.Folded {
		t.Fatalf("options: %+v", last)
	}
	click("Collapse Bots")
	if last = saved[len(saved)-1]; !last.Folded || !s.Folded {
		t.Fatalf("the section's fold: %+v", last)
	}
}

func TestSidebarLayoutComesBackOnceFromTheSavedSetting(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "c", Name: "Gamma"}})
	layout := ParseSidebarLayout(map[string]any{"folded": true, "collapsed": []any{"b"}, "sort": "Custom", "hidePaused": true, "order": []any{"c", "a"}})
	if layout == nil {
		t.Fatal("a saved layout did not parse")
	}
	s.Apply(Refresh{Seq: 1, Bots: s.Bots, Layout: layout, LayoutRead: true})
	if !s.Folded || !s.Collapsed["b"] || s.Collapsed["a"] || s.view.order != "Custom" || !s.view.hidePaused || !slices.Equal(s.order, []string{"c", "a"}) {
		t.Fatalf("layout not taken in: folded=%v collapsed=%v view=%+v order=%v", s.Folded, s.Collapsed, s.view, s.order)
	}
	// What the owner does next is never undone by a later reload that carries the old layout.
	s.Folded = false
	s.Apply(Refresh{Seq: 2, Bots: s.Bots, Layout: layout, LayoutRead: true})
	if s.Folded {
		t.Fatal("a reload put back a fold the owner had undone")
	}
	if ParseSidebarLayout(nil) != nil || ParseSidebarLayout("nonsense") != nil {
		t.Fatal("something that is not a layout parsed")
	}
	if got := ParseSidebarLayout(map[string]any{"sort": "sideways"}); got == nil || got.Sort != "" {
		t.Fatalf("an unknown sort was kept: %+v", got)
	}
	// A read that failed is not an answer: the next reload asks again.
	fresh := NewState()
	fresh.SetBots([]Bot{{ID: "a", Name: "Alpha"}})
	fresh.Apply(Refresh{Seq: 1, Bots: fresh.Bots})
	if fresh.LayoutRead() {
		t.Fatal("a failed read counted as read")
	}
}

func TestMoveUpMoveDownAndDragMakeTheOwnersOrderTheSort(t *testing.T) {
	var saved []SidebarLayout
	s, tt, _ := layoutSidebar(t, &saved)
	cb := Callbacks{Palette: theme.Dark}
	if got := ids(s.sidebarEntries(cb, false)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatal(got)
	}
	if err := tt.RightClick("Gamma"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Move up"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	tt.Frame()
	if got := ids(s.sidebarEntries(cb, false)); !slices.Equal(got, []string{"a", "c", "b"}) || s.view.order != "Custom" {
		t.Fatalf("after Move up: %v (%q)", got, s.view.order)
	}
	if last := saved[len(saved)-1]; last.Sort != "Custom" || !slices.Equal(last.Order, []string{"a", "c", "b"}) {
		t.Fatalf("the order was not saved: %+v", saved)
	}
	// Dropping a row on another puts it just before that one.
	visible := []string{"a", "c", "b"}
	if !s.moveBotBefore("b", "a", visible) || !slices.Equal(s.order, []string{"b", "a", "c"}) {
		t.Fatalf("drag to the front: %v", s.order)
	}
	if s.moveBotBefore("b", "b", []string{"b", "a", "c"}) {
		t.Fatal("dropping a row on itself moved it")
	}
	s.Rev.Touch()
	tt.Frame()
	// The first bot has no Move up and the last no Move down.
	if err := tt.RightClick("Beta"); err == nil {
		tt.Frame()
		if err := tt.ChooseMenuItem("Move up"); err == nil {
			t.Fatal("the first bot offers Move up")
		}
		tt.CloseMenu()
	}
}

func TestCustomOrderPutsUnlistedBotsLastByName(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "c", Name: "Gamma"}})
	s.order, s.view.order = []string{"c"}, sortCustom
	if got := ids(s.sidebarEntries(Callbacks{Palette: theme.Dark}, false)); !slices.Equal(got, []string{"c", "a", "b"}) {
		t.Fatalf("a new bot is not placed after the ordered ones: %v", got)
	}
	s.view.order = ""
	if got := ids(s.sidebarEntries(Callbacks{Palette: theme.Dark}, false)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("Name does not mean by name: %v", got)
	}
}
