package bots

import (
	"fmt"
	"net/url"
	"path/filepath"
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
	"github.com/egoist/mygo/ui/markdown"
)

type ItemEvent struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	At    int64  `json:"at"`
	Actor struct {
		Kind      string `json:"kind"`
		BotID     string `json:"botId"`
		SessionID string `json:"sessionId"`
		From      string `json:"from"`
		Why       string `json:"why"`
	} `json:"actor"`
	Body struct {
		Text     string     `json:"text"`
		Note     string     `json:"note"`
		Status   string     `json:"status"`
		From     string     `json:"from"`
		To       string     `json:"to"`
		StatusTo string     `json:"statusTo"`
		Field    string     `json:"field"`
		Kind     string     `json:"kind"`
		Ref      string     `json:"ref"`
		Forced   bool       `json:"forced"`
		Until    int64      `json:"until"`
		Asks     []Question `json:"asks"`
		Files    []string   `json:"files"`
		Answer   *struct {
			Ask    int    `json:"ask"`
			Option string `json:"option"`
		} `json:"answer"`
	} `json:"body"`
}

type itemActivity struct {
	number        int
	version       int64
	events        []ItemEvent
	loading, more bool
	err           error
}

func findItem(d *Detail, number int) *Item {
	for i := range d.Items {
		if number != 0 && d.Items[i].Number == number {
			return &d.Items[i]
		}
	}
	return nil
}

// itemNumbered is the bot's item as its list has it, or as a link opened it when the list lacks it
// or is behind.
func (s *State) itemNumbered(botID string, number int) *Item {
	s.Rev.Track()
	listed, linked := findItem(s.Detail(botID), number), s.Panel.linked
	if linked != nil && linked.BotID == botID && linked.Number == number && (listed == nil || listed.Version < linked.Version) {
		return linked
	}
	return listed
}

// ShowItem opens it in the right panel of the group on screen, or of its bot. A group's panel
// opens without it when no member has it.
func (s *State) ShowItem(it Item) {
	defer s.Rev.Touch()
	d := &s.Panel
	if s.GroupID != "" {
		s.ShowMember("")
		d.own("group:" + s.GroupID)
	} else {
		d.own(it.BotID)
	}
	s.Page, d.Hidden, d.tab = "", false, panelHome
	d.home()
	if s.GroupID != "" && !slices.ContainsFunc(s.OpenGroup().Members, func(m GroupMember) bool { return m.BotID == it.BotID }) {
		return
	}
	d.activity, d.item, d.itemBot = nil, it.Number, it.BotID
	if listed := findItem(s.Detail(it.BotID), it.Number); listed == nil || listed.Version < it.Version {
		d.linked = &it
	}
}

// ItemChanged takes in an item the owner changed, when a link opened it.
func (s *State) ItemChanged(it Item) {
	if at := s.Panel.linked; at != nil && at.BotID == it.BotID && at.Number == it.Number {
		s.Panel.linked = &it
		s.Rev.Touch()
	}
}

// itemText shows an item's words, which are Markdown, as the chat shows its own.
func (v *view) itemText[S ui.StringValue](text S) {
	markdown.View(text, &markdown.Options{
		Theme:              theme.MarkdownTheme,
		PreserveLineBreaks: true,
		OnLink: func(link string) {
			if v.cb.OnLink != nil {
				v.cb.OnLink(ui.Untrack(v.bot), link)
			}
		},
	}).Style(fill)
}

