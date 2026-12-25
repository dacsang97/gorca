package chatpane

import (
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

// GroupPost is one row of a bot group's room: the owner's message, a bot's turn, or the caption
// of what one bot did with another.
type GroupPost struct {
	ID string
	// OperationID names the group turn on the host so its intermediate tool rows can be expanded.
	OperationID string
	// Bot names the member whose turn this is; BotID is its face. Both are empty otherwise.
	BotID, Bot string
	// Text is the owner's words, or the caption; Tip is what a shortened caption stands for.
	Text string
	// Images are the host paths of the pictures the owner attached.
	Images  []string
	Caption bool
	Tip     string
	// Parts are what a turn said; Note stands for them when it said nothing.
	Parts   []string
	Note    string
	Worked  time.Duration
	Working bool
	At      int64
}

// GroupPrompt is an open approval or question waiting in one of a group room's member chats.
type GroupPrompt struct {
	BotID     string
	BotName   string
	SessionID string
	Item      orcarpc.ChatItem
}

// GroupRoom is what a bot group's chat shows. The pane follows its data; which of the functions
// are nil is settled as the pane is made.
type GroupRoom struct {
	Name  string
	Posts []GroupPost
	// Prompts are unresolved approvals or questions across the room's member sessions.
	Prompts []GroupPrompt
	// Working says a turn is in flight, so there is something to stop.
	Working, HasOlder bool
	// Face makes a member's avatar, Faces the room's stack of them.
	Face    func(botID string, size float32)
	Faces   func()
	OnOlder func()
	// LoadTurnSteps loads the intermediate tool/reasoning summaries of one completed group turn.
	LoadTurnSteps   func(operationID string, done func([]string))
	OnApprovePrompt func(sessionID, itemID string, revision int, optionID string, done func(error))
	OnAnswerPrompt  func(sessionID, itemID string, revision int, answers []orcarpc.QuestionAnswer, done func(error))
	OnDismissPrompt func(sessionID, itemID string, revision int, done func(error))
	// Names are the members an @Name in a message addresses.
	Names []orcarpc.MentionName
	// OnBot shows a member's details; OnTitle the room's own.
	OnBot   func(botID string)
	OnTitle func()
}

const (
	groupFaceSize float32 = 20
	// groupOlderRoom is the room over the first row for the button that loads older posts.
	groupOlderRoom float32 = 44
)

// ScrollToLatest forgets the reader's place: the pane opens at the newest row again.
func (s *SessionState) ScrollToLatest() {
	s.atEnd, s.topRow, s.place = true, "", ui.NewScrollState()
	if s.list != nil {
		s.list.ScrollToEnd()
	}
}

// RenderGroup makes a bot group a chat: the timeline of its posts over the composer, both as a
// chat's own. It runs once for as long as the pane shows s; room is read now and after every
// change of what it reads. s keeps the draft and the reader's place; cb.OnSend posts to the room
// and cb.OnStop stops its turns.
func RenderGroup(s *SessionState, room func() GroupRoom, cb Callbacks) {
	p := cb.Palette
	s.MDOpts.LinkColor = func(dest string) (style.Color, bool) {
		return p.Accent, strings.HasPrefix(dest, MentionScheme)
	}
	cb.BotName = func() string {
		s.shown.Track()
		return s.room.Name
	}
	s.picturesOnly = true
	v := &view{s: s, cb: cb, p: p, c: ui.Current(), day: ui.NewSignal(0), actionsShown: true, viewer: &pictureViewer{}}
	n := 0
	ui.WatchFunc(func() groupCause {
		s.Rev.Track()
		n++
		return groupCause{n, rx.On(cb.Offline), room()}
	}, func(now, _ groupCause) {
		s.syncGroup(now.room, now.offline)
		s.shown.Touch()
	}, nil)
	v.tickAtMidnight()
	v.expireCopied()
	v.memos()
	v.post = v.renderGroupPost
	v.older = v.renderOlderButton

	v.root = ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.ChatCanvas))
	v.root.OnKey(func(ev ui.KeyEvent) bool {
		if ev.Mods != 0 || ev.Key != ui.KeyEscape || !s.f.working || cb.OnStop == nil {
			return false
		}
		cb.OnStop(s.SessionID)
		return true
	})
	dropTarget := v.takeFileDrops()
	v.root.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(theme.HeaderH), style.NoShrink(true), style.Justify(style.Center), style.Align(style.Center)).Children(func() {
			name := v.bot.Get
			title := nameButton(func() string { return "Show " + name() + " details" }, s.room.OnTitle, p)
			title.Children(func() {
				if s.room.Faces != nil {
					s.room.Faces()
				}
				ui.Text(name).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true))
			})
		})
		v.renderGroupTimeline()
		v.renderGroupApprovalDock()
		v.renderComposer()
		dropTarget()
		v.renderPictureViewer()
		v.attachContextMenu()
	})
}

