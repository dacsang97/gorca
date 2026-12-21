package bots

import (
	"cmp"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type sidebarView struct {
	open, hidePaused, hideSleeping bool
	order                          string
}

func (s *State) renderOptions(c *ui.Context, p theme.Palette, cb Callbacks) {
	v := &s.view
	menu := ui.MenuBase(c.Key("bot-options"), &v.open)
	changed := v.order != "" || v.hidePaused || v.hideSleeping
	uikit.StyleActionIcon(c, menu.Trigger, icons.Sliders, p, uikit.ActionIconProps{Title: "Bot options", Tooltip: "Bot options", Active: v.open || changed, BoxSize: theme.ControlSM, GlyphSize: 14})
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 210, p)
		option := func(label string, on bool) bool {
			var glyph *ui.SVG
			if on {
				glyph = icons.Check
			}
			return uikit.MenuRow(c, menu, glyph, label, "", false, false, p).Clicked()
		}
		ui.Text(c, "Sort by").Padding(theme.Space2).FontSize(theme.FontXS).TextColor(p.TextMuted)
		for _, order := range []string{"", "Agent Activity", "Recent", sortCustom} {
			label := order
			if label == "" {
				label = "Name"
			}
			if option(label, v.order == order) {
				v.order = order
				s.saveLayout(cb)
			}
		}
		theme.HDivider(c, p.BorderSubtle)
		if option("Hide paused bots", v.hidePaused) {
			v.hidePaused = !v.hidePaused
			s.saveLayout(cb)
		}
		if option("Hide sleeping bots", v.hideSleeping) {
			v.hideSleeping = !v.hideSleeping
			s.saveLayout(cb)
		}
		if changed {
			theme.HDivider(c, p.BorderSubtle)
			if option("Reset bot options", false) {
				*v = sidebarView{}
				s.saveLayout(cb)
			}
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
func (s *State) botRowMenu(m *ui.Menu, b Bot, visible []string, cb Callbacks) {
	i := slices.Index(visible, b.ID)
	if i > 0 && m.Item("Move up").Chosen() && s.moveBotBy(b.ID, visible, -1) {
		s.saveLayout(cb)
	}
	if i >= 0 && i < len(visible)-1 && m.Item("Move down").Chosen() && s.moveBotBy(b.ID, visible, 1) {
		s.saveLayout(cb)
	}
}
