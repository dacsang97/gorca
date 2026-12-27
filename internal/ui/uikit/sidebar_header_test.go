package uikit

import (
	"image"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// A sidebar too narrow for the collapse-all button and the quiet ones hides the former whole, as half
// a button would show beside them.
func TestSidebarHeaderHidesAccessoryItHasNoRoomFor(t *testing.T) {
	p := theme.Colors
	drawn := func(width float32) bool {
		tester := ui.NewTester(func() {
			SidebarSectionHeader(p, SidebarHeader{
				Title: func() string { return "Projects" },
				Fold: &SectionFold{
					Collapsed: func() bool { return false },
					Label:     func() string { return "Collapse Projects" }, OnToggle: func() {},
				},
				Accessory: func() {
					CollapseAllIcon(p, func() bool { return false }, func() string { return "Collapse all" })
				},
				Quiet: func() {
					HeaderIcon(icons.Sliders, p, ActionIconProps{Title: "Options"}).Style(HeaderReveal(nil))
					HeaderIcon(icons.FolderPlus, p, ActionIconProps{Title: "Add project"}).Style(HeaderReveal(nil))
				},
				Actions: func() { HeaderIcon(icons.Plus, p, ActionIconProps{Title: "New"}) },
			})
		}, width, 60)
		tester.Frame()
		if err := tester.Hover("Collapse Projects"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		tester.Frame()
		all, ok := tester.Find("Collapse all")
		options, found := tester.Find("Options")
		if !ok || !found {
			t.Fatal("the header should have both buttons")
		}
		box, end := all, options.X
		img := tester.Image()
		ground := img.At(int(box.X)+1, int(box.Y)+1)
		for y := int(box.Y) + 1; y < int(box.Y+box.H)-1; y++ {
			for x := int(box.X) + 1; x < int(min(box.X+box.W, end))-1; x++ {
				if (image.Point{X: x, Y: y}).In(img.Bounds()) && img.At(x, y) != ground {
					return true
				}
			}
		}
		return false
	}
	if !drawn(280) {
		t.Error("a wide header should show collapse-all on hover")
	}
	if drawn(174) {
		t.Error("a narrow header should not show part of collapse-all")
	}
}
