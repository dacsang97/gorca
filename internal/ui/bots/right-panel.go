package bots

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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

const defaultItemGroupRows = 5

var (
	// Item status glyphs share a 10 px box, one unit a pixel, and a 2 px stroke, so rows read at one weight.
	svgItemWorking  = itemGlyph(`<circle cx="5" cy="5" r="4"/><path d="M5 2a3 3 0 0 1 0 6z" fill="currentColor" stroke="none"/>`)
	svgItemWaiting  = itemGlyph(`<circle cx="5" cy="5" r="4"/><path d="M2 5a3 3 0 0 0 6 0z" fill="currentColor" stroke="none"/>`)
	svgItemPlanned  = itemGlyph(`<path d="M5 1a4 4 0 0 1 0 8a4 4 0 0 1 0-8" stroke-dasharray="4 2.283"/>`)
	svgItemDone     = itemGlyph(`<circle cx="5" cy="5" r="4"/><path d="m3.75 5 .83.83 1.67-1.66" stroke-linecap="round" stroke-linejoin="round"/>`)
	svgItemCanceled = itemGlyph(`<circle cx="5" cy="5" r="4"/><path d="m3.75 6.25 2.5-2.5" stroke-linecap="round"/>`)
	svgListChecks   = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m3 17 2 2 4-4"/><path d="m3 7 2 2 4-4"/><path d="M13 6h8"/><path d="M13 12h8"/><path d="M13 18h8"/></svg>`))
)

func itemGlyph(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" fill="none" stroke="currentColor" stroke-width="2">` + shapes + `</svg>`))
}

func itemStatusLabel(status string) string {
	switch status {
	case "needs_you":
		return "Needs you"
	case "working", "doing", "in-progress":
		return "Working"
	case "waiting":
		return "Waiting"
	case "planned":
		return "Planned"
	case "done":
		return "Done"
	case "canceled", "cancelled":
		return "Canceled"
	}
	if status == "" {
		return "Planned"
	}
	return strings.ReplaceAll(status, "_", " ")
}

// renderItemStatusIcon draws an item's status. muted greys the dot of a question gone stale or snoozed.
func (v *view) renderItemStatusIcon(status string, muted bool) {
	p := v.p
	glyph := func(svg *ui.SVG, col style.Color) {
		ui.Icon(svg).Style(square(10), style.TextColor(col))
	}
	ui.Row().Style(square(12), centered).Children(func() {
		switch status {
		case "needs_you":
			col := p.AgentQuestion
			if muted {
				col = p.TextMuted.Alpha(.6)
			}
			ui.Box().Style(square(10), style.Radius(5), style.Background(col))
		case "working", "doing", "in-progress":
			glyph(svgItemWorking, p.AgentWorking)
		case "waiting":
			glyph(svgItemWaiting, p.TextMuted)
		case "done":
			glyph(svgItemDone, p.Success)
		case "canceled", "cancelled":
			glyph(svgItemCanceled, p.TextMuted)
		default:
			glyph(svgItemPlanned, p.TextMuted)
		}
	})
}

func itemActivityAt(it Item) int64 {
	if it.LastActivityAt > 0 {
		return it.LastActivityAt
	}
	if it.UpdatedAt > 0 {
		return it.UpdatedAt
	}
	return it.CreatedAt
}

func itemIsSnoozed(it Item, nowMS int64) bool {
	if it.Status == "done" || it.Status == "canceled" {
		return false
	}
	return it.SnoozedUntil != nil && *it.SnoozedUntil > nowMS
}

func itemIsUnseen(it Item) bool {
	if it.LastActivityAt <= 0 || it.OpenedAt == nil {
		return false
	}
	return it.LastActivityAt > *it.OpenedAt
}

type snoozeChoice struct {
	label string
	until int64
}

func snoozeChoices(now time.Time) []snoozeChoice {
	loc := now.Location()
	tomorrow := time.Date(now.Year(), now.Month(), now.Day()+1, 9, 0, 0, 0, loc)
	daysToMon := (8 - int(now.Weekday())) % 7
	if daysToMon == 0 {
		daysToMon = 7
	}
	nextMon := time.Date(now.Year(), now.Month(), now.Day()+daysToMon, 9, 0, 0, 0, loc)
	return []snoozeChoice{
		{label: "In 3 hours", until: now.Add(3 * time.Hour).UnixMilli()},
		{label: "Tomorrow morning (9:00)", until: tomorrow.UnixMilli()},
		{label: "Next Monday (9:00)", until: nextMon.UnixMilli()},
	}
}