// itemPage renders one item in Orca's 3-zone detail layout:
//  1. Top navigation bar (← Home, #number, 1/N ↑↓ stepper, Refresh) + frozen sticky header (title, status/snooze pill, link chips)
//  2. Scrollable body (Markdown description, close/waiting callout, 2-col metadata grid, Needs-you question card, vertical-rail Activity timeline)
//  3. Bottom-docked chat-style comment composer with @mention picker
func (v *view) itemPage(number int) {
	p, d := v.p, &v.s.Panel
	last := Item{Number: number}
	item := rx.DeriveDeep(func() Item {
		if it := v.s.itemNumbered(v.botID, number); it != nil {
			last = *it
		}
		return last
	}).Get

	if cur := ui.Untrack(item); v.cb.OnItemOpened != nil && (cur.OpenedAt == nil || (cur.LastActivityAt > 0 && *cur.OpenedAt < cur.LastActivityAt)) {
		b := ui.Untrack(v.bot)
		ui.Current().After(0, func() {
			v.cb.OnItemOpened(b, cur)
		})
	}

	loadEvents := func() {
		if v.cb.LoadItemEvents == nil {
			return
		}
		it := ui.Untrack(item)
		a := &itemActivity{number: it.Number, version: it.Version, loading: true}
		v.change(func() { d.activity = a })
		v.cb.LoadItemEvents(ui.Untrack(v.bot), it, func(events []ItemEvent, more bool, err error) {
			v.change(func() { a.loading, a.events, a.more, a.err = false, events, more, err })
		})
	}
	if v.cb.LoadItemEvents != nil {
		ui.Watch(func() bool {
			it := item()
			v.s.Rev.Track()
			return d.activity == nil || d.activity.number != it.Number || d.activity.version != it.Version
		}, func(stale, _ bool) {
			if stale {
				loadEvents()
			}
		})
	}

	var closeMentionPicker func()
	ui.Shortcut(0, ui.KeyEscape, func() { v.change(d.home) })
	scroll := ui.NewScrollState()
	ui.Watch(scroll.Y, func(y, prev float32) {
		if y != prev && closeMentionPicker != nil {
			closeMentionPicker()
		}
	})

	ui.Column().Style(fill, style.Height(style.Fill), style.MinHeight(0)).
		OnScroll(func(ui.ScrollEvent) bool {
			if closeMentionPicker != nil {
				closeMentionPicker()
			}
			return false
		}).
		Children(func() {
			v.itemNavBar(number, loadEvents)
			v.itemStickyHeader(item, number)
			theme.HDivider(p.BorderSubtle)

			ui.ScrollView().Key("detail-item").
				TrackScroll(scroll).
				Style(fill, style.Grow(1), style.MinHeight(0)).
				Children(func() {
					ui.Column().Style(fill, style.Padding(12, 12, 18, 12), style.Gap(12)).Children(func() {
						v.itemDescriptionBlock(item, number)
						v.itemStatusCallout(item)
						v.itemMetadataGrid(item)
						v.itemQuestionCard(item, number)
						if v.cb.LoadItemEvents != nil {
							v.itemActivitySection(loadEvents)
						}
					})
				})

			v.itemCommentDock(item, number, &closeMentionPicker)
		})
}

func (v *view) itemNavBar(number int, reload func()) {
	p, d := v.p, &v.s.Panel
	home := d.home

	navInfo := rx.DeriveDeep(func() [3]int {
		items := v.detail().Items
		idx := slices.IndexFunc(items, func(it Item) bool { return it.Number == number })
		prev, next := 0, 0
		if idx > 0 {
			prev = items[idx-1].Number
		}
		if idx >= 0 && idx+1 < len(items) {
			next = items[idx+1].Number
		}
		return [3]int{idx + 1, len(items), prev*1_000_000 + next}
	})

	ui.Row().Style(fill, style.Padding(6, 10, 4, 8), style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
			back, title := "Back to bot home", fmt.Sprintf("Item #%d", number)
			if v.s.GroupID != "" && d.member == "" {
				back, title = "Back to group", ui.Untrack(v.bot).Name+" · "+title
			}
			v.panelIcon(back, icons.ArrowLeft, home)
			ui.Text(title).Style(style.FontSize(theme.FontBase), semibold, style.FontFeatures("tnum"), style.TextColor(p.TextPrimary))
		})

		ui.Box().Style(style.Grow(1))

		ui.Show(func() bool { return navInfo.Get()[1] > 1 && navInfo.Get()[0] > 0 }, func() {
			ui.Row().Style(style.Gap(2), style.Align(style.Center)).Children(func() {
				ui.Text(func() string {
					info := navInfo.Get()
					return fmt.Sprintf("%d / %d", info[0], info[1])
				}).Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.PaddingRight(2))

				prevNum := func() int {
					items := v.detail().Items
					idx := slices.IndexFunc(items, func(it Item) bool { return it.Number == number })
					if idx > 0 {
						return items[idx-1].Number
					}
					return 0
				}
				nextNum := func() int {
					items := v.detail().Items
					idx := slices.IndexFunc(items, func(it Item) bool { return it.Number == number })
					if idx >= 0 && idx+1 < len(items) {
						return items[idx+1].Number
					}
					return 0
				}
				uikit.ActionIcon(icons.ChevronUp, p, uikit.ActionIconProps{
					BoxSize: 22, GlyphSize: 13, Title: "Previous item",
					Disabled: v.read(func() bool { return prevNum() == 0 }),
				}).Key("item-prev").OnClick(func() {
					if target := prevNum(); target != 0 {
						v.change(func() { d.activity, d.item = nil, target })
					}
				})
				uikit.ActionIcon(icons.ChevronDown, p, uikit.ActionIconProps{
					BoxSize: 22, GlyphSize: 13, Title: "Next item",
					Disabled: v.read(func() bool { return nextNum() == 0 }),
				}).Key("item-next").OnClick(func() {
					if target := nextNum(); target != 0 {
						v.change(func() { d.activity, d.item = nil, target })
					}
				})
			})
		})

		if v.cb.LoadItemEvents != nil {
			loading := v.read(func() bool { return d.activity != nil && d.activity.loading })
			ui.Show(rx.Not(loading), func() {
				v.panelIcon("Refresh item activity", icons.Refresh, reload)
			})
		}
	})
}