type groupCause struct {
	n       int
	offline bool
	room    GroupRoom
}

// syncGroup makes the room's posts the pane's rows, in place of a journal's.
func (s *SessionState) syncGroup(room GroupRoom, offline bool) {
	s.room = room
	t := timeline{
		rows:   make([]*orcarpc.ChatItem, len(room.Posts)),
		ids:    make([]string, len(room.Posts)),
		at:     make(map[string]int, len(room.Posts)),
		byID:   make(map[string]*orcarpc.ChatItem, len(room.Posts)),
		latest: -1,
	}
	t.closes = make([]bool, len(room.Posts))
	for i, post := range room.Posts {
		body := orcarpc.ChatBody{Kind: "message", Role: "user", Blocks: []orcarpc.ChatBlock{{Type: "text", Text: post.Text}}}
		switch {
		case post.Caption:
			body = orcarpc.ChatBody{Kind: "status", Text: post.Text}
		case post.Bot != "":
			body.Role, body.Blocks[0].Text = "assistant", strings.Join(post.Parts, "\n\n")
		default:
			for _, file := range post.Images {
				body.Blocks = append(body.Blocks, orcarpc.ChatBlock{Type: "image-ref", Path: file})
			}
		}
		it := &orcarpc.ChatItem{ItemID: post.ID, ObservedAt: post.At, Body: body}
		t.rows[i], t.ids[i], t.at[post.ID], t.byID[post.ID] = it, post.ID, i, it
	}
	if !slices.Equal(s.mentions, room.Names) {
		s.mentions, s.linked = room.Names, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tl = t
	f := &s.f
	f.built, f.link = true, linkLive
	f.working = room.Working && !offline
	f.offline, f.reachable, f.canSend, f.takesFiles = offline, !offline, !offline, !offline
	f.hasOlder = room.HasOlder
	f.sending, f.notice = s.sending, s.notice
	if restore := s.restore; restore != nil {
		s.restore = nil
		s.putBack(restore)
	}
}

func (v *view) renderGroupTimeline() {
	p := v.p
	viewport := ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0))
	viewport.Children(func() {
		ui.Show(func() bool { return len(v.ids.Get()) == 0 }, func() {
			uikit.EmptyState(icons.MessageSquare, v.bot.Get, "Mention bots with @Name or @everyone.", "", p, nil)
		}, func() { v.renderRows(viewport) })
	})
}

