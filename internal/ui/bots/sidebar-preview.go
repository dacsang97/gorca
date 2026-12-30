package bots

import (
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botPreview struct {
	id, name, status           string
	face                       face
	pinned, attention, running bool
	waiting                    int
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
	return botPreview{id: e.bot.ID, name: e.bot.Name, status: status, face: faceOf(e.bot), pinned: e.pin >= 0, attention: e.attention, running: e.running, waiting: e.waiting}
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
		uikit.StyleMenuPopup(panel, 372, p)
		bot := v.aboutID(id)
		showHome := func(needs bool) {
			closeCard()
			v.openBot(id)
			d := &v.s.Panel
			d.own(id)
			d.home()
			d.Hidden, d.tab, d.needsOnly = false, panelHome, needs
			d.itemSearch, d.itemSearchOpen = "", false
			delete(d.folded, "Needs you")
		}
		ui.OnCleanup(func() { overPanel = false })
		panel.Key("bot-preview-"+id).OnHover(func(in bool) { overPanel = in; hover() }).Style(style.Padding(12), style.Gap(9), style.Background(p.BgPanel))
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(9)).Children(func() {
			v.botFace(func() face { return get().face }, 40).Style(style.Radius(theme.RadiusMD))
			ui.Column().Style(grow, style.Gap(3)).Children(func() {
				ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
					ui.Icon(func() *ui.SVG { return choose(bot.bot().MachineID == "", icons.Desktop, icons.Server) }).Style(square(12), style.TextColor(p.TextMuted))
					ui.Text(func() string { return get().name }).Style(grow, oneLine, semibold, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
				})
				ui.Row().Style(style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Box().Style(square(8), style.Radius(4), style.BorderWidth(1), style.BorderColor(p.TextMuted))
					ui.Text(func() string {
						if bot.bot().Paused {
							return "Paused"
						}
						if get().running {
							return "Working"
						}
						return "Idle"
					}).Style(v.small(p.TextMuted))
				})
			})
			ui.Show(func() bool { return get().pinned }, func() { ui.Icon(icons.Pin).Style(square(14), style.TextColor(p.TextMuted)) })
			v.panelIcon("Open bot home", icons.House, func() { showHome(false) })
		})
		activity := ui.NewMemo(func() string {
			b := bot.bot()
			chats := liveChats(bot.detail().Chats, bot.cb)
			line, _, state := botActivity(b, chats)
			if state == botWorking || state == botAsking || b.Paused {
				line = b.Specialty
				for _, ch := range chats {
					if !ch.Closed && ch.Status == "running" {
						line = chatLabel(b, ch)
						break
					}
				}
			}
			if b.MachineName != "" && line != "" {
				return b.MachineName + " · " + line
			}
			if line == "" {
				return b.MachineName
			}
			return line
		})
		ui.Show(func() bool { return get().waiting == 0 && activity.Get() != "" }, func() {
			ui.Text(activity.Get).Style(fill, oneLine, v.small(p.TextSecondary))
		})
		ui.Show(func() bool { return get().waiting > 0 }, func() {
			theme.HDivider(p.BorderSubtle)
			ui.Column().Style(fill, style.Gap(2)).Children(func() {
				ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Text(func() string { return fmt.Sprintf("%d pending", get().waiting) }).Style(grow, medium, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
					uikit.Button("View", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ArrowRight}).
						Key("bot-preview-view-" + id).OnClick(func() { v.change(func() { showHome(true) }) })
				})
				itemsOnly := func() bool {
					v.s.Rev.Track()
					return get().waiting > 1 && get().waiting == v.s.NeedsYou(id)
				}
				expanded := ui.NewSignal(false)
				ui.Show(itemsOnly, func() {
					summary := func() string { return fmt.Sprintf("%d items flagged for you", get().waiting) }
					ui.ButtonBase().Label(summary).Style(fill, style.Cursor(style.CursorPointer), v.hoverFill(), style.Radius(theme.RadiusSM)).
						OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
						ui.Row().Style(fill, style.Gap(6), style.Align(style.Center), style.Padding(3, 0)).Children(func() {
							ui.Icon(icons.Layers).Style(square(12), style.TextColor(p.TextSecondary))
							ui.Text(summary).Style(grow, oneLine, v.small(p.TextSecondary))
							ui.Icon(chevron(expanded.Get)).Style(square(12), style.TextColor(p.TextMuted))
						})
					})
				})
				ui.Show(func() bool { return !itemsOnly() || expanded.Get() }, func() { bot.pendingPreview(showHome, closeCard) })
			})
		})
	}, place)
}