func (v *view) itemStickyHeader(item func() Item, number int) {
	p := v.p
	ago := newClock()
	statusMenuOpen := ui.NewSignal(false)

	ui.Column().Style(fill, style.Padding(2, 14, 10, 14), style.Gap(8), style.NoShrink(true)).Children(func() {
		ui.Text(func() string { return orcarpc.PlainBotMentions(item().Title) }).
			Style(fill, style.FontSize(15), semibold, style.TextColor(p.TextPrimary)).Selectable()

		ui.Row().Style(fill, style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			menu := ui.MenuBase(statusMenuOpen)
			menu.Trigger.Key(fmt.Sprintf("item-status-trigger-%d", number)).
				Label(func() string { return "Status: " + itemStatusLabel(item().Status) }).
				Style(
					style.Height(24),
					style.Padding(0, 8),
					style.Radius(12),
					style.Background(p.FillTertiary),
					style.BorderWidth(1),
					style.BorderColor(p.BorderSubtle),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(p.FillSecondary)),
					style.When(statusMenuOpen.Get, style.Background(p.FillSecondary)),
				).
				Children(func() {
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.DynamicOn(func() string { return item().Status }, func(st string) {
							v.renderItemStatusIcon(st, false)
						})
						ui.Text(func() string { return itemStatusLabel(item().Status) }).
							Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextPrimary))
						ui.Icon(icons.ChevronDown).Style(square(11), style.TextColor(p.TextMuted))
					})
				})
			menu.Popup(func(panel ui.Element) {
				uikit.StyleMenuPopup(panel, 200, p)
				cur := ui.Untrack(item)
				for _, opt := range []struct{ st, label string }{
					{"working", "Working"},
					{"waiting", "Waiting"},
					{"planned", "Planned"},
					{"needs_you", "Needs you"},
					{"done", "Done"},
					{"canceled", "Canceled"},
				} {
					st := opt.st
					active := cur.Status == st
					trail := choose(active, "Current", "")
					uikit.MenuRow(menu, icons.Check, opt.label, trail, false, nil, p).OnClick(func() {
						statusMenuOpen.Set(false)
						if !active {
							v.change(func() { v.setItemStatus(ui.Untrack(item), st, "") })
						}
					})
				}
				if cur.Status != "done" && cur.Status != "canceled" {
					theme.HDivider(p.BorderSubtle)
					if cur.SnoozedUntil != nil && *cur.SnoozedUntil > time.Now().UnixMilli() {
						uikit.MenuRow(menu, icons.Clock, "Unsnooze", "", false, nil, p).OnClick(func() {
							statusMenuOpen.Set(false)
							v.change(func() { v.setItemSnooze(ui.Untrack(item), 0) })
						})
					}
					for _, choice := range snoozeChoices(time.Now()) {
						ch := choice
						uikit.MenuRow(menu, icons.Clock, "Snooze · "+ch.label, "", false, nil, p).OnClick(func() {
							statusMenuOpen.Set(false)
							v.change(func() { v.setItemSnooze(ui.Untrack(item), ch.until) })
						})
					}
				}
			})

			ui.Show(func() bool { return item().Stale }, func() {
				uikit.Tag("Stale", p, uikit.TagProps{Tone: uikit.ToneWarning})
			})
			ui.Show(func() bool { return itemIsSnoozed(item(), time.Now().UnixMilli()) }, func() {
				uikit.Tag(func() string {
					if u := item().SnoozedUntil; u != nil {
						return "Snoozed until " + formatSnoozeShort(*u)
					}
					return "Snoozed"
				}, p, uikit.TagProps{Tone: uikit.ToneNeutral})
			})
			ui.Box().Style(style.Grow(1))
			v.age(ago, func() int64 { return itemActivityAt(item()) })
		})

		links := rx.DeriveDeep(func() []ItemLink { return slices.Clone(item().Links) })
		ui.Show(func() bool { return len(links.Get()) > 0 }, func() {
			ui.Row().Style(fill, style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
				ui.For(links, func(l ItemLink) string { return l.Kind + ":" + l.Ref }, func(l ItemLink) {
					v.renderItemLinkChip(l, item)
				})
			})
		})
	})
}

func compactLinkLabel(l ItemLink) string {
	switch l.Kind {
	case "dispatch":
		if strings.TrimSpace(l.Title) != "" {
			return strings.TrimSpace(l.Title)
		}
		if strings.TrimSpace(l.Agent) != "" {
			return "Worker · " + l.Agent
		}
		return "Worker " + l.Ref
	case "pr":
		if u, err := url.Parse(l.Ref); err == nil {
			parts := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(parts) >= 4 && parts[2] == "pull" {
				return parts[1] + "#" + parts[3]
			}
		}
		return "PR"
	case "url":
		if u, err := url.Parse(l.Ref); err == nil && u.Host != "" {
			p := strings.Trim(u.Path, "/")
			if p == "" {
				return u.Host
			}
			base := filepath.Base(p)
			if len(base) > 22 {
				base = base[:20] + "…"
			}
			return u.Host + "/" + base
		}
		return l.Ref
	case "file":
		return filepath.Base(l.Ref)
	case "automation":
		if strings.TrimSpace(l.Name) != "" {
			return strings.TrimSpace(l.Name)
		}
		return "Automation"
	}
	return l.Ref
}

