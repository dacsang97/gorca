package chatpane

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// SenderInfo is live metadata resolved by the host for an orchestration sender or target bot
// (such as "orca_session_id:<sid>", "bot:<id>", or "term_<handle>").
type SenderInfo struct {
	Name         string
	Agent        string
	Bot          bool
	BotID        string
	ChatID       string
	Working      bool
	Failed       bool
	RenderAvatar func(size float32) bool
}

type parsedAgentMail struct {
	messages []orcarpc.ChatMailEnvelope
	senders  []orcarpc.ChatMessageSender
}

func (r item) parseMailMemo() *ui.Memo[parsedAgentMail] {
	return rx.DeriveDeep(func() parsedAgentMail {
		body := r.body()
		orch, senders, ok := orcarpc.ParseAgentMailBody(body)
		if !ok || orch == nil {
			return parsedAgentMail{}
		}
		return parsedAgentMail{messages: orch.Messages, senders: senders}
	}, &r.s.shown)
}

func mailKindVerb(typ string) string {
	switch strings.TrimSpace(typ) {
	case "task":
		return "Task from"
	case "handoff":
		return "Handed off by"
	case "question":
		return "Asked by"
	case "escalation":
		return "Escalated by"
	case "answer":
		return "Reply from"
	case "worker_done":
		return "Worker finished"
	case "item":
		return "Item update from"
	default:
		return "Note from"
	}
}

func mailTypeChip(typ string) string {
	switch strings.TrimSpace(typ) {
	case "task":
		return "Task"
	case "handoff":
		return "Handoff"
	case "question":
		return "Question"
	case "escalation":
		return "Escalation"
	case "answer":
		return "Reply"
	case "worker_done":
		return "Worker report"
	case "item":
		return "Item"
	default:
		return "Note"
	}
}

func mailTypeAccented(typ string) bool {
	switch strings.TrimSpace(typ) {
	case "task", "handoff", "question", "escalation":
		return true
	default:
		return false
	}
}

func stripDuplicateSubjectHeading(subject, body string) string {
	sub := strings.TrimSpace(subject)
	b := strings.TrimSpace(body)
	if sub == "" || b == "" {
		return b
	}
	first, rest, hasMore := strings.Cut(b, "\n")
	cleanFirst := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(first), "#"))
	if strings.EqualFold(cleanFirst, sub) {
		if !hasMore {
			return ""
		}
		return strings.TrimSpace(rest)
	}
	return b
}

func friendlySenderFallback(addr, recorded string) string {
	if s := strings.TrimSpace(recorded); s != "" && s != addr {
		return s
	}
	addr = strings.TrimSpace(addr)
	switch {
	case addr == "owner":
		return "Owner"
	case addr == "coordinator":
		return "Coordinator"
	case strings.HasPrefix(addr, "term_"):
		return "Worker"
	case strings.HasPrefix(addr, "orca_session_id:"):
		return "Bot"
	case strings.HasPrefix(addr, "bot:"):
		return strings.TrimSpace(strings.TrimPrefix(addr, "bot:"))
	case addr != "":
		return addr
	default:
		return "Agent"
	}
}

func oneLinePreview(subject, body string, maxRunes int) string {
	if s := strings.TrimSpace(subject); s != "" {
		return clipRunes(s, maxRunes)
	}
	clean := strings.TrimSpace(orcarpc.StripQuietBotMarker(body))
	for line := range strings.SplitSeq(clean, "\n") {
		line = strings.TrimLeft(strings.TrimSpace(line), "#*- >`")
		line = strings.TrimSpace(line)
		if line != "" {
			return clipRunes(line, maxRunes)
		}
	}
	return ""
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:maxRunes])) + "…"
}

