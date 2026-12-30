package bots

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// botRow is what the list shows of a bot and its chats.
type botRow struct {
	botPreview
	line, host         string
	at                 int64
	standing           standing
	current            bool
	foldable, expanded bool
	searching          bool
	showOlder          bool
	chats, older       []chatRow
}

// chatRow is what a list shows of a chat.
type chatRow struct {
	id, label, answer                         string
	at                                        int64
	home, needsReply, running, unseen, active bool
}

func newChatRow(b Bot, ch Chat, active bool) chatRow {
	return chatRow{
		id: ch.ID, label: chatLabel(b, ch), answer: strings.TrimSpace(ch.LastAnswer), at: ch.UpdatedAt,
		home: ch.Home, needsReply: ch.NeedsReply, running: ch.Status == "running", unseen: ch.Unseen, active: active,
	}
}

// showsChat tells whether the selected bot's page shows ch.
func (s *State) showsChat(ch Chat) bool {
	return s.Editing == "" && s.Tab == TabChat && (s.ChatID == ch.ID || s.ChatID == "" && ch.Home)
}

func (v *view) botRows(active bool) []botRow {
	s, query := v.s, v.s.query()
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	var rows []botRow
	for _, entry := range s.sidebarEntries(v.cb, active) {
		b, chats := entry.bot, entry.chats
		match := strings.Contains(strings.ToLower(b.Name+" "+b.Agent+" "+b.Specialty+" "+b.MachineName), query)
		if !match && !slices.ContainsFunc(chats, func(ch Chat) bool { return !ch.Closed && chatMatches(b, ch, query) }) {
			continue
		}
		var host string
		if b.MachineID != "" {
			host = b.MachineName
			if host == "" {
				host = "Remote"
			}
		}
		row := botRow{
			botPreview: entry.preview(), host: host,
			current:   active && s.Page == "" && s.GroupID == "" && b.ID == s.SelectedID,
			foldable:  b.foldable(),
			searching: query != "", showOlder: s.ShowOlder[b.ID],
		}
		row.expanded = row.foldable && (row.searching || !s.Collapsed[b.ID])
		if row.expanded {
			row.line, row.at, row.standing = botActivity(b, chats)
		} else {
			row.line, row.at, row.standing = s.sidebarActivity(entry)
		}
		if row.expanded {
			for _, ch := range homeFirst(chats) {
				if !ch.listed() || !match && !chatMatches(b, ch, query) {
					continue
				}
				shown := row.current && s.showsChat(ch)
				if query == "" && !ch.Home && !ch.Unseen && !ch.NeedsReply && !shown && ch.Status == "idle" && ch.UpdatedAt > 0 && ch.UpdatedAt < cutoff {
					row.older = append(row.older, newChatRow(b, ch, false))
					continue
				}
				row.chats = append(row.chats, newChatRow(b, ch, shown))
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// Keep the timestamp paired with the prompt, task or conversation shown on the second line.
func (s *State) sidebarActivity(entry sidebarEntry) (string, int64, standing) {
	b := entry.bot
	line, at, state := botActivity(b, entry.chats)
	if !b.foldable() || b.Paused {
		return line, at, state
	}
	if state == botAsking {
		for _, ch := range entry.chats {
			if !ch.Closed && ch.NeedsReply && (ch.Ask.Approval || strings.TrimSpace(ch.Ask.Text) != "") {
				return ch.Ask.line(), ch.UpdatedAt, botAsking
			}
		}
	}
	if entry.waiting > 0 && at == 0 {
		var title string
		var latest int64
		for _, it := range s.Detail(b.ID).Items {
			if it.Status != "needs_you" {
				continue
			}
			updated := max(it.LastActivityAt, it.UpdatedAt)
			if text := strings.TrimSpace(it.Title); text != "" && (title == "" || updated > latest) {
				title, latest = text, updated
			}
		}
		if title != "" {
			return firstAnswerLine(title), latest, botAsking
		}
	}
	if state == botWorking {
		for _, ch := range entry.chats {
			if !ch.Closed && ch.Status == "running" && ch.UpdatedAt == at && ch.GroupID == "" {
				if ask := firstAnswerLine(strings.TrimSpace(ch.LastAsk)); ask != "" {
					return ask, at, state
				}
				if !ch.Home && ch.Title != "" && ch.Title != "New chat" && ch.Title != b.Name {
					return ch.Title, at, state
				}
			}
		}
	}
	return line, at, state
}

func (v *view) botRow(row func() botRow, ago clock, at func() arrangement) {
	id := ui.Untrack(row).id
	name := func() string { return row().name }
	card := v.sidebarCard(sidebarCard{
		key: "bot-card-" + id, buttonKey: "bot-row-" + id, name: name,
		pinned: func() bool { return row().pinned },
		host:   func() string { return row().host }, line: func() string { return row().line }, at: func() int64 { return row().at },
		current: func() bool { return row().current }, standing: func() standing { return row().standing },
		asks: func() string { return "Needs you" }, waiting: func() int { return row().waiting },
		picture: func() {
			v.botFace(func() face { return row().face }, sidebarPicture).Style(style.Radius(theme.RadiusMD), style.Overflow(style.Clip), style.NoShrink(true))
		},
		open:       func() { v.openBot(id) },
		controlled: func() bool { return row().foldable && !row().searching },
		controls:   func() []ui.Element { return v.botRowControls(row) },
	}, ago)
	v.previewCard(card, id, func() botPreview { return row().botPreview }, func() bool { return row().foldable && !row().expanded }, ui.Placement{Side: ui.SideRight, Offset: 4})
	v.movable(card, id, at, func(m *ui.Menu) {
		v.pinMenu(m, id)
		// A bot waiting to be imported or without a home has no files to export.
		if b := v.s.byID(id); v.cb.OnExport == nil || b == nil || !b.foldable() {
			return
		}
		m.Separator()
		m.Item("Export bot…").OnClick(func() {
			v.change(func() {
				if b := v.s.byID(id); b != nil {
					v.cb.OnExport(*b)
				}
			})
		})
	})
}

// botRowControls start a chat with a bot and fold its chats.
func (v *view) botRowControls(row func() botRow) []ui.Element {
	id := ui.Untrack(row).id
	expanded := func() bool { return row().expanded }
	add := uikit.ActionIcon(icons.Plus, v.p, uikit.ActionIconProps{
		TitleFunc: func() string { return "New chat with " + row().name }, Tooltip: "New chat",
		BoxSize: theme.ControlXS, GlyphSize: 14, Disabled: v.busy("new-chat"),
	})
	add.Key("new-chat-" + id).OnClick(func() { v.change(func() { v.newChat(row) }) })
	fold := uikit.ActionIcon(nil, v.p, uikit.ActionIconProps{
		Glyph:     chevron(expanded),
		TitleFunc: func() string { return choose(expanded(), "Collapse ", "Expand ") + row().name },
		BoxSize:   theme.ControlXS, GlyphSize: 14,
	})
	fold.Key("fold-" + id).OnClick(func() {
		v.change(func() {
			setFlag(&v.s.Collapsed, id, ui.Untrack(expanded))
			v.s.saveLayout(v.cb)
		})
	})
	return []ui.Element{add, fold}
}

// standingMark is a warning sign, with asks as its tooltip, while the owner is waited for, and a
// spinner at work.
func (v *view) standingMark[S ui.StringValue](at func() standing, asks S) {
	ui.DynamicOn(at, func(at standing) {
		switch at {
		case botAsking:
			ui.Icon(icons.ChatQuestion).Style(square(13), style.TextColor(v.p.Warning)).Tooltip(asks)
		case botWorking:
			uikit.Spinner(12, v.p.TextSecondary)
		}
	})
}

func (v *view) botChats(row func() botRow, ago clock) {
	id := ui.Untrack(row).id
	chatWorkers := func(chatID string) []Work {
		v.s.Rev.Track()
		var out []Work
		for _, w := range v.s.Detail(id).Work {
			if w.ChatID == chatID && (w.WorkerStatus == "running" || w.WorkerStatus == "idle" || w.WorkerStatus == "needs-you" || w.WorkerStatus == "working" || w.SessionID != "" && v.s.ChatID == w.SessionID) {
				out = append(out, w)
			}
		}
		return out
	}
	list := func(get func(botRow) []chatRow) {
		chats := ui.NewMemoFunc(func() []chatRow { return get(row()) }, slices.Equal)
		ui.ForStore(chats, func(ch chatRow) string { return ch.id }, func(ch *ui.Store[chatRow]) {
			chatID := ch.Peek().id
			v.chatRow(ch.Get, ago, false, func() { v.openChat(id, chatID, ch.Peek().home) }, v.deleteChat(id))
			workers := ui.NewMemoFunc(func() []Work { return chatWorkers(chatID) }, slices.Equal)
			ui.Show(func() bool { return len(workers.Get()) > 0 }, func() {
				ui.Column().Key("sidebar-workers-"+chatID).Style(fill, style.Padding(0, 0, 0, sidebarWorkerIndent), style.Gap(2)).Children(func() {
					ui.For(workers.Get, workKey, func(w Work) {
						v.sidebarWorkerRow(id, w)
					})
				})
			})
		})
	}
	ui.Column().Style(fill, style.Padding(2, 0, 6, sidebarChatIndent), style.Gap(4)).Children(func() {
		list(func(b botRow) []chatRow { return b.chats })
		ui.Show(func() bool { return len(row().older) > 0 }, func() {
			shown := func() bool { return row().showOlder }
			label := func() string {
				if shown() {
					return "Hide older"
				}
				return fmt.Sprintf("Show %d older", len(row().older))
			}
			v.sidebarLine(ui.ButtonBase().Label(label), nil).Children(func() {
				ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
					lineIcon(func() { ui.Icon(chevron(shown)).Style(square(12), style.TextColor(v.p.TextMuted)) })
					ui.Text(label).Style(grow, v.small(v.p.TextMuted), oneLine)
				})
			}).
				Key("older-" + id).OnClick(func() { v.change(func() { setFlag(&v.s.ShowOlder, id, !ui.Untrack(shown)) }) })
			ui.Show(shown, func() { list(func(b botRow) []chatRow { return b.older }) })
		})
	})
}

// deleteChat is the bot's chat rows' way to delete a chat, nil where chats cannot be deleted.
func (v *view) deleteChat(botID string) func(chatID string) {
	if v.cb.OnDeleteChat == nil {
		return nil
	}
	return func(chatID string) {
		if b := v.s.byID(botID); b != nil {
			v.cb.OnDeleteChat(*b, chatID)
		}
	}
}

// chatRow is a chat of a list. preview adds the first line of its last answer. del deletes the
// chat, from the menu its ··· button or a right click opens and after a confirmation under the row; the Home Chat is never
// offered, as that is where the bot's mail and connectors land.
func (v *view) chatRow(row func() chatRow, ago clock, preview bool, open func(), del func(chatID string)) {
	p := v.p
	id := ui.Untrack(row).id
	confirm := "delete-chat-" + id
	defer func() {
		if del == nil {
			return
		}
		ui.Show(v.read(func() bool { return v.s.Confirm == confirm }), func() {
			ui.Row().Key("confirm-"+id).Style(fill, style.Align(style.Center), style.Gap(4), style.Padding(0, 6)).Children(func() {
				ui.Text("Delete this chat?").Style(grow, v.small(p.TextSecondary), oneLine)
				v.action("keep-chat-"+id, "Cancel", nil, func() { v.s.Confirm = "" })
				uikit.Button("Delete", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM}).
					Key("delete-chat-" + id).OnClick(func() {
					v.change(func() {
						v.s.Confirm = ""
						del(id)
					})
				})
			})
		})
	}()
	label := func() string { return row().label }
	answered := func() bool { return preview && row().answer != "" }
	b := v.sidebarLine(ui.ButtonBase().Key("chat-"+ui.Untrack(row).id).Label(label), func() bool { return row().active }).
		OnClick(func() { v.change(open) })
	// The row's actions show while the pointer or the focus is on it, and for as
	// long as their menu is open.
	over, menuOpen := ui.NewSignal(false), ui.NewSignal(false)
	b.OnHover(over.Set)
	offered := func() bool { return !row().home && (over.Get() || b.Focused() || menuOpen.Get()) }
	if del != nil {
		b.ContextMenu(func(m *ui.Menu) {
			m.Item("Open").OnClick(func() { v.change(open) })
			if !row().home {
				m.Item("Delete chat…").OnClick(func() { v.change(func() { v.s.Confirm = confirm }) })
			}
		})
	}
	if preview {
		b.Style(style.When(answered, style.Height(46), style.Direction(style.Vertical), style.Align(style.Start), style.Gap(theme.Space1)))
	}
	b.Children(func() {
		ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
			lineIcon(func() { v.chatMark(row) })
			ui.Text(label).Style(grow, v.small(p.TextPrimary), oneLine, style.When(func() bool { return row().active || row().unseen }, semibold))
			ui.Show(func() bool { return row().unseen }, func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.TextPrimary)).Tooltip("Unread")
			})
			// The actions take the time's place, so the title keeps its width.
			timeSpot(func() {
				ui.Row().Style(style.Opacity(func() float32 {
					if del != nil && offered() {
						return 0
					}
					return 1
				})).Children(func() { v.age(ago, func() int64 { return row().at }) })
				if del == nil {
					return
				}
				ui.Show(offered, func() {
					lit := style.Background(p.FillSecondary)
					menu := ui.MenuBase(menuOpen)
					menu.Trigger.Key("chat-actions-"+id).Label(func() string { return "Chat actions for " + row().label }).Tooltip("Chat actions").
						Style(style.Position(style.Absolute), style.Right(-3), style.Top(style.Percent(50)), style.Translate(0, -10),
							square(20), style.NoShrink(true), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Justify(style.Center),
							style.Cursor(style.CursorPointer), style.Hover(lit), style.When(menuOpen.Get, lit)).
						Children(func() { ui.Icon(icons.MoreHorizontal).Style(square(14), style.TextColor(p.TextSecondary)) })
					menu.Popup(func(panel ui.Element) {
						uikit.StyleMenuPopup(panel, 0, p)
						uikit.MenuRow(menu, icons.ExternalLink, "Open", "", false, nil, p).OnClick(func() { v.change(open) })
						uikit.MenuRow(menu, icons.Trash, "Delete chat", "", true, nil, p).OnClick(func() { v.change(func() { v.s.Confirm = confirm }) })
					})
				})
			})
		})
		if preview {
			ui.Show(answered, func() {
				ui.Text(func() string { return firstAnswerLine(row().answer) }).Style(style.Padding(0, 0, 0, 19), fill, oneLine, v.small(p.TextMuted))
			})
		}
	})
}

