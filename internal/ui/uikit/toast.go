package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The types of a ui.Toast that Toasts shows with an icon.
const (
	ToastError   = "error"
	ToastSuccess = "success"
	ToastLoading = "loading"
)

// Toasts shows the window's toasts as Orca does: cards stacked in the bottom right corner, clear of
// the composer. Call it before the first toast.
func Toasts(p theme.Palette) {
	ui.ToastViewportBase(func(v ui.Element) {
		v.Style(s.Position(s.Absolute), s.Right(16), s.Bottom(40), s.Gap(8), s.Align(s.End))
	}, func(t ui.ToastParts) {
		t.Root.Style(s.Direction(s.Horizontal), s.Align(s.Start), s.Gap(10), s.Padding(12, 12, 12, 14), s.MaxWidth(416), s.Radius(theme.RadiusLG),
			s.Background(p.BgElevated), s.TextColor(p.TextPrimary), s.BorderWidth(1), s.BorderColor(p.BorderStrong), p.Elevate(theme.ElevationOverlay))
		icon := func(svg *ui.SVG, col s.Color) {
			ui.Icon(svg).Style(s.Width(16), s.Height(16), s.Margin(1, 0, 0, 0), s.NoShrink(true), s.TextColor(col))
		}
		switch t.Type {
		case ToastError:
			icon(icons.CircleX, p.Danger)
		case ToastSuccess:
			icon(icons.CircleCheck, p.Success)
		case ToastLoading:
			Spinner(16, p.TextSecondary)
		}
		ui.Column().Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(t.Title).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Medium))
			if t.Description != "" {
				ui.Text(t.Description).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
			}
		})
		if t.Action != "" {
			t.ActionButton().Style(s.NoShrink(true), s.Padding(3, 8), s.Radius(theme.RadiusSM), s.Background(p.BgHover), s.Hover(s.Background(p.BgActive))).
				Children(func() { ui.Text(t.Action).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Medium)) })
		}
		t.CloseButton().Label("Close").Style(s.NoShrink(true), s.Padding(1), s.Radius(theme.RadiusSM), s.TextColor(p.TextMuted), s.Hover(s.TextColor(p.TextPrimary))).
			Children(func() { ui.Icon(icons.Close).Style(s.Width(14), s.Height(14)) })
	})
}
