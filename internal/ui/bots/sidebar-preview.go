package bots

import (
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botPreview struct {
	id, name, status  string
	face              face
	pinned, attention bool
	waiting           int
}

func (e sidebarEntry) preview() botPreview {
	status := "Idle"
	switch {
	case e.attention:
		status = "Needs you"
	case e.unread:
		status = "Unread"
	case e.running:
		status = "Working"
	case e.bot.Paused:
		status = "Paused"
	}
	return botPreview{id: e.bot.ID, name: e.bot.Name, status: status, face: faceOf(e.bot), pinned: e.pin >= 0, attention: e.attention, waiting: e.waiting}
}

// The anchor and the popup are separate hit targets. Allow enough time to
// cross their gap, but cancel a pending open when just passing over a row.
func (v *view) previewCard(anchor ui.Element, id string, get func() botPreview, enabled func() bool, place ui.Placement) {
	c, p := ui.Current(), v.p
	open := ui.NewSignal(false)
	var cancel func()
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	ui.OnCleanup(stop)
	closeCard := func() { stop(); open.Set(false) }
	var overAnchor, overPanel bool
	hover := func() {
		in := overAnchor || overPanel
		stop()
		if in == open.Peek() {
			return
		}
		if in && !ui.Untrack(enabled) {
			return
		}
		cancel = c.After(choose(in, 300*time.Millisecond, 180*time.Millisecond), func() {
			cancel = nil
			open.Set(in && ui.Untrack(enabled))
		})
	}
	anchor.OnHover(func(in bool) { overAnchor = in; hover() }).OnPressInside(func() {
		// MyGo counts a press on the attached popover as inside the anchor.
		if !overPanel {
			closeCard()
		}
	})
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 242, p)
		ui.OnCleanup(func() { overPanel = false })
		panel.Key("bot-preview-"+id).OnHover(func(in bool) { overPanel = in; hover() }).Style(style.Padding(12), style.Gap(10))
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(9)).Children(func() {
			v.botFace(func() face { return get().face }, 32).Style(style.Radius(theme.RadiusSM))
			ui.Column().Style(grow, style.Gap(2)).Children(func() {
				ui.Text(func() string { return get().name }).Style(oneLine, medium, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
				ui.Text(func() string { return get().status }).Style(v.small(p.TextMuted), style.When(func() bool { return get().attention }, style.TextColor(p.Warning)))
			})
			ui.Show(func() bool { return get().pinned }, func() { ui.Icon(icons.Pin).Style(square(14), style.TextColor(p.TextMuted)) })
		})
		ui.Show(func() bool { return get().waiting > 0 }, func() {
			theme.HDivider(p.BorderSubtle)
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Icon(icons.ChatQuestion).Style(square(14), style.TextColor(p.Warning))
				ui.Text(func() string { return fmt.Sprintf("%d pending", get().waiting) }).Style(grow, medium, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
				v.action("bot-preview-view-"+id, "View", nil, func() {
					closeCard()
					v.openBot(id)
					d := &v.s.Panel
					d.own(id)
					d.home()
					d.Hidden, d.tab, d.needsOnly = false, panelHome, true
					d.itemSearch, d.itemSearchOpen = "", false
					delete(d.folded, "Needs you")
				}).Style(style.Background(p.BgActive))
			})
		})
	}, place)
}