func (v *view) resolveMailSender(addr string, senders []orcarpc.ChatMessageSender, fallbackName string) SenderInfo {
	var recorded orcarpc.ChatMessageSender
	for _, s := range senders {
		sAddr := s.EffectiveAddress()
		if sAddr == addr || (addr == "" && sAddr != "") {
			recorded = s.Normalize()
			break
		}
	}
	var live SenderInfo
	if v.cb.ResolveSender != nil {
		key := addr
		if key == "" && recorded.BotID != "" {
			key = "bot:" + recorded.BotID
		}
		if key != "" {
			live = v.cb.ResolveSender(key)
		}
		if recorded.BotID != "" && (live.BotID == "" || live.RenderAvatar == nil) {
			if byBot := v.cb.ResolveSender("bot:" + recorded.BotID); byBot.Name != "" {
				if live.ChatID != "" && byBot.ChatID == "" {
					byBot.ChatID = live.ChatID
				}
				live = byBot
			}
		}
	}
	if live.Name == "" {
		live.Name = friendlySenderFallback(addr, firstNonEmptyString(recorded.Name, fallbackName))
	}
	if live.Agent == "" {
		live.Agent = recorded.Agent
	}
	if !live.Bot && (recorded.Bot || recorded.BotID != "" || strings.HasPrefix(addr, "orca_session_id:")) {
		live.Bot = true
	}
	if live.BotID == "" {
		live.BotID = recorded.BotID
	}
	if live.ChatID == "" {
		live.ChatID = recorded.ChatID
		if live.ChatID == "" && strings.HasPrefix(addr, "orca_session_id:") {
			live.ChatID = strings.TrimPrefix(addr, "orca_session_id:")
		}
	}
	return live
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func renderSenderAvatar(info SenderInfo, size float32, p theme.Palette) {
	if info.RenderAvatar != nil && info.RenderAvatar(size) {
		return
	}
	if info.Agent != "" {
		icons.RenderAgent(info.Agent, max(size-2, 12), p.TextSecondary)
		return
	}
	glyph := icons.Mail
	if info.Bot {
		glyph = icons.Bot
	}
	ui.Icon(glyph).Style(style.Width(max(size-2, 13)), style.Height(max(size-2, 13)), style.TextColor(p.TextMuted), style.NoShrink(true))
}

func (v *view) renderSenderBadge(addr string, getInfo func() SenderInfo) {
	p := v.p
	canOpen := func() bool {
		if v.cb.OpenSender == nil {
			return false
		}
		info := getInfo()
		return info.BotID != "" || info.ChatID != "" || strings.HasPrefix(addr, "term_")
	}
	content := func() {
		type avatar struct {
			id, agent, name string
			size            float32
		}
		ui.DynamicOn(func() avatar {
			info := getInfo()
			size := float32(18)
			if v.post == nil && v.bot.Get() != "" {
				size = 14
			}
			return avatar{info.BotID, info.Agent, info.Name, size}
		}, func(a avatar) {
			renderSenderAvatar(ui.Untrack(getInfo), a.size, p)
		})
		ui.Show(func() bool { return getInfo().Working }, func() {
			uikit.Spinner(10, p.UrgencyWorking)
		})
		ui.Show(func() bool { return !getInfo().Working && getInfo().Failed }, func() {
			ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.Background(p.Danger), style.NoShrink(true))
		})
		ui.Text(func() string { return getInfo().Name }).
			Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.NoShrink(true))
	}
	ui.DynamicOn(canOpen, func(clickable bool) {
		look := style.Of(style.Gap(5), style.Align(style.Center), style.Padding(2, 5), style.MarginLeft(-5), style.Radius(theme.RadiusSM), style.NoShrink(true))
		if !clickable {
			ui.Row().Style(look).Children(content)
			return
		}
		lit := style.Background(p.FillTertiary)
		ui.ButtonBase().
			Label(func() string { return "Open " + getInfo().Name }).
			Tooltip(func() string { return "Open " + getInfo().Name }).
			Style(look, style.Cursor(style.CursorPointer), style.Hover(lit), style.FocusVisible(lit), theme.ButtonTransition).
			OnClick(func() {
				info := ui.Untrack(getInfo)
				v.cb.OpenSender(addr, info.BotID, info.ChatID)
			}).
			Children(content)
	})
}

// renderAgentMail renders incoming bot/worker orchestration mail as a left-aligned Orca timeline
// event card (SingleAgentMessageCard for 1 message, FoldedMailCard for bursts of 2+ messages),
// hiding prompt-injection fencing and raw session IDs.
func (r item) renderAgentMail() {
	s, p := r.s, r.p
	parsed := r.parseMailMemo()
	ui.DynamicOn(func() int { return len(parsed.Get().messages) }, func(count int) {
		if count == 0 {
			return
		}
		if count == 1 {
			r.renderSingleAgentMail(parsed)
			return
		}
		r.renderFoldedAgentMail(parsed, count)
	})
	_ = p
	_ = s
}

