package chatpane

import (
	"path/filepath"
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

// pictures are the files a message carries, by path.
func pictures(blocks []orcarpc.ChatBlock) []string {
	var out []string
	for _, b := range blocks {
		if b.Type != "image-ref" {
			continue
		}
		if b.Path != "" {
			out = append(out, b.Path)
		} else if b.URL != "" {
			out = append(out, b.URL)
		}
	}
	return out
}

// A user's message that may be long, by its length or its lines, folds to
// userFoldHeight once it is measured taller, fading out over userFoldFade.
const (
	userFoldBytes  = 600
	userFoldLines  = 8
	userFoldHeight = 176
	userFoldFade   = 28
)

// userFoldMask fades the end of a folded message.
var userFoldMask = ui.Mask{Image: ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{
	{Color: style.RGBA(0, 0, 0, 1), At: 0},
	{Color: style.RGBA(0, 0, 0, 1), At: 1 - float32(userFoldFade)/userFoldHeight},
	{Color: style.Transparent, At: 1},
}}}

func (r item) renderUser() {
	p := r.p
	type words struct {
		quoted bool
		quote  replyTarget
		own    string
		files  []string
	}
	said := rx.DeriveDeep(func() words {
		quote, rawOwn := splitReply(r.body().MessageText())
		own, files := splitAttachedFiles(rawOwn)
		if quote == nil {
			return words{own: own, files: files}
		}
		return words{quoted: true, quote: *quote, own: own, files: files}
	}, &r.s.shown)
	line := ui.Column().Style(style.Width(style.Fill), style.Padding(14, 0, 0, 0), style.Gap(2), style.Align(style.End)).Group()
	if r.nested {
		line.Style(style.PaddingBottom(6))
	}
	line.Children(func() {
		ui.Column().Style(style.MaxWidth(style.Percent(80)), style.Padding(9, 13), style.Gap(7), style.Radius(theme.RadiusLG), style.Background(p.ChatUser), style.BorderWidth(1), style.BorderColor(p.ChatUserBorder)).Children(func() {
			pics := func() []string { return pictures(r.body().Blocks) }
			ui.Show(func() bool { return len(pics()) > 0 }, func() {
				ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
					eachIndexed(pics, func(_ int, pic string) {
						r.renderSentPicture(pic)
					})
				})
			})
			files := func() []string { return said.Get().files }
			ui.Show(func() bool { return len(files()) > 0 }, func() {
				ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
					eachIndexed(files, func(_ int, fp string) {
						ui.Row().Style(style.Padding(4, 8), style.Gap(5), style.Radius(theme.RadiusSM), style.Background(p.FillTertiary), style.Align(style.Center)).
							Tooltip(fp).Children(func() {
							ui.Icon(icons.Paperclip).Style(style.Width(13), style.Height(13), style.TextColor(p.TextSecondary), style.NoShrink(true))
							ui.Text(filepath.Base(fp)).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
						})
					})
				})
			})
			ui.Show(func() bool { return said.Get().quoted }, func() {
				ui.Row().Style(style.MinWidth(0), style.Gap(theme.Space1), style.Align(style.Center)).Children(func() {
					renderQuote(func() replyTarget { return said.Get().quote }, p, false)
				})
			})
			ui.Show(func() bool { return said.Get().own != "" }, func() {
				r.renderUserText(ui.NewMemo(func() string { return said.Get().own }))
			})
		})
		if !r.nested {
			r.renderMessageActions(true, false)
		}
	})
}

func splitAttachedFiles(raw string) (string, []string) {
	if !strings.Contains(raw, "[Attached file: ") {
		return raw, nil
	}
	var kept, files []string
	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[Attached file: ") && strings.HasSuffix(trimmed, "]") {
			fp := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[Attached file: "), "]"))
			if fp != "" {
				files = append(files, fp)
				continue
			}
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), files
}