func formatSnoozeShort(untilMS int64) string {
	t := time.UnixMilli(untilMS)
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	if t.Sub(now) >= 6*24*time.Hour {
		return t.Format("Jan 2, 15:04")
	}
	return t.Format("Mon 15:04")
}

func (v *view) setItemStatus(it Item, status, note string) {
	if status == "waiting" && note == "" && v.waitOn != nil {
		v.waitOn(it)
		return
	}
	b := v.bot()
	if v.cb.OnItemStatus != nil {
		v.cb.OnItemStatus(b, it, status, note)
		return
	}
	if status == "done" && v.cb.OnItemChange != nil {
		v.cb.OnItemChange(b, it, fmt.Sprintf("item-%s-%d", v.botID, it.Number), "")
	}
}

func (v *view) setItemSnooze(it Item, until int64) {
	if v.cb.OnItemSnooze != nil {
		v.cb.OnItemSnooze(v.bot(), it, until)
	}
}

func (v *view) openItemDetail(it Item) {
	d := &v.s.Panel
	d.activity, d.item = nil, it.Number
	d.walk = v.detail().newWalk(it, strings.TrimSpace(d.itemSearch))
	if it.Status != "needs_you" || len(it.Questions) == 0 {
		d.walk.focus = "editor"
	}
}

func (d *DetailPanel) CloseItem(number int) {
	if d.item == number {
		d.item = 0
		d.activity, d.walk = nil, nil
	}
}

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
	case v.s.itemNumbered(v.botID, d.item) != nil:
		return panelPage{item: d.item}
	}
	return panelPage{}
}

func (v *view) rightPanel() {
	p, d := v.p, &v.s.Panel
	titleBar := ui.Current().TitleBar()
	ui.Column().Style(fill, style.Height(style.Fill), style.MinWidth(0), style.Background(p.BgSidebar), style.Overflow(style.Clip)).Children(func() {
		header := ui.Row().Style(fill, style.Height(theme.HeaderH), style.PaddingLeft(6), style.PaddingRight(func() float32 { return 6 + titleBar.Get().Right }), style.Gap(2), style.NoShrink(true), style.Align(style.Center)).DragWindow()
		size := header.Size()
		wide := func() bool { return size.Get().Width-titleBar.Get().Right >= 388 }
		header.Children(func() {
			v.panelTab(panelHome, "Home", icons.House, wide)
			v.panelTab(panelChats, "Chats", icons.MessageSquare, wide)
			v.panelTab(panelFiles, "Files", icons.Folder, wide)
			v.panelTab(panelPeople, "People", icons.Users, wide)
			v.panelTab(panelConnectors, "Connectors", icons.Plug, wide)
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
	d := v.detail()
	chats := liveChats(d.Chats, v.cb)
	count := v.s.NeedsYou(v.botID) + v.s.PendingTools(v.botID) + d.extraNeeds(chats, nil)
	for _, ch := range chats {
		if ch.NeedsReply && !ch.Closed {
			count++
		}
	}
	return count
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

func (v *view) revealAsk(ch Chat) {
	v.openChat(v.botID, ch.ID, ch.Home)
	if v.cb.OnRevealAsk != nil {
		v.cb.OnRevealAsk(v.bot(), ch)
	}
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
			v.revealAsk(ch.Peek())
		})
	})
}

// Narrow panels retain the active label and Home count.
func (v *view) panelTab(tab int, label string, icon *ui.SVG, wide func() bool) {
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
			return strings.TrimSpace(choose(open() || wide(), label, "") + " " + countText(waiting)())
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

func (d *DetailPanel) backFromItem() {
	number, walk := d.item, d.walk
	d.home()
	d.returnItem, d.returnWalk = number, walk
}

func (d *DetailPanel) home() {
	d.prefs.generator.stop()
	d.settings, d.item, d.automation, d.suggestion, d.itemBot, d.linked = false, 0, "", "", "", nil
	d.walk, d.returnWalk, d.returnItem = nil, nil, 0
}

// panelBack heads a page of the panel, which Escape leaves too.
func (v *view) panelBack(title string) {
	p, home := v.p, v.s.Panel.home
	ui.Shortcut(0, ui.KeyEscape, func() { v.change(home) })
	ui.Row().Style(fill, style.Padding(8), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		v.panelIcon("Back to bot home", icons.ArrowLeft, home)
		ui.Text(title).Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary))
	})
}