// renderOlderButton offers the earlier posts over the top of the list.
func (v *view) renderOlderButton(list *ui.ListElement[string, string], atTop func() bool) {
	s, p := v.s, v.p
	if s.room.OnOlder == nil {
		return
	}
	more := follow(s, func() bool { return s.f.hasOlder })
	list.Style(style.PaddingTop(func() float32 {
		if more.Get() {
			return groupOlderRoom
		}
		return listPadY
	}))
	ui.Row().Style(style.Position(style.Absolute), style.Top(8), style.Left(0), style.Right(0), style.Justify(style.Center)).PassThrough(true).Children(func() {
		ui.Show(func() bool { return more.Get() && atTop() }, func() {
			uikit.Button("Load earlier messages", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
				OnClick(func() { s.room.OnOlder() })
		})
	})
}

func samePost(a, b GroupPost) bool {
	return a.ID == b.ID && a.OperationID == b.OperationID && a.BotID == b.BotID && a.Bot == b.Bot && a.Text == b.Text && a.Caption == b.Caption && a.Tip == b.Tip &&
		a.Note == b.Note && a.Worked == b.Worked && a.Working == b.Working && a.At == b.At && slices.Equal(a.Parts, b.Parts) && slices.Equal(a.Images, b.Images)
}

func (v *view) renderGroupPost(id string) {
	s, p := v.s, v.p
	last := GroupPost{ID: id}
	post := ui.NewMemoFunc(func() GroupPost {
		s.shown.Track()
		if at, ok := s.tl.at[id]; ok && at < len(s.room.Posts) {
			last = s.room.Posts[at]
		}
		return last
	}, samePost)
	const (
		captionPost = iota
		ownerPost
		turnPost
	)
	ui.DynamicOn(func() int {
		switch at := post.Get(); {
		case at.Caption:
			return captionPost
		case at.Bot == "":
			return ownerPost
		}
		return turnPost
	}, func(kind int) {
		switch kind {
		case captionPost:
			ui.Row().Style(style.Width(style.Fill), style.PaddingY(8), style.Justify(style.Center)).Children(func() {
				ui.Text(func() string { return post.Get().Text }).
					Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.TextAlign(style.Center)).
					Tooltip(func() string { return post.Get().Tip })
			})
		case ownerPost:
			v.row(id, false).renderUser()
		default:
			v.renderGroupTurn(id, post)
		}
	})
}

// renderGroupTurn is a member's turn: who, how long it worked and a way to mention it, then its
// words with a reply's actions.
func (v *view) renderGroupTurn(id string, post *ui.Memo[GroupPost]) {
	s, p := v.s, v.p
	room := s.room
	botID := ui.Untrack(post.Get).BotID // a turn stays its bot's
	name := func() string { return post.Get().Bot }
	stepsOpen := ui.NewSignal(false)
	stepsLoading := ui.NewSignal(false)
	stepsLoaded := ui.NewSignal(false)
	steps := ui.NewSignalFunc([]string(nil), slices.Equal)
	stepsOpenMemo := ui.NewMemo(stepsOpen.Get)
	canExpandSteps := func() bool {
		return s.room.LoadTurnSteps != nil && post.Get().OperationID != ""
	}
	toggleSteps := func() {
		next := !stepsOpen.Peek()
		stepsOpen.Set(next)
		opID := ui.Untrack(post.Get).OperationID
		loader := s.room.LoadTurnSteps
		if next && !stepsLoaded.Peek() && !stepsLoading.Peek() && loader != nil && opID != "" {
			stepsLoading.Set(true)
			loader(opID, func(lines []string) {
				stepsLoading.Set(false)
				stepsLoaded.Set(true)
				steps.Set(lines)
			})
		}
	}
	ui.Column().Style(style.Width(style.Fill), style.PaddingY(8), style.Gap(8)).Group().Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(theme.ControlMD), style.Align(style.Center), style.Gap(theme.Space2)).Children(func() {
			var show func()
			if room.OnBot != nil && botID != "" {
				show = func() { room.OnBot(botID) }
			}
			who := nameButton(func() string { return "Show " + name() }, show, p).Style(style.MarginLeft(-4))
			who.Children(func() {
				if room.Face != nil {
					room.Face(botID, groupFaceSize)
				}
				ui.Text(name).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
			})
			ui.Show(func() bool { return post.Get().Working }, func() {
				uikit.Spinner(11, p.TextMuted)
				ui.Text("Working…").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
				if v.cb.OnStopBot != nil && botID != "" {
					uikit.Button("Stop", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
						OnClick(func() { v.cb.OnStopBot(botID) })
				}
			}, func() {
				ui.Show(func() bool { return post.Get().Worked > 0 }, func() {
					workedLabel := func() string { return "Worked for " + formatDuration(max(post.Get().Worked, time.Second)) }
					ui.Show(canExpandSteps, func() {
						lit := style.Background(p.FillTertiary)
						ui.ButtonBase().Label(workedLabel).
							Style(style.Height(theme.ControlSM), style.PaddingX(6), style.Gap(4), style.Radius(theme.RadiusSM), style.Align(style.Center), style.Cursor(style.CursorPointer), style.Hover(lit), style.FocusVisible(lit)).
							OnClick(toggleSteps).
							Children(func() {
								ui.Text(workedLabel).Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
								chevron(stepsOpenMemo, p)
							})
					}, func() {
						ui.Text(workedLabel).
							Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.TextColor(p.TextMuted), style.SingleLine(true))
					})
				})
			})
			ui.Box().Style(style.Grow(1))
			uikit.ActionIcon(icons.ChatReply, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Reply to " + ui.Untrack(name)}).
				OnClick(func() { s.mention(ui.Untrack(name)) })
		})
		ui.Show(stepsOpen.Get, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(6, 10), style.Gap(4), style.Radius(theme.RadiusMD), style.Background(p.FillQuaternary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
				ui.Show(stepsLoading.Get, func() {
					ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
						uikit.Spinner(11, p.TextMuted)
						ui.Text("Loading activity…").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
					})
				}, func() {
					ui.Show(func() bool { return len(steps.Get()) == 0 }, func() {
						ui.Text("No tool calls in this turn.").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
					}, func() {
						eachIndexed(steps.Get, func(_ int, line string) {
							ui.Text(line).Style(style.Font("monospace"), style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.MaxLines(2))
						})
					})
				})
			})
		})
		ui.Show(func() bool { return len(post.Get().Parts) == 0 }, func() {
			ui.Text(func() string { return post.Get().Note }).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
		}, func() {
			eachIndexed(func() []string {
				s.shown.Track()
				parts := post.Get().Parts
				linked := make([]string, len(parts))
				for i, part := range parts {
					linked[i] = s.linkMentions(part)
				}
				return linked
			}, func(_ int, part string) {
				markdown.View(part, &s.MDOpts).Style(style.Width(style.Fill))
			})
			// The reply actions of a turn address the bot, and offer no fork.
			turn := *v
			turn.cb.BotName, turn.cb.RenderFork = name, nil
			turn.row(id, false).renderMessageActions(false, true)
		})
	})
}