func (v *view) renderItemLinkChip(l ItemLink, item func() Item) {
	p := v.p
	label := compactLinkLabel(l)
	onClick := func() {
		switch l.Kind {
		case "dispatch":
			sid := l.SessionID
			if sid == "" {
				for _, w := range v.detail().Work {
					if w.DispatchID == l.Ref && w.SessionID != "" {
						sid = w.SessionID
						break
					}
				}
			}
			if sid == "" {
				sid = item().ChatID
			}
			if sid != "" {
				v.openChat(v.botID, sid, sid == v.bot().ChatSessionID)
			}
		case "pr", "url":
			if v.cb.OpenURL != nil {
				v.cb.OpenURL(l.Ref)
			}
		case "file":
			if v.cb.RevealFolder != nil {
				v.cb.RevealFolder(l.Ref)
			}
		case "automation":
			if v.s.GroupID != "" {
				v.s.ShowMember(v.botID) // the group's own panel has no automation page
			}
			v.s.Panel.automation = l.Ref
			v.s.Panel.item = 0
		}
	}

	ui.Row().Style(
		style.Height(22),
		style.Padding(0, 7),
		style.Gap(4),
		style.Align(style.Center),
		style.Radius(theme.RadiusSM),
		style.Background(p.BgSurface),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.ButtonBase().Key("item-link-" + l.Kind + "-" + l.Ref).Label(label).Tooltip(l.Ref).
			Style(style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(onClick) }).
			Children(func() {
				ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
					switch l.Kind {
					case "dispatch":
						switch l.State {
						case "working":
							uikit.Spinner(11, p.Warning)
						case "completed":
							ui.Icon(icons.CircleCheck).Style(square(11), style.TextColor(p.Success))
						case "failed":
							ui.Icon(icons.Close).Style(square(11), style.TextColor(p.Danger))
						default:
							ui.Icon(icons.Terminal).Style(square(11), style.TextColor(p.TextMuted))
						}
					case "pr":
						ui.Icon(icons.Branch).Style(square(11), style.TextColor(p.Accent))
					case "file":
						ui.Icon(icons.File).Style(square(11), style.TextColor(p.TextSecondary))
					case "automation":
						ui.Icon(icons.CalendarClock).Style(square(11), style.TextColor(p.TextSecondary))
					default:
						ui.Icon(icons.ExternalLink).Style(square(11), style.TextColor(p.TextSecondary))
					}
					ui.Text(label).Style(style.FontSize(theme.FontXS), medium, style.MaxWidth(170), oneLine, style.TextColor(p.TextPrimary))
				})
			})
		if l.Kind == "dispatch" && l.State == "working" && v.cb.OnStopWorker != nil {
			ui.ButtonBase().Key("stop-linked-worker-"+l.Ref).Label("Stop worker "+label).Tooltip("Stop worker").
				Style(square(16), centered, style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), v.hoverFill()).
				OnClick(func() {
					v.change(func() { v.cb.OnStopWorker(v.bot(), Work{DispatchID: l.Ref, Title: l.Title}) })
				}).
				Children(func() { ui.Icon(icons.StopSquare).Style(square(10), style.TextColor(p.TextMuted)) })
		}
	})
}

func clampDescriptionText(text string, expanded bool) (shown string, clamped bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	lines := strings.Split(text, "\n")
	tooLong := len(lines) > 6 || len([]rune(text)) > 360
	if !tooLong {
		return text, false
	}
	if expanded {
		return text, true
	}
	if len(lines) > 6 {
		text = strings.Join(lines[:6], "\n")
	}
	runes := []rune(text)
	if len(runes) > 360 {
		text = strings.TrimSpace(string(runes[:360])) + "…"
	}
	return text, true
}

func (v *view) itemDescriptionBlock(item func() Item, number int) {
	p, d := v.p, &v.s.Panel
	hasDesc := func() bool { return strings.TrimSpace(item().Description) != "" }
	ui.Show(hasDesc, func() {
		expanded := v.read(func() bool { return d.descOpen != nil && d.descOpen[number] })
		ui.Column().Style(fill, style.Gap(4)).Children(func() {
			ui.DynamicOn(func() string {
				shown, _ := clampDescriptionText(orcarpc.PlainBotMentions(item().Description), expanded())
				return shown
			}, func(md string) {
				if md != "" {
					v.itemText(md)
				}
			})
			needsToggle := func() bool {
				_, clamped := clampDescriptionText(orcarpc.PlainBotMentions(item().Description), expanded())
				return clamped
			}
			ui.Show(needsToggle, func() {
				ui.ButtonBase().Key("toggle-item-desc").
					Label(func() string { return choose(expanded(), "Show less", "Show more") }).
					Style(style.Padding(2, 0), style.Cursor(style.CursorPointer)).
					OnClick(func() {
						v.change(func() {
							if d.descOpen == nil {
								d.descOpen = map[int]bool{}
							}
							d.descOpen[number] = !d.descOpen[number]
						})
					}).
					Children(func() {
						ui.Text(func() string { return choose(expanded(), "Show less", "Show more") }).
							Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.Accent))
					})
			})
		})
	})
}