// chatMark is a chat's state, or its kind while it has none.
func (v *view) chatMark(row func() chatRow) {
	const (
		plain = iota
		home
		running
		asking
	)
	p := v.p
	ui.DynamicOn(func() int {
		switch ch := row(); {
		case ch.needsReply:
			return asking
		case ch.running:
			return running
		case ch.home:
			return home
		}
		return plain
	}, func(mark int) {
		switch mark {
		case asking:
			ui.Icon(icons.ChatQuestion).Style(style.Width(13), style.Height(13), style.TextColor(p.Warning)).Tooltip("Needs you")
		case running:
			uikit.Spinner(13, p.TextSecondary)
		case home:
			ui.Icon(icons.House).Style(square(13), style.TextColor(p.TextMuted))
		default:
			ui.Icon(icons.MessageSquare).Style(square(13), style.TextColor(p.TextMuted))
		}
	})
}

func (v *view) sidebarWorkerRow(botID string, w Work) {
	p := v.p
	title := strings.TrimSpace(w.Title)
	if title == "" {
		title = strings.TrimSpace(w.TaskID)
	}
	if title == "" {
		title = w.DispatchID
	}
	targetSession := w.SessionID
	if targetSession == "" {
		targetSession = w.ChatID
	}
	isSelected := func() bool {
		v.s.Rev.Track()
		return w.SessionID != "" && v.s.SelectedID == botID && v.s.Tab == TabChat && v.s.ChatID == w.SessionID
	}
	v.sidebarLine(ui.ButtonBase().Key("sidebar-worker-"+w.DispatchID).Label(title), isSelected).
		OnClick(func() {
			if targetSession != "" {
				v.change(func() {
					isHome := false
					if b := v.s.byID(botID); b != nil && targetSession == b.ChatSessionID {
						isHome = true
					}
					v.openChat(botID, targetSession, isHome)
				})
			}
		}).
		Children(func() {
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
				lineIcon(func() {
					switch w.WorkerStatus {
					case "needs-you":
						ui.Icon(icons.ChatQuestion).Style(square(sidebarLineIcon), style.TextColor(p.Warning)).Tooltip("Needs you")
					case "running", "working":
						uikit.Spinner(sidebarLineIcon, p.TextSecondary)
					case "idle":
						ui.Icon(icons.Layers).Style(square(sidebarLineIcon), style.TextColor(p.TextMuted)).Tooltip("Idle")
					default:
						ui.Icon(icons.Layers).Style(square(sidebarLineIcon), style.TextColor(p.TextMuted))
					}
				})
				ui.Text(title).Style(grow, v.small(p.TextSecondary), oneLine, style.When(isSelected, semibold, style.TextColor(p.TextPrimary)))
			})
		})
}