// renderGroupApprovalDock renders Orca's BotGroupApprovalDock above the group composer when one or
// more member sessions are waiting on an approval or structured question.
func (v *view) renderGroupApprovalDock() {
	s, p := v.s, v.p
	selectedBot := ui.NewSignal("")
	submittingKey := ui.NewSignal("")
	prompts := rx.DeriveDeep(func() []GroupPrompt {
		s.shown.Track()
		return s.room.Prompts
	})
	ui.Show(func() bool { return len(prompts.Get()) > 0 }, func() {
		type waitingBot struct{ id, name string }
		waitingBots := rx.DeriveDeep(func() []waitingBot {
			var out []waitingBot
			for _, gp := range prompts.Get() {
				if !slices.ContainsFunc(out, func(w waitingBot) bool { return w.id == gp.BotID }) {
					out = append(out, waitingBot{id: gp.BotID, name: gp.BotName})
				}
			}
			return out
		})
		activeKey := func() string {
			list := prompts.Get()
			if len(list) == 0 {
				return ""
			}
			want := selectedBot.Get()
			gp := list[0]
			for _, cand := range list {
				if cand.BotID == want {
					gp = cand
					break
				}
			}
			return gp.SessionID + "\x00" + gp.Item.ItemID + "\x00" + strconv.Itoa(gp.Item.Revision)
		}
		ui.Row().Style(style.Width(style.Fill), style.Padding(4, 16, 4, 16), style.Justify(style.Center), style.NoShrink(true)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(contentWidth), style.Gap(6)).Children(func() {
				ui.Show(func() bool { return len(waitingBots.Get()) > 1 }, func() {
					ui.Row().Style(style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
						ui.For(waitingBots, func(w waitingBot) string { return w.id }, func(w waitingBot) {
							active := func() bool {
								sel := selectedBot.Get()
								if sel == "" {
									list := waitingBots.Get()
									return len(list) > 0 && list[0].id == w.id
								}
								return sel == w.id
							}
							uikit.Button(w.name+" · Needs you", p, uikit.ButtonProps{
								Variant: uikit.BtnGhost,
								Size:    theme.SizeSM,
								Active:  active,
							}).OnClick(func() { selectedBot.Set(w.id) })
						})
					})
				}, func() {
					ui.Text(func() string {
						list := waitingBots.Get()
						if len(list) == 0 {
							return ""
						}
						return list[0].name + " · Needs you"
					}).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.Warning))
				})
				ui.DynamicOn(activeKey, func(key string) {
					if key == "" {
						return
					}
					var gp GroupPrompt
					found := false
					for _, cand := range ui.Untrack(prompts.Get) {
						if cand.SessionID+"\x00"+cand.Item.ItemID+"\x00"+strconv.Itoa(cand.Item.Revision) == key {
							gp = cand
							found = true
							break
						}
					}
					if !found {
						return
					}
					busy := func() bool { return submittingKey.Get() == key }
					finishSubmit := func(draftKey string) func(error) {
						return func(err error) {
							if submittingKey.Peek() == key {
								submittingKey.Set("")
							}
							if err == nil && draftKey != "" {
								delete(s.drafts, draftKey)
							}
						}
					}
					dismiss := func() {
						if s.room.OnDismissPrompt == nil {
							return
						}
						submittingKey.Set(key)
						s.room.OnDismissPrompt(gp.SessionID, gp.Item.ItemID, gp.Item.Revision, finishSubmit(gp.SessionID+":"+gp.Item.ItemID))
					}
					switch gp.Item.Body.Kind {
					case "approval":
						ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(8), style.Radius(theme.RadiusLG), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Start)).Children(func() {
								leadGlyph(icons.ChatApproval, rowGlyph, 3, p.Warning)
								ui.Text(approvalTitle(&gp.Item.Body)).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.Grow(1), style.MinWidth(0))
								uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Dismiss", Disabled: busy}).OnClick(dismiss)
							})
							if gp.Item.Body.ToolName != "" {
								ui.Text(gp.Item.Body.ToolName).Style(style.Font("monospace"), style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.SingleLine(true))
							}
							if detail := clip(strings.TrimSpace(gp.Item.Body.Detail)); detail != "" {
								ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(160), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
									ui.Text(detail).Style(style.Font("monospace"), style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary), style.Padding(6, 8)).Selectable()
								})
							}
							ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true)).Children(func() {
								for _, opt := range approvalOptions(&gp.Item.Body) {
									o := opt
									uikit.Button(o.label, p, uikit.ButtonProps{
										Variant:  o.variant,
										Size:     theme.SizeSM,
										Disabled: busy,
									}).OnClick(func() {
										if s.room.OnApprovePrompt == nil {
											return
										}
										submittingKey.Set(key)
										s.room.OnApprovePrompt(gp.SessionID, gp.Item.ItemID, gp.Item.Revision, o.id, finishSubmit(""))
									})
								}
							})
						})
					case "question":
						qs := questionsOf(&gp.Item.Body)
						draftPrefix := gp.SessionID + ":" + gp.Item.ItemID
						complete := ui.NewMemo(func() bool {
							for i := range qs {
								if !s.draftOf(draftPrefix, &qs[i]).answered() {
									return false
								}
							}
							return true
						})
						qTitle := gp.Item.Body.Question
						if qTitle == "" || len(qs) == 1 {
							if len(qs) > 1 {
								qTitle = "Questions"
							} else {
								qTitle = "Question"
							}
						}
						ui.Column().Style(style.Width(style.Fill), style.Padding(10, 12), style.Gap(10), style.Radius(theme.RadiusLG), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.InfoBorder)).Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Start)).Children(func() {
								leadGlyph(icons.ChatQuestion, 15, 2, p.Info)
								ui.Text(qTitle).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.Grow(1), style.MinWidth(0))
								uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Dismiss", Disabled: busy}).OnClick(dismiss)
							})
							for i := range qs {
								q := qs[i]
								renderQuestionPart(q, s.draftOf(draftPrefix, &q), busy, p)
							}
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								uikit.Button("Submit", p, uikit.ButtonProps{
									Variant:  uikit.BtnPrimary,
									Size:     theme.SizeSM,
									Disabled: func() bool { return !complete.Get() || busy() },
								}).OnClick(func() {
									if s.room.OnAnswerPrompt == nil {
										return
									}
									var answers []orcarpc.QuestionAnswer
									for i := range qs {
										a := s.draftOf(draftPrefix, &qs[i])
										answers = append(answers, orcarpc.QuestionAnswer{
											QuestionID: qs[i].ID,
											OptionIDs:  append([]string{}, a.picked...),
											Other:      a.text(),
										})
									}
									submittingKey.Set(key)
									s.room.OnAnswerPrompt(gp.SessionID, gp.Item.ItemID, gp.Item.Revision, answers, finishSubmit(draftPrefix))
								})
							})
						})
					}
				})
			})
		})
	})
}