func (v *view) itemStatusCallout(item func() Item) {
	p := v.p
	callout := func() (string, string) {
		it := item()
		if (it.Status == "done" || it.Status == "canceled" || it.Status == "cancelled") && strings.TrimSpace(it.CloseNote) != "" {
			head := choose(it.Status == "done", "Done note", "Cancel reason")
			return head, orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(strings.TrimSpace(it.CloseNote)))
		}
		if it.Status == "waiting" && strings.TrimSpace(it.WaitingOn) != "" {
			return "Waiting on", orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(strings.TrimSpace(it.WaitingOn)))
		}
		return "", ""
	}
	ui.Show(func() bool { h, _ := callout(); return h != "" }, func() {
		ui.Column().Style(
			fill,
			style.Padding(8, 10),
			style.Gap(3),
			style.Radius(theme.RadiusMD),
			style.Background(p.FillQuaternary),
			style.BorderWidth(1),
			style.BorderColor(p.BorderSubtle),
		).Children(func() {
			ui.Text(func() string { h, _ := callout(); return h }).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextMuted))
			ui.Text(func() string { _, body := callout(); return body }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary)).Selectable()
		})
	})
}

func (v *view) itemMetadataGrid(item func() Item) {
	p := v.p
	const labelColW = float32(76)

	related := ui.NewMemo(func() chatRow {
		it := item()
		b := v.bot()
		if id := it.ChatID; id != "" {
			for _, ch := range v.detail().Chats {
				if ch.ID == id && !ch.Closed {
					lbl := chatLabel(b, ch)
					if ch.Home {
						lbl = "Home Chat"
					}
					return chatRow{id: id, label: lbl, home: ch.Home}
				}
			}
			if id == b.ChatSessionID {
				return chatRow{id: id, label: "Home Chat", home: true}
			}
		}
		return chatRow{}
	}).Get

	reassignOpen := ui.NewSignal(false)
	sameMachineBots := rx.DeriveDeep(func() []Bot {
		v.s.Rev.Track()
		mID := v.bot().MachineID
		var list []Bot
		for _, other := range v.s.Bots {
			if other.MachineID == mID && other.Status != "imported" && other.Status != "home_missing" {
				list = append(list, other)
			}
		}
		return list
	})

	ui.Column().Style(fill, style.Gap(6)).Children(func() {
		// Row 1: Assignee
		ui.Row().Style(fill, style.MinHeight(24), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Text("Assignee").Style(style.Width(labelColW), style.NoShrink(true), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			ui.Show(func() bool { return len(sameMachineBots.Get()) > 1 && v.cb.OnItemReassign != nil }, func() {
				menu := ui.MenuBase(reassignOpen)
				menu.Trigger.Key("item-assignee-menu").Label(func() string { return "Assignee: " + v.bot().Name }).
					Style(style.Height(24), style.Padding(0, 6), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill(),
						style.When(reassignOpen.Get, style.Background(p.FillTertiary))).
					Children(func() {
						ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
							v.botFace(func() face { return faceOf(v.bot()) }, 16).Style(style.Radius(8))
							ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary), oneLine)
							ui.Icon(icons.ChevronDown).Style(square(11), style.TextColor(p.TextMuted))
						})
					})
				menu.Popup(func(panel ui.Element) {
					uikit.StyleMenuPopup(panel, 190, p)
					curBot := ui.Untrack(v.bot)
					for _, candidate := range sameMachineBots.Peek() {
						cand := candidate
						trail := choose(cand.ID == curBot.ID, "Assigned", "")
						uikit.MenuRow(menu, icons.Bot, cand.Name, trail, false, nil, p).OnClick(func() {
							reassignOpen.Set(false)
							if cand.ID != curBot.ID {
								v.change(func() { v.cb.OnItemReassign(curBot, ui.Untrack(item), cand.ID) })
							}
						})
					}
				})
			}, func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Padding(0, 4)).Children(func() {
					v.botFace(func() face { return faceOf(v.bot()) }, 16).Style(style.Radius(8))
					ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary), oneLine)
				})
			})
		})

		// Row 2: Related Chat
		ui.Show(func() bool { return related().id != "" }, func() {
			ui.Row().Style(fill, style.MinHeight(24), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Text("Chat").Style(style.Width(labelColW), style.NoShrink(true), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
				ui.ButtonBase().Key("item-chat").Label("Open related chat").Tooltip("Open related chat").
					Style(style.Height(24), style.Padding(0, 6), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill(), grow).
					OnClick(func() {
						v.change(func() {
							rel := related()
							v.openBot(v.botID)
							v.s.ChatID = choose(rel.home, "", rel.id)
						})
					}).
					Children(func() {
						ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.MessageSquare).Style(square(12), style.TextColor(p.TextSecondary))
							ui.Text(func() string { return related().label }).Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary), oneLine, style.Shrink(1))
							ui.Icon(icons.ArrowRight).Style(square(11), style.TextColor(p.TextMuted))
						})
					})
			})
		})

		// Row 3: Done means
		ui.Show(func() bool { return strings.TrimSpace(item().DoneMeans) != "" }, func() {
			ui.Row().Style(fill, style.Gap(8), style.Align(style.Start), style.PaddingTop(2)).Children(func() {
				ui.Text("Done means").Style(style.Width(labelColW), style.NoShrink(true), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.PaddingTop(2))
				ui.Text(func() string {
					return orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(strings.TrimSpace(item().DoneMeans)))
				}).
					Style(grow, style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary)).Selectable()
			})
		})
	})
}

