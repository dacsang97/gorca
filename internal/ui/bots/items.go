package bots

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	svgStarFilled = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="currentColor"><path d="M11.525 2.295a.53.53 0 0 1 .95 0l2.31 4.679a2.123 2.123 0 0 0 1.595 1.16l5.166.756a.53.53 0 0 1 .294.904l-3.736 3.638a2.123 2.123 0 0 0-.611 1.878l.882 5.14a.53.53 0 0 1-.771.56l-4.618-2.428a2.122 2.122 0 0 0-1.973 0L6.396 21.01a.53.53 0 0 1-.77-.56l.881-5.139a2.122 2.122 0 0 0-.611-1.879L2.16 9.795a.53.53 0 0 1 .294-.906l5.165-.755a2.122 2.122 0 0 0 1.597-1.16z"/></svg>`))
	svgReplyQuote = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="15 10 20 15 15 20"/><path d="M4 4v7a4 4 0 0 0 4 4h12"/></svg>`))
)

func statusTone(st string) uikit.Tone {
	switch st {
	case "needs_you":
		return uikit.ToneWarning
	case "done":
		return uikit.ToneSuccess
	case "waiting":
		return uikit.ToneInfo
	case "canceled":
		return uikit.ToneNeutral
	}
	return uikit.ToneAccent
}

// items is the page of the bot's suggestions, workers and items.
func (v *view) items() {
	empty := func() bool {
		d := v.detail()
		return len(d.Items) == 0 && len(d.Suggestions) == 0 && len(d.Work) == 0
	}
	ui.Show(empty, func() {
		uikit.EmptyState(icons.CircleCheck, "No open items", func() string {
			return "What " + v.bot().Name + " is doing for you, and what it needs from you, shows here."
		}, "", v.p, nil)
	}, func() { scrollPage(v.itemRows) })
}

func (v *view) itemRows() {
	suggestions := rx.DeriveDeep(func() []Suggestion { return slices.Clone(v.detail().Suggestions) })
	ui.For(suggestions, func(x Suggestion) string { return x.ID }, func(x Suggestion) {
		uikit.SettingRow(x.Title, x.Why, nil, v.p, func() {
			if x.Ask != "" {
				ui.Text("Start sends: " + x.Ask).Style(v.small(v.p.TextSecondary)).Selectable()
			}
			v.suggestionActions(x.ID, nil)
		})
	})
	work := rx.DeriveDeep(func() []Work { return slices.Clone(v.detail().Work) })
	ui.For(work, func(w Work) string { return w.DispatchID }, func(w Work) {
		title := w.Title
		if title == "" {
			title = w.TaskID
		}
		if title == "" {
			title = w.DispatchID
		}
		targetChat := w.SessionID
		if targetChat == "" {
			targetChat = w.ChatID
		}
		uikit.SettingRow(title, strings.TrimSpace(w.WorkerStatus+" "+w.PR), nil, v.p, func() {
			v.action("work-"+w.DispatchID, "Open chat", rx.Const(targetChat == ""), func() {
				v.openChat(v.botID, targetChat, targetChat == v.bot().ChatSessionID)
			})
		})
	})
	items := rx.DeriveDeep(func() []Item { return slices.Clone(v.detail().Items) })
	ui.ForStore(items, func(it Item) int { return it.Number }, func(it *ui.Store[Item]) { v.itemCard(it.Get) })
}

// suggestionActions starts or dismisses a suggestion. noStart may be nil.
func (v *view) suggestionActions(id string, noStart func() bool) {
	busy := v.busy(id)
	for _, act := range []string{"Start", "Dismiss"} {
		v.action(act+id, act, func() bool { return busy() || act == "Start" && rx.On(noStart) }, func() {
			if v.cb.OnSuggestion != nil {
				v.cb.OnSuggestion(v.bot(), id, strings.ToLower(act))
			}
		})
	}
}