func (r item) renderSingleAgentMail(parsed *ui.Memo[parsedAgentMail]) {
	s, p := r.s, r.p
	msgMemo := rx.DeriveDeep(func() orcarpc.ChatMailEnvelope {
		msgs := parsed.Get().messages
		if len(msgs) == 0 {
			return orcarpc.ChatMailEnvelope{}
		}
		return msgs[0]
	}, &s.shown)
	addr := ui.Untrack(msgMemo.Get).From
	senderInfo := func() SenderInfo {
		pm := parsed.Get()
		m := msgMemo.Get()
		return r.resolveMailSender(m.From, pm.senders, m.FromName)
	}
	verb := ui.NewMemo(func() string { return mailKindVerb(msgMemo.Get().Type) })
	preview := ui.NewMemo(func() string {
		m := msgMemo.Get()
		return oneLinePreview(m.Subject, m.Body, 88)
	})
	cleanBody := ui.NewMemo(func() string {
		m := msgMemo.Get()
		raw := strings.TrimSpace(orcarpc.StripQuietBotMarker(m.Body))
		return stripDuplicateSubjectHeading(m.Subject, raw)
	})
	hasContent := ui.NewMemo(func() bool {
		return cleanBody.Get() != "" || strings.TrimSpace(msgMemo.Get().Subject) != ""
	})
	folds := ui.NewMemo(func() bool { return cleanBody.Get() != "" })
	open := follow(s, func() bool { return folds.Get() && s.open(r.id, false) })

	ui.Column().Style(style.Width(style.Fill), style.Padding(5, 0, 5, 0), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlSM), style.Gap(6), style.Align(style.Center)).Children(func() {
			compact := func() bool {
				typ := msgMemo.Get().Type
				return r.post == nil && r.bot.Get() != "" && senderInfo().Bot && (typ == "note" || typ == "handoff" || typ == "item")
			}
			ui.Show(func() bool { return !compact() }, func() {
				ui.Text(verb).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			})
			r.renderSenderBadge(addr, senderInfo)
			ui.DynamicOn(func() string {
				if compact() {
					return ""
				}
				return msgMemo.Get().Type
			}, func(typ string) {
				chip := mailTypeChip(typ)
				if typ == "" || chip == "Note" || chip == "" {
					return
				}
				accent := mailTypeAccented(typ)
				bg := p.FillTertiary
				fg := p.TextSecondary
				if accent {
					bg = p.Accent.Alpha(0.14)
					fg = p.Accent
				}
				ui.Row().Style(style.Padding(1, 6), style.Radius(theme.RadiusPill), style.Background(bg), style.NoShrink(true)).Children(func() {
					ui.Text(chip).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(fg), style.SingleLine(true))
				})
			})
			ui.DynamicOn(folds.Get, func(canFold bool) {
				toggleLabel := func() string {
					if preview.Get() != "" {
						return preview.Get()
					}
					return "Show message"
				}
				line := rowLine(toggleLabel, canFold).Style(style.Grow(1), style.MinWidth(0))
				if canFold {
					line.OnClick(r.toggle)
				}
				line.Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						ui.Show(func() bool { return preview.Get() != "" }, func() {
							ui.Show(func() bool { return !compact() }, func() {
								ui.Text("·").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.NoShrink(true))
							})
							ui.Text(preview).Style(style.FontSize(theme.FontBase), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"), rowInk(p.TextSecondary, p.TextPrimary), style.When(compact, style.FontSize(theme.FontMD), rowInk(p.TextMuted, p.TextPrimary)))
						})
						ui.Box().Style(style.Grow(1))
						r.renderCame("")
						if canFold {
							chevron(open, p)
						}
					})
				})
			})
		})
		_ = hasContent
		ui.Show(open, func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.Margin(2, 0, 2, 6),
				style.Padding(9, 13),
				style.Gap(6),
				style.Radius(theme.RadiusMD),
				style.Background(p.BgPanel),
				style.BorderWidth(1),
				style.BorderColor(p.BorderSubtle),
			).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(msgMemo.Get().Subject) != "" }, func() {
					ui.Text(func() string { return msgMemo.Get().Subject }).
						Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary)).
						Selectable()
				})
				ui.Show(func() bool { return cleanBody.Get() != "" }, func() {
					markdown.View(s.itemLinks(cleanBody.Get), &s.MDOpts).Style(style.Width(style.Fill))
				})
			})
		})
	})
}

