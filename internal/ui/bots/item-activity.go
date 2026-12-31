package bots

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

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
		Text     string       `json:"text"`
		Note     string       `json:"note"`
		Status   string       `json:"status"`
		From     string       `json:"from"`
		To       string       `json:"to"`
		StatusTo string       `json:"statusTo"`
		Field    string       `json:"field"`
		Kind     string       `json:"kind"`
		Ref      string       `json:"ref"`
		Forced   bool         `json:"forced"`
		Until    int64        `json:"until"`
		Asks     []Question   `json:"asks"`
		Answers  []ItemAnswer `json:"answers"`
		Plain    bool         `json:"plain"`
		Files    []string     `json:"files"`
		Images   []string     `json:"images"`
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
	d.walk = s.Detail(it.BotID).newWalk(it, "")
	if listed := findItem(s.Detail(it.BotID), it.Number); listed == nil || listed.Version < it.Version {
		d.linked = &it
	}
}

// Apply the owner response before the next poll so a submitted decision cannot be picked twice.
func (s *State) ItemChanged(it Item) {
	if listed := findItem(s.Detail(it.BotID), it.Number); listed != nil && listed.Version < it.Version {
		*listed = it
		s.Rev.Touch()
	}
	if at := s.Panel.linked; at != nil && at.BotID == it.BotID && at.Number == it.Number && at.Version <= it.Version {
		s.Panel.linked = &it
		s.Rev.Touch()
	}
}

// itemText shows an item's words, which are Markdown, as the chat shows its own.
func (v *view) itemText[S ui.StringValue](text S) ui.Element {
	return markdown.View(text, &markdown.Options{
		Theme:              theme.MarkdownTheme,
		PreserveLineBreaks: true,
		OnLink: func(link string) bool {
			if v.cb.OnLink != nil {
				v.cb.OnLink(ui.Untrack(v.bot), link)
			}
			return true
		},
	}).Style(fill)
}