// itemCard shows one item on the full Items tab, with status icon, reply box, and answers.
func (v *view) itemCard(item func() Item) {
	s, p := v.s, v.p
	number := ui.Untrack(item).Number
	line := func(get func(Item) string, attrs ...style.Attr) {
		text := func() string { return orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(get(item()))) }
		ui.Show(func() bool { return text() != "" }, func() { ui.Text(text).Style(attrs...) })
	}
	after := func(prefix, text string) string { return choose(text == "", "", prefix+text) }
	ui.Column().Style(fill, style.Padding(12, 10), style.Gap(8), style.Radius(theme.RadiusMD), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
		ui.Row().Style(fill, style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(func() string { return item().Status }, func(st string) {
				v.renderItemStatusIcon(st, false)
			})
			ui.Textf("#%d", number).Style(v.small(p.TextMuted), style.FontFeatures("tnum"), style.NoShrink(true))
			ui.Text(func() string { return orcarpc.PlainBotMentions(item().Title) }).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), grow)
			ui.DynamicOn(func() string { return item().Status }, func(status string) {
				uikit.StatusBadge(strings.ReplaceAll(status, "_", " "), statusTone(status), p)
			})
		})
		ui.Show(func() bool { return item().Description != "" }, func() {
			v.itemText(func() string { return orcarpc.PlainBotMentions(item().Description) })
		})
		line(func(it Item) string { return after("Waiting on ", it.WaitingOn) }, v.small(p.TextSecondary))
		ui.Show(func() bool { return item().Stale }, func() { uikit.Tag("Stale", p, uikit.TagProps{Tone: uikit.ToneWarning}) })
		line(func(it Item) string { return after("Done means: ", it.DoneMeans) }, v.small(p.TextMuted))

		key := fmt.Sprintf("item-%s-%d", v.botID, number)
		draft := v.read(func() string { return s.Drafts[key] })
		busy := v.busy(key)
		unready := func() bool { return busy() || v.itemOffline() || strings.TrimSpace(draft()) == "" }
		reply := func() {
			if !unready() {
				text := draft()
				if picks := s.picks[key]; picks != nil {
					picks.Sync(text, -1)
					text = uikit.LinkMentions(text, picks.List())
				}
				if !v.replyToDecision(item(), text, nil) && v.cb.OnItemChange != nil {
					v.cb.OnItemChange(v.bot(), item(), key, text)
				}
			}
		}
		v.itemReply(key, draft, func() { v.change(reply) })
		ui.Row().Style(fill, style.Gap(theme.Space2), style.Wrap(true)).Children(func() {
			v.action(key+"-comment", "Reply", unready, reply)
			ui.Show(func() bool { st := item().Status; return st != "done" && st != "canceled" }, func() {
				v.action(key+"-done", "Mark done", busy, func() { v.setItemStatus(item(), "done", "") })
			})
		})
		v.questions(item, number)
	})
}

type orderedQuickReply struct {
	origIdx     int
	label       string
	detail      string
	recommended bool
}

// orderedQuestionOptions puts the recommended option first while keeping the agent's order for the rest,
// matching Orca's BotItemQuickReplyRows.orderedReplies.
func orderedQuestionOptions(q Question) []orderedQuickReply {
	if len(q.Options) == 0 {
		return nil
	}
	out := make([]orderedQuickReply, len(q.Options))
	for i, opt := range q.Options {
		pos := i
		if q.Recommended > 0 && q.Recommended <= len(q.Options) {
			if i+1 == q.Recommended {
				pos = 0
			} else if i+1 < q.Recommended {
				pos++
			}
		}
		label, detail, ok := strings.Cut(opt, "|")
		if !ok {
			label, detail, _ = strings.Cut(opt, "\n")
		}
		out[pos] = orderedQuickReply{origIdx: i, label: strings.TrimSpace(label), detail: strings.TrimSpace(detail), recommended: q.Recommended == i+1}
	}
	return out
}

func firstPlainQuestionLine(text string) string {
	plain := strings.TrimSpace(orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(text)))
	for line := range strings.SplitSeq(plain, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#>-*+ ")
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return plain
}