func (r item) renderFoldedAgentMail(parsed *ui.Memo[parsedAgentMail], count int) {
	s, p := r.s, r.p
	open := follow(s, func() bool { return s.open(r.id, false) })
	senderSummary := ui.NewMemo(func() string {
		pm := parsed.Get()
		var names []string
		seen := map[string]bool{}
		for _, m := range pm.messages {
			info := r.resolveMailSender(m.From, pm.senders, m.FromName)
			if info.Name != "" && !seen[info.Name] {
				seen[info.Name] = true
				names = append(names, info.Name)
			}
		}
		if len(names) == 0 {
			return "Agents"
		}
		return strings.Join(names, ", ")
	})
	countLabel := fmt.Sprintf("%d messages", count)

	ui.Column().Style(style.Width(style.Fill), style.Padding(5, 0, 5, 0), style.Gap(6)).Children(func() {
		btn := rowLine(func() string { return "Mail from " + senderSummary.Get() + " (" + countLabel + ")" }, true).OnClick(r.toggle)
		btn.Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlSM), style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Mail).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text("Mail from").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
				ui.Text(senderSummary).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"), rowInk(p.TextPrimary, p.TextPrimary))
				ui.Row().Style(style.Padding(1, 7), style.Radius(theme.RadiusPill), style.Background(p.FillTertiary), style.NoShrink(true)).Children(func() {
					ui.Text(countLabel).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.SingleLine(true))
				})
				ui.Box().Style(style.Grow(1))
				r.renderCame("")
				chevron(open, p)
			})
		})
		ui.Show(open, func() {
			pm := ui.Untrack(parsed.Get)
			ui.Column().Style(style.Width(style.Fill), style.Padding(2, 0, 2, rowIndent), style.Gap(8)).Children(func() {
				for idx := range pm.messages {
					i := idx
					msgKey := fmt.Sprintf("%s:mail:%d", r.id, i)
					itemOpen := follow(s, func() bool { return s.open(msgKey, true) })
					getEnv := func() orcarpc.ChatMailEnvelope {
						msgs := parsed.Get().messages
						if i < len(msgs) {
							return msgs[i]
						}
						return orcarpc.ChatMailEnvelope{}
					}
					addr := ui.Untrack(getEnv).From
					infoFn := func() SenderInfo {
						cur := parsed.Get()
						env := getEnv()
						return r.resolveMailSender(env.From, cur.senders, env.FromName)
					}
					bodyText := ui.NewMemo(func() string {
						return strings.TrimSpace(orcarpc.StripQuietBotMarker(getEnv().Body))
					})
					ui.Column().Style(
						style.Width(style.Fill),
						style.Padding(8, 12),
						style.Gap(6),
						style.Radius(theme.RadiusMD),
						style.Background(p.BgPanel),
						style.BorderWidth(1),
						style.BorderColor(p.BorderSubtle),
					).Children(func() {
						ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
							r.renderSenderBadge(addr, infoFn)
							ui.Row().Style(style.Padding(1, 6), style.Radius(theme.RadiusPill), style.Background(p.FillTertiary), style.NoShrink(true)).Children(func() {
								ui.Text(func() string { return mailTypeChip(getEnv().Type) }).
									Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.SingleLine(true))
							})
							subToggle := rowLine(func() string {
								return firstNonEmptyString(getEnv().Subject, "Toggle message")
							}, true).Style(style.Grow(1), style.MinWidth(0)).OnClick(func() { s.toggle(msgKey, true) })
							subToggle.Children(func() {
								ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
									ui.Show(func() bool { return strings.TrimSpace(getEnv().Subject) != "" }, func() {
										ui.Text(func() string { return getEnv().Subject }).
											Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"))
									})
									ui.Box().Style(style.Grow(1))
									chevron(itemOpen, p)
								})
							})
						})
						ui.Show(itemOpen, func() {
							markdown.View(s.itemLinks(bodyText.Get), &s.MDOpts).Style(style.Width(style.Fill))
						})
					})
				}
			})
		})
	})
}