func (v *view) panelHome() {
	page := *v
	v = &page
	v.waitingDialog()
	p, d := v.p, &v.s.Panel
	rows := &itemRowFocus{groups: make(map[string]func() []Item), rows: make(map[int]ui.Element)}
	v.rowFocus = rows
	returning := d.returnItem != 0
	if returning {
		number, walk := d.returnItem, d.returnWalk
		d.returnItem, d.returnWalk = 0, nil
		ui.Current().After(0, func() {
			returning = false
			rows.restore(number, walk)
		})
	}
	ui.Row().Style(fill, style.Padding(12, 10, 10, 14), style.Gap(10), style.Align(style.Center), style.NoShrink(true)).Children(v.panelHeader)
	searchOpen := v.read(func() bool { return d.itemSearchOpen || strings.TrimSpace(d.itemSearch) != "" })
	ui.Show(searchOpen, func() {
		ui.Row().Style(fill, style.Padding(0, 12, 8, 12), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			field := v.input(func() string { return d.itemSearch }, func(q string) { d.itemSearch = q }, uikit.InputProps{
				Label:       "Search items",
				Placeholder: "Filter items by title or #number…",
				Size:        theme.SizeSM,
				AutoFocus:   !returning,
			})
			field.OnTextKey(func(k ui.TextKey) bool {
				if k.Mods != 0 || field.Composing() {
					return false
				}
				if k.Key == ui.KeyEscape {
					v.change(func() { d.itemSearch, d.itemSearchOpen = "", false })
					return true
				}
				if strings.TrimSpace(d.itemSearch) == "" {
					return false
				}
				switch k.Key {
				case ui.KeyDown:
					return rows.focus(rows.edge(0, 1))
				case ui.KeyEnter:
					if it := findItem(v.detail(), rows.edge(0, 1)); it != nil {
						v.change(func() { v.openItemDetail(*it) })
					}
					return true
				}
				return false
			}).Key("bot-item-search-input").Style(grow)
			ui.Show(v.read(func() bool { return d.itemSearch != "" || d.itemSearchOpen }), func() {
				uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 13, Title: "Clear item search"}).
					Key("bot-item-search-clear").OnClick(func() {
					v.change(func() {
						d.itemSearch = ""
						d.itemSearchOpen = false
					})
				})
			})
		})
	})
	home := ui.ScrollView().Key("bot-activity").Label("Bot Home items").Focusable().Style(fill, style.Height(style.Fill))
	ui.Watch(v.read(func() bool { return d.focusHome }), func(focus, _ bool) {
		if focus {
			ui.OnCleanup(ui.Current().After(0, func() {
				d.focusHome = false
				home.Focus()
				v.s.Rev.Touch()
			}))
		}
	})
	home.Children(func() {
		ui.Column().Style(fill, style.Padding(0, 8, 14, 10), style.Gap(4)).Children(v.panelSections)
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
		next string
		at   standing
	}
	now := ui.NewMemo(func() activity {
		b := v.bot()
		det := v.detail()
		line, _, at := botActivity(b, liveChats(det.Chats, v.cb))
		if n := v.waiting(); n > 0 && !b.Paused {
			line = choose(n == 1, "Needs you", fmt.Sprintf("%d need your attention", n))
		}
		var nextLine string
		if !b.Paused && at != botWorking && v.waiting() == 0 {
			var soonest int64
			var soonestName string
			nowMS := time.Now().UnixMilli()
			for _, au := range det.Automations {
				if au.Enabled && au.NextRunAt > nowMS && (soonest == 0 || au.NextRunAt < soonest) {
					soonest, soonestName = au.NextRunAt, au.Name
				}
			}
			if soonest > 0 && soonestName != "" {
				nextLine = "Next · " + soonestName
			}
		}
		return activity{line: line, next: nextLine, at: at}
	})
	v.pictureButton("bot-picture", "Change bot picture", 9, p.TextSecondary)
	ui.Column().Style(grow, style.Gap(2)).Children(func() {
		ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontMD), semibold, style.TextColor(p.TextPrimary), oneLine)
		ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool { return now.Get().at == botWorking }, func() { uikit.Spinner(11, p.AgentWorking) }, func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(func() style.Color {
					if v.waiting() > 0 || now.Get().at == botAsking {
						return p.AgentQuestion
					}
					if !v.bot().Paused {
						return p.Success
					}
					return p.TextMuted
				}))
			})
			ui.Text(func() string {
				cur := now.Get()
				if cur.next != "" && (cur.line == "Idle" || cur.line == "Ready" || cur.line == "") {
					return cur.next
				}
				return cur.line
			}).Style(grow, v.small(p.TextMuted), oneLine)
		})
	})
	searchActive := v.read(func() bool { return d.itemSearchOpen || strings.TrimSpace(d.itemSearch) != "" })
	ui.Show(func() bool { return searchActive() || len(v.detail().Items) > 0 }, func() {
		uikit.ActionIcon(icons.Search, p, uikit.ActionIconProps{BoxSize: 24, GlyphSize: 14, Title: "Search items", Active: searchActive}).
			Key("bot-item-search").OnClick(func() {
			v.change(func() {
				d.itemSearchOpen = !d.itemSearchOpen
				if !d.itemSearchOpen {
					d.itemSearch = ""
				}
			})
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

func classifyPanelItem(it Item, nowMS int64) string {
	switch it.Status {
	case "done", "canceled", "cancelled":
		return "closed"
	}
	if itemIsSnoozed(it, nowMS) {
		return "snoozed"
	}
	if it.Stale {
		return "stale"
	}
	switch it.Status {
	case "needs_you":
		return "needs_you"
	case "working", "doing", "in-progress":
		return "working"
	case "waiting":
		return "waiting"
	default:
		return "planned"
	}
}

func matchesItemQuery(it Item, q string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	qTrim := strings.TrimPrefix(q, "#")
	if strconv.Itoa(it.Number) == qTrim || strings.Contains(strconv.Itoa(it.Number), qTrim) {
		return true
	}
	for _, field := range []string{it.Title, it.Description, it.WaitingOn, it.CloseNote, it.DoneMeans} {
		if field != "" && strings.Contains(strings.ToLower(orcarpc.PlainBotMentions(field)), q) {
			return true
		}
	}
	for _, ask := range it.Questions {
		if strings.Contains(strings.ToLower(orcarpc.PlainBotMentions(ask.Text)), q) {
			return true
		}
	}
	return false
}

func (v *view) panelSections() {
	s, d, p, cb := v.s, &v.s.Panel, v.p, v.cb
	ago := newClock()
	needsOnly := v.read(func() bool { return d.needsOnly })
	query := v.read(func() string { return strings.TrimSpace(d.itemSearch) })
	tools := func() int { s.Rev.Track(); return s.PendingTools(v.botID) }

	maxNumWidth := v.read(func() float32 {
		widest := 2
		for _, it := range v.detail().Items {
			if n := len(strconv.Itoa(it.Number)) + 1; n > widest {
				widest = n
			}
		}
		return float32(widest*7 + 4)
	})

	groupItems := func(groupID string) []Item {
		nowMS := time.Now().UnixMilli()
		q := query()
		var list []Item
		for _, it := range v.detail().Items {
			if classifyPanelItem(it, nowMS) != groupID {
				continue
			}
			if q != "" && !matchesItemQuery(it, q) {
				continue
			}
			list = append(list, it)
		}
		return list
	}

	ui.Show(func() bool { return needsOnly() || v.waiting() > 0 }, func() {
		v.panelSection("Needs you", func() int {
			if query() != "" {
				return len(groupItems("needs_you"))
			}
			return v.waiting()
		}, nil, func() {
			ui.Show(func() bool { return query() == "" && tools() > 0 }, func() {
				v.panelRow("pending-tools", func() string { return fmt.Sprintf("Approvals (%d)", tools()) }, rx.Const("Review pending tools"), icons.Shield, v.openPreferences("Tools"))
			})
			ui.Show(func() bool { return query() == "" }, func() {
				v.panelAsks()
				extra := rx.DeriveDeep(func() []previewRequest {
					var asks []previewRequest
					detail := v.detail()
					detail.extraNeeds(liveChats(detail.Chats, cb), func(r previewRequest) { asks = append(asks, r) })
					return asks
				})
				ui.ForStore(extra, func(r previewRequest) string { return r.key }, func(row *ui.Store[previewRequest]) {
					v.panelRow(row.Peek().key, func() string { return row.Get().title }, func() string { return row.Get().hint }, row.Peek().icon, func() {
						if row.Peek().tools {
							v.openPreferences("Tools")()
						} else {
							v.openPendingWorker(row.Peek().worker)
						}
					})
				})
			})
			v.panelItemGroup("needs_you", ago, maxNumWidth)
			ui.Show(func() bool { return v.waiting() == 0 }, func() { v.panelNote("Nothing needs your attention.") })
		})
	})

	ui.Show(rx.Not(needsOnly), func() {
		// Calm all-clear indicator when items exist and nothing needs the owner right now.
		ui.Show(func() bool { return len(v.detail().Items) > 0 && v.waiting() == 0 && query() == "" }, func() {
			ui.Row().Style(fill, style.Padding(4, 8, 6, 8), style.Gap(7), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.CircleCheck).Style(square(13), style.TextColor(p.Success))
				ui.Text("Nothing needs you").Style(v.small(p.TextMuted))
			})
		})

		// Compact Orca-style empty state without dead vertical padding.
		ui.Show(func() bool { return len(v.detail().Items) == 0 && v.waiting() == 0 }, func() {
			ui.Column().Style(fill, style.Padding(8, 8, 12, 8), style.Gap(6)).Children(func() {
				ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Icon(svgListChecks).Style(square(15), style.TextColor(p.TextMuted))
					ui.Text("No items yet").Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
				})
				ui.Text(func() string {
					return "When " + v.bot().Name + " takes on something for you, it shows up here with what it is doing and what it needs from you."
				}).Style(v.small(p.TextMuted))
			})
		})

		type itemGroupSpec struct {
			id            string
			title         string
			defaultFolded bool
		}
		specs := []itemGroupSpec{
			{id: "working", title: "Working", defaultFolded: false},
			{id: "waiting", title: "Waiting", defaultFolded: false},
			{id: "planned", title: "Planned", defaultFolded: true},
			{id: "snoozed", title: "Snoozed", defaultFolded: true},
			{id: "stale", title: "Stale", defaultFolded: true},
			{id: "closed", title: "Closed", defaultFolded: true},
		}
		for _, spec := range specs {
			count := func() int {
				return v.detail().groupTotal(spec.id, query(), len(groupItems(spec.id)))
			}
			ui.Show(func() bool { return count() > 0 }, func() {
				var headerActions func()
				if spec.id == "stale" {
					headerActions = func() {
						uikit.Button("Cancel all", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
							Key("cancel-all-stale").OnClick(func() {
							v.change(func() {
								for _, it := range groupItems("stale") {
									v.setItemStatus(it, "canceled", "Stale item canceled")
								}
							})
						})
					}
				}
				v.panelSectionFoldable(spec.title, spec.defaultFolded, func() bool { return query() != "" }, count, func() int {
					if spec.id != "closed" {
						return 0
					}
					fresh := 0
					for _, it := range groupItems("closed") {
						if itemIsUnseen(it) {
							fresh++
						}
					}
					return fresh
				}, headerActions, func() {
					v.panelItemGroup(spec.id, ago, maxNumWidth)
				})
			})
		}

		ui.Show(func() bool {
			if query() == "" || len(v.detail().Items) == 0 {
				return false
			}
			for _, id := range []string{"needs_you", "working", "waiting", "planned", "snoozed", "stale", "closed"} {
				if len(groupItems(id)) > 0 {
					return false
				}
			}
			return true
		}, func() {
			v.panelNote("No items match your search.")
		})
	})

	theme.HDivider(p.BorderSubtle)

	automations := rx.DeriveDeep(func() []Automation { return slices.Clone(v.detail().Automations) })
	v.panelSection("Upcoming", func() int { return len(automations.Get()) }, func() {
		if cb.OnTab != nil {
			v.panelIcon("All automations", icons.CalendarClock, func() { cb.OnTab(TabSchedules) })
		}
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
			ui.DynamicOn(func() *ui.SVG { return a.Get().icon() }, func(icon *ui.SVG) {
				v.panelRow("automation-"+id, func() string { return a.Get().Name }, func() string {
					ago.track()
					auto := a.Get()
					line := auto.detail(v.bot().Paused, time.Now())
					if auto.Outcome != "" {
						return auto.Outcome + " · " + line
					}
					return line
				}, icon, func() {
					s.Confirm = ""
					d.automation = id
				})
			})
		})
	})

	suggestions := rx.DeriveDeep(func() []Suggestion { return slices.Clone(v.detail().Suggestions) })
	v.lookSection(suggestions)
}