// itemPage renders one item in Orca's 3-zone detail layout:
//  1. Top navigation bar (← Item #number, Refresh) + sticky header (title, status/snooze, link chips)
//  2. Auto-following scrollable body (Markdown description, close note, 2-col metadata grid, Activity timeline with inline Needs-you quick replies, folded answered asks, clamped older comments, and floating Jump-to-latest pill)
//  3. Bottom-docked composer with reply context, @mention picker and item stepper
func (v *view) itemPage(number int) {
	// Keep keyboard handoff local to this page, including retained question rows.
	page := *v
	v = &page
	p, d := v.p, &v.s.Panel
	v.waitingDialog()
	last := Item{Number: number}
	item := rx.DeriveDeep(func() Item {
		if it := v.s.itemNumbered(v.botID, number); it != nil {
			last = *it
		}
		return last
	}).Get

	if cur := ui.Untrack(item); v.cb.OnItemOpened != nil && ui.Untrack(v.bot).shouldOpenItem(cur) {
		b := ui.Untrack(v.bot)
		ui.Current().After(0, func() {
			v.cb.OnItemOpened(b, cur)
		})
	}

	var closeMentionPicker func()
	var focusOtherInput func()
	scroll := ui.NewScrollState()
	following := ui.NewSignal(true)
	jumpToLatest := func() {
		following.Set(true)
		if maxY := ui.Untrack(scroll.MaxY); maxY > 0 {
			scroll.ScrollTo(0, maxY)
		}
	}

	loadEvents := func() {
		if v.cb.LoadItemEvents == nil {
			return
		}
		it := ui.Untrack(item)
		a := &itemActivity{number: it.Number, version: it.Version, loading: true}
		if prior := d.activity; prior != nil && prior.number == it.Number {
			a.events, a.err = prior.events, prior.err
		}
		v.change(func() { d.activity = a })
		v.cb.LoadItemEvents(ui.Untrack(v.bot), it, func(events []ItemEvent, more bool, err error) {
			v.change(func() {
				a.loading, a.err = false, err
				if err == nil {
					a.events, a.more = events, more
				}
			})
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

	// Keep the viewport pinned to the latest activity / open Needs-you question on open and when new events arrive,
	// unless the user scrolled up to inspect older history (matching Orca's useBotTranscriptFollow).
	ui.Watch(func() [2]float32 {
		v.s.Rev.Track()
		var cnt float32
		if d.activity != nil && !d.activity.loading {
			cnt = float32(len(d.activity.events))
		}
		return [2]float32{scroll.MaxY(), cnt}
	}, func(cur, _ [2]float32) {
		if ui.Untrack(following.Get) && cur[0] > 0 {
			scroll.ScrollTo(0, cur[0])
		}
	})

	ui.Watch(scroll.Y, func(y, prev float32) {
		if y != prev && closeMentionPicker != nil {
			closeMentionPicker()
		}
		maxY := ui.Untrack(scroll.MaxY)
		if maxY <= 0 {
			return
		}
		atBottom := maxY-y <= 48
		if y < prev && !atBottom {
			following.Set(false)
		} else if atBottom {
			following.Set(true)
		}
	})

	stepItem := func(delta int) {
		v.change(func() { v.stepItem(number, delta) })
	}
	keys := v.itemKeys()
	back := func() { v.change(d.backFromItem) }
	run := func(action int) {
		if action == ItemBack {
			back()
			return
		}
		stepItem(choose(action == ItemNext, 1, -1))
	}
	ui.Shortcut(0, ui.KeyEscape, back)
	for action, chord := range keys {
		if !chord.IsZero() {
			ui.Shortcut(chord.Mods, chord.Key, func() { run(action) })
		}
	}
	v.itemTextKey = func(k ui.TextKey) bool {
		if k.Mods == 0 && k.Key == ui.KeyEscape {
			back()
			return true
		}
		for action, chord := range keys {
			if !chord.IsZero() && chord.Mods == k.Mods && chord.Key == k.Key {
				run(action)
				if action != ItemBack && d.item != number && d.walk != nil {
					d.walk.focus = "editor"
				}
				return true
			}
		}
		return false
	}
	readFailed := v.read(func() bool { return d.activity != nil && d.activity.number == number && d.activity.err != nil })
	digitKeys := []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9}
	for idx, dk := range digitKeys {
		slot := idx
		ui.Shortcut(0, dk, func() {
			if readFailed() {
				return
			}
			cur := ui.Untrack(item)
			if cur.Status != "needs_you" || len(cur.Questions) == 0 {
				return
			}
			index := v.openDecision(cur)
			if index < 0 {
				return
			}
			ordered := orderedQuestionOptions(cur.Questions[index])
			if slot < len(ordered) {
				if cur.Questions[index].Multi {
					if v.toggleAnswer != nil {
						v.toggleAnswer(ordered[slot].origIdx)
					}
					return
				}
				busyKey := fmt.Sprintf("answer-%s-%d-%d", v.botID, number, index)
				v.change(func() {
					v.submitQuestionAnswer(cur, index, ordered[slot].label, busyKey)
				})
				jumpToLatest()
			} else if slot == len(ordered) && focusOtherInput != nil {
				focusOtherInput()
			}
		})
	}

	farFromLatest := func() bool {
		maxY := scroll.MaxY()
		y := scroll.Y()
		return maxY > 72 && maxY-y > 72
	}

	root := ui.Column().Style(fill, style.Height(style.Fill), style.MinHeight(0), style.Background(p.BgBase))
	pane := root.Size()
	root.
		OnScroll(func(ui.ScrollEvent) bool {
			if closeMentionPicker != nil {
				closeMentionPicker()
			}
			return false
		}).
		Children(func() {
			details := ui.NewSignal(false)
			compact := func() bool { return item().Status == "needs_you" && len(item().Questions) > 0 }
			v.announceItem(number, item)
			v.itemNavBar(number, loadEvents, compact, details)
			ui.Show(func() bool {
				pages := v.detail().closedPages
				return pages != nil && pages.failed && pages.walk != nil && pages.walk == d.walk
			}, func() {
				ui.Row().Style(fill, style.Padding(0, 16), style.Align(style.Center)).Children(func() {
					ui.Text("Could not load closed items.").Style(grow, v.small(p.TextSecondary))
					v.action("retry-item-step", "Retry", nil, func() { v.stepItem(number, 1) })
				})
			})
			ui.Show(readFailed, func() {
				ui.ScrollView().Style(fill, grow, style.MinHeight(0)).Children(func() {
					ui.Column().Style(fill, style.Padding(16), style.Gap(10)).Children(func() {
						ui.Text(func() string { return item().Title }).Style(fill, semibold, style.TextColor(p.TextPrimary))
						ui.Text(v.read(func() string {
							if d.activity == nil || d.activity.err == nil {
								return ""
							}
							var failure *orcarpc.RPCError
							if errors.As(d.activity.err, &failure) && failure.Code == "not_found" {
								return "This item was deleted."
							}
							return "Showing the last read item. Changes are unavailable. " + d.activity.err.Error()
						})).Style(fill, v.small(p.TextMuted))
						v.itemText(func() string { return item().Description })
						for _, event := range d.activity.events {
							if text := event.text(); text != "" {
								v.itemText(text)
							}
						}
						uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Disabled: v.read(func() bool { return d.activity != nil && d.activity.loading })}).OnClick(loadEvents)
					})
				})
				ui.Row().Style(fill, style.Padding(8, 16)).Children(func() { v.itemStepper(number, stepItem) })
			}, func() {
				ui.OnCleanup(func() { closeMentionPicker = nil; focusOtherInput = nil; v.answerInBox = nil })
				v.itemStickyHeader(item, number)
				theme.HDivider(p.BorderSubtle)

				ui.Column().Style(fill, style.Grow(1), style.MinHeight(0), style.Position(style.Relative)).Children(func() {
					ui.ScrollView().Key("detail-item").
						TrackScroll(scroll).
						Style(fill, style.Grow(1), style.MinHeight(0)).
						Children(func() {
							ui.Column().Style(fill, style.Padding(4, 16, 16, 16), style.Gap(8)).Children(func() {
								v.itemDescriptionBlock(item, number, func() { following.Set(false) })
								v.itemStatusCallout(item, v.cb.LoadItemEvents != nil)
								ui.Show(func() bool { return !compact() || details.Get() }, func() { v.itemMetadataGrid(item) })
								if v.cb.LoadItemEvents != nil {
									v.itemActivitySection(item, number, &focusOtherInput)
								} else {
									v.itemStandaloneQuestionCard(item, number, &focusOtherInput)
								}
							})
						})

					// Floating Jump-to-latest pill when scrolled up (Orca's NativeChatJumpToLatest).
					ui.Row().Style(
						style.Position(style.Absolute),
						style.Right(0),
						style.Bottom(10),
						style.Left(0),
						style.Justify(style.Center),
					).PassThrough(true).Children(func() {
						ui.Show(farFromLatest, func() {
							uikit.ActionIcon(icons.ArrowDown, p, uikit.ActionIconProps{
								Variant:   uikit.IconOutlined,
								BoxSize:   28,
								GlyphSize: 14,
								Title:     "Jump to latest",
								Tooltip:   "Jump to latest",
							}).Key("item-jump-latest").
								Style(style.Radius(theme.RadiusPill), style.Background(p.BgElevated), p.Elevate(theme.ElevationTooltip)).
								OnClick(jumpToLatest)
						})
					})
				})

				v.itemCommentDock(item, number, &closeMentionPicker, jumpToLatest, stepItem, pane)
			})
		})
}

func (v *view) itemNavBar(number int, reload func(), compact func() bool, details *ui.Signal[bool]) {
	p, d := v.p, &v.s.Panel
	home := d.backFromItem

	over := ui.NewSignal(false)
	ui.Row().Style(fill, style.Padding(6, 12, 4, 10), style.Gap(4), style.Align(style.Center), style.NoShrink(true)).OnHover(over.Set).Children(func() {
		back, title := "Back to bot home", "Home"
		if v.s.GroupID != "" && d.member == "" {
			back, title = "Back to group", fmt.Sprintf("%s · Item #%d", ui.Untrack(v.bot).Name, number)
		}
		v.panelIcon(back, icons.ArrowLeft, home).Tooltip(itemKeyTip(back, v.itemKeys()[ItemBack]))
		ui.Text(title).Style(grow, oneLine, style.FontSize(theme.FontSM), medium, style.FontFeatures("tnum"), style.TextColor(p.TextSecondary)).Tooltip(title)
		ui.Show(func() bool { return compact() && (over.Get() || details.Get()) }, func() {
			uikit.ActionIcon(icons.ListFilter, p, uikit.ActionIconProps{Title: "Item details", Tooltip: "Item details", Active: details.Get, BoxSize: theme.ControlSM, GlyphSize: 15}).
				OnClick(func() { details.Set(!details.Peek()) })
		})

		if v.cb.LoadItemEvents != nil {
			loading := v.read(func() bool { return d.activity != nil && d.activity.loading })
			ui.Show(func() bool { return !loading() && (!compact() || over.Get()) }, func() {
				v.panelIcon("Refresh item activity", icons.Refresh, reload)
			})
		}
	})
}

