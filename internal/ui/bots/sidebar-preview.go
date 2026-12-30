package bots

import (
	"cmp"
	"fmt"
	"slices"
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
	case e.bot.Paused:
		status = "Paused"
	case e.attention:
		status = "Needs you"
	case e.unread:
		status = "Unread"
	case e.running:
		status = "Working"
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
		uikit.StyleMenuPopup(panel, 360, p)
		bot := v.aboutID(id)
		host := func() string {
			b := bot.bot()
			return cmp.Or(b.MachineName, b.MachineID, "This computer")
		}
		down := ui.NewMemo(func() string {
			if v.cb.HostUnavailable != nil {
				return v.cb.HostUnavailable(bot.bot().MachineID)
			}
			return ""
		})
		status := ui.NewMemo(func() string {
			switch {
			case down.Get() != "":
				return down.Get()
			case bot.bot().Paused:
				return "Paused"
			case get().running:
				return "Working"
			default:
				return "Idle"
			}
		})
		showHome := func(needs bool) {
			closeCard()
			v.openBot(id)
			d := &v.s.Panel
			d.own(id)
			d.home()
			d.Hidden, d.tab, d.needsOnly = false, panelHome, needs
			d.focusHome = !needs
			d.itemSearch, d.itemSearchOpen = "", false
			delete(d.folded, "Needs you")
		}
		ui.OnCleanup(func() { overPanel = false })
		win := c.Size()
		panel.Key("bot-preview-"+id).OnHover(func(in bool) { overPanel = in; hover() }).Style(style.MaxWidth(func() float32 { return max(0, win.Get().Width-16) }), style.Padding(12), style.Gap(10), style.Background(p.BgPanel))
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(9)).Children(func() {
			v.botFace(func() face { return get().face }, 40).Style(style.Radius(theme.RadiusMD))
			ui.Column().Style(grow, style.Gap(3)).Children(func() {
				ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
					ui.Icon(func() *ui.SVG { return choose(bot.bot().MachineID == "", icons.Desktop, icons.Server) }).Label(func() string { return "Runs on " + host() }).Tooltip(host).Style(square(12), style.TextColor(p.TextMuted))
					ui.Text(func() string { return get().name }).Style(grow, oneLine, semibold, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary)).Tooltip(func() string {
						if desc := bot.bot().Specialty; desc != "" {
							return get().name + "\n" + desc
						}
						return get().name
					})
				})
				ui.Row().Tooltip(status.Get).Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
					ui.Box().Style(square(12), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
						ui.DynamicOn(status.Get, func(state string) {
							switch state {
							case "Paused":
								ui.Icon(icons.Pause).Style(square(12), style.TextColor(p.TextMuted))
							case "Working", "Connecting", "Connecting…":
								uikit.Spinner(12, p.TextSecondary)
							case "Idle":
								ui.Box().Style(square(8), style.Radius(4), style.BorderWidth(1), style.BorderColor(p.TextMuted))
							default:
								ui.Icon(icons.Plug).Style(square(12), style.TextColor(p.TextMuted))
							}
						})
					})
					ui.Text(status.Get).Style(grow, oneLine, v.small(p.TextMuted))
				})
			})
			ui.DynamicOn(func() string { return get().name }, func(name string) {
				v.panelIcon("Open "+name+"’s Home", icons.House, func() { showHome(false) })
			})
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
			return line
		})
		ui.Show(func() bool { return get().waiting == 0 && activity.Get() != "" }, func() {
			ui.Text(activity.Get).Style(fill, oneLine, v.small(p.TextSecondary))
		})
		ui.Show(func() bool { return down.Get() == "" && !bot.bot().Paused && get().waiting > 0 }, func() {
			theme.HDivider(p.BorderSubtle)
			ui.Column().Style(fill, style.Gap(6)).Children(func() {
				ui.ButtonBase().Key("bot-preview-view-"+id).Label("Review").Style(fill, style.Cursor(style.CursorPointer), style.Radius(theme.RadiusSM), v.hoverFill()).OnClick(func() { v.change(func() { showHome(false) }) }).Children(func() {
					ui.Row().Style(fill, style.Align(style.Center), style.Gap(4), style.Padding(2, 0)).Children(func() {
						ui.Text(func() string {
							if get().waiting == 1 {
								return "1 thing needs you"
							}
							return fmt.Sprintf("%d things need you", get().waiting)
						}).Style(grow, medium, v.small(p.TextPrimary))
						ui.Text("Review").Style(v.small(p.TextSecondary))
						ui.Icon(icons.ArrowRight).Style(square(12), style.TextColor(p.TextSecondary))
					})
				})
				count := ui.NewMemo(v.read(func() int { return v.s.NeedsYou(id) }))
				bot.pendingPreview(showHome, closeCard, false)
				ui.Show(func() bool { return get().waiting-count.Get() > 4 }, func() {
					ui.Text(func() string {
						return fmt.Sprintf("+%d more asks", get().waiting-count.Get()-3)
					}).Style(style.PaddingLeft(18), v.small(p.TextMuted))
				})
				ui.Show(func() bool { return count.Get() > 0 }, func() {
					expanded := ui.NewSignal(false)
					summary := func() string {
						if count.Get() == 1 {
							return "1 item it flagged for you"
						}
						return fmt.Sprintf("%d items it flagged for you", count.Get())
					}
					ui.ButtonBase().Label(summary).Style(fill, style.Cursor(style.CursorPointer), v.hoverFill(), style.Radius(theme.RadiusSM)).
						OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
						ui.Row().Style(fill, style.Gap(6), style.Align(style.Center), style.Padding(3, 0)).Children(func() {
							ui.Icon(previewInbox).Style(square(12), style.TextColor(p.TextSecondary))
							ui.Text(summary).Style(grow, oneLine, v.small(p.TextPrimary))
						})
					})
					ui.Show(expanded.Get, func() { bot.pendingPreview(showHome, closeCard, true) })
				})
			})
		})
	}, place)
}