func (v *view) panelItemGroup(groupID string, ago clock, numWidth func() float32) {
	d, p := &v.s.Panel, v.p
	allRows := rx.DeriveDeep(func() []Item {
		return v.detail().orderedItems(groupID, strings.TrimSpace(d.itemSearch), time.Now().UnixMilli())
	})
	shownRows := rx.DeriveDeep(func() []Item {
		list := allRows.Get()
		if strings.TrimSpace(d.itemSearch) != "" || groupID == "needs_you" {
			return list
		}
		capRows := defaultItemGroupRows
		if d.groupRows != nil && d.groupRows[groupID] > capRows {
			capRows = d.groupRows[groupID]
		}
		if len(list) <= capRows+1 {
			return list
		}
		return list[:capRows]
	})
	v.rowFocus.groups[groupID] = shownRows.Get
	ui.OnCleanup(func() { delete(v.rowFocus.groups, groupID) })
	ui.ForStore(shownRows, func(it Item) int { return it.Number }, func(it *ui.Store[Item]) {
		v.panelItemRow(it, groupID, ago, numWidth)
	})
	moreCount := v.read(func() int {
		return v.detail().groupTotal(groupID, strings.TrimSpace(d.itemSearch), len(allRows.Get())) - len(shownRows.Get())
	})
	if groupID == "closed" {
		v.closedPageStatus()
	}
	ui.Show(func() bool { return moreCount() > 0 }, func() {
		ui.ButtonBase().Key("show-more-"+groupID).
			Label(func() string { return fmt.Sprintf("Show %d more", moreCount()) }).
			Style(style.Padding(4, 8, 4, 26), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill()).
			OnClick(func() {
				v.change(func() {
					if d.groupRows == nil {
						d.groupRows = map[string]int{}
					}
					rows := len(allRows.Get())
					d.groupRows[groupID] = max(defaultItemGroupRows, rows)
					if groupID == "closed" && rows == len(shownRows.Get()) {
						v.moreClosed(nil)
					}
				})
			}).
			Children(func() {
				ui.Text(func() string { return fmt.Sprintf("Show %d more", moreCount()) }).Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextMuted))
			})
	})
}