func (v *view) waitingDialog() {
	open := ui.NewSignal(false)
	note := ui.NewSignal("")
	attempted := ui.NewSignal(false)
	var target Item
	v.waitOn = func(it Item) {
		target = it
		note.Set(choose(it.Status == "waiting", it.WaitingOn, ""))
		attempted.Set(false)
		open.Set(true)
	}
	problem := func() string {
		if attempted.Get() && strings.TrimSpace(note.Get()) == "" {
			return "Enter what this item is waiting on."
		}
		units := 0
		for _, r := range note.Get() {
			units += utf16.RuneLen(r)
			if units > 200 {
				return "Use at most 200 characters."
			}
		}
		return ""
	}
	invalid := func() bool { return problem() != "" }
	submit := func() {
		attempted.Set(true)
		if invalid() {
			return
		}
		open.Set(false)
		v.change(func() { v.setItemStatus(target, "waiting", strings.TrimSpace(note.Peek())) })
	}
	uikit.Modal(open, v.p, uikit.ModalProps{
		Title: "What is this item waiting on?", Width: 420, OkText: "Set Waiting", OnOk: submit,
		SubtitleFunc: func() string { return fmt.Sprintf("#%d %s", target.Number, target.Title) },
	}, func() {
		uikit.Input(note, v.p, uikit.InputProps{
			Label: "Waiting on", Placeholder: "Waiting on", AutoFocus: true, Invalid: invalid,
		}).OnSubmit(submit)
		ui.Show(invalid, func() { ui.Text(problem).Style(v.small(v.p.Danger)) })
	})
}