func renderItemKeycap(label string, p theme.Palette) ui.Element {
	return ui.Row().Style(
		style.MinWidth(18),
		style.Height(18),
		style.Padding(0, 4),
		style.NoShrink(true),
		centered,
		style.Radius(4),
		style.Background(p.BgSurface),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.Text(label).Style(style.FontSize(11), medium, style.FontFeatures("tnum"), style.TextColor(p.TextSecondary), style.SingleLine(true))
	})
}

func (v *view) itemOffline() bool {
	return v.cb.HostUnavailable != nil && v.cb.HostUnavailable(v.bot().MachineID) != ""
}

func (v *view) submitQuestionAnswer(it Item, askIdx int, words, busyKey string) {
	words = strings.TrimSpace(words)
	if words == "" || v.s.Busy[busyKey] || v.itemOffline() {
		return
	}
	if len(it.Questions) > 1 && v.cb.OnDecisionReply != nil {
		v.holdDecision(it, askIdx, heldDecision{words: words})
		return
	}
	if v.cb.OnAnswer != nil {
		v.s.Busy[busyKey] = true
		v.cb.OnAnswer(v.bot(), it, it.questionSlot(askIdx), words, busyKey)
		return
	}
	if v.cb.OnItemChange != nil {
		v.cb.OnItemChange(v.bot(), it, busyKey, words)
	}
}

// questions renders what a waiting item asks the owner in Orca's vertical quick-reply layout:
// recommended option first on an elevated card surface with a Suggested star badge, 1..N keycaps,
// and an N+1 inline Other… field.
func (v *view) questions(item func() Item, number int) {
	v.questionsWithOtherFocus(item, number, nil)
}