// nameButton holds a face and a name, and presses as one when there is something to show.
func nameButton(label func() string, show func(), p theme.Palette) ui.Element {
	look := style.Of(style.PaddingX(4), style.Gap(theme.Space2), style.Align(style.Center), style.Shrink(1), style.MinWidth(0))
	if show == nil {
		return ui.Row().Style(look)
	}
	lit := style.Background(p.FillTertiary)
	return ui.ButtonBase().Label(label).
		Style(look, style.Height(theme.ControlMD), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), style.Hover(lit), style.FocusVisible(lit)).
		OnClick(show)
}

// MentionScheme starts the link an @Name in a member's reply becomes; a member's id follows.
const MentionScheme = "mention:"

var mentionLabel = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`)

// linkMentions is text with each @Name of a member made a link to them, in bold.
func (s *SessionState) linkMentions(text string) string {
	if linked, ok := s.linked[text]; ok {
		return linked
	}
	var out strings.Builder
	last := 0
	for _, m := range orcarpc.FindMentions(text, s.mentions) {
		if m.Start > 0 && text[m.Start-1] == '[' {
			continue // already a link's words
		}
		id := "" // @everyone leads to the room's own panel
		if !m.Everyone {
			id = m.IDs[0]
		}
		out.WriteString(text[last:m.Start])
		out.WriteString("[**" + mentionLabel.Replace(text[m.Start:m.End]) + "**](" + MentionScheme + id + ")")
		last = m.End
	}
	linked := text
	if last > 0 {
		out.WriteString(text[last:])
		linked = out.String()
	}
	if s.linked == nil {
		s.linked = map[string]string{}
	}
	s.linked[text] = linked
	return linked
}

// mentionSpans is the owner's words with each @Name of a member marked.
func (s *SessionState) mentionSpans(text string, color style.Color) []ui.Span {
	var spans []ui.Span
	last := 0
	mark := style.Of(style.TextColor(color), style.FontWeight(style.Weight(theme.WeightSemibold)))
	for _, m := range orcarpc.FindMentions(text, s.mentions) {
		spans = append(spans, ui.Span{Text: text[last:m.Start]}, ui.Span{Text: text[m.Start:m.End], Style: mark})
		last = m.End
	}
	return append(spans, ui.Span{Text: text[last:]})
}

// Draft is the message being written. A view reading it follows the typing.
func (s *SessionState) Draft() string {
	s.composer.Edits()
	return s.composer.String()
}

// mention adds "@name " to the message being written.
func (s *SessionState) mention(name string) {
	text := s.composer.String()
	if text != "" && !strings.HasSuffix(text, " ") && !strings.HasSuffix(text, "\n") {
		text += " "
	}
	s.composer.Set(text + "@" + name + " ")
	s.focusComposer, s.caretToEnd = true, true
}