func (v *view) itemStickyHeader(item func() Item, number int) {
	p := v.p
	ago := newClock()
	statusMenuOpen := ui.NewSignal(false)

	ui.Column().Style(fill, style.Padding(2, 16, 8, 16), style.Gap(5), style.NoShrink(true)).Children(func() {
		ui.Row().Style(fill, style.Gap(5), style.Align(style.Start)).Children(func() {
			ui.Text(fmt.Sprintf("#%d", number)).Label(fmt.Sprintf("Item #%d", number)).
				Style(style.NoShrink(true), style.FontSize(theme.FontLG), style.TextColor(p.TextMuted))
			title := func() string { return orcarpc.PlainBotMentions(item().Title) }
			ui.Text(title).
				Style(grow, style.Shrink(1), style.FontSize(theme.FontLG), semibold, style.TextColor(p.TextPrimary), style.MaxLines(2), style.Ellipsis("…")).Selectable().Tooltip(title)
		})

		ui.Row().Style(fill, style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
			menu := ui.MenuBase(statusMenuOpen)
			menu.Trigger.Key(fmt.Sprintf("item-status-trigger-%d", number)).
				Label(func() string { return "Status: " + itemStatusLabel(item().Status) }).
				Style(
					style.Height(24),
					style.Padding(0, 4),
					style.Radius(theme.RadiusSM),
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
					{"planned", "Planned"},
					{"working", "Working"},
					{"waiting", "Waiting"},
					{"needs_you", "Needs you"},
					{"done", "Done"},
					{"canceled", "Canceled"},
				} {
					st := opt.st
					active := cur.Status == st
					trail := choose(active, "Current", "")
					disabled := func() bool { return active && st != "waiting" }
					uikit.MenuRow(menu, choose(active, icons.Check, nil), opt.label, trail, false, disabled, p).OnClick(func() {
						statusMenuOpen.Set(false)
						v.change(func() { v.setItemStatus(ui.Untrack(item), st, "") })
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

			if v.cb.OnNewItemAutomation != nil {
				ui.Show(func() bool {
					it := item()
					return it.Number > 0 && it.Status != "done" && it.Status != "canceled"
				}, func() {
					v.action("item-automate", "Create automation…", v.itemOffline, func() {
						v.cb.OnNewItemAutomation(v.bot(), item())
					})
				})
			}
			ui.Show(func() bool { return item().Stale }, func() {
				uikit.Tag("Stale", p, uikit.TagProps{Tone: uikit.ToneWarning})
			})
			ui.Show(func() bool { return item().CreatedAt > 0 }, func() {
				ui.Text(func() string { ago.track(); return formatEventTimestamp(item().CreatedAt) }).
					Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true)).
					Tooltip(func() string { return time.UnixMilli(item().CreatedAt).Format("Monday, 2 January 2006, 15:04") })
			})
		})

		ui.Show(func() bool {
			ago.track()
			return itemIsSnoozed(item(), time.Now().UnixMilli())
		}, func() {
			ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Clock).Style(square(12), style.TextColor(p.TextMuted))
				ui.Text(func() string {
					ago.track()
					if until := item().SnoozedUntil; until != nil {
						return "Snoozed until " + formatSnoozeShort(*until)
					}
					return ""
				}).Style(grow, oneLine, v.small(p.TextMuted))
				v.action("item-unsnooze", "Unsnooze", nil, func() { v.setItemSnooze(item(), 0) })
			})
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
			if v.cb.OnManageAutomations != nil && l.Ref != "" {
				v.cb.OnManageAutomations(v.bot(), l.Ref)
				return
			}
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

func (v *view) itemDescriptionBlock(item func() Item, number int, onToggle func()) {
	p, d := v.p, &v.s.Panel
	hasDesc := func() bool { return strings.TrimSpace(item().Description) != "" }
	ui.Show(hasDesc, func() {
		expanded := v.read(func() bool { return d.descOpen != nil && d.descOpen[number] })
		ui.Column().Style(fill, style.Gap(4), style.Padding(10, 12), style.Radius(theme.RadiusMD), style.Background(p.BgSurfaceAlt)).Children(func() {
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
						if onToggle != nil {
							onToggle()
						}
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

func (v *view) itemStatusCallout(item func() Item, hasActivityTimeline bool) {
	p := v.p
	callout := func() (string, string) {
		it := item()
		if (it.Status == "done" || it.Status == "canceled" || it.Status == "cancelled") && strings.TrimSpace(it.CloseNote) != "" {
			head := choose(it.Status == "done", "Done note", "Cancel reason")
			return head, orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(strings.TrimSpace(it.CloseNote)))
		}
		// When Activity is shown, "Waiting on" renders as Orca's BotItemWaitCard at the bottom of Activity.
		if !hasActivityTimeline && it.Status == "waiting" && strings.TrimSpace(it.WaitingOn) != "" {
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

func (v *view) renderNeedsYouTag() {
	p := v.p
	ui.Row().Style(
		style.Height(18),
		style.Padding(0, 7),
		style.Gap(5),
		style.Align(style.Center),
		style.NoShrink(true),
		style.Radius(9),
		style.Background(p.AgentQuestion.Alpha(0.12)),
	).Children(func() {
		ui.Box().Style(square(6), style.Radius(3), style.Background(p.AgentQuestion))
		ui.Text("Needs you").Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextPrimary), style.SingleLine(true))
	})
}

func (v *view) itemStandaloneQuestionCard(item func() Item, number int, focusOther *func()) {
	p := v.p
	hasQuestions := func() bool {
		it := item()
		return it.Status == "needs_you" && len(it.Questions) > 0
	}
	ui.Show(hasQuestions, func() {
		ui.Column().Style(
			fill,
			style.Padding(13, 14),
			style.Gap(8),
			style.Radius(12),
			style.Background(p.BgSurface),
			style.BorderWidth(1),
			style.BorderColor(p.BorderSubtle),
		).Children(func() {
			ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
				v.renderTimelineActorAvatar("bot", v.botID, 20)
				ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontSM), semibold, style.TextColor(p.TextPrimary), oneLine, style.MinWidth(0), style.Shrink(1))
				v.renderNeedsYouTag()
			})
			v.questionsWithOtherFocus(item, number, focusOther)
		})
	})
}

func (v *view) itemActivitySection(item func() Item, number int, focusOther *func()) {
	d, p := &v.s.Panel, v.p
	activity := v.read(func() itemActivity {
		if d.activity == nil {
			return itemActivity{loading: true}
		}
		return *d.activity
	})
	loading := func() bool { return activity().loading }

	ui.Column().Style(fill, style.Gap(8), style.PaddingTop(4)).Children(func() {
		ui.Show(loading, func() {
			ui.Row().Style(fill, style.Padding(8, 4), style.Gap(8), style.Align(style.Center)).Children(func() {
				uikit.Spinner(12, p.TextMuted)
				ui.Text("Loading activity…").Style(v.small(p.TextMuted))
			})
			v.itemStandaloneQuestionCard(item, number, focusOther)
		}, func() {
			v.itemTimeline(item, number, activity, focusOther)
		})
	})
}

type timelineEntry struct {
	key            int64
	index          int
	isCard         bool
	isLiveAsk      bool
	isAnsweredAsk  bool
	isLatestBot    bool
	actorKind      string
	actorBotID     string
	actorName      string
	timeLabel      string
	bodyMD         string
	foldedQuestion string
	foldedAnswer   string
	replyQuote     string
	files          []string
	images         []string
	footnote       string
	lineText       string
	eventKind      string
	toStatus       string
}

func clampCommentText(text string, expanded bool) (shown string, clamped bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	lines := strings.Split(text, "\n")
	tooLong := len(lines) > 3 || len([]rune(text)) > 220
	if !tooLong {
		return text, false
	}
	if expanded {
		return text, true
	}
	if len(lines) > 3 {
		text = strings.Join(lines[:3], "\n")
	}
	runes := []rune(text)
	if len(runes) > 220 {
		text = strings.TrimSpace(string(runes[:220])) + "…"
	} else if len(lines) > 3 {
		text = strings.TrimSpace(text) + "…"
	}
	return text, true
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
	yesterday := now.AddDate(0, 0, -1)
	if t.Year() == yesterday.Year() && t.YearDay() == yesterday.YearDay() {
		return "Yesterday " + t.Format("15:04")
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

func (v *view) resolveLinkedRefLabel(it Item, kind, ref string) string {
	for _, l := range it.Links {
		if l.Kind == kind && l.Ref == ref {
			return compactLinkLabel(l)
		}
	}
	if kind == "dispatch" {
		for _, w := range v.detail().Work {
			if w.DispatchID == ref && strings.TrimSpace(w.Title) != "" {
				return strings.TrimSpace(w.Title)
			}
		}
	}
	return compactLinkLabel(ItemLink{Kind: kind, Ref: ref})
}

func findLiveAskEventIndex(it Item, raw []ItemEvent) int {
	if it.Status != "needs_you" || len(it.Questions) == 0 || len(raw) == 0 {
		return -1
	}
	if it.QuestionEvent != 0 {
		for i := len(raw) - 1; i >= 0; i-- {
			if raw[i].ID == it.QuestionEvent {
				return i
			}
		}
	}
	for i := len(raw) - 1; i >= 0; i-- {
		if len(raw[i].Body.Asks) > 0 || raw[i].Body.To == "needs_you" {
			return i
		}
	}
	return -1
}

// isRedundantPairedStatus filters out noisy status moves that arrived in the same write as a
// Needs-you ask comment, an owner's answer comment, or the active Waiting-on card at the end of Activity.
func isRedundantPairedStatus(it Item, raw []ItemEvent, i int, waitStatusIdx int) bool {
	if i == waitStatusIdx {
		return true
	}
	e := raw[i]
	if e.Kind != "status" || len(e.Body.Asks) > 0 || strings.TrimSpace(e.Body.Note) != "" {
		return false
	}
	if i > 0 {
		prev := raw[i-1]
		sameMoment := e.At == 0 || prev.At == 0 || (e.At-prev.At >= -1500 && e.At-prev.At <= 1500)
		if sameMoment && e.Body.To == "needs_you" && (prev.Kind == "commented" || prev.Kind == "comment") {
			return true
		}
		if sameMoment && e.Body.To == "working" && prev.Actor.Kind == "owner" && (prev.Kind == "commented" || prev.Kind == "comment") {
			return true
		}
	}
	_ = it
	return false
}

func (v *view) buildTimelineEntries(it Item, raw []ItemEvent) (entries []timelineEntry, hasInlineLiveAsk bool) {
	liveAskIdx := findLiveAskEventIndex(it, raw)
	waitStatusIdx := -1
	if it.Status == "waiting" && strings.TrimSpace(it.WaitingOn) != "" {
		for i := len(raw) - 1; i >= 0; i-- {
			if raw[i].Kind == "status" {
				if raw[i].Body.To == "waiting" {
					waitStatusIdx = i
				}
				break
			}
		}
	}

	// Pair historical asks with the next owner reply so answered asks fold to "Answered <question>"
	// and owner replies quote the question they answered (matching Orca's bot-item-question-answers.ts).
	askAnswers := map[int]string{}
	replyQuotes := map[int]string{}
	lastOpenAskIdx := -1
	var lastOpenAskQuestions []Question
	for i, e := range raw {
		if len(e.Body.Asks) > 0 {
			lastOpenAskIdx = i
			lastOpenAskQuestions = e.Body.Asks
			continue
		}
		if lastOpenAskIdx >= 0 && e.Actor.Kind == "owner" && (e.Kind == "commented" || e.Kind == "comment") {
			if e.Body.Plain {
				continue
			}
			if len(e.Body.Answers) > 0 {
				askAnswers[lastOpenAskIdx] = orcarpc.PlainBotMentions(e.Body.Text)
				continue
			}
			ans := strings.TrimSpace(e.Body.Text)
			if e.Body.Answer != nil && strings.TrimSpace(e.Body.Answer.Option) != "" {
				if ans == "" {
					ans = strings.TrimSpace(e.Body.Answer.Option)
				}
				askSlot := e.Body.Answer.Ask
				if askSlot >= 0 && askSlot < len(lastOpenAskQuestions) {
					replyQuotes[i] = firstPlainQuestionLine(lastOpenAskQuestions[askSlot].Text)
				}
			}
			if replyQuotes[i] == "" && len(lastOpenAskQuestions) > 0 {
				replyQuotes[i] = firstPlainQuestionLine(lastOpenAskQuestions[0].Text)
			}
			if ans != "" && askAnswers[lastOpenAskIdx] == "" {
				askAnswers[lastOpenAskIdx] = orcarpc.PlainBotMentions(ans)
			}
			lastOpenAskIdx = -1
			lastOpenAskQuestions = nil
		}
	}

	entries = make([]timelineEntry, 0, len(raw))
	for i, ev := range raw {
		if isRedundantPairedStatus(it, raw, i, waitStatusIdx) {
			continue
		}
		isLive := i == liveAskIdx
		if isLive {
			hasInlineLiveAsk = true
		}
		entry := v.buildSingleTimelineEntry(it, i, ev, isLive, askAnswers[i], replyQuotes[i])
		entries = append(entries, entry)
	}

	// Mark the latest bot/agent comment so it shows whole without clamping (Orca's latestBotCommentKey).
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].isCard && entries[i].actorKind != "owner" && !entries[i].isAnsweredAsk {
			entries[i].isLatestBot = true
			break
		}
	}
	return entries, hasInlineLiveAsk
}

func (v *view) buildSingleTimelineEntry(it Item, index int, e ItemEvent, isLiveAsk bool, pairedAnswer, replyQuote string) timelineEntry {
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
	entryKey := e.ID
	if entryKey == 0 {
		entryKey = int64(index + 1)
	}

	isComment := isLiveAsk || e.Kind == "commented" || e.Kind == "comment" || len(e.Body.Asks) > 0 ||
		(strings.TrimSpace(e.Body.Text) != "" && e.Kind != "status" && e.Kind != "closed" && e.Kind != "reassigned")
	if isComment {
		var parts []string
		if strings.TrimSpace(e.Body.Text) != "" {
			parts = append(parts, strings.TrimSpace(e.Body.Text))
		}
		if strings.TrimSpace(e.Body.Note) != "" && strings.TrimSpace(e.Body.Note) != strings.TrimSpace(e.Body.Text) {
			parts = append(parts, strings.TrimSpace(e.Body.Note))
		}
		// If owner answered via quick-reply without extra prose, render the chosen option cleanly as the reply text.
		if len(parts) == 0 && e.Body.Answer != nil && strings.TrimSpace(e.Body.Answer.Option) != "" {
			parts = append(parts, strings.TrimSpace(e.Body.Answer.Option))
		}
		// Only append static question lines on historical asks (live asks render interactive quick-reply rows!).
		if !isLiveAsk {
			for _, ask := range e.Body.Asks {
				if strings.TrimSpace(ask.Text) != "" {
					qLine := "**" + strings.TrimSpace(ask.Text) + "**"
					if pairedAnswer != "" && len(e.Body.Asks) == 1 {
						qLine += " → " + pairedAnswer
					}
					parts = append(parts, qLine)
				}
			}
		}

		isAnsweredAsk := !isLiveAsk && len(e.Body.Asks) > 0
		foldedQ := ""
		if isAnsweredAsk {
			if len(e.Body.Asks) == 1 {
				foldedQ = firstPlainQuestionLine(e.Body.Asks[0].Text)
			} else {
				foldedQ = fmt.Sprintf("%d questions", len(e.Body.Asks))
			}
		}

		footnote := ""
		if !isLiveAsk && replyQuote == "" {
			if e.Body.StatusTo != "" && e.Actor.Kind != "owner" {
				footnote = "Moved to " + itemStatusLabel(e.Body.StatusTo)
			} else if e.Body.To != "" && e.Kind == "status" && e.Body.To != "needs_you" {
				footnote = "Moved to " + itemStatusLabel(e.Body.To)
			}
		}
		body := orcarpc.PlainBotMentions(strings.Join(parts, "\n\n"))
		return timelineEntry{
			key:            entryKey,
			index:          index,
			isCard:         true,
			isLiveAsk:      isLiveAsk,
			isAnsweredAsk:  isAnsweredAsk,
			actorKind:      e.Actor.Kind,
			actorBotID:     e.Actor.BotID,
			actorName:      who,
			timeLabel:      ts,
			bodyMD:         body,
			foldedQuestion: foldedQ,
			foldedAnswer:   orcarpc.PlainItemLinks(pairedAnswer),
			replyQuote:     replyQuote,
			files:          slices.Clone(e.Body.Files),
			images:         slices.Clone(e.Body.Images),
			footnote:       footnote,
			eventKind:      e.Kind,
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
		if n := strings.TrimSpace(e.Body.Note); n != "" {
			line += " — " + n
		}
	case "reassigned":
		target := v.botNameOrFallback(e.Body.To)
		line = fmt.Sprintf("%s reassigned to %s", who, target)
	case "linked":
		refLabel := v.resolveLinkedRefLabel(it, e.Body.Kind, e.Body.Ref)
		if e.Body.Kind == "dispatch" {
			line = fmt.Sprintf("%s · Worker started: %s", who, refLabel)
		} else {
			line = fmt.Sprintf("%s linked %s", who, refLabel)
		}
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
		key:        entryKey,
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

func (v *view) itemTimeline(item func() Item, number int, activity func() itemActivity, focusOther *func()) {
	p := v.p
	type projectedTimeline struct {
		entries          []timelineEntry
		hasInlineLiveAsk bool
	}
	projected := rx.DeriveDeep(func() projectedTimeline {
		entries, inlineAsk := v.buildTimelineEntries(item(), activity().events)
		return projectedTimeline{entries: entries, hasInlineLiveAsk: inlineAsk}
	})
	entries := rx.DeriveDeep(func() []timelineEntry { return projected.Get().entries })

	hasAnyTimelineContent := func() bool {
		it := item()
		if len(entries.Get()) > 0 {
			return true
		}
		if it.Status == "waiting" && strings.TrimSpace(it.WaitingOn) != "" {
			return true
		}
		return it.Status == "needs_you" && len(it.Questions) > 0
	}

	ui.Show(rx.Not(hasAnyTimelineContent), func() {
		ui.Text("No comments yet.").Style(v.small(p.TextMuted))
	}, func() {
		ui.Column().Style(fill, style.Gap(12)).Children(func() {
			ui.For(entries, func(e timelineEntry) int64 { return e.key }, func(e timelineEntry) {
				if e.isCard {
					v.renderTimelineCommentCard(item, number, e, focusOther)
				} else {
					v.renderTimelineEventRow(e)
				}
			})

			// Calm Waiting-on card at the end of Activity while the item is Waiting (Orca's BotItemWaitCard).
			ui.Show(func() bool {
				it := item()
				return it.Status == "waiting" && strings.TrimSpace(it.WaitingOn) != ""
			}, func() {
				v.renderTimelineWaitCard(item)
			})

			// Fallback inline Needs-you card at the bottom of Activity if the ask event wasn't in the loaded page.
			ui.Show(func() bool {
				it := item()
				return it.Status == "needs_you" && len(it.Questions) > 0 && !projected.Get().hasInlineLiveAsk
			}, func() {
				v.itemStandaloneQuestionCard(item, number, focusOther)
			})

			ui.Show(func() bool { return activity().more }, func() {
				v.panelNote("Showing the first 100 events.")
			})
		})
	})
}

func (v *view) renderTimelineWaitCard(item func() Item) {
	p := v.p
	ui.Column().Style(
		fill,
		style.Padding(10, 12),
		style.Gap(5),
		style.Radius(theme.RadiusMD),
		style.Background(p.BgSurface),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
			v.renderTimelineActorAvatar("bot", v.botID, 18)
			ui.Text(func() string { return v.bot().Name }).Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextPrimary), oneLine)
			v.renderItemStatusIcon("waiting", false)
			ui.Text("Waiting on").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
		})
		ui.DynamicOn(func() string { return orcarpc.PlainBotMentions(strings.TrimSpace(item().WaitingOn)) }, func(md string) {
			if md != "" {
				v.itemText(md)
			}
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

func (v *view) renderTimelineCommentFiles(files []string) {
	if len(files) == 0 {
		return
	}
	p := v.p
	ui.Row().Style(fill, style.Gap(5), style.Wrap(true), style.Align(style.Center)).Children(func() {
		for _, rawPath := range files {
			fPath := strings.TrimSpace(rawPath)
			if fPath == "" {
				continue
			}
			base := filepath.Base(fPath)
			ui.ButtonBase().Key("comment-file-"+fPath).Label(base).Tooltip(fPath).
				Style(
					style.Height(22),
					style.Padding(0, 7),
					style.Radius(theme.RadiusSM),
					style.Background(p.FillTertiary),
					style.BorderWidth(1),
					style.BorderColor(p.BorderSubtle),
					style.Cursor(style.CursorPointer),
					v.hoverFill(),
				).
				OnClick(func() {
					if strings.HasPrefix(fPath, "http://") || strings.HasPrefix(fPath, "https://") {
						if v.cb.OpenURL != nil {
							v.cb.OpenURL(fPath)
						}
					} else if v.cb.RevealFolder != nil {
						v.cb.RevealFolder(fPath)
					}
				}).
				Children(func() {
					ui.Row().Style(style.Gap(4), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.File).Style(square(11), style.TextColor(p.TextSecondary))
						ui.Text(base).Style(style.FontSize(theme.FontXS), medium, style.MaxWidth(190), oneLine, style.TextColor(p.TextPrimary))
					})
				})
		}
	})
}

func (v *view) renderTimelineCommentCard(item func() Item, number int, e timelineEntry, focusOther *func()) {
	p, d := v.p, &v.s.Panel
	unfolded := v.read(func() bool { return d.commentOpen != nil && d.commentOpen[e.key] })
	toggleOpen := func() {
		v.change(func() {
			if d.commentOpen == nil {
				d.commentOpen = map[int64]bool{}
			}
			d.commentOpen[e.key] = !d.commentOpen[e.key]
		})
	}

	cardBg := p.BgSurfaceAlt
	if e.isAnsweredAsk {
		cardBg = p.FillQuaternary
	}

	ui.Column().Style(
		fill,
		style.Padding(13, 14),
		style.Gap(7),
		style.Radius(12),
		style.Background(cardBg),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
			v.renderTimelineActorAvatar(e.actorKind, e.actorBotID, 20)
			ui.Text(e.actorName).Style(style.FontSize(theme.FontSM), semibold, style.TextColor(p.TextPrimary), oneLine, style.MinWidth(0), style.Shrink(1)).Tooltip(e.actorName)
			if e.isLiveAsk {
				v.renderNeedsYouTag()
			}
			ui.Box().Style(style.Grow(1))
			if e.timeLabel != "" {
				ui.Text(e.timeLabel).Style(style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.NoShrink(true))
			}
		})

		if e.replyQuote != "" {
			ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Icon(svgReplyQuote).Style(square(11), style.TextColor(p.TextMuted))
				ui.Text(e.replyQuote).Style(grow, style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine)
			})
		}

		if e.isAnsweredAsk {
			ui.ButtonBase().Key(fmt.Sprintf("toggle-answered-ask-%d", e.key)).
				Label(func() string {
					if unfolded() {
						return "Fold answered question"
					}
					return "Answered " + e.foldedQuestion
				}).
				Tooltip(choose(e.foldedAnswer != "", e.foldedQuestion+": "+e.foldedAnswer, e.foldedQuestion)).
				Style(fill, style.Padding(2, 0), style.Justify(style.Start), style.Cursor(style.CursorPointer)).
				OnClick(toggleOpen).
				Children(func() {
					ui.Row().Style(fill, style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Icon(chevron(unfolded)).Style(square(11), style.TextColor(p.TextMuted))
						ui.Text("Answered").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.NoShrink(true))
						ui.Text(e.foldedQuestion).Style(grow, style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary), oneLine)
					})
				})
			ui.Show(unfolded, func() {
				ui.Column().Style(fill, style.Gap(6), style.PaddingTop(2)).Children(func() {
					if e.bodyMD != "" {
						v.itemText(e.bodyMD)
					}
					v.renderTimelineCommentFiles(e.files)
					v.itemPictures(e.images)
				})
			})
			return
		}

		if e.bodyMD != "" {
			canClamp := !e.isLiveAsk && !e.isLatestBot
			if !canClamp {
				v.itemText(e.bodyMD)
			} else {
				_, needsClamp := clampCommentText(e.bodyMD, false)
				if !needsClamp {
					v.itemText(e.bodyMD)
				} else {
					ui.DynamicOn(func() string {
						shown, _ := clampCommentText(e.bodyMD, unfolded())
						return shown
					}, func(md string) {
						if md != "" {
							v.itemText(md)
						}
					})
					ui.ButtonBase().Key(fmt.Sprintf("toggle-comment-%d", e.key)).
						Label(func() string { return choose(unfolded(), "Show less", "Show more") }).
						Style(style.Padding(1, 0), style.Cursor(style.CursorPointer)).
						OnClick(toggleOpen).
						Children(func() {
							ui.Text(func() string { return choose(unfolded(), "Show less", "Show more") }).
								Style(style.FontSize(theme.FontXS), medium, style.TextColor(p.TextMuted))
						})
				}
			}
		}

		v.renderTimelineCommentFiles(e.files)
		v.itemPictures(e.images)

		if e.isLiveAsk {
			v.questionsWithOtherFocus(item, number, focusOther)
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
			case e.eventKind == "linked" && strings.Contains(e.lineText, "Worker started:"):
				ui.Icon(icons.Play).Style(square(10), style.TextColor(p.TextMuted))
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

func (v *view) itemStepper(number int, step func(int)) {
	position := rx.DeriveDeep(func() [2]int {
		v.s.Rev.Track()
		return v.s.Panel.walk.position(number)
	})
	ui.Show(func() bool {
		pos := position.Get()
		return pos[0] > 0
	}, func() {
		row := ui.Row().Style(grow, style.MinWidth(0), style.Gap(2), style.Align(style.Center), style.Justify(style.End))
		size := row.Size()
		w := v.s.Panel.walk
		pending := func() bool { return v.walkPending(w) }
		slow := ui.NewSignal(false)
		ctx := ui.Current()
		var cancel func()
		ui.Watch(pending, func(loading, _ bool) {
			if loading {
				cancel = ctx.After(400*time.Millisecond, func() {
					slow.Set(true)
					ctx.Announce("Loading item…")
				})
			} else if cancel != nil {
				cancel()
				cancel = nil
				slow.Set(false)
			}
		})
		ui.OnCleanup(func() {
			if cancel != nil {
				cancel()
			}
		})
		counter := func() string {
			pos := position.Get()
			return fmt.Sprintf("%d / %d", pos[0], pos[1])
		}
		fits := func() bool { return size.Get().Width >= 74+float32(len(counter()))*7 }
		row.Children(func() {
			ui.Show(fits, func() {
				ui.Show(slow.Get, func() {
					uikit.Spinner(14, v.p.TextMuted)
				}, func() {
					ui.Text(counter).Style(oneLine, style.FontSize(theme.FontXS), style.FontFeatures("tnum"), style.TextColor(v.p.TextSecondary))
				})
			})
			keys := v.itemKeys()
			arrow := func(delta int, icon *ui.SVG, key, title string, chord ui.KeyShortcut) {
				disabled := func() bool {
					pos := position.Get()
					return pending() || pos[0]+delta < 1 || pos[0]+delta > pos[1]
				}
				button := uikit.ActionIcon(icon, v.p, uikit.ActionIconProps{
					BoxSize: 28, GlyphSize: 16, Title: title, Disabled: disabled,
				}).Key(key).Tooltip(func() string {
					label := title
					if !fits() {
						pos := position.Get()
						label += fmt.Sprintf(" · %d of %d", pos[0], pos[1])
					}
					return itemKeyTip(label, chord)
				}).OnClick(func() {
					step(delta)
					if v.s.Panel.item != number {
						w.focus = key
					}
				})
				if w.focus == key {
					w.focus = ""
					if !ui.Untrack(disabled) {
						ui.Current().After(0, func() { button.Focus() })
					}
				}
			}
			arrow(-1, icons.ChevronUp, "item-prev", "Previous item", keys[ItemPrevious])
			ui.Show(func() bool { return slow.Get() && !fits() }, func() {
				ui.Row().Label("Loading next item").Style(square(28), centered).Children(func() { uikit.Spinner(16, v.p.TextMuted) })
			}, func() {
				arrow(1, icons.ChevronDown, "item-next", "Next item", keys[ItemNext])
			})
			ui.Show(func() bool { return size.Get().Width > 90 }, func() {
				ui.Box().Style(style.MarginLeft(6), style.Width(1), style.Height(16), style.Background(v.p.BorderSubtle))
			})
		})
	}, func() {
		ui.Box().Style(grow)
	})
}

func (v *view) itemCommentDock(item func() Item, number int, closePicker *func(), onRevealLatest func(), step func(int), pane ui.Reader[ui.Size]) {
	s, d, p := v.s, &v.s.Panel, v.p
	key := fmt.Sprintf("item-%s-%d", v.botID, number)
	draft := v.read(func() string { return s.Drafts[key] })
	busy := v.busy(key)
	scope := func() itemFileScope { return itemFileScope{machine: v.bot().MachineID, key: key} }
	files := v.read(func() *itemFileDraft { return s.itemFiles[scope()] })
	unready := func() bool { return busy() || v.itemOffline() || (files() == nil && strings.TrimSpace(draft()) == "") }
	reply := func() {
		if !unready() {
			text := draft()
			if picks := s.picks[key]; picks != nil {
				picks.Sync(text, -1)
				text = uikit.LinkMentions(text, picks.List())
			}
			var attached []ItemAttachment
			if f := files(); f != nil {
				attached = f.files
			}
			if v.replyToDecision(item(), text, attached) {
				return
			}
			if len(attached) > 0 {
				v.cb.OnItemFiles(v.bot(), item(), key, text, attached)
			} else if v.cb.OnItemChange != nil {
				v.cb.OnItemChange(v.bot(), item(), key, text)
			}
			if onRevealLatest != nil {
				onRevealLatest()
			}
		}
	}

	replyingQuestion := v.read(func() string {
		if d.hideReplyMark != nil && d.hideReplyMark[number] {
			return ""
		}
		it := item()
		if it.Status != "needs_you" || len(it.Questions) == 0 {
			return ""
		}
		index := v.openDecision(it)
		if index < 0 {
			return ""
		}
		return firstPlainQuestionLine(it.Questions[index].Text)
	})

	placeholder := v.read(func() string {
		it := item()
		if it.Status == "needs_you" && len(it.Questions) > 0 && (d.hideReplyMark == nil || !d.hideReplyMark[number]) {
			index := v.openDecision(it)
			if index < 0 {
				return "All questions reviewed"
			}
			if len(it.Questions[index].Options) > 0 {
				return "Reply or pick an option…"
			}
			return "Reply to " + v.bot().Name + "…"
		}
		return "Add a comment…"
	})

	narrow := func() bool { return pane.Get().Width < 288 }
	dock := ui.Column().Style(fill, style.Padding(8, 16, 12, 16), style.When(narrow, style.PaddingX(12)), style.NoShrink(true))
	dock.Children(func() {
		ui.Column().Style(
			fill,
			style.Padding(10, 11),
			style.When(narrow, style.Padding(8)),
			style.Gap(6),
			style.Radius(14),
			style.Background(p.ChatComposer),
			style.BorderWidth(1),
			style.BorderColor(p.ChatComposerBorder),
		).Children(func() {
			// Orca's BotItemReplyingTo mark: names the waiting question, clicks to reveal it, × dismisses.
			ui.Show(func() bool { return replyingQuestion() != "" }, func() {
				ui.Row().Style(
					fill,
					style.Height(23),
					style.Padding(0, 2, 0, 9),
					style.Gap(4),
					style.Align(style.Center),
					style.Radius(theme.RadiusSM),
					style.Background(p.FillTertiary),
				).Children(func() {
					ui.ButtonBase().Key("item-replying-to-reveal").
						Label(func() string { return "Replying to: " + replyingQuestion() }).
						Tooltip("Show question").
						Style(grow, style.Cursor(style.CursorPointer)).
						OnClick(func() {
							if onRevealLatest != nil {
								onRevealLatest()
							}
						}).
						Children(func() {
							ui.Row().Style(fill, style.Gap(6), style.Align(style.Center)).Children(func() {
								ui.Box().Style(square(6), style.Radius(3), style.Background(p.Warning))
								ui.Text("Replying to:").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.NoShrink(true))
								ui.Text(replyingQuestion).Style(grow, style.FontSize(theme.FontXS), medium, style.TextColor(p.TextPrimary), oneLine)
							})
						})
					ui.ButtonBase().Key("item-replying-to-hide").Label("Hide replying to").Tooltip("Hide").
						Style(square(20), centered, style.Radius(theme.RadiusXS), style.Cursor(style.CursorPointer), v.hoverFill()).
						OnClick(func() {
							v.change(func() {
								if d.hideReplyMark == nil {
									d.hideReplyMark = map[int]bool{}
								}
								d.hideReplyMark[number] = true
							})
						}).
						Children(func() { ui.Icon(icons.Close).Style(square(10), style.TextColor(p.TextMuted)) })
				})
			})

			var field *ui.TextAreaElement
			if v.cb.OnItemFiles != nil {
				ui.DynamicOn(files, func(d *itemFileDraft) {
					if d != nil {
						ui.ScrollView().Style(fill, style.PaddingRight(8), style.MaxHeight(func() float32 {
							return max(22, min(128, pane.Get().Height*0.14))
						})).Children(func() {
							v.itemFileChips(key, d.files, func() { field.Focus() })
						})
					}
				})
			}

			// Move the same editor above the tools when it wraps. Keep it there until
			// cleared, so gaining the tools' width doesn't make it jump back inline.
			grown := ui.NewSignal(false)
			stacked := func() bool {
				return pane.Get().Width < 520 || grown.Get() || strings.Contains(draft(), "\n")
			}
			ui.Row().Style(fill, style.Wrap(true), style.Gap(2), style.Align(style.Center)).Children(func() {
				if v.cb.PickItemFiles != nil && v.cb.OnItemFiles != nil {
					uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{
						Title: "Attach files", Tooltip: "Attach files", BoxSize: 26, GlyphSize: 16,
						Disabled: func() bool { return files().full() },
					}).Key(key + "-attach").OnClick(func() {
						target := scope()
						v.cb.PickItemFiles(v.bot(), func(picked []ItemAttachment) {
							if b := s.byID(v.botID); b != nil && b.MachineID == target.machine {
								s.addItemFiles(target, picked)
							}
						})
					})
				}
				slot := ui.Column().Style(style.MinWidth(0), style.Grow(2), style.Basis(0),
					style.When(stacked, style.Order(-1), style.Basis(style.Percent(100))))
				slot.Children(func() {
					field = v.itemReplyWithOpts(key, draft, placeholder, uikit.FieldBorderless, func() { v.change(reply) }, closePicker)
					field.Lines(1, 6).Style(style.LineHeight(20/theme.FontBase), style.Padding(6, 4),
						style.When(stacked, style.PaddingX(0)),
						style.MaxHeight(func() float32 { return max(32, min(132, pane.Get().Height/4)) }))
				})
				size := field.Size()
				ui.Watch(func() [2]bool {
					return [2]bool{draft() == "", size.Get().Height > 40}
				}, func(state, _ [2]bool) {
					empty, tall := state[0], state[1]
					if empty || tall {
						grown.Set(!empty)
					}
				})
				if d.walk != nil && d.walk.focus == "editor" {
					d.walk.focus = ""
					ui.Current().After(0, func() { v.answerInBox("") })
				}
				if v.cb.OnItemFiles != nil {
					v.itemFileTransfers(dock, field, scope)
				}
				v.itemStepper(number, step)
				uikit.ActionIcon(icons.ArrowUp, p, uikit.ActionIconProps{
					Variant:   uikit.IconFilled,
					BoxSize:   30,
					GlyphSize: 16,
					Title:     "Reply",
					Tooltip:   "Send comment (Enter)",
					Disabled:  unready,
				}).Key(key + "-comment").Style(style.Radius(theme.RadiusPill)).OnClick(func() { v.change(reply) })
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