func (v *view) itemQuestionCard(item func() Item, number int) {
	p := v.p
	hasQuestions := func() bool {
		it := item()
		return it.Status == "needs_you" && len(it.Questions) > 0
	}
	ui.Show(hasQuestions, func() {
		ui.Column().Style(
			fill,
			style.Padding(12),
			style.Gap(10),
			style.Radius(theme.RadiusMD),
			style.Background(p.BgSurface),
			style.BorderWidth(1),
			style.BorderColor(p.Warning.Alpha(0.42)),
		).Children(func() {
			ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
				v.renderItemStatusIcon("needs_you", false)
				ui.Text(func() string { return v.bot().Name + " needs your decision" }).
					Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.Warning))
			})
			v.questions(item, number)
		})
	})
}

func (v *view) itemActivitySection(_ func()) {
	d, p := &v.s.Panel, v.p
	activity := v.read(func() itemActivity {
		if d.activity == nil {
			return itemActivity{loading: true}
		}
		return *d.activity
	})
	loading := func() bool { return activity().loading }

	ui.Column().Style(fill, style.Gap(8), style.PaddingTop(4)).Children(func() {
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
			ui.Text("Activity").Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextMuted))
			ui.Show(func() bool { return !loading() && len(activity().events) > 0 }, func() {
				ui.Text(func() string { return strconv.Itoa(len(activity().events)) }).
					Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted))
			})
		})
		ui.Show(loading, func() {
			ui.Row().Style(fill, style.Padding(8, 4), style.Gap(8), style.Align(style.Center)).Children(func() {
				uikit.Spinner(12, p.TextMuted)
				ui.Text("Loading activity…").Style(v.small(p.TextMuted))
			})
		}, func() {
			problem := func() string {
				if err := activity().err; err != nil {
					return err.Error()
				}
				return ""
			}
			ui.Show(func() bool { return problem() != "" }, func() {
				v.panelNote(problem)
			}, func() {
				v.itemTimeline(activity)
			})
		})
	})
}

type timelineEntry struct {
	index      int
	isCard     bool
	actorKind  string
	actorBotID string
	actorName  string
	timeLabel  string
	bodyMD     string
	answerChip string
	footnote   string
	lineText   string
	eventKind  string
	toStatus   string
}

func formatEventTimestamp(ms int64) string {
	if ms <= 0 {
		return ""
	}
	t := time.UnixMilli(ms)
	now := time.Now()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("2 Jan, 15:04")
}

func (v *view) botNameOrFallback(botID string) string {
	if botID == "" || botID == v.botID {
		return v.bot().Name
	}
	for _, other := range v.s.Bots {
		if other.ID == botID && other.Name != "" {
			return other.Name
		}
	}
	return botID
}