// renderBotRequest renders an outgoing BotRequestCard ("Asked <Bot>" / "Handed to <Bot>" /
// "Not sent to <Bot>"), showing live status, clickable jump to the target bot's chat, and
// expandable request & reply Markdown (matching Orca's NativeChatBotRequestCard).
func (r item) renderBotRequest() {
	s, p := r.s, r.p
	reqMemo := rx.DeriveDeep(func() orcarpc.ChatBotRequest {
		if req := r.body().BotRequest; req != nil {
			return *req
		}
		return orcarpc.ChatBotRequest{}
	}, &s.shown)

	type liveBotOutcome struct {
		outcome   string
		chatID    string
		answer    string
		settled   bool
		delivered bool
		loaded    bool
	}
	liveOutcome := ui.NewSignal(liveBotOutcome{})

	// Poll bots.request.outcome while the request has a messageId and has not settled yet.
	initReq := ui.Untrack(reqMemo.Get)
	alreadyInTranscript := initReq.MessageID != "" && (s.tl.botAnswers[initReq.MessageID] != "" || s.tl.botOutcomes[initReq.MessageID] != "")
	if initReq.MessageID != "" && initReq.Refusal == "" && !alreadyInTranscript && r.cb.LoadBotRequestOutcome != nil {
		var cancelTimer func()
		disposed := false
		errAttempts := 0
		var fetch func()
		fetch = func() {
			if disposed {
				return
			}
			cur := ui.Untrack(reqMemo.Get)
			if s.tl.botAnswers[cur.MessageID] != "" || s.tl.botOutcomes[cur.MessageID] != "" {
				return
			}
			r.cb.LoadBotRequestOutcome(firstNonEmptyString(cur.ToBotID, cur.ToBotName), cur.MessageID, func(res orcarpc.BotRequestOutcomeResult, err error) {
				if disposed {
					return
				}
				if err != nil {
					errAttempts++
					errStr := err.Error()
					if errAttempts >= 3 || strings.Contains(errStr, "not_found") || strings.Contains(errStr, "invalid_argument") || strings.Contains(errStr, "forbidden") {
						return
					}
					cancelTimer = r.c.After(time.Duration(errAttempts)*3*time.Second, fetch)
					return
				}
				errAttempts = 0
				liveOutcome.Set(liveBotOutcome{
					outcome:   res.Outcome,
					chatID:    res.ChatID,
					answer:    res.Answer,
					settled:   res.Settled,
					delivered: res.Delivered,
					loaded:    true,
				})
				if res.Settled {
					return
				}
				cancelTimer = r.c.After(2500*time.Millisecond, fetch)
			})
		}
		cancelTimer = r.c.After(0, fetch)
		ui.OnCleanup(func() {
			disposed = true
			if cancelTimer != nil {
				cancelTimer()
			}
		})
	}

	targetAddr := "bot:" + firstNonEmptyString(initReq.ToBotID, initReq.ToBotName)
	targetInfo := func() SenderInfo {
		req := reqMemo.Get()
		key := "bot:" + firstNonEmptyString(req.ToBotID, req.ToBotName)
		var info SenderInfo
		if r.cb.ResolveSender != nil {
			info = r.cb.ResolveSender(key)
		}
		info.Bot = true
		if info.BotID == "" {
			info.BotID = req.ToBotID
		}
		if info.Name == "" {
			info.Name = firstNonEmptyString(req.ToBotName, req.ToBotID, "Bot")
		}
		if out := liveOutcome.Get(); out.chatID != "" {
			info.ChatID = out.chatID
		} else if req.ChatID != "" {
			info.ChatID = req.ChatID
		}
		return info
	}

	answerText := ui.NewMemo(func() string {
		req := reqMemo.Get()
		if out := liveOutcome.Get(); strings.TrimSpace(out.answer) != "" {
			return strings.TrimSpace(orcarpc.StripQuietBotMarker(out.answer))
		}
		s.shown.Track()
		if ans := s.tl.botAnswers[req.MessageID]; strings.TrimSpace(ans) != "" {
			return strings.TrimSpace(ans)
		}
		return ""
	})

	effectiveOutcome := ui.NewMemo(func() string {
		req := reqMemo.Get()
		if req.Refusal != "" {
			return "refused:" + req.Refusal
		}
		if out := liveOutcome.Get(); out.outcome != "" {
			return out.outcome
		}
		s.shown.Track()
		if o := s.tl.botOutcomes[req.MessageID]; o != "" {
			return o
		}
		if answerText.Get() != "" {
			return "answered"
		}
		return ""
	})

	isWorking := ui.NewMemo(func() bool {
		req := reqMemo.Get()
		if req.Refusal != "" || req.MessageID == "" {
			return false
		}
		if effectiveOutcome.Get() != "" {
			return false
		}
		if out := liveOutcome.Get(); out.loaded {
			return !out.settled
		}
		return targetInfo().Working
	})

	verb := ui.NewMemo(func() string {
		req := reqMemo.Get()
		out := effectiveOutcome.Get()
		switch {
		case req.Refusal == "bot_paused":
			return "Paused — queued for"
		case req.Refusal == "bots_disabled":
			return "Bots off — not sent to"
		case req.Refusal != "":
			return "Not sent to"
		case strings.HasPrefix(out, "could_not_finish") || out == "cancelled":
			return "Could not finish —"
		case out == "unanswered":
			return "No answer from"
		case isWorking.Get():
			if req.Purpose == "handoff" {
				return "Handing to"
			}
			return "Asking"
		case req.Purpose == "handoff":
			return "Handed to"
		default:
			return "Asked"
		}
	})

	preview := ui.NewMemo(func() string {
		req := reqMemo.Get()
		return oneLinePreview(req.Subject, req.Body, 84)
	})
	reqBody := ui.NewMemo(func() string {
		return strings.TrimSpace(reqMemo.Get().Body)
	})
	folds := ui.NewMemo(func() bool {
		return answerText.Get() != "" || reqBody.Get() != ""
	})
	open := follow(s, func() bool {
		return folds.Get() && s.open(r.id, false)
	})

	ui.Column().Style(style.Width(style.Fill), style.Padding(5, 0, 5, 0), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlSM), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.DynamicOn(func() string {
				req := reqMemo.Get()
				if req.Refusal != "" && req.Refusal != "bot_paused" {
					return "error"
				}
				out := effectiveOutcome.Get()
				if strings.HasPrefix(out, "could_not_finish") || out == "cancelled" || out == "unanswered" {
					return "warn"
				}
				if isWorking.Get() {
					return "working"
				}
				return "send"
			}, func(state string) {
				switch state {
				case "error":
					ui.Icon(icons.CircleX).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.Danger), style.NoShrink(true))
				case "warn":
					ui.Icon(icons.TriangleAlert).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.Warning), style.NoShrink(true))
				case "working":
					uikit.Spinner(rowGlyph, p.UrgencyWorking)
				default:
					ui.Icon(icons.Send).Style(style.Width(rowGlyph-1), style.Height(rowGlyph-1), style.TextColor(p.TextMuted), style.NoShrink(true))
				}
			})
			ui.Text(verb).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			r.renderSenderBadge(targetAddr, targetInfo)
			ui.DynamicOn(folds.Get, func(canFold bool) {
				line := rowLine(func() string {
					return firstNonEmptyString(preview.Get(), "Bot request details")
				}, canFold).Style(style.Grow(1), style.MinWidth(0))
				if canFold {
					line.OnClick(r.toggle)
				}
				line.Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						ui.Show(func() bool { return preview.Get() != "" }, func() {
							ui.Text("·").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.NoShrink(true))
							ui.Text(preview).Style(style.FontSize(theme.FontBase), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"), rowInk(p.TextSecondary, p.TextPrimary))
						})
						ui.Show(func() bool { return answerText.Get() != "" }, func() {
							ui.Row().Style(style.Padding(1, 6), style.Radius(theme.RadiusPill), style.Background(p.FillTertiary), style.NoShrink(true)).Children(func() {
								ui.Text("Answered").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.SingleLine(true))
							})
						})
						ui.Box().Style(style.Grow(1))
						r.renderCame("")
						if canFold {
							chevron(open, p)
						}
					})
				})
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.Margin(2, 0, 2, rowIndent),
				style.Padding(8, 12),
				style.Gap(8),
				style.Radius(theme.RadiusMD),
				style.Background(p.BgPanel),
				style.BorderWidth(1),
				style.BorderColor(p.BorderSubtle),
			).Children(func() {
				ui.Show(func() bool { return reqBody.Get() != "" }, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
						ui.Text("Request").Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextMuted))
						markdown.View(s.itemLinks(reqBody.Get), &s.MDOpts).Style(style.Width(style.Fill))
					})
				})
				ui.Show(func() bool { return answerText.Get() != "" }, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
						ui.Text(func() string { return targetInfo().Name + " replied" }).
							Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary))
						markdown.View(s.itemLinks(answerText.Get), &s.MDOpts).Style(style.Width(style.Fill))
					})
				})
			})
		})
	})
}

