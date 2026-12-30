package bots

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestItemScreenReaderSteps(t *testing.T) {
	b := Bot{ID: "scout", Name: "Scout"}
	var finish func([]Item, string, error)
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{LoadClosedItems: func(_ Bot, _ string, done func([]Item, string, error)) { finish = done }})
	d := s.Details[b.ID]
	d.Items = []Item{{BotID: b.ID, Number: 3, Title: "Scope", Status: "done"}, {BotID: b.ID, Number: 2, Title: "Review", Status: "done"}}
	d.ClosedTotal, d.ClosedCursor = 3, "2"
	s.Rev.Touch()
	settle(tt)
	tt.UseScreenReader()
	click("Closed")
	click("Scope")
	expect := func(want ...string) {
		t.Helper()
		if got := tt.Announcements(); !slices.Equal(got, want) {
			t.Fatalf("announcements %q, want %q", got, want)
		}
	}
	expect()
	step := func(key ui.Key) { tt.Key(ui.Cmd|ui.Alt, key); tt.Frame() }
	step(ui.KeyUp)
	expect("First item")
	step(ui.KeyDown)
	expect("Item 2 of 3: Review")
	s.Rev.Touch()
	settle(tt)
	expect()
	step(ui.KeyDown)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	expect()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	expect("Loading item…")
	finish([]Item{{BotID: b.ID, Number: 1, Title: "Publish", Status: "done"}}, "", nil)
	settle(tt)
	expect("Item 3 of 3: Publish")
	step(ui.KeyDown)
	expect("Last item")
	step(ui.KeyDown)
	expect("Last item")
}