func (v *view) buildTimelineEntry(index int, e ItemEvent) timelineEntry {
	who := "Orca"
	switch e.Actor.Kind {
	case "owner":
		who = "You"
	case "bot":
		who = v.botNameOrFallback(e.Actor.BotID)
	case "agent":
		if e.Actor.From != "" {
			who = e.Actor.From
		} else {
			who = "Agent"
		}
	}
	ts := formatEventTimestamp(e.At)

	isComment := e.Kind == "commented" || e.Kind == "comment" || len(e.Body.Asks) > 0 || (strings.TrimSpace(e.Body.Text) != "" && e.Kind != "status" && e.Kind != "closed" && e.Kind != "reassigned")
	if isComment {
		var parts []string
		if strings.TrimSpace(e.Body.Text) != "" {
			parts = append(parts, strings.TrimSpace(e.Body.Text))
		}
		if strings.TrimSpace(e.Body.Note) != "" && strings.TrimSpace(e.Body.Note) != strings.TrimSpace(e.Body.Text) {
			parts = append(parts, strings.TrimSpace(e.Body.Note))
		}
		for _, ask := range e.Body.Asks {
			if strings.TrimSpace(ask.Text) != "" {
				parts = append(parts, "**Question:** "+strings.TrimSpace(ask.Text))
			}
		}
		answerChip := ""
		if e.Body.Answer != nil && strings.TrimSpace(e.Body.Answer.Option) != "" {
			answerChip = "Selected: " + strings.TrimSpace(e.Body.Answer.Option)
		}
		footnote := ""
		if e.Body.StatusTo != "" {
			footnote = "Moved to " + itemStatusLabel(e.Body.StatusTo)
		} else if e.Body.To != "" && e.Kind == "status" {
			footnote = "Moved to " + itemStatusLabel(e.Body.To)
		}
		body := orcarpc.PlainBotMentions(strings.Join(parts, "\n\n"))
		return timelineEntry{
			index:      index,
			isCard:     true,
			actorKind:  e.Actor.Kind,
			actorBotID: e.Actor.BotID,
			actorName:  who,
			timeLabel:  ts,
			bodyMD:     body,
			answerChip: orcarpc.PlainBotMentions(answerChip),
			footnote:   footnote,
			eventKind:  e.Kind,
		}
	}

	var line string
	var toSt string
	switch e.Kind {
	case "created", "made":
		st := firstTimelineNonempty(e.Body.Status, "planned")
		toSt = st
		line = fmt.Sprintf("%s created this item (%s)", who, strings.ToLower(itemStatusLabel(st)))
	case "closed":
		st := firstTimelineNonempty(e.Body.Status, e.Body.To, "done")
		toSt = st
		verb := choose(st == "canceled" || st == "cancelled", "canceled this item", "marked done")
		line = who + " " + verb
		if n := strings.TrimSpace(e.Body.Note); n != "" {
			line += " — " + n
		}
	case "status":
		toSt = e.Body.To
		line = fmt.Sprintf("%s moved to %s", who, itemStatusLabel(e.Body.To))
		if len(e.Body.Asks) > 0 {
			line += " — " + e.Body.Asks[0].Text
		} else if n := strings.TrimSpace(e.Body.Note); n != "" {
			line += " — " + n
		}
	case "reassigned":
		target := v.botNameOrFallback(e.Body.To)
		line = fmt.Sprintf("%s reassigned to %s", who, target)
	case "linked":
		refLabel := compactLinkLabel(ItemLink{Kind: e.Body.Kind, Ref: e.Body.Ref})
		line = fmt.Sprintf("%s linked %s", who, refLabel)
	case "edited":
		field := strings.ReplaceAll(firstTimelineNonempty(e.Body.Field, "details"), "_", " ")
		line = fmt.Sprintf("%s updated %s", who, field)
	case "snoozed":
		if e.Body.Until > 0 {
			line = fmt.Sprintf("%s snoozed until %s", who, formatSnoozeShort(e.Body.Until))
		} else {
			line = who + " snoozed this item"
		}
	case "unsnoozed":
		line = who + " unsnoozed this item"
	case "wait_ended":
		line = "Wait condition ended"
	default:
		line = who + " · " + e.text()
	}
	return timelineEntry{
		index:      index,
		isCard:     false,
		actorKind:  e.Actor.Kind,
		actorBotID: e.Actor.BotID,
		actorName:  who,
		timeLabel:  ts,
		lineText:   orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(line)),
		eventKind:  e.Kind,
		toStatus:   toSt,
	}
}

func firstTimelineNonempty(vals ...string) string {
	for _, s := range vals {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (v *view) itemTimeline(activity func() itemActivity) {
	p := v.p
	entries := rx.DeriveDeep(func() []timelineEntry {
		raw := activity().events
		out := make([]timelineEntry, 0, len(raw))
		for i, ev := range raw {
			out = append(out, v.buildTimelineEntry(i, ev))
		}
		return out
	})

	ui.Show(func() bool { return len(entries.Get()) == 0 }, func() {
		ui.Text("No activity recorded yet.").Style(v.small(p.TextMuted))
	}, func() {
		ui.Column().Style(fill, style.Gap(8)).Children(func() {
			ui.For(entries, func(e timelineEntry) int { return e.index }, func(e timelineEntry) {
				if e.isCard {
					v.renderTimelineCommentCard(e)
				} else {
					v.renderTimelineEventRow(e)
				}
			})
			ui.Show(func() bool { return activity().more }, func() {
				v.panelNote("Showing the first 100 events.")
			})
		})
	})
}

func (v *view) renderTimelineActorAvatar(actorKind, actorBotID string, size float32) {
	p := v.p
	switch actorKind {
	case "owner":
		ui.Row().Style(square(size), centered, style.Radius(size/2), style.Background(p.Accent.Alpha(0.18))).Children(func() {
			ui.Text("Y").Style(style.FontSize(9), semibold, style.TextColor(p.Accent))
		})
	case "bot":
		v.botFace(func() face {
			if actorBotID != "" && actorBotID != v.botID {
				for _, other := range v.s.Bots {
					if other.ID == actorBotID {
						return faceOf(other)
					}
				}
			}
			return faceOf(v.bot())
		}, size).Style(style.Radius(size / 2))
	default:
		ui.Row().Style(square(size), centered, style.Radius(size/2), style.Background(p.FillTertiary)).Children(func() {
			ui.Icon(icons.Sparkles).Style(square(size*0.58), style.TextColor(p.TextMuted))
		})
	}
}

func (v *view) renderTimelineCommentCard(e timelineEntry) {
	p := v.p
	ui.Column().Style(
		fill,
		style.Padding(9, 10),
		style.Gap(6),
		style.Radius(theme.RadiusMD),
		style.Background(p.BgSurface),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
			v.renderTimelineActorAvatar(e.actorKind, e.actorBotID, 18)
			ui.Text(e.actorName).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextPrimary), oneLine)
			ui.Box().Style(style.Grow(1))
			if e.timeLabel != "" {
				ui.Text(e.timeLabel).Style(style.FontSize(10), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
			}
		})
		if e.answerChip != "" {
			uikit.Tag(e.answerChip, p, uikit.TagProps{Tone: uikit.ToneAccent})
		}
		if e.bodyMD != "" {
			v.itemText(e.bodyMD)
		}
		if e.footnote != "" {
			ui.Text(e.footnote).Style(style.FontSize(10), style.TextColor(p.TextMuted))
		}
	})
}