// renderUserText shows a user's words. A long message shows its start
// over the button that shows the rest.
func (r item) renderUserText(text *ui.Memo[string]) {
	s, p := r.s, r.p
	words := func() ui.Element {
		var t ui.Element
		if s.mentions != nil {
			t = ui.Spans(func() []ui.Span {
				s.shown.Track()
				return s.mentionSpans(text.Get(), p.Accent)
			})
		} else if len(orcarpc.BotMentions(ui.Untrack(text.Get))) > 0 {
			t = ui.Spans(func() []ui.Span { return linkSpans(text.Get(), p.Accent) })
		} else {
			t = ui.Text(text)
		}
		return t.Style(style.FontSize(theme.FontMD), style.LineHeight(1.45), style.TextColor(p.ChatText), style.NoShrink(true)).Selectable()
	}
	ui.Show(func() bool {
		t := text.Get()
		return len(t) > userFoldBytes || strings.Count(t, "\n") >= userFoldLines
	}, func() {
		open := follow(s, func() bool { return s.open(r.id, false) })
		clip := ui.Column()
		var whole ui.Reader[ui.Size]
		clip.Children(func() { whole = words().Size() })
		// Laid out whole under the clip, the text tells by its height
		// whether there is more of it. A message not yet laid out is taken
		// to fold, as most this long do.
		tall := ui.NewMemo(func() bool {
			h := whole.Get().Height
			return h <= 0 || h > userFoldHeight
		})
		folded := ui.NewMemo(func() bool { return tall.Get() && !open.Get() })
		clip.Style(style.When(folded, style.MaxHeight(userFoldHeight), style.Overflow(style.Clip)))
		ui.Watch(folded.Get, func(on, _ bool) {
			if on {
				clip.Mask(userFoldMask)
			} else {
				clip.Mask()
			}
		})
		ui.Show(tall, func() {
			uikit.Button(func() string {
				if open.Get() {
					return "Show less"
				}
				return "Show full message"
			}, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Style(style.AlignSelf(style.End)).OnClick(func() {
				folds := s.open(r.id, false)
				r.toggle()
				if folds && !r.nested {
					// Folded from its end, the message would leave the view.
					s.scrollToRow(r.id, 0)
				}
			})
		})
	}, func() { words() })
}

func (r item) renderAssistant() {
	s, p := r.s, r.p
	// A reply the agent may still add to takes no actions yet.
	acts := follow(s, func() bool {
		at, ok := s.tl.at[r.id]
		return !r.nested && ok && s.tl.closes[at] && (at != s.tl.latest || !s.f.working)
	})
	quietOnly := ui.NewMemo(func() bool {
		it := r.it.Get()
		return it.Body.State != "running" && len(pictures(it.Body.Blocks)) == 0 && orcarpc.IsQuietBotResult(it.Body.MessageText())
	})
	ui.Column().Style(style.Width(style.Fill), style.Padding(6, 0, 6, 0), style.Gap(8)).Group().Children(func() {
		ui.Show(quietOnly, func() {
			ui.Text("Nothing to report").Style(style.FontSize(theme.FontBase), style.TextColor(p.TextMuted))
		}, func() {
			text := r.textMemo(func(it *orcarpc.ChatItem) string {
				cleaned := it.Body.MessageText()
				if it.Body.State != "running" {
					cleaned = orcarpc.StripQuietBotMarker(cleaned)
				}
				return orcarpc.ReplaceBotMentions(cleaned, boldMention)
			})
			markdown.Stream(s.itemLinks(text.Get), r.settled(), &s.MDOpts).Style(style.Width(style.Fill))
			ui.Show(acts, func() {
				ui.DynamicOn(func() bool { return r.bot.Get() != "" }, func(bot bool) { r.renderMessageActions(false, bot) })
			})
		})
	})
}

// settled reports whether nothing more is written into the row.
func (r item) settled() *ui.Memo[bool] {
	return ui.NewMemo(func() bool { return r.body().State != "running" || !r.working.Get() })
}

// copiedFor is how long a copied message says so.
const copiedFor = 1500 * time.Millisecond

// copy puts text on the clipboard and has id say so for a moment.
func (v *view) copy(id, text string) {
	s, until := v.s, v.c.Now().Add(copiedFor)
	v.c.WriteClipboardThen(text, func(err error) {
		if err != nil {
			return
		}
		s.copiedUntil = until
		s.copied.Set(id)
		v.expireCopied()
	})
}

// expireCopied ends what the last copy says once its moment is over.
func (v *view) expireCopied() {
	s, until := v.s, v.s.copiedUntil
	if s.copied.Peek() == "" {
		return
	}
	v.c.After(max(until.Sub(v.c.Now()), 0), func() {
		if s.copiedUntil.Equal(until) {
			s.copied.Set("")
		}
	})
}

// renderMessageActions is the line under a message: copy it, bring it to
// the top of the chat, and when it came. It shows with the message hovered
// or holding the focus, and always under the latest reply. A line not shown
// keeps its room, so that showing it moves nothing. mine puts it under a
// user's bubble. A bot's reply goes as Orca's: Copy, Reply, Fork when
// offered, Scroll this message to top, then the time.
func (r item) renderMessageActions(mine, bot bool) {
	s, p := r.s, r.p
	// A message of pictures alone has no words to copy. An agent's visual
	// lines mean nothing outside the chat: copy and quote leave them out.
	text := r.textMemo(func(it *orcarpc.ChatItem) string {
		if mine {
			return it.Body.ShownText()
		}
		return withoutVisualDirectiveLines(it.Body.ShownText())
	})
	latest := follow(s, func() bool {
		at, ok := s.tl.at[r.id]
		return !mine && ok && at == s.tl.latest
	})
	lit := style.Opacity(1)
	line := ui.Row().Style(style.Height(theme.ControlXS), style.Gap(theme.Space1),
		style.Opacity(0), style.GroupHover(lit), style.GroupFocusWithin(lit), style.When(func() bool { return r.actionsShown || latest.Get() }, lit), fadeTransition)
	// The glyph of the outer button sits on the edge of the message.
	const inset = -5
	if mine {
		line.Style(style.MarginRight(inset))
	} else {
		line.Style(style.MarginLeft(inset))
	}
	line.Children(func() {
		reply := func() {
			ui.Show(func() bool { return text.Get() != "" && r.id != "" && r.canSend.Get() }, func() {
				uikit.ActionIcon(icons.ChatReply, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Reply to message", Tooltip: "Reply"}).OnClick(func() {
					at, ok := s.tl.at[r.id]
					if !ok {
						return
					}
					s.startReply(at, mine)
					if bot && s.reply != nil {
						s.reply.agent = textOf(r.cb.BotName)
						s.Rev.Touch()
					}
				})
			})
		}
		copyText := func() {
			ui.Show(func() bool { return text.Get() != "" }, func() {
				copied := ui.NewMemo(func() bool { return s.copied.Get() == r.id })
				uikit.ActionIcon(icons.Copy, p, uikit.ActionIconProps{Size: theme.SizeSM, Glyph: func() *ui.SVG {
					if copied.Get() {
						return icons.Check
					}
					return icons.Copy
				}, TitleFunc: func() string {
					if copied.Get() {
						return "Copied"
					}
					return "Copy message"
				}}).OnClick(func() { r.copy(r.id, ui.Untrack(text.Get)) })
			})
		}
		switch {
		case mine:
			r.renderCame("")
			reply()
			copyText()
			return
		case bot:
			copyText()
			reply()
			if r.cb.RenderFork != nil {
				r.cb.RenderFork(s.SessionID, r.it.Get, p)
			}
		default:
			reply()
			copyText()
		}
		uikit.ActionIcon(icons.ArrowUp, p, uikit.ActionIconProps{Size: theme.SizeSM, Title: "Scroll this message to top"}).
			OnClick(func() { s.scrollToRow(r.id, style.Start) })
		r.renderCame("")
	})
}