func (v *view) questionsWithOtherFocus(item func() Item, number int, focusOther *func()) {
	p, d := v.p, &v.s.Panel
	type ask struct {
		index int
		event int64
		Question
	}
	asks := rx.DeriveDeep(func() []ask {
		it := item()
		if it.Status != "needs_you" {
			return nil
		}
		v.s.Rev.Track()
		list := make([]ask, 0, len(it.Questions))
		open := v.openDecision(it)
		for i, q := range it.Questions {
			if v.cb.OnDecisionReply != nil && i != open {
				continue
			}
			q.Options = slices.Clone(q.Options)
			list = append(list, ask{i, it.QuestionEvent, q})
		}
		return list
	})

	ui.Column().Style(fill, style.Gap(10)).Children(func() {
		if v.cb.OnDecisionReply != nil {
			v.decisionSummary(item)
		}
		ui.For(asks, func(q ask) [3]int64 { return [3]int64{q.event, int64(q.index), int64(q.Slot)} }, func(q ask) {
			key := fmt.Sprintf("answer-%s-%d-%d", v.botID, number, q.index)
			current := ui.Untrack(item)
			otherKey := v.otherAnswerKey(current, q.index)
			commentKey := fmt.Sprintf("item-%s-%d", v.botID, number)
			pendingKey := key
			if len(current.Questions) > 1 && v.cb.OnDecisionReply != nil {
				pendingKey = commentKey
			}
			busy := v.read(func() bool { return v.s.Busy[pendingKey] || v.itemOffline() })
			ordered := orderedQuestionOptions(q.Question)
			checked := v.read(func() uint16 { return d.checkedDrafts[otherKey] })
			toggle := func(index int) {
				if d.checkedDrafts == nil {
					d.checkedDrafts = map[string]uint16{}
				}
				d.checkedDrafts[otherKey] ^= 1 << index
				v.s.Rev.Touch()
			}
			if q.Multi {
				if q.index == 0 || v.cb.OnDecisionReply != nil {
					v.toggleAnswer = func(index int) {
						if !ui.Untrack(busy) {
							toggle(index)
						}
					}
					ui.OnCleanup(func() { v.toggleAnswer = nil })
				}
			}
			ctx := ui.Current()
			var stops []ui.Element
			edit := func(opt orderedQuickReply) {
				v.change(func() {
					words := orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(opt.label))
					if q.Multi {
						if checked()&(1<<opt.origIdx) == 0 {
							toggle(opt.origIdx)
						}
						words = v.choiceDraft(current, q.index).words
						delete(d.checkedDrafts, otherKey)
						delete(d.otherDrafts, otherKey)
					}
					delete(d.hideReplyMark, number)
					if v.answerInBox != nil {
						v.answerInBox(words)
						return
					}
					v.s.Drafts[commentKey] = strings.TrimSpace(v.s.Drafts[commentKey] + " " + words)
				})
			}
			pick := func(opt orderedQuickReply) {
				if q.Multi {
					toggle(opt.origIdx)
					return
				}
				v.change(func() { v.submitQuestionAnswer(ui.Untrack(item), q.index, opt.label, key) })
			}
			var recommendedOpt string
			for _, opt := range ordered {
				if opt.recommended {
					recommendedOpt = opt.label
					break
				}
			}

			ui.Column().Style(fill, style.Gap(10)).Children(func() {
				ui.Row().Style(fill, style.Align(style.Start), style.Gap(8)).Children(func() {
					ui.Column().Style(grow).Children(func() {
						v.itemText(orcarpc.PlainBotMentions(q.Text)).Style(semibold, style.TextColor(p.TextPrimary))
					})
					if len(current.Questions) > 1 && v.cb.OnDecisionReply != nil {
						uikit.Button("Skip", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Disabled: busy}).Style(style.TextColor(p.TextSecondary)).OnClick(func() {
							v.change(func() { v.holdDecision(ui.Untrack(item), q.index, heldDecision{skipped: true}) })
						})
					}
				})

				ui.Column().Style(
					fill,
					style.Padding(7),
					style.Gap(2),
					style.Radius(10),
					style.Background(p.FillTertiary),
					style.BorderWidth(1),
					style.BorderColor(p.BorderSubtle),
				).Children(func() {
					for dispIdx, opt := range ordered {
						optCopy := opt
						keyNum := strconv.Itoa(dispIdx + 1)
						plainLabel := orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(optCopy.label))

						rowBtn := ui.ButtonBase().
							Key(fmt.Sprintf("%s-%d", key, optCopy.origIdx)).
							Label(plainLabel).
							Disabled(busy).
							Style(
								fill,
								style.MinHeight(38),
								style.Padding(8, 9),
								style.Radius(theme.RadiusSM),
								style.Justify(style.Start),
								style.Cursor(style.CursorPointer),
								theme.ButtonTransition,
								style.When(busy, style.Opacity(0.5), style.Cursor(style.CursorNotAllowed)),
							)

						if q.Multi {
							rowBtn.Style(style.When(func() bool { return checked()&(1<<optCopy.origIdx) != 0 }, style.Background(p.FillSecondary)), style.Hover(style.Background(p.FillTertiary)), style.Focused(style.Background(p.FillSecondary)))
						} else if optCopy.recommended {
							rowBtn.Style(
								style.Background(p.BgElevated),
								style.Hover(style.Background(p.FillSecondary)),
								style.Focused(style.Background(p.FillSecondary)),
							)
						} else {
							rowBtn.Style(
								style.BorderWidth(1),
								style.BorderColor(style.Transparent),
								style.Hover(style.Background(p.FillTertiary)),
								style.Focused(style.Background(p.FillTertiary)),
							)
						}

						if focusOther != nil {
							stops = append(stops, rowBtn)
						}
						rowBtn.OnClick(func() {
							if ctx.Modifiers()&(ui.Shift|ui.Alt) != 0 {
								edit(optCopy)
								return
							}
							pick(optCopy)
						})
						rowBtn.ContextMenu(func(m *ui.Menu) {
							m.Item("Select option").OnClick(func() { pick(optCopy) })
							m.Item("Edit in comment box").OnClick(func() { edit(optCopy) })
						})

						rowBtn.Children(func() {
							ui.Row().Style(fill, style.Gap(8), style.Align(style.Start)).Children(func() {
								if !q.Multi {
									renderItemKeycap(keyNum, p)
								} else {
									ui.Row().Style(square(16), centered, style.Radius(4), style.BorderWidth(1), style.BorderColor(p.BorderStrong)).Children(func() {
										ui.Show(func() bool { return checked()&(1<<optCopy.origIdx) != 0 }, func() {
											ui.Icon(icons.Check).Style(square(13), style.TextColor(p.TextPrimary))
										})
									})
								}
								ui.Column().Style(grow, style.Gap(2)).Children(func() {
									ui.Text(plainLabel).Style(fill, style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
									if optCopy.detail != "" {
										ui.Text(orcarpc.PlainItemLinks(orcarpc.PlainBotMentions(optCopy.detail))).Style(fill, style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
									}
								})
								if optCopy.recommended {
									ui.Icon(svgStarFilled).Label("Suggested").Tooltip("Suggested").Style(square(14), style.NoShrink(true), style.TextColor(p.Accent))
								}
								if q.Multi {
									renderItemKeycap(keyNum, p)
								}
							})
						})
					}

					// Row N+1: Inline "Other…" custom answer field (matches Orca's BotItemQuickReplyRows).
					otherGetter := func() string {
						if d.otherDrafts == nil {
							return ""
						}
						return d.otherDrafts[otherKey]
					}
					otherSetter := func(val string) {
						if d.otherDrafts == nil {
							d.otherDrafts = map[string]string{}
						}
						if val == "" {
							delete(d.otherDrafts, otherKey)
						} else {
							d.otherDrafts[otherKey] = val
						}
					}
					answerText := func() string { return v.choiceDraft(current, q.index).words }
					submitOther := func() {
						if ui.Untrack(busy) {
							return
						}
						words := answerText()
						if words != "" {
							v.change(func() {
								if len(current.Questions) > 1 && v.cb.OnDecisionReply != nil {
									v.holdDecision(ui.Untrack(item), q.index, v.choiceDraft(current, q.index))
									return
								}
								otherSetter("")
								delete(d.checkedDrafts, otherKey)
								v.submitQuestionAnswer(ui.Untrack(item), q.index, words, key)
							})
						} else if !q.Multi && recommendedOpt != "" {
							v.change(func() {
								v.submitQuestionAnswer(ui.Untrack(item), q.index, recommendedOpt, key)
							})
						}
					}

					ui.Row().Style(
						fill,
						style.MinHeight(36),
						style.Padding(3, 10),
						style.Gap(8),
						style.Align(style.Center),
						style.Radius(theme.RadiusSM),
						v.hoverFill(),
					).Children(func() {
						renderItemKeycap(strconv.Itoa(len(ordered)+1), p)
						otherField := v.input(otherGetter, otherSetter, uikit.InputProps{
							Variant:     uikit.FieldBorderless,
							Size:        theme.SizeSM,
							Label:       choose(q.index == 0, "Other answer", fmt.Sprintf("Other answer %d", q.index+1)),
							Placeholder: choose(len(ordered) == 0, "Your answer…", "Other…"),
							Disabled:    busy,
							Grow:        true,
						})
						otherField.OnSubmit(submitOther).Key(otherKey)
						var navigate func(ui.TextKey) bool
						if (q.index == 0 || v.cb.OnDecisionReply != nil) && focusOther != nil {
							*focusOther = func() { otherField.Focus() }
							if len(stops) > 0 {
								navigate = quickReplyNavigation(ctx, stops, otherField, otherGetter, busy)
							}
						}
						otherField.OnTextKey(func(k ui.TextKey) bool {
							if !otherField.Composing() && v.itemTextKey != nil && v.itemTextKey(k) {
								return true
							}
							if navigate != nil && navigate(k) {
								return true
							}
							if k.Key != ui.KeyEnter || k.Mods&(ui.Shift|ui.Alt) == 0 || otherField.Composing() || v.answerInBox == nil {
								return false
							}
							words := answerText()
							if q.Multi {
								delete(d.checkedDrafts, otherKey)
							}
							v.change(func() {
								otherSetter("")
								delete(d.hideReplyMark, number)
								v.answerInBox(words)
							})
							return true
						})
						hasOtherText := v.read(func() bool { return strings.TrimSpace(otherGetter()) != "" })
						if q.Multi {
							if len(current.Questions) > 1 && v.cb.OnDecisionReply != nil && len(v.s.decisions[v.decisionScope(current)]) == len(current.Questions)-1 {
								return
							}
							uikit.Button(choose(len(current.Questions) > 1, "Next", "Send"), p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: func() bool {
								return busy() || (checked() == 0 && !hasOtherText())
							}}).OnClick(submitOther)
							return
						}
						ui.Show(hasOtherText, func() {
							ui.ButtonBase().Key(otherKey + "-send").Label("Send other answer").Tooltip("Send answer (Enter)").
								Disabled(busy).
								Style(style.Cursor(style.CursorPointer)).
								OnClick(submitOther).
								Children(func() { renderItemKeycap("↵", p) })
						})
					})
				})
			})
		})
		if v.cb.OnDecisionReply != nil {
			v.decisionFooter(item)
		}
	})
}