func (v *view) renderTimelineEventRow(e timelineEntry) {
	p := v.p
	ui.Row().Style(fill, style.Padding(1, 2, 1, 3), style.Gap(7), style.Align(style.Center)).Children(func() {
		ui.Row().Style(square(14), centered).Children(func() {
			switch {
			case e.toStatus != "":
				v.renderItemStatusIcon(e.toStatus, false)
			case e.eventKind == "linked":
				ui.Icon(icons.ExternalLink).Style(square(11), style.TextColor(p.TextMuted))
			case e.eventKind == "snoozed" || e.eventKind == "unsnoozed":
				ui.Icon(icons.Clock).Style(square(11), style.TextColor(p.TextMuted))
			default:
				ui.Box().Style(square(5), style.Radius(2.5), style.Background(p.BorderStrong))
			}
		})
		ui.Text(e.lineText).Style(grow, style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary)).Selectable()
		if e.timeLabel != "" {
			ui.Text(e.timeLabel).Style(style.FontSize(10), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
		}
	})
}

func (v *view) itemCommentDock(item func() Item, number int, closePicker *func()) {
	s, p := v.s, v.p
	key := fmt.Sprintf("item-%s-%d", v.botID, number)
	draft := v.read(func() string { return s.Drafts[key] })
	busy := v.busy(key)
	unready := func() bool { return busy() || strings.TrimSpace(draft()) == "" }
	reply := func() {
		if !unready() {
			text := draft()
			if picks := s.picks[key]; picks != nil {
				picks.Sync(text, -1)
				text = uikit.LinkMentions(text, picks.List())
			}
			if v.cb.OnItemChange != nil {
				v.cb.OnItemChange(v.bot(), item(), key, text)
			}
		}
	}

	ui.Column().Style(fill, style.Padding(6, 10, 8, 10), style.NoShrink(true), style.Background(p.BgSidebar)).Children(func() {
		ui.Column().Style(
			fill,
			style.Padding(6, 8),
			style.Gap(4),
			style.Radius(theme.RadiusMD),
			style.Background(p.ChatComposer),
			style.BorderWidth(1),
			style.BorderColor(p.ChatComposerBorder),
		).Children(func() {
			ui.Show(func() bool {
				it := item()
				return it.Status == "needs_you" && len(it.Questions) > 0
			}, func() {
				ui.Row().Style(fill, style.Gap(5), style.Align(style.Center), style.Padding(0, 2)).Children(func() {
					v.renderItemStatusIcon("needs_you", false)
					ui.Text("Replying answers this item's open question").Style(style.FontSize(10), style.TextColor(p.TextMuted), oneLine)
				})
			})

			v.itemReplyWithClose(key, draft, func() { v.change(reply) }, closePicker)

			ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Text("@ to mention").Style(style.FontSize(10), style.TextColor(p.TextMuted))
				ui.Box().Style(style.Grow(1))
				ui.Show(func() bool {
					st := item().Status
					return st != "done" && st != "canceled" && st != "cancelled"
				}, func() {
					uikit.Button("Mark done", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Check, Disabled: busy}).
						Key(key + "-done").OnClick(func() {
						v.change(func() { v.setItemStatus(item(), "done", "") })
					})
				})
				uikit.Button("Reply", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.ArrowUp, Disabled: unready}).
					Key(key + "-comment").OnClick(func() { v.change(reply) })
			})
		})
	})
}

func (e ItemEvent) text() string {
	text := e.Body.Text
	if e.Body.To != "" {
		text = "Status · " + strings.ReplaceAll(e.Body.To, "_", " ")
	}
	if e.Body.Note != "" {
		text = strings.TrimSpace(text + "\n" + e.Body.Note)
	}
	for _, ask := range e.Body.Asks {
		text = strings.TrimSpace(text + "\n" + ask.Text)
	}
	if text == "" {
		text = strings.ReplaceAll(e.Kind, "_", " ")
	}
	return orcarpc.PlainBotMentions(text)
}