func (v *view) panelItemRow(store *ui.Store[Item], groupID string, ago clock, numWidth func() float32) {
	p := v.p
	number := store.Peek().Number
	item := store.Get
	closed := func() bool {
		st := item().Status
		return st == "done" || st == "canceled" || st == "cancelled"
	}
	muted := func() bool {
		return closed() || groupID == "stale" || groupID == "snoozed"
	}
	title := func() string { return orcarpc.PlainBotMentions(item().Title) }
	subtitle := func() string {
		it := item()
		if groupID == "needs_you" && len(it.Questions) > 0 {
			return orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(it.Questions[0].Text))
		}
		if groupID == "waiting" && strings.TrimSpace(it.WaitingOn) != "" {
			return orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(it.WaitingOn))
		}
		return ""
	}

	over, snoozeOpen := ui.NewSignal(false), ui.NewSignal(false)
	openDetail := func() { v.openItemDetail(store.Peek()) }

	rowBox := ui.Row().
		Style(fill, style.Padding(5, 6), style.Gap(4), style.Align(style.Center), style.Radius(theme.RadiusSM),
			style.When(func() bool { return over.Get() || snoozeOpen.Get() }, style.Background(p.FillTertiary))).
		OnHover(over.Set)

	rowBox.ContextMenu(func(m *ui.Menu) {
		cur := store.Peek()
		m.Item("Open item").OnClick(func() { v.change(openDetail) })
		if cur.ChatID != "" {
			m.Item("Open related chat").OnClick(func() {
				v.change(func() {
					isHome := cur.ChatID == v.bot().ChatSessionID
					v.openChat(v.botID, cur.ChatID, isHome)
				})
			})
		}
		m.Separator()
		for _, target := range []struct{ st, label string }{
			{"working", "Move to Working"},
			{"waiting", "Move to Waiting"},
			{"planned", "Move to Planned"},
			{"done", "Mark done"},
			{"canceled", "Cancel item"},
		} {
			if cur.Status == target.st && target.st != "waiting" {
				continue
			}
			st := target.st
			m.Item(target.label).OnClick(func() {
				v.change(func() { v.setItemStatus(store.Peek(), st, "") })
			})
		}
		if cur.Status != "done" && cur.Status != "canceled" {
			m.Separator()
			if cur.SnoozedUntil != nil && *cur.SnoozedUntil > time.Now().UnixMilli() {
				m.Item("Unsnooze").OnClick(func() {
					v.change(func() { v.setItemSnooze(store.Peek(), 0) })
				})
			}
			for _, choice := range snoozeChoices(time.Now()) {
				ch := choice
				m.Item("Snooze · " + ch.label).OnClick(func() {
					v.change(func() { v.setItemSnooze(store.Peek(), ch.until) })
				})
			}
		}
	})

	rowBox.Children(func() {
		mainBtn := ui.ButtonBase().Key("open-item-"+strconv.Itoa(number)).Label(title).
			Style(grow, style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(openDetail) })
		v.rowFocus.rows[number] = mainBtn
		ui.OnCleanup(func() {
			if v.rowFocus.rows[number] == mainBtn {
				delete(v.rowFocus.rows, number)
			}
		})
		mainBtn.OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 {
				return false
			}
			d := &v.s.Panel
			if ev.Key == ui.KeyEscape && (d.itemSearchOpen || d.itemSearch != "") {
				v.change(func() { d.itemSearch, d.itemSearchOpen = "", false })
				return true
			}
			return v.rowFocus.move(groupID, number, ev.Key, strings.TrimSpace(d.itemSearch) != "")
		})
		mainBtn.Children(func() {
			ui.Row().Style(fill, style.Gap(6), style.Align(style.Start)).Children(func() {
				ui.Row().Style(style.PaddingTop(3), style.NoShrink(true)).Children(func() {
					ui.DynamicOn(func() [2]any { return [2]any{item().Status, muted()} }, func(st [2]any) {
						sName, _ := st[0].(string)
						isMuted, _ := st[1].(bool)
						v.renderItemStatusIcon(sName, isMuted)
					})
				})
				ui.Textf("#%d", number).Style(
					style.Width(numWidth),
					style.NoShrink(true),
					style.PaddingTop(2),
					style.FontSize(theme.FontXS),
					style.FontFeatures("tnum"),
					style.TextColor(p.TextMuted),
					oneLine,
				)
				ui.Column().Style(grow, style.Gap(2)).Children(func() {
					ui.Text(title).Style(
						style.FontSize(theme.FontBase),
						style.TextColor(func() style.Color {
							return choose(muted(), p.TextMuted, p.TextPrimary)
						}),
						style.When(func() bool { return itemIsUnseen(item()) && !closed() }, semibold),
						style.When(func() bool { return !itemIsUnseen(item()) && !closed() }, medium),
						oneLine,
					)
					ui.Show(func() bool { return subtitle() != "" }, func() {
						ui.Text(subtitle).Style(v.small(p.TextMuted), oneLine)
					})
				})
			})
		})

		showActions := func() bool {
			return !closed() && (over.Get() || mainBtn.Focused() || snoozeOpen.Get())
		}
		ui.Show(showActions, func() {
			lit := style.Hover(style.Background(p.FillSecondary))
			ui.Row().Style(style.Gap(2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.ButtonBase().Key(fmt.Sprintf("item-row-done-%d", number)).Label("Mark done").Tooltip("Done").
					Style(square(20), centered, style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), lit).
					OnClick(func() { v.change(func() { v.setItemStatus(store.Peek(), "done", "") }) }).
					Children(func() { ui.Icon(icons.Check).Style(square(13), style.TextColor(p.TextSecondary)) })

				menu := ui.MenuBase(snoozeOpen)
				menu.Trigger.Key(fmt.Sprintf("item-row-snooze-%d", number)).Label("Snooze item").Tooltip("Snooze").
					Style(square(20), centered, style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), lit,
						style.When(snoozeOpen.Get, style.Background(p.FillSecondary))).
					Children(func() { ui.Icon(icons.Clock).Style(square(13), style.TextColor(p.TextSecondary)) })
				menu.Popup(func(panel ui.Element) {
					uikit.StyleMenuPopup(panel, 200, p)
					cur := store.Peek()
					if cur.SnoozedUntil != nil && *cur.SnoozedUntil > time.Now().UnixMilli() {
						uikit.MenuRow(menu, icons.Clock, "Unsnooze", "", false, nil, p).OnClick(func() {
							snoozeOpen.Set(false)
							v.change(func() { v.setItemSnooze(store.Peek(), 0) })
						})
					}
					for _, choice := range snoozeChoices(time.Now()) {
						ch := choice
						uikit.MenuRow(menu, icons.Clock, ch.label, "", false, nil, p).OnClick(func() {
							snoozeOpen.Set(false)
							v.change(func() { v.setItemSnooze(store.Peek(), ch.until) })
						})
					}
				})

				ui.ButtonBase().Key(fmt.Sprintf("item-row-cancel-%d", number)).Label("Cancel item").Tooltip("Cancel").
					Style(square(20), centered, style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), lit).
					OnClick(func() { v.change(func() { v.setItemStatus(store.Peek(), "canceled", "") }) }).
					Children(func() { ui.Icon(icons.Close).Style(square(13), style.TextColor(p.TextSecondary)) })
			})
		}, func() {
			ui.Row().Style(style.Gap(5), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Show(func() bool { return itemIsUnseen(item()) }, func() {
					ui.Box().Style(square(6), style.Radius(3), style.Background(p.TextPrimary)).Tooltip("Unread activity")
				})
				ui.Show(func() bool { return groupID == "snoozed" && item().SnoozedUntil != nil }, func() {
					ui.Text(func() string {
						if u := item().SnoozedUntil; u != nil {
							return "until " + formatSnoozeShort(*u)
						}
						return ""
					}).Style(style.FontSize(10), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
				}, func() {
					v.age(ago, func() int64 { return itemActivityAt(item()) })
				})
			})
		})
	})
}