// renderBotReplyCard renders a synthesized outgoing reply card in a child bot's chat timeline
// when the bot answered an incoming request via `orchestration reply` and ended its turn quietly.
func (r item) renderBotReplyCard() {
	s, p := r.s, r.p
	repMemo := rx.DeriveDeep(func() orcarpc.ChatBotReply {
		if rep := r.body().BotReplyCard; rep != nil {
			return *rep
		}
		return orcarpc.ChatBotReply{}
	}, &s.shown)
	initRep := ui.Untrack(repMemo.Get)
	targetAddr := firstNonEmptyString(initRep.ToAddress, "bot:"+firstNonEmptyString(initRep.ToBotID, initRep.ToName))
	targetInfo := func() SenderInfo {
		rep := repMemo.Get()
		var info SenderInfo
		if r.cb.ResolveSender != nil {
			if rep.ToAddress != "" {
				info = r.cb.ResolveSender(rep.ToAddress)
			}
			if (info.BotID == "" || info.RenderAvatar == nil) && rep.ToBotID != "" {
				if byBot := r.cb.ResolveSender("bot:" + rep.ToBotID); byBot.Name != "" {
					if info.ChatID != "" && byBot.ChatID == "" {
						byBot.ChatID = info.ChatID
					}
					info = byBot
				}
			}
		}
		if info.BotID == "" {
			info.BotID = rep.ToBotID
		}
		if info.ChatID == "" {
			info.ChatID = rep.ChatID
		}
		if info.Name == "" {
			info.Name = friendlySenderFallback(rep.ToAddress, rep.ToName)
		}
		if info.BotID != "" || strings.HasPrefix(rep.ToAddress, "orca_session_id:") {
			info.Bot = true
		}
		return info
	}
	preview := ui.NewMemo(func() string {
		rep := repMemo.Get()
		return oneLinePreview(rep.Subject, rep.Body, 84)
	})
	bodyText := ui.NewMemo(func() string {
		rep := repMemo.Get()
		return stripDuplicateSubjectHeading(rep.Subject, strings.TrimSpace(orcarpc.StripQuietBotMarker(rep.Body)))
	})
	folds := ui.NewMemo(func() bool { return bodyText.Get() != "" })
	open := follow(s, func() bool { return folds.Get() && s.open(r.id, false) })

	ui.Column().Style(style.Width(style.Fill), style.Padding(5, 0, 5, 0), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlSM), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Send).Style(style.Width(rowGlyph-1), style.Height(rowGlyph-1), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text("Replied to").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			r.renderSenderBadge(targetAddr, targetInfo)
			ui.DynamicOn(folds.Get, func(canFold bool) {
				line := rowLine(func() string {
					return firstNonEmptyString(preview.Get(), "Reply details")
				}, canFold).Style(style.Grow(1), style.MinWidth(0))
				if canFold {
					line.OnClick(r.toggle)
				}
				line.Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						ui.Show(func() bool { return preview.Get() != "" }, func() {
							ui.Text("·").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.NoShrink(true))
							ui.Text(preview).Style(style.FontSize(theme.FontBase), style.SingleLine(true), style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"), rowInk(p.TextSecondary, p.TextPrimary))
						})
						ui.Box().Style(style.Grow(1))
						r.renderCame("")
						if canFold {
							chevron(open, p)
						}
					})
				})
			})
		})
		ui.Show(open, func() {
			ui.Column().Style(
				style.Width(style.Fill),
				style.Margin(2, 0, 2, rowIndent),
				style.Padding(9, 13),
				style.Gap(6),
				style.Radius(theme.RadiusMD),
				style.Background(p.BgPanel),
				style.BorderWidth(1),
				style.BorderColor(p.BorderSubtle),
			).Children(func() {
				ui.Show(func() bool { return strings.TrimSpace(repMemo.Get().Subject) != "" }, func() {
					ui.Text(func() string { return repMemo.Get().Subject }).
						Style(style.FontSize(theme.FontSM+0.5), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary)).
						Selectable()
				})
				markdown.View(s.itemLinks(bodyText.Get), &s.MDOpts).Style(style.Width(style.Fill))
			})
		})
	})
}