// renderCame says when the row came, after lead, where the host told.
func (r item) renderCame(lead string) {
	came := ui.NewMemo(func() int64 { return r.it.Get().ObservedAt })
	size := theme.FontXS
	if lead != "" {
		size = theme.FontSM
	}
	at := func() time.Time { return r.localTime(came.Get()) }
	ui.Show(func() bool { return came.Get() > 0 }, func() {
		ui.Text(func() string { return lead + messageTime(at(), r.now()) }).
			Style(style.FontSize(size), style.FontFeatures("tnum"), style.TextColor(r.p.TextMuted), style.SingleLine(true), style.NoShrink(true)).
			Tooltip(func() string { return at().Format("Monday, January 2, 2006, 3:04:05 PM") })
	})
}

// messageTime writes when a message came, as far as tells it from now: the
// time today, "Yesterday" before it, the date further back.
func messageTime(at, now time.Time) string {
	clock := at.Format("3:04 PM")
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	switch {
	case !at.Before(today):
		return clock
	case !at.Before(today.AddDate(0, 0, -1)):
		return "Yesterday " + clock
	case at.Year() == y:
		return at.Format("Jan 2, ") + clock
	}
	return at.Format("Jan 2, 2006, ") + clock
}

// reasoningMaxHeight bounds the thinking a row shows before it scrolls.
const reasoningMaxHeight = 320

// thoughtLabel heads a reasoning row with how long the thinking took,
// where the row tells both its ends.
func thoughtLabel(it *orcarpc.ChatItem) string {
	body := &it.Body
	if body.State != "completed" || it.ObservedAt <= 0 || body.CompletedAt < it.ObservedAt {
		return "Thought"
	}
	took := time.Duration(body.CompletedAt-it.ObservedAt) * time.Millisecond
	return "Thought for " + formatDuration(max(took, time.Second))
}

func (r item) renderReasoning() {
	s, p := r.s, r.p
	done := r.settled()
	label := func() string {
		if !done.Get() {
			return "Thinking…"
		}
		return thoughtLabel(r.it.Get())
	}
	text := r.textMemo(func(it *orcarpc.ChatItem) string { return strings.TrimSpace(it.Body.MessageText()) })
	folds := ui.NewMemo(func() bool { return text.Get() != "" })
	open := follow(s, func() bool { return folds.Get() && s.open(r.id, false) })
	ui.Column().Style(style.Width(style.Fill), style.Padding(1, 0, 1, 0)).Children(func() {
		ui.DynamicOn(folds.Get, func(folds bool) {
			line := rowLine(label, folds)
			if folds {
				line.OnClick(r.toggle)
			}
			line.Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Gap(rowGap)).Children(func() {
					ui.Icon(icons.ChatThinking).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
					ui.Text(label).Style(style.FontSize(theme.FontBase), style.FontFeatures("tnum"), style.SingleLine(true), rowInk(p.TextMuted, p.TextSecondary))
					if folds {
						// The mark keeps its room, so that showing it moves nothing.
						lit := style.Opacity(1)
						chevron(open, p).Style(style.Opacity(0), style.GroupHover(lit), style.GroupFocusWithin(lit), style.When(open, lit))
					}
				})
			})
		})
		ui.Show(open, func() {
			ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(reasoningMaxHeight), style.Margin(theme.Space1, 0, 0, 0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, 0, 0, rowIndent), style.Opacity(0.72)).Children(func() {
					markdown.Stream(s.itemLinks(text.Get), done, &s.MDOpts).Style(style.Width(style.Fill))
				})
			})
		})
	})
}