// panelSection is a titled part of the panel that folds (open by default). actions may be nil.
func (v *view) panelSection(title string, count func() int, actions, body func()) {
	v.panelSectionFoldable(title, false, nil, count, nil, actions, body)
}

func (v *view) panelSectionFoldable(title string, defaultFolded bool, forceOpen func() bool, count, freshCount func() int, actions, body func()) {
	p, d := v.p, &v.s.Panel
	foldKey := title
	if defaultFolded {
		foldKey = "open:" + title
	}
	open := v.read(func() bool {
		if forceOpen != nil && forceOpen() {
			return true
		}
		if defaultFolded {
			return d.folded[foldKey]
		}
		return !d.folded[foldKey]
	})
	toggle := func() {
		if defaultFolded {
			setFlag(&d.folded, foldKey, !d.folded[foldKey])
		} else {
			setFlag(&d.folded, foldKey, !d.folded[foldKey])
		}
	}
	ui.Row().Style(fill, style.Height(26), style.Align(style.Center), style.Padding(0, 6, 0, 6)).Children(func() {
		ui.ButtonBase().Key("fold-"+title).Label(func() string { return choose(open(), "Collapse ", "Expand ") + title }).
			Style(grow, style.Height(26), style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(toggle) }).
			Children(func() {
				ui.Row().Style(fill, style.Align(style.Center), style.Gap(5)).Children(func() {
					ui.Icon(chevron(open)).Style(square(11), style.TextColor(p.TextMuted))
					ui.Text(title).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextMuted))
					ui.Show(func() bool { return count() > 0 }, func() {
						ui.Text(countText(count)).Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
					})
					if freshCount != nil {
						ui.Show(func() bool { return !open() && freshCount() > 0 }, func() {
							ui.Text(func() string { return fmt.Sprintf("· %d new", freshCount()) }).Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextPrimary))
						})
					}
				})
			})
		if actions != nil {
			actions()
		}
	})
	ui.Show(open, body)
}
