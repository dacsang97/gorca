package uikit

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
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
		value := "MO"
		disabled := false
		changed := 0
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(p.UITheme())
			ui.Column(c).Fill().Padding(12).Children(func() {
				if Select(c, &value, value, options, p, SelectProps{Label: "Weekday", Block: true, Size: theme.SizeSM, Disabled: disabled}).Changed() {
					changed++
				}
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
		if value != "SU" || changed != 1 || tt.HasText("Sunday") {
			t.Fatalf("selection=%s changed=%d", value, changed)
		}
		tt.Key(0, ui.KeyDown)
		if !tt.HasText("Sunday") {
			t.Fatal("trigger lost focus on selection")
		}
		tt.Key(0, ui.KeyHome)
		tt.Key(0, ui.KeyEscape)
		if value != "SU" || changed != 1 || tt.HasText("Monday") {
			t.Fatal("Escape should cancel")
		}
		tt.Key(0, ui.KeyDown)
		tt.Type("th")
		tt.Key(0, ui.KeyEnter)
		if value != "TH" {
			t.Fatalf("typeahead selected %q", value)
		}
		tt.Key(0, ui.KeyDown)
		tt.Type("mo")
		tt.Key(0, ui.KeyEnter)
		if value != "MO" {
			t.Fatalf("typeahead persisted from prior popup: %q", value)
		}
		disabled = true
		tt.Frame()
		tt.ClickAt(trigger.X+4, trigger.Y+4)
		if tt.HasText("Monday") {
			t.Fatal("disabled select opened")
		}
	}
}

func TestInputAdornmentFocusAndClear(t *testing.T) {
	var value string
	disabled := false
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).Fill().Padding(12).Children(func() {
			Input(c, &value, theme.Dark, InputProps{Label: "Query", Prefix: icons.Search, Clearable: true, Disabled: disabled})
		})
	}, 260, 100)
	tt.Frame()
	tt.ClickAt(30, 30)
	tt.Type("search")
	if value != "search" {
		t.Fatalf("click on prefix did not focus field, got %q", value)
	}
	if err := tt.Click("Clear"); err != nil {
		t.Fatal(err)
	}
	tt.Type("again")
	if value != "again" {
		t.Fatalf("clearing lost focus, got %q", value)
	}
	disabled = true
	tt.Frame()
	tt.ClickAt(30, 30)
	tt.Type("disabled")
	if value != "again" || tt.HasText("Clear") {
		t.Fatal("disabled field accepted edits")
	}
}

func TestButtonDensityAndDisabledOpacity(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light, theme.Dark} {
		tt := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(p.UITheme())
			ui.Column(c).Fill().Padding(12).Gap(6).Background(p.BgPanel).Children(func() {
				Button(c, "Compact", p, ButtonProps{Size: theme.SizeSM})
				Button(c, "Small", p, ButtonProps{Size: theme.SizeForm})
				Button(c, "Default", p, ButtonProps{})
				Button(c, "Large", p, ButtonProps{Size: theme.SizeLG})
				Button(c, "Save", p, ButtonProps{Variant: BtnPrimary, Disabled: true, Block: true})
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