var previewInbox = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"><path d="M3 12 7 4h10l4 8v8H3zM3 12h5l2 3h4l2-3h5"/></svg>`))

type previewRequest struct {
	key, title, hint string
	icon             *ui.SVG
	item             int
	chat             string
	tools            bool
	worker           string
}

func (d *Detail) extraNeeds(chats []Chat, emit func(previewRequest)) int {
	n := 0
	for _, tool := range d.Tools {
		if tool.Pending || !tool.SignIn || tool.SignedIn || tool.Problem != "" {
			continue
		}
		n++
		if emit != nil {
			emit(previewRequest{key: "sign-in-" + tool.Name, title: tool.Name, hint: "Needs you to sign in", icon: icons.TriangleAlert, tools: true})
		}
	}
	for _, w := range d.Work {
		if w.WorkerStatus != "needs-you" && w.WorkerStatus != "blocked" && w.WorkerStatus != "waiting" {
			continue
		}
		if w.DispatchID == "" || w.SessionID != "" && slices.ContainsFunc(chats, func(ch Chat) bool { return ch.ID == w.SessionID && !ch.Closed && ch.NeedsReply }) {
			continue
		}
		n++
		if emit != nil {
			emit(previewRequest{key: "work-" + w.DispatchID, worker: w.DispatchID, title: cmp.Or(w.Title, w.TaskID, w.DispatchID), hint: "Waiting for your answer", icon: icons.ChatQuestion})
		}
	}
	return n
}

func (v *view) openPendingWorker(id string) {
	for _, w := range v.detail().Work {
		if w.DispatchID != id {
			continue
		}
		if target := cmp.Or(w.SessionID, w.ChatID); target != "" {
			v.openChat(v.botID, target, target == v.bot().ChatSessionID)
		} else {
			v.s.Panel.tab = panelChats
		}
		return
	}
}

// Collect only while the popover is mounted. Keep the same order as the Needs you panel.
func (v *view) previewRequests(items bool) []previewRequest {
	const limit = 3
	v.s.Rev.Track()
	var rows []previewRequest
	if !items {
		for _, tool := range v.detail().Tools {
			if tool.Pending {
				rows = append(rows, previewRequest{key: "approval-" + tool.Name, title: tool.Name, hint: "Wants your approval", icon: icons.Shield, tools: true})
			}
		}
		for _, ch := range v.askingChats() {
			title := chatLabel(v.bot(), ch)
			if ch.Home {
				title = "Your chat with " + v.bot().Name
			}
			rows = append(rows, previewRequest{key: "chat-" + ch.ID, chat: ch.ID, title: title, hint: choose(ch.Ask.Approval, "Wants your approval", "Waiting for your answer"), icon: choose(ch.Ask.Approval, icons.Shield, icons.ChatQuestion)})
		}
		v.detail().extraNeeds(liveChats(v.detail().Chats, v.cb), func(r previewRequest) { rows = append(rows, r) })
		if len(rows) > limit+1 {
			return rows[:limit]
		}
		return rows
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

func (v *view) pendingPreview(showHome func(bool), closeCard func(), items bool) {
	rows := rx.DeriveDeep(func() []previewRequest { return v.previewRequests(items) })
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
			case r.worker != "":
				showHome(true)
				v.openPendingWorker(r.worker)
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
			Tooltip(func() string {
				r := row.Get()
				if r.hint == "" {
					return r.title
				}
				return r.title + " · " + r.hint
			}).
			Style(fill, style.Cursor(style.CursorPointer), theme.MenuItemTransition, style.Radius(theme.RadiusSM), v.hoverFill()).
			OnClick(func() { v.change(open) }).Children(func() {
			ui.Row().Style(fill, style.Gap(6), style.Padding(3, 2), style.Align(style.Center)).Children(func() {
				ink := v.p.AgentQuestion
				if row.Peek().item != 0 {
					ink = v.p.TextMuted
				} else if row.Peek().icon == icons.TriangleAlert {
					ink = v.p.DangerText
				}
				ui.Icon(row.Peek().icon).Style(square(12), style.TextColor(ink))
				ui.Text(title).Style(grow, oneLine, v.small(v.p.TextPrimary))
				ui.Show(func() bool { return row.Get().hint != "" }, func() {
					ui.Text(func() string { return "· " + row.Get().hint }).Style(style.MaxWidth(178), oneLine, v.small(v.p.TextMuted))
				})
			})
		})
	})
}
