package bots

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	panelHome = iota
	panelChats
	panelFiles
	panelConnectors
	panelPeople
)

// panelPage is what the bot's panel shows: another page is made anew.
type panelPage struct {
	tab                    int
	settings               bool
	automation, suggestion string
	item                   int
}

// panelPage skips an automation, suggestion or item that is gone.
func (v *view) panelPage() panelPage {
	d, data := &v.s.Panel, v.detail()
	switch {
	case d.tab != panelHome:
		return panelPage{tab: d.tab}
	case d.settings:
		return panelPage{settings: true}
	case findAutomation(data, d.automation) != nil:
		return panelPage{automation: d.automation}
	case findSuggestion(data, d.suggestion) != nil:
		return panelPage{suggestion: d.suggestion}
	case findItem(data, d.item) != nil:
		return panelPage{item: d.item}
	}
	return panelPage{}
}

func (v *view) rightPanel() {
	p, d := v.p, &v.s.Panel
	titleBar := ui.Current().TitleBar()
	ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgSidebar), style.Overflow(style.Clip)).Children(func() {
		ui.Row().Style(fill, style.Height(theme.HeaderH), style.PaddingLeft(6), style.PaddingRight(func() float32 { return 6 + titleBar.Get().Right }), style.Gap(2), style.NoShrink(true), style.Align(style.Center)).DragWindow().Children(func() {
			v.panelTab(panelHome, "Home", icons.House)
			v.panelTab(panelConnectors, "Connectors", icons.Plug)
			v.panelTab(panelChats, "Chats", icons.MessageSquare)
			v.panelTab(panelPeople, "People", icons.Users)
			v.panelTab(panelFiles, "Files", icons.Folder)
			ui.Box().Style(style.Grow(1))
			v.panelToggle()
		})
		theme.HDivider(p.BorderSubtle)
		if d.member != "" {
			v.memberCrumb(v.botID)
		}
		ui.Column().Key("panel-"+v.botID).Style(fill, style.Grow(1), style.MinHeight(0), style.Overflow(style.Clip)).Children(func() {
			page := ui.NewMemo(v.panelPage)
			ui.DynamicOn(page.Get, func(at panelPage) {
				switch {
				case at.tab == panelChats:
					v.panelChats()
				case at.tab == panelConnectors:
					v.panelConnectors()
				case at.tab == panelPeople:
					v.panelPeople()
				case at.tab == panelFiles:
					if v.cb.RenderFiles != nil {
						v.cb.RenderFiles(ui.Untrack(v.bot))
					}
				case at.settings:
					v.settings()
				case at.automation != "":
					v.automationPage(at.automation)
				case at.suggestion != "":
					v.suggestionPage(at.suggestion)
				case at.item != 0:
					v.itemPage(at.item)
				default:
					v.panelHome()
				}
			})
			// What is gone does not come back by itself.
			ui.Watch(v.read(func() bool {
				at := page.Get()
				return at == panelPage{} && (d.automation != "" || d.suggestion != "" || d.item != 0)
			}), func(gone, _ bool) {
				if gone {
					v.change(func() { d.automation, d.suggestion, d.item = "", "", 0 })
				}
			})
		})
	})
}

// waiting counts what waits on the owner.
func (v *view) waiting() int {
	return v.s.NeedsYou(v.botID) + v.s.PendingTools(v.botID) + len(v.askingChats())
}

// askingChats are the bot's chats that wait for the owner, those with something to approve first.
func (v *view) askingChats() []Chat {
	v.s.Rev.Track()
	var chats []Chat
	for _, ch := range liveChats(v.detail().Chats, v.cb) {
		if ch.NeedsReply && !ch.Closed {
			chats = append(chats, ch)
		}
	}
	slices.SortStableFunc(chats, func(a, b Chat) int { return choose(a.Ask.Approval, 0, 1) - choose(b.Ask.Approval, 0, 1) })
	return chats
}

// panelAsks lists the chats that wait for the owner; each opens at what it asks.
func (v *view) panelAsks() {
	asks := rx.DeriveDeep(v.askingChats)
	type key struct {
		id       string
		approval bool
	}
	ui.ForStore(asks, func(ch Chat) key { return key{ch.ID, ch.Ask.Approval} }, func(ch *ui.Store[Chat]) {
		title := func() string {
			if ch.Get().Home {
				return "Your chat with " + v.bot().Name
			}
			return chatLabel(v.bot(), ch.Get())
		}
		v.panelRow("ask-"+ch.Peek().ID, title, func() string { return ch.Get().Ask.line() }, choose(ch.Peek().Ask.Approval, icons.Shield, icons.ChatQuestion), func() {
			at := ch.Peek()
			v.openChat(v.botID, at.ID, at.Home)
			if v.cb.OnRevealAsk != nil {
				v.cb.OnRevealAsk(v.bot(), at)
			}
		})
	})
}

