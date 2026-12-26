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
	id, name, line, host string
	face                 face
	at                   int64
	waiting              int // on the owner
	standing             standing
	current              bool
	foldable, expanded   bool
	searching            bool
	showOlder            bool
	chats, older         []chatRow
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
		asking := 0
		for _, ch := range chats {
			if !ch.Closed && ch.NeedsReply {
				asking++
			}
		}
		row := botRow{
			id: b.ID, name: b.Name, host: host, face: faceOf(b), waiting: s.NeedsYou(b.ID) + s.PendingTools(b.ID) + asking,
			current:   active && s.Page == "" && s.GroupID == "" && b.ID == s.SelectedID,
			foldable:  b.foldable(),
			searching: query != "", showOlder: s.ShowOlder[b.ID],
		}
		row.line, row.at, row.standing = botActivity(b, chats)
		row.expanded = row.foldable && (row.searching || !s.Collapsed[b.ID])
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

func (v *view) botRow(row func() botRow, ago clock, visible func() []string) {
	p, id := v.p, ui.Untrack(row).id
	name := func() string { return row().name }
	active := style.Background(p.BgActive)
	card := ui.Row().Key("bot-card-"+id).Style(fill, style.Align(style.Center), style.Radius(theme.RadiusMD), style.Padding(0, 4, 0, 0), v.hoverFill(),
		style.When(func() bool { return row().current }, active, style.Hover(active)))
	// A bot moves by its menu, or by dragging its row onto another to land just before that one.
	over := ui.NewSignal(false)
	card.ContextMenu(func(m *ui.Menu) { v.botRowMenu(m, id, visible()) }).
		Drag(botRowDrag{ID: id}).
		OnDragOver(func(drag botRowDrag, in bool) { over.Set(in && drag.ID != id) }).
		OnDrop(func(drag botRowDrag, _ ui.Point) {
			over.Set(false)
			v.change(func() {
				if v.s.query() == "" && v.s.moveBotBefore(drag.ID, id, visible()) {
					v.s.saveLayout(v.cb)
				}
			})
		}).
		Style(style.When(over, style.BorderWidth(1), style.BorderColor(p.Accent)))
	card.Children(func() {
		ui.ButtonBase().Key("bot-row-"+id).Label(name).Style(grow, style.Padding(6, 4, 6, 8), style.Cursor(style.CursorPointer)).
			OnClick(func() { v.change(func() { v.openBot(id) }) }).
			Children(func() {
				ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
					v.botFace(func() face { return row().face }, 32).Style(style.Radius(theme.RadiusSM))
					ui.Column().Style(grow, style.Gap(2)).Children(func() {
						ui.Row().Style(fill, style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Text(name).Style(grow, oneLine, style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary))
							v.age(ago, func() int64 { return row().at })
						})
						ui.Row().Style(fill, style.Align(style.Center), style.Gap(4)).Children(func() {
							ui.Show(func() bool { return row().host != "" }, func() {
								ui.Row().Style(style.Align(style.Center), style.Gap(3), style.NoShrink(true)).Children(func() {
									ui.Icon(icons.Server).Style(square(11), style.TextColor(p.TextMuted))
									ui.Text(func() string { return row().host }).Style(v.small(p.TextMuted), style.NoShrink(true))
								})
							})
							ui.Text(func() string { return row().line }).Style(v.small(p.TextMuted), oneLine, grow, style.MinWidth(0),
								style.When(func() bool { return row().standing == botAsking }, style.TextColor(p.Warning)))
						})
					})
				})
			})
		waiting := func() int { return row().waiting }
		ui.Show(func() bool { return waiting() > 0 }, func() {
			uikit.Tag(countText(waiting), p, uikit.TagProps{Tone: uikit.ToneWarning, Round: true, Tabular: true})
		}, func() {
			v.standingMark(func() standing { return row().standing }, "Needs you")
		})
		ui.Show(func() bool { return row().foldable && !row().searching }, func() {
			expanded := func() bool { return row().expanded }
			uikit.ActionIcon(icons.ChevronRight, p, uikit.ActionIconProps{
				Glyph:     chevron(expanded),
				TitleFunc: func() string { return choose(expanded(), "Collapse ", "Expand ") + name() },
				BoxSize:   22, GlyphSize: 14,
			}).Key("fold-" + id).OnClick(func() {
				v.change(func() {
					setFlag(&v.s.Collapsed, id, ui.Untrack(expanded))
					v.s.saveLayout(v.cb)
				})
			})
		})
	})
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
			if w.ChatID == chatID && (w.WorkerStatus == "running" || w.WorkerStatus == "needs-you" || w.WorkerStatus == "working" || w.SessionID != "" && v.s.ChatID == w.SessionID) {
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
				ui.Column().Key("sidebar-workers-"+chatID).Style(fill, style.Padding(0, 0, 0, 14), style.Gap(2)).Children(func() {
					ui.For(workers.Get, workKey, func(w Work) {
						v.sidebarWorkerRow(id, w)
					})
				})
			})
		})
	}
	ui.Column().Style(fill, style.Padding(0, 0, 0, 12), style.Gap(4)).Children(func() {
		ui.Show(func() bool { return !row().searching }, func() {
			uikit.Button("New chat", v.p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnGhost, Block: true, AlignStart: true, Size: theme.SizeSM, Disabled: v.busy("new-chat")}).
				Label(func() string { return "New chat with " + row().name }).
				Key("new-chat-" + id).OnClick(func() { v.change(func() { v.newChat(row) }) })
		})
		list(func(b botRow) []chatRow { return b.chats })
		ui.Show(func() bool { return len(row().older) > 0 }, func() {
			shown := func() bool { return row().showOlder }
			label := func() string {
				if shown() {
					return "Hide older"
				}
				return fmt.Sprintf("Show %d older", len(row().older))
			}
			v.styleGhost(ui.ButtonBase().Label(label), ghost{icon: chevron(shown), text: label, block: true}).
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
	active := style.Background(p.BgActive)
	b := ui.ButtonBase().Key("chat-"+ui.Untrack(row).id).Label(label).
		Style(fill, style.Height(24), style.Padding(0, 6), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill(),
			style.When(func() bool { return row().active }, active, style.Hover(active))).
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
			v.chatMark(row)
			ui.Text(label).Style(grow, v.small(p.TextPrimary), oneLine, style.When(func() bool { return row().active || row().unseen }, semibold))
			ui.Show(func() bool { return row().unseen }, func() {
				ui.Box().Style(style.Width(6), style.Height(6), style.Radius(3), style.Background(p.TextPrimary)).Tooltip("Unread")
			})
			v.age(ago, func() int64 { return row().at })
			if del != nil {
				ui.Show(offered, func() {
					lit := style.Background(p.FillSecondary)
					menu := ui.MenuBase(menuOpen)
					menu.Trigger.Key("chat-actions-"+id).Label(func() string { return "Chat actions for " + row().label }).Tooltip("Chat actions").
						Style(square(20), style.NoShrink(true), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Justify(style.Center),
							style.Cursor(style.CursorPointer), style.Hover(lit), style.When(menuOpen.Get, lit)).
						Children(func() { ui.Icon(icons.MoreHorizontal).Style(square(14), style.TextColor(p.TextSecondary)) })
					menu.Popup(func(panel ui.Element) {
						uikit.StyleMenuPopup(panel, 0, p)
						uikit.MenuRow(menu, icons.ExternalLink, "Open", "", false, nil, p).OnClick(func() { v.change(open) })
						uikit.MenuRow(menu, icons.Trash, "Delete chat", "", true, nil, p).OnClick(func() { v.change(func() { v.s.Confirm = confirm }) })
					})
				})
			}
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
	active := style.Background(p.BgActive)
	ui.ButtonBase().Key("sidebar-worker-"+w.DispatchID).Label(title).
		Style(fill, style.Height(22), style.Padding(0, 6), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), v.hoverFill(),
			style.When(isSelected, active, style.Hover(active))).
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
				switch w.WorkerStatus {
				case "needs-you":
					ui.Icon(icons.ChatQuestion).Style(square(12), style.TextColor(p.Warning)).Tooltip("Needs you")
				case "running", "working":
					uikit.Spinner(11, p.TextSecondary)
				default:
					ui.Icon(icons.Layers).Style(square(12), style.TextColor(p.TextMuted))
				}
				ui.Text(title).Style(grow, v.small(p.TextSecondary), oneLine, style.When(isSelected, semibold, style.TextColor(p.TextPrimary)))
			})
		})
}