// renderBotCreateOffer renders an Orca `bot-create-offer` proposal card (`gorca bot create --offer`)
// with a 1-click "Create bot" action for the owner.
func (r item) renderBotCreateOffer() {
	s, p := r.s, r.p
	offerMemo := rx.DeriveDeep(func() orcarpc.ChatBotCreateOffer {
		if of := r.body().BotCreateOfferOf(); of != nil {
			return *of
		}
		return orcarpc.ChatBotCreateOffer{}
	}, &s.shown)
	creating := ui.NewSignal(false)
	createdRemote := ui.NewSignal("")
	existingBot := func() SenderInfo {
		if offerMemo.Get().Proposal.Destination != nil {
			return SenderInfo{}
		}
		name := strings.TrimSpace(offerMemo.Get().Proposal.Name)
		if name == "" || r.cb.ResolveSender == nil {
			return SenderInfo{}
		}
		info := r.cb.ResolveSender("bot:" + name)
		if strings.EqualFold(strings.TrimSpace(info.Name), name) && info.BotID != "" {
			return info
		}
		return SenderInfo{}
	}

	ui.Column().Style(
		style.Width(style.Fill),
		style.Margin(4, 0, 4, 0),
		style.Padding(11, 14),
		style.Gap(8),
		style.Radius(theme.RadiusMD),
		style.Background(p.BgPanel),
		style.BorderWidth(1),
		style.BorderColor(p.BorderSubtle),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Icon(icons.Bot).Style(style.Width(16), style.Height(16), style.TextColor(p.Accent), style.NoShrink(true))
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
					ui.Text(func() string { return offerMemo.Get().Proposal.Name }).
						Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
					ui.Show(func() bool { return offerMemo.Get().Proposal.Agent != "" }, func() {
						ui.Row().Style(style.Padding(1, 7), style.Radius(theme.RadiusPill), style.Background(p.FillTertiary)).Children(func() {
							ui.Text(func() string {
								prop := offerMemo.Get().Proposal
								parts := []string{orcarpc.AgentCLIName(prop.Agent)}
								if prop.Launch != nil && prop.Launch.Model != "" {
									parts = append(parts, prop.Launch.Model)
								}
								if prop.Launch != nil && prop.Launch.Options["effort"] != "" {
									parts = append(parts, prop.Launch.Options["effort"])
								}
								return strings.Join(parts, " · ")
							}).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.SingleLine(true))
						})
					})
				})
				ui.Show(func() bool { return offerMemo.Get().Proposal.Destination != nil }, func() {
					ui.Text(func() string {
						if d := offerMemo.Get().Proposal.Destination; d != nil {
							return "On " + d.Label
						}
						return ""
					}).Style(style.FontSize(theme.FontSM), style.TextColor(p.Accent))
				})
				ui.Text(func() string { return offerMemo.Get().Proposal.Purpose }).
					Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextSecondary)).
					Selectable()
			})
			ui.DynamicOn(func() bool {
				return existingBot().BotID != "" || createdRemote.Get() != "" && createdRemote.Get() == offerMemo.Get().OfferID
			}, func(created bool) {
				if created {
					if r.cb.OpenSender != nil && offerMemo.Get().Proposal.Destination == nil {
						lit := style.Background(p.FillSecondary)
						ui.ButtonBase().
							Label(func() string { return "Open " + offerMemo.Get().Proposal.Name }).
							Style(style.Padding(4, 10), style.Radius(theme.RadiusSM), style.Background(p.FillTertiary), style.Cursor(style.CursorPointer), style.Hover(lit), theme.ButtonTransition).
							OnClick(func() {
								ex := ui.Untrack(existingBot)
								r.cb.OpenSender("bot:"+ex.BotID, ex.BotID, ex.ChatID)
							}).
							Children(func() {
								ui.Text("Open bot").Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true))
							})
					} else {
						ui.Row().Style(style.Padding(3, 9), style.Radius(theme.RadiusPill), style.Background(p.FillTertiary)).Children(func() {
							ui.Text("Created").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextSecondary), style.SingleLine(true))
						})
					}
					return
				}
				if r.cb.OnAcceptBotOffer == nil {
					return
				}
				uikit.Button(func() string {
					if creating.Get() {
						return "Creating…"
					}
					return "Create bot"
				}, p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: creating.Get,
				}).OnClick(func() {
					if ui.Untrack(creating.Get) {
						return
					}
					creating.Set(true)
					resetTimer := r.c.After(5*time.Second, func() {
						creating.Set(false)
					})
					offer := ui.Untrack(offerMemo.Get)
					r.cb.OnAcceptBotOffer(offer, func() {
						if offer.Proposal.Destination != nil {
							createdRemote.Set(offer.OfferID)
						}
						if resetTimer != nil {
							resetTimer()
						}
						creating.Set(false)
					})
				})
			})
		})
		ui.Show(func() bool {
			prop := offerMemo.Get().Proposal
			return prop.Watches != "" || prop.Does != "" || prop.Reports != ""
		}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(4, 0, 0, 24), style.Gap(2)).Children(func() {
				ui.Show(func() bool { return offerMemo.Get().Proposal.Watches != "" }, func() {
					ui.Text(func() string { return "Watches: " + offerMemo.Get().Proposal.Watches }).
						Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted)).Selectable()
				})
				ui.Show(func() bool { return offerMemo.Get().Proposal.Does != "" }, func() {
					ui.Text(func() string { return "Does: " + offerMemo.Get().Proposal.Does }).
						Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted)).Selectable()
				})
				ui.Show(func() bool { return offerMemo.Get().Proposal.Reports != "" }, func() {
					ui.Text(func() string { return "Reports: " + offerMemo.Get().Proposal.Reports }).
						Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted)).Selectable()
				})
			})
		})
	})
}