// panelTab opens a tab of the panel. Only the open tab carries its title; the others are
// their glyph, with the title as tooltip and name. Home's count of what waits shows either way.
func (v *view) panelTab(tab int, label string, icon *ui.SVG) {
	s, d := v.s, &v.s.Panel
	open := v.read(func() bool { return d.tab == tab })
	waiting := func() int {
		if tab != panelHome {
			return 0
		}
		return v.waiting()
	}
	v.styleGhost(ui.ButtonBase(), ghost{
		icon: rx.Const(icon), active: open,
		text: func() string {
			return strings.TrimSpace(choose(open(), label, "") + " " + countText(waiting)())
		},
	}).Label("Bot " + label).Tooltip(func() string {
		if n := waiting(); n > 0 {
			return fmt.Sprintf("%s: %d waiting", label, n)
		}
		return label
	}).Key("bot-panel-" + label).OnClick(func() {
		v.change(func() {
			s.ClearKeys()
			d.tab = tab
			d.home()
			s.Confirm = ""
		})
	})
}

func (d *DetailPanel) home() {
	d.prefs.generator.stop()
	d.settings, d.item, d.automation, d.suggestion = false, 0, "", ""
}

// panelBack heads a page of the panel, which Escape leaves too.
func (v *view) panelBack(title string) {
	p, home := v.p, v.s.Panel.home
	ui.Shortcut(0, ui.KeyEscape, func() { v.change(home) })
	ui.Row().Style(fill, style.Padding(8), style.Gap(6), style.Align(style.Center)).Children(func() {
		v.panelIcon("Back to bot home", icons.ArrowLeft, home)
		ui.Text(title).Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary))
	})
}

func (v *view) panelHome() {
	ui.Row().Style(fill, style.Padding(14, 12, 12, 16), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).Children(v.panelHeader)
	ui.ScrollView().Key("bot-activity").Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(0, 8, 14, 14), style.Gap(4)).Children(v.panelSections)
	})
}

func (v *view) openPreferences(page string) func() {
	return func() { v.s.Panel.openPreferences(v.bot(), page) }
}

// panelHeader is who the bot is and what it is doing.
func (v *view) panelHeader() {
	p, d := v.p, &v.s.Panel
	type activity struct {
		line string
		at   standing
	}
	now := ui.NewMemo(func() activity {
		b := v.bot()
		line, _, at := botActivity(b, liveChats(v.detail().Chats, v.cb))
		if n := v.waiting(); n > 0 && !b.Paused {
			line = choose(n == 1, "Needs you", fmt.Sprintf("%d need your attention", n))
		}
		return activity{line, at}
	})
	v.pictureButton("bot-picture", "Change bot picture", 9, p.TextSecondary)
	ui.Column().Style(grow, style.Gap(3)).Children(func() {
		ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontMD), semibold, style.TextColor(p.TextPrimary), oneLine)
		ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool { return now.Get().at == botWorking }, func() { uikit.Spinner(11, p.TextMuted) }, func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(func() style.Color {
					return choose(v.waiting() > 0 || now.Get().at == botAsking, p.Warning, p.TextMuted)
				}))
			})
			ui.Text(func() string { return now.Get().line }).Style(grow, v.small(p.TextMuted), oneLine)
		})
	})
	needsOnly := v.read(func() bool { return d.needsOnly })
	ui.Show(func() bool { return needsOnly() || len(v.detail().Items) > 0 }, func() {
		uikit.ActionIcon(icons.ListFilter, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 15, Title: "Filter items needing you", Active: needsOnly}).
			Key("bot-filter").OnClick(func() { v.change(func() { d.needsOnly = !d.needsOnly }) })
	})
	v.panelIcon("Bot settings", icons.Gear, v.openPreferences(""))
}

// pictureButton shows the bot's picture and opens the page changing it.
func (v *view) pictureButton(key, label string, radius float32, ink style.Color) {
	ui.ButtonBase().Key(key).Label(label).
		Style(style.Width(36), style.Height(36), centered, style.Radius(radius), style.Overflow(style.Clip), style.Background(v.p.FillTertiary), style.Cursor(style.CursorPointer)).
		OnClick(func() { v.change(v.openPreferences("Picture")) }).
		Children(func() { v.picture(func() face { return faceOf(v.bot()) }, 36, 20, ink) })
}