func quickReplyNavigation(ctx *ui.Context, options []ui.Element, other *ui.TextInputElement, text func() string, busy func() bool) func(ui.TextKey) bool {
	step := func(dir int) {
		if busy() || other.Composing() || ctx.FocusTakesText() && !other.Focused() {
			return
		}
		index := slices.IndexFunc(options, func(row ui.Element) bool { return row.Focused() })
		if other.Focused() {
			index = len(options)
		}
		if index < 0 && dir < 0 {
			index = 0
		}
		next := (index + dir + len(options) + 1) % (len(options) + 1)
		if next == len(options) {
			other.Focus()
			end := utf8.RuneCountInString(text())
			other.SetTextSelection(end, end)
			other.ScrollIntoView(ui.ScrollIntoViewOptions{})
			return
		}
		options[next].Focus()
		options[next].ScrollIntoView(ui.ScrollIntoViewOptions{})
	}
	ui.Shortcut(ui.Cmd, ui.KeyDown, func() { step(1) })
	ui.Shortcut(ui.Cmd, ui.KeyUp, func() { step(-1) })
	return func(k ui.TextKey) bool {
		if k.Mods != ui.Cmd || k.Key != ui.KeyUp && k.Key != ui.KeyDown || other.Composing() {
			return false
		}
		dir := choose(k.Key == ui.KeyUp, -1, 1)
		if ui.Cmd == ui.Super {
			a, b := other.TextSelection()
			boundary := choose(dir < 0, 0, utf8.RuneCountInString(text()))
			if a != boundary || b != boundary {
				return false
			}
		}
		step(dir)
		return true
	}
}

