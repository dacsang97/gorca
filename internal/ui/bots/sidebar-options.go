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
		for _, order := range []string{"", "Name", "Agent Activity", "Recent", sortCustom} {
			option(choose(order == "", "Priority", order), o.order == order, func() { o.order = order; save() })
		}
		theme.HDivider(p.BorderSubtle)
		option("Hide paused bots", o.hidePaused, func() { o.hidePaused = !o.hidePaused; save() })
		option("Hide sleeping bots", o.hideSleeping, func() { o.hideSleeping = !o.hideSleeping; save() })
		if v.canExportBots() {
			theme.HDivider(p.BorderSubtle)
			uikit.MenuRow(menu, icons.Upload, "Export bots…", "", false, nil, p).Key("export-bots").
				OnClick(func() { v.change(func() { v.exportBots(nil) }) })
		}
		if o.changed() {
			theme.HDivider(p.BorderSubtle)
			option("Reset bot options", false, func() { *o = sidebarView{}; save() })
		}
	})
}

type sidebarEntry struct {
	bot                        Bot
	chats                      []Chat
	attention, unread, running bool
	waiting, pin               int
	recent                     int64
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
		entry := sidebarEntry{bot: b, chats: liveChats(d.Chats, cb), waiting: s.NeedsYou(b.ID) + s.PendingTools(b.ID), pin: slices.Index(s.pins, b.ID)}
		entry.waiting += d.extraNeeds(entry.chats, nil)
		for _, it := range d.Items {
			entry.unread = entry.unread || itemIsUnseen(it)
			entry.running = entry.running || it.Status == "working" || it.Status == "doing" || it.Status == "in-progress"
		}
		for _, ch := range entry.chats {
			if ch.Closed {
				continue
			}
			if ch.NeedsReply {
				entry.waiting++
			}
			entry.unread = entry.unread || ch.Unseen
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
		entry.attention = entry.attention || entry.waiting > 0
		if !current && v.hideSleeping && !entry.attention && !entry.unread && !entry.running {
			continue
		}
		entries = append(entries, entry)
	}
	// Needs and pins lead every sort. Explicit sorts order the remaining
	// rows; the compact face strip always prioritizes unread and working bots.
	smart := s.Folded || v.order == "" || v.order == "Agent Activity"
	slices.SortStableFunc(entries, func(a, b sidebarEntry) int {
		if diff := a.priority(smart) - b.priority(smart); diff != 0 {
			return diff
		}
		if a.pin != b.pin {
			if a.pin < 0 {
				return 1
			}
			if b.pin < 0 {
				return -1
			}
			return a.pin - b.pin
		}
		switch v.order {
		case sortCustom:
			return s.orderIndex(a.bot.ID) - s.orderIndex(b.bot.ID)
		case "Agent Activity", "Recent":
			return cmp.Compare(b.recent, a.recent)
		}
		return 0
	})
	return entries
}

func (e sidebarEntry) priority(smart bool) int {
	switch {
	case e.attention:
		return 0
	case e.pin >= 0:
		return 1
	case smart && e.unread:
		return 2
	case smart && e.running:
		return 3
	}
	return 4
}

func (v *view) pinMenu(m *ui.Menu, id string) {
	s := v.s
	m.Item(choose(slices.Contains(s.pins, id), "Unpin bot", "Pin bot")).OnClick(func() {
		v.change(func() {
			if i := slices.Index(s.pins, id); i >= 0 {
				s.pins = slices.Delete(s.pins, i, i+1)
			} else {
				s.pins = append(s.pins, id)
			}
			s.saveLayout(v.cb)
		})
	})
}
