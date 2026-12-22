package uikit

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSelectKeyboardAndLongList(t *testing.T) {
	for _, p := range []theme.Palette{theme.Dark, theme.Light} {
		options := []Option[string]{
			{Value: "MO", Label: "Monday"},
			{Value: "TU", Label: "Tuesday"},
			{Value: "WE", Label: "Wednesday"},
			{Value: "TH", Label: "Thursday"},
			{Value: "FR", Label: "Friday"},
			{Value: "SA", Label: "Saturday"},
			{Value: "SU", Label: "Sunday"},
		}
		value := ui.NewSignal("MO")
		disabled := ui.NewSignal(false)
		changed := 0
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(p.UITheme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
				Select(value, rx.Const(options), theme.Colors, SelectProps[string]{
					Label: "Weekday", Block: true, Size: theme.SizeSM, Disabled: disabled.Get, Text: value.Get, OnChange: func(string) { changed++ },
				})
			})
		}, 220, 174)
		tt.Frame()
		trigger, ok := tt.Find("Weekday")
		if !ok || trigger.H != 28 || trigger.W != 196 {
			t.Fatalf("compact trigger geometry %+v", trigger)
		}
		if err := tt.Click("Weekday"); err != nil {
			t.Fatal(err)
		}
		tt.Key(0, ui.KeyEnd)
		tt.Advance(time.Second)
		row, ok := tt.Find("Sunday")
		if !ok || row.Y+row.H > 174 || row.Y < trigger.Y+trigger.H {
			t.Fatalf("last option outside visible popup: %+v", row)
		}
		tt.Key(0, ui.KeyEnter)
		if value.Peek() != "SU" || changed != 1 || tt.HasText("Sunday") {
			t.Fatalf("selection=%s changed=%d", value.Peek(), changed)
		}
		tt.Key(0, ui.KeyDown)
		if !tt.HasText("Sunday") {
			t.Fatal("trigger lost focus on selection")
		}
		tt.Key(0, ui.KeyHome)
		tt.Key(0, ui.KeyEscape)
		if value.Peek() != "SU" || changed != 1 || tt.HasText("Monday") {
			t.Fatal("Escape should cancel")
		}
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyT)
		tt.Key(0, ui.KeyH)
		tt.Key(0, ui.KeyEnter)
		if value.Peek() != "TH" {
			t.Fatalf("typeahead selected %q", value.Peek())
		}
		tt.Key(0, ui.KeyDown)
		tt.Key(0, ui.KeyM)
		tt.Key(0, ui.KeyO)
		tt.Key(0, ui.KeyEnter)
		if value.Peek() != "MO" {
			t.Fatalf("typeahead persisted from prior popup: %q", value.Peek())
		}
		disabled.Set(true)
		tt.Frame()
		tt.ClickAt(ui.Point{X: trigger.X + 4, Y: trigger.Y + 4})
		if tt.HasText("Monday") {
			t.Fatal("disabled select opened")
		}
	}
}

func TestInputAdornmentFocusAndClear(t *testing.T) {
	value := ui.NewSignal("")
	disabled := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(theme.Dark.UITheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			Input(value, theme.Colors, InputProps{Label: "Query", Prefix: icons.Search, Clearable: true, Disabled: disabled.Get})
		})
	}, 260, 100)
	tt.Frame()
	tt.ClickAt(ui.Point{X: 30, Y: 30})
	tt.Type("search")
	if value.Peek() != "search" {
		t.Fatalf("click on prefix did not focus field, got %q", value.Peek())
	}
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	tt.Type("again")
	if value.Peek() != "again" {
		t.Fatalf("clearing lost focus, got %q", value.Peek())
	}
	disabled.Set(true)
	tt.Frame()
	tt.ClickAt(ui.Point{X: 30, Y: 30})
	tt.Type("disabled")
	if value.Peek() != "again" || tt.HasText("Clear") {
		t.Fatal("disabled field accepted edits")
	}
}

func TestButtonDensityAndDisabledOpacity(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light, theme.Dark} {
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(p.UITheme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(6), s.Background(p.BgPanel)).Children(func() {
				Button("Compact", p, ButtonProps{Size: theme.SizeSM})
				Button("Small", p, ButtonProps{Size: theme.SizeForm})
				Button("Default", p, ButtonProps{})
				Button("Large", p, ButtonProps{Size: theme.SizeLG})
				Button("Save", p, ButtonProps{Variant: BtnPrimary, Disabled: Yes, Block: true})
			})
		}, 280, 260)
		tt.Frame()
		for label, want := range map[string]float32{"Compact": 24, "Small": 32, "Default": 36, "Large": 40} {
			if rect, ok := tt.Find(label); !ok || rect.H != want {
				t.Errorf("%s button height %g, want %g", label, rect.H, want)
			}
		}
		rect, ok := tt.Find("Save")
		if !ok {
			t.Fatal("missing disabled action")
		}
		// Half-strength monochrome on the panel should remain mid-gray in either scheme.
		r, _, _, _ := tt.Image().At(int(rect.X+16), int(rect.Y+rect.H/2)).RGBA()
		if v := r >> 8; v < 104 || v > 156 {
			t.Fatalf("disabled primary should dim once, got red channel %d", v)
		}
	}
}
