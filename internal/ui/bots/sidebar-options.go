package bots

import (
	"cmp"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sidebarView struct {
	hidePaused, hideSleeping bool
	order                    string
}

func (o sidebarView) changed() bool { return o != sidebarView{} }

func (v *view) options() {
	p, o := v.p, &v.s.view
	open := ui.NewSignal(false)
	changed := v.read(func() bool { return o.changed() })
	menu := ui.MenuBase(open)
	uikit.StyleHeaderIcon(menu.Trigger.Key("bot-options"), icons.Sliders, p, uikit.ActionIconProps{
		Title: "Bot options", Tooltip: "Bot options", Active: func() bool { return open.Get() || changed() },
	}).Style(uikit.HeaderReveal(func() bool { return open.Get() || changed() }))
	// A choice closes the menu, which shows the options as they are when it opens.
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 210, p)
		option := func(label string, on bool, run func()) {
			var glyph *ui.SVG
			if on {
				glyph = icons.Check
			}
			uikit.MenuRow(menu, glyph, label, "", false, nil, p).OnClick(func() { v.change(run) })
		}
		ui.Text("Sort by").Style(style.Padding(theme.Space2), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
		save := func() { v.s.saveLayout(v.cb) }
		for _, order := range []string{"", "Agent Activity", "Recent", sortCustom} {
			option(choose(order == "", "Name", order), o.order == order, func() { o.order = order; save() })
		}
		theme.HDivider(p.BorderSubtle)
		option("Hide paused bots", o.hidePaused, func() { o.hidePaused = !o.hidePaused; save() })
		option("Hide sleeping bots", o.hideSleeping, func() { o.hideSleeping = !o.hideSleeping; save() })
		if o.changed() {
			theme.HDivider(p.BorderSubtle)
			option("Reset bot options", false, func() { *o = sidebarView{}; save() })
		}
	})
}

type sidebarEntry struct {
	bot                Bot
	chats              []Chat
	attention, running bool
	recent             int64
}

func (s *State) sidebarEntries(cb Callbacks, active bool) []sidebarEntry {
	v := s.view
	entries := make([]sidebarEntry, 0, len(s.Bots))
	for _, b := range s.Bots {
		current := active && s.Page == "" && s.GroupID == "" && s.SelectedID == b.ID
		if !current && v.hidePaused && b.Paused {
			continue
		}
		d := s.Detail(b.ID)
		entry := sidebarEntry{bot: b, chats: liveChats(d.Chats, cb), attention: s.NeedsYou(b.ID)+s.PendingTools(b.ID) > 0}
		for _, ch := range entry.chats {
			if ch.Closed {
				continue
			}
			entry.attention = entry.attention || ch.NeedsReply || ch.Unseen
			entry.recent = max(entry.recent, ch.UpdatedAt)
			entry.running = entry.running || ch.Status == "running"
		}
		for _, w := range d.Work {
			switch w.WorkerStatus {
			case "running", "working":
				entry.running = true
			case "blocked", "waiting", "needs-you":
				entry.attention = true
			}
		}
		if !current && v.hideSleeping && !entry.attention && !entry.running {
			continue
		}
		entries = append(entries, entry)
	}
	if v.order == sortCustom {
		slices.SortStableFunc(entries, func(a, b sidebarEntry) int { return s.orderIndex(a.bot.ID) - s.orderIndex(b.bot.ID) })
	} else if v.order != "" {
		slices.SortStableFunc(entries, func(a, b sidebarEntry) int {
			if v.order == "Agent Activity" {
				if a.attention != b.attention {
					if a.attention {
						return -1
					}
					return 1
				}
				if a.running != b.running {
					if a.running {
						return -1
					}
					return 1
				}
			}
			return cmp.Compare(b.recent, a.recent)
		})
	}
	return entries
}

// botRowMenu is a bot row's right-click menu: where it sits in the list. Moving one makes the
// owner's own order the sort.
func (v *view) botRowMenu(m *ui.Menu, id string, visible []string) {
	i := slices.Index(visible, id)
	move := func(delta int) func() {
		return func() {
			v.change(func() {
				if v.s.moveBotBy(id, visible, delta) {
					v.s.saveLayout(v.cb)
				}
			})
		}
	}
	if i > 0 {
		m.Item("Move up").OnClick(move(-1))
	}
	if i >= 0 && i < len(visible)-1 {
		m.Item("Move down").OnClick(move(1))
	}
}