func (v *view) panelSections() {
	s, d, p, cb := v.s, &v.s.Panel, v.p, v.cb
	needsOnly := v.read(func() bool { return d.needsOnly })
	tools := func() int { s.Rev.Track(); return s.PendingTools(v.botID) }
	ui.Show(func() bool { return needsOnly() || v.waiting() > 0 }, func() {
		v.panelSection("Needs you", v.waiting, nil, func() {
			ui.Show(func() bool { return tools() > 0 }, func() {
				v.panelRow("pending-tools", func() string { return fmt.Sprintf("Approvals (%d)", tools()) }, rx.Const("Review pending tools"), icons.Shield, v.openPreferences("Tools"))
			})
			v.panelAsks()
			v.panelItems("needs_you")
			ui.Show(func() bool { return v.waiting() == 0 }, func() { v.panelNote("Nothing needs your attention.") })
		})
	})
	ui.Show(rx.Not(needsOnly), func() {
		ui.Show(func() bool { return len(v.detail().Items) == 0 && v.waiting() == 0 }, func() {
			ui.Column().Style(fill, style.Padding(44, 8), style.Gap(8)).Children(func() {
				ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Icon(icons.CircleCheck).Style(style.Width(16), style.Height(16), style.TextColor(p.TextMuted))
					ui.Text("No items yet").Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
				})
				ui.Text(func() string {
					return "When " + v.bot().Name + " takes on something for you, it shows up here with what it is doing and what it needs from you."
				}).Style(v.small(p.TextMuted))
			})
		})
		for _, group := range []struct{ status, title string }{{"working", "Working"}, {"waiting", "Waiting"}, {"planned", "Planned"}, {"done", "Done"}, {"canceled", "Canceled"}} {
			count := func() int {
				n := 0
				for _, it := range v.detail().Items {
					if it.Status == group.status {
						n++
					}
				}
				return n
			}
			ui.Show(func() bool { return count() > 0 }, func() {
				v.panelSection(group.title, count, nil, func() { v.panelItems(group.status) })
			})
		}
	})
	theme.HDivider(p.BorderSubtle)

	automations := rx.DeriveDeep(func() []Automation { return slices.Clone(v.detail().Automations) })
	v.panelSection("Automations", func() int { return len(automations.Get()) }, func() {
		v.panelIcon("New automation", icons.Plus, func() {
			v.draftSchedule()
			cb.OnTab(TabSchedules)
		})
	}, func() {
		ui.Show(func() bool { return len(automations.Get()) == 0 }, func() {
			v.panelNote(func() string { return "Ask " + v.bot().Name + " in chat to run something on a schedule." })
		})
		ui.ForStore(automations, func(a Automation) string { return a.ID }, func(a *ui.Store[Automation]) {
			id := a.Peek().ID
			v.panelRow("automation-"+id, func() string { return a.Get().Name }, func() string { return automationDetail(a.Get()) }, icons.CalendarClock, func() {
				s.Confirm = ""
				d.automation = id
			})
		})
	})

	suggestions := rx.DeriveDeep(func() []Suggestion { return slices.Clone(v.detail().Suggestions) })
	claude := func() bool { return v.bot().Agent == "claude" }
	ui.Show(func() bool { return claude() && v.bot().LookAroundOn || len(suggestions.Get()) > 0 }, func() {
		theme.HDivider(p.BorderSubtle)
		v.panelSection("Up next", func() int { return len(suggestions.Get()) }, func() {
			ui.Show(func() bool { return claude() && cb.OnLookNow != nil }, func() {
				v.panelIcon("Look around now", icons.Refresh, func() { cb.OnLookNow(v.bot()) })
			})
		}, func() {
			ui.Show(func() bool { return len(suggestions.Get()) == 0 }, func() { v.panelNote("No suggestions yet.") })
			ui.ForStore(suggestions, func(x Suggestion) string { return x.ID }, func(x *ui.Store[Suggestion]) {
				id := x.Peek().ID
				v.panelRow("suggestion-"+id, func() string { return x.Get().Title }, func() string { return x.Get().Why }, icons.Sparkles, func() { d.suggestion = id })
			})
		})
	})
}

// panelItems lists the bot's items of one status.
func (v *view) panelItems(status string) {
	type row struct {
		number        int
		title, detail string
	}
	rows := rx.DeriveDeep(func() []row {
		var rows []row
		for _, it := range v.detail().Items {
			if it.Status != status {
				continue
			}
			r := row{number: it.Number, title: orcarpc.PlainBotMentions(it.Title)}
			if status == "needs_you" && len(it.Questions) > 0 {
				r.detail = orcarpc.PlainBotMentions(it.Questions[0].Text)
			}
			rows = append(rows, r)
		}
		return rows
	})
	ui.ForStore(rows, func(r row) int { return r.number }, func(r *ui.Store[row]) {
		number := r.Peek().number
		v.panelRow("open-item-"+strconv.Itoa(number), func() string { return r.Get().title }, func() string { return r.Get().detail }, icons.CircleCheck, func() {
			d := &v.s.Panel
			d.activity, d.item = nil, number
		})
	})
}

// panelSection is a titled part of the panel that folds. actions may be nil.
func (v *view) panelSection(title string, count func() int, actions, body func()) {
	p, d := v.p, &v.s.Panel
	open := v.read(func() bool { return !d.folded[title] })
	ui.Row().Style(fill, style.Height(28), style.Align(style.Center), style.Padding(0, 8, 0, 8)).Children(func() {
		ui.ButtonBase().Key("fold-"+title).Label(func() string { return choose(open(), "Collapse ", "Expand ") + title }).
			Style(grow, style.Height(28), style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(func() { setFlag(&d.folded, title, !d.folded[title]) }) }).
			Children(func() {
				ui.Row().Style(fill, style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Text(title).Style(v.small(p.TextMuted), semibold)
					ui.Show(func() bool { return count() > 0 }, func() { ui.Text(countText(count)).Style(v.small(p.TextMuted)) })
					ui.Icon(chevron(open)).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted))
				})
			})
		if actions != nil {
			actions()
		}
	})
	ui.Show(open, body)
}