// itemReply is the owner's comment box, where "@" picks another bot. Its draft and picks stay
// until the comment is posted.
func (v *view) itemReply(key string, draft func() string, post func()) {
	v.itemReplyWithOpts(key, draft, nil, uikit.FieldOutlined, post, nil)
}

func (v *view) itemReplyWithOpts(key string, draft func() string, placeholder func() string, variant uikit.FieldVariant, post func(), closeFn *func()) *ui.TextAreaElement {
	s, p := v.s, v.p
	value, changed := control(v, draft, func(text string) { s.Drafts[key] = text })
	picks := s.picks[key]
	if picks == nil {
		if s.picks == nil {
			s.picks = map[string]*uikit.MentionPicks{}
		}
		picks = &uikit.MentionPicks{}
		s.picks[key] = picks
	}
	offered := func() []uikit.MentionCandidate {
		if v.cb.Mentions == nil {
			return nil
		}
		return v.cb.Mentions(v.botID)
	}
	var picker *uikit.MentionPicker
	field := ui.TextAreaBase(value).Placeholder("Add a comment…")
	field.Label("Reply to item").Style(fill, style.MinWidth(0),
		style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary), style.PlaceholderColor(p.TextMuted))
	if variant == uikit.FieldBorderless {
		field.FocusRing(false)
	} else {
		win := ui.Current().Size()
		field.Lines(1, 8).Style(style.Padding(6, 8), style.MaxHeight(func() float32 { return max(32, win.Get().Height/4) }),
			style.Background(p.BgInput), style.BorderWidth(1), style.BorderColor(p.Border), style.Radius(theme.RadiusMD))
	}
	if placeholder != nil {
		field.Placeholder(placeholder)
	}
	sync := func() {
		_, caret := field.TextSelection()
		picks.Sync(value.Peek(), caret)
	}
	picker = uikit.NewMentionPicker(uikit.MentionSource{
		Candidates: offered,
		Text:       value.Peek,
		Selection:  field.TextSelection,
		Composing:  field.Composing,
		Done: func(start, caret int) bool {
			sync()
			return picks.Ends(value.Peek(), start, caret)
		},
		Replace: func(start, end int, text string) {
			field.ReplaceText(start, end, text)
			changed(value.Peek())
		},
		Picked: func(start int, c uikit.MentionCandidate) {
			_, caret := field.TextSelection()
			picks.Add(value.Peek(), uikit.MentionPick{Start: start, End: start + 1 + utf8.RuneCountInString(c.Name), ID: c.ID, Name: c.Name}, caret)
		},
	})
	if closeFn != nil {
		*closeFn = picker.Close
		v.answerInBox = func(words string) {
			field.Focus()
			current := value.Peek()
			end := utf8.RuneCountInString(current)
			field.SetTextSelection(end, end)
			if words != "" {
				if last, _ := utf8.DecodeLastRuneInString(current); current != "" && !unicode.IsSpace(last) {
					words = " " + words
				}
				field.ReplaceText(end, end, words+" ")
				changed(value.Peek())
			}
		}
	}
	field.OnChange(func() { changed(value.Peek()) })
	// Before the input takes a key, so that Enter picks rather than posts.
	field.OnTextKey(func(k ui.TextKey) bool {
		if field.Composing() {
			return false
		}
		if picker.Key(k.Key, k.Mods) {
			return true
		}
		if k.Mods == 0 && k.Key == ui.KeyEscape && (strings.TrimSpace(value.Peek()) != "" || s.itemFiles[itemFileScope{machine: v.bot().MachineID, key: key}] != nil) {
			return true
		}
		if uikit.InsertAltNewline(field, k) {
			return true
		}
		if k.Mods == 0 && k.Key == ui.KeyEnter {
			post()
			return true
		}
		if v.itemTextKey != nil && v.itemTextKey(k) {
			return true
		}
		picks.Key(k.Key, k.Mods)
		return false
	})
	field.TextRanges(func() []ui.TextRange {
		value.Get()
		picks.Rev.Track()
		s.Rev.Track()
		sync()
		if len(picks.List()) == 0 {
			return nil
		}
		return picks.Ranges(value.Peek(), offered(), p)
	})
	field.OnSubmit(post).Key(key)
	picker.Follow(field.Element)
	ui.Watch(value.Get, func(_, _ string) {
		if _, kept := s.Drafts[key]; !kept {
			picks.Reset() // posted
		}
		sync()
		picker.Refresh()
	})
	picker.Render(field.Element, p)
	hint := ui.NewMemo(func() string {
		value.Get()
		picks.Rev.Track()
		s.Rev.Track()
		sync()
		if len(picks.List()) == 0 {
			return ""
		}
		return picks.Hint(value.Peek(), offered())
	})
	ui.Show(func() bool { return hint.Get() != "" }, func() { ui.Text(hint.Get).Style(v.small(p.TextMuted)) })
	return field
}
