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
		if s.Address == addr || (addr == "" && s.Address != "") {
			recorded = s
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
		if live.BotID == "" && recorded.BotID != "" {
			if byBot := v.cb.ResolveSender("bot:" + recorded.BotID); byBot.Name != "" {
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
		ui.DynamicOn(func() string {
			info := getInfo()
			return info.BotID + "|" + info.Agent + "|" + info.Name
		}, func(string) {
			renderSenderAvatar(ui.Untrack(getInfo), 18, p)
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
		return strings.TrimSpace(orcarpc.StripQuietBotMarker(msgMemo.Get().Body))
	})
	folds := ui.NewMemo(func() bool { return cleanBody.Get() != "" })
	open := follow(s, func() bool { return folds.Get() && s.open(r.id, false) })

	ui.Column().Style(style.Width(style.Fill), style.Padding(5, 0, 5, 0), style.Gap(4)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(theme.ControlSM), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Text(verb).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
			r.renderSenderBadge(addr, senderInfo)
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
				style.Margin(2, 0, 2, 6),
				style.Padding(8, 12),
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
				markdown.View(cleanBody, &s.MDOpts).Style(style.Width(style.Fill))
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
							markdown.View(bodyText, &s.MDOpts).Style(style.Width(style.Fill))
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
						markdown.View(reqBody, &s.MDOpts).Style(style.Width(style.Fill))
					})
				})
				ui.Show(func() bool { return answerText.Get() != "" }, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
						ui.Text(func() string { return targetInfo().Name + " replied" }).
							Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextSecondary))
						markdown.View(answerText, &s.MDOpts).Style(style.Width(style.Fill))
					})
				})
			})
		})
	})
}