type previewRequest struct {
	key, title, hint string
	icon             *ui.SVG
	item             int
	chat             string
	tools            bool
}

// Collect only while the popover is mounted. Keep the same order as the Needs you panel.
func (v *view) previewRequests() []previewRequest {
	const limit = 3
	v.s.Rev.Track()
	var rows []previewRequest
	if n := v.s.PendingTools(v.botID); n > 0 {
		rows = append(rows, previewRequest{key: "tools", title: fmt.Sprintf("Approvals (%d)", n), hint: "Review pending tools", icon: icons.Shield, tools: true})
	}
	for _, ch := range v.askingChats() {
		title := chatLabel(v.bot(), ch)
		if ch.Home {
			title = "Your chat with " + v.bot().Name
		}
		rows = append(rows, previewRequest{key: "chat-" + ch.ID, chat: ch.ID, title: title, hint: ch.Ask.line(), icon: choose(ch.Ask.Approval, icons.Shield, icons.ChatQuestion)})
		if len(rows) == limit {
			return rows
		}
	}
	for _, it := range v.detail().Items {
		if it.Status != "needs_you" {
			continue
		}
		hint := it.WaitingOn
		if len(it.Questions) > 0 {
			hint = it.Questions[0].Text
		}
		rows = append(rows, previewRequest{key: fmt.Sprintf("item-%d", it.Number), item: it.Number, title: fmt.Sprintf("#%d %s", it.Number, it.Title), hint: hint, icon: icons.File})
		if len(rows) == limit {
			break
		}
	}
	return rows
}

func (v *view) pendingPreview(showHome func(bool), closeCard func()) {
	rows := rx.DeriveDeep(v.previewRequests)
	type requestKey struct {
		id   string
		icon *ui.SVG
	}
	ui.ForStore(rows, func(r previewRequest) requestKey { return requestKey{r.key, r.icon} }, func(row *ui.Store[previewRequest]) {
		open := func() {
			r := row.Peek()
			switch {
			case r.tools:
				showHome(true)
				v.openPreferences("Tools")()
			case r.item != 0:
				if it := findItem(v.detail(), r.item); it != nil && it.Status == "needs_you" {
					showHome(true)
					v.openItemDetail(*it)
				}
			default:
				for _, ch := range v.askingChats() {
					if ch.ID == r.chat {
						closeCard()
						v.revealAsk(ch)
						return
					}
				}
			}
		}
		title := func() string { return row.Get().title }
		ui.ButtonBase().Key("preview-"+row.Peek().key).Label(title).
			Style(fill, style.Cursor(style.CursorPointer), theme.MenuItemTransition, style.Radius(theme.RadiusSM), v.hoverFill()).
			OnClick(func() { v.change(open) }).Children(func() {
			ui.Row().Style(fill, style.Gap(6), style.Padding(3, 2), style.Align(style.Center)).Children(func() {
				ui.Icon(row.Peek().icon).Style(square(12), style.TextColor(v.p.TextMuted))
				ui.Text(title).Style(grow, oneLine, v.small(v.p.TextSecondary))
			})
			ui.Show(func() bool { return row.Get().hint != "" }, func() {
				ui.Text(func() string { return row.Get().hint }).Style(fill, style.PaddingLeft(20), oneLine, v.small(v.p.TextMuted))
			})
		})
	})
}
