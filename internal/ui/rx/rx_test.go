package rx

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

type model struct {
	rev    Rev
	shown  int
	hidden int
	rows   []string
}

func TestATouchWakesOnlyReadersOfWhatChanged(t *testing.T) {
	m := &model{rows: []string{"a"}}
	runs := 0
	tt := ui.NewTester(func() {
		shown := Derive(func() int { return m.shown }, &m.rev)
		ui.Text(func() string { runs++; return strconv.Itoa(shown.Get()) })
		rows := DeriveDeep(func() []string { return append([]string(nil), m.rows...) }, &m.rev)
		ui.For(rows, func(r string) string { return r }, func(r string) { ui.Text(r) })
	}, 200, 100)
	tt.Frame()
	before, made := runs, tt.Stats().Made

	m.hidden = 7
	m.rev.Touch()
	tt.Frame()
	if runs != before || tt.Stats().Made != made {
		t.Fatalf("an unread change ran %d bindings and made %d nodes", runs-before, tt.Stats().Made-made)
	}

	m.shown, m.rows = 3, append(m.rows, "b")
	m.rev.Touch()
	tt.Frame()
	if runs != before+1 || !tt.HasExactText("3") || !tt.HasExactText("b") {
		t.Fatalf("runs = %d, texts = %q", runs-before, tt.Texts())
	}
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("untracked reads: %v", u)
	}
}

func TestMirrorFollowsTheModelAndKeepsEdits(t *testing.T) {
	m := &model{}
	var sig *ui.Signal[int]
	tt := ui.NewTester(func() {
		sig = Mirror(func() int { m.rev.Track(); return m.shown })
		ui.Textf("%d", sig)
	}, 200, 100)
	m.shown = 4
	m.rev.Touch()
	tt.Frame()
	if sig.Peek() != 4 || !tt.HasExactText("4") {
		t.Fatalf("mirror = %d, texts = %q", sig.Peek(), tt.Texts())
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("owned writes: %v", w)
	}
}
