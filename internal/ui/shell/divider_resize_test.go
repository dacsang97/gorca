package shell

import (
	"slices"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDividerDragMeasuresOnlyFinalTerminalGrid(t *testing.T) {
	app, _ := workingApp(t)
	var views []ui.Element
	app.SetTerminalAdapter(TerminalAdapter{Render: func(string, TerminalViewProps) {
		views = append(views, ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)))
	}})
	tt := newAppTester(app, app.View, 1600, 900)
	tt.Advance(time.Second)
	if len(views) != 2 {
		t.Fatalf("got %d terminal views, want two", len(views))
	}
	widths := func() [2]float32 { return [2]float32{views[0].LayoutBounds().W, views[1].LayoutBounds().W} }
	for i, name := range []string{"left sidebar", "pane", "right sidebar"} {
		var dividers []float32
		for _, item := range tt.AccessAll() {
			if item.Role == ui.RoleSplitter && item.Bounds.H > 400 {
				dividers = append(dividers, item.Bounds.X+item.Bounds.W/2)
			}
		}
		slices.Sort(dividers)
		if len(dividers) != 3 {
			t.Fatalf("expected three visible dividers, got %v", dividers)
		}
		before := widths()
		at := ui.Point{X: dividers[i], Y: 450}
		tt.PressButton(at, 0, 1)
		for range 3 {
			if i == 2 {
				at.X -= 24
			} else {
				at.X += 24
			}
			tt.MoveTo(at)
			tt.Advance(100 * time.Millisecond)
			if got := widths(); got != before {
				t.Fatalf("%s: intermediate terminal widths %v, want %v", name, got, before)
			}
		}
		// Capture must end even where the workbench cannot observe the up.
		tt.ReleaseButton(ui.Point{X: at.X, Y: -10}, 0)
		tt.Frame()
		if got := widths(); got[0] == before[0] || got[1] == before[1] {
			t.Fatalf("%s: release did not refit both terminals: %v -> %v", name, before, got)
		}
	}
	before := widths()
	tt.Resize(1700, 900)
	tt.Frame()
	if got := widths(); got == before {
		t.Fatal("window resize still held after divider release")
	}
}
