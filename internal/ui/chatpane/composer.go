package chatpane

import (
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const (
	attachmentLimit = 20
	composerWidth   = 736 // Orca's comfortable 46rem column.
)

func (v *view) renderComposer() {
	window := v.c.Size()
	ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(8, 16, 16, 16), style.Justify(style.Center),
		style.When(func() bool { return window.Get().Width < 640 }, style.PaddingX(12))).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.MaxWidth(composerWidth), style.Gap(8)).Children(func() {
			v.renderComposerState()
			v.renderWaiting()
			// The context line sits under the card, close enough to read as its caption.
			ui.Column().Style(style.Width(style.Fill), style.Gap(4)).Children(func() { v.renderContextLine(v.renderComposerCard()) })
		})
	})
}

// notice is a one-line message above the composer. One without text is not shown.
type notice struct {
	tone uikit.Tone
	busy bool
	text string
}

// strip shows what at returns; onClose, unless nil, gives it a button.
func strip(at func() notice, p theme.Palette, onClose func()) {
	ui.DynamicOn(at, func(n notice) {
		if n.text == "" {
			return
		}
		glyph, ink, fill, edge := icons.Info, p.TextMuted, p.FillTertiary, p.BorderSubtle
		switch n.tone {
		case uikit.ToneDanger:
			glyph, ink, fill, edge = icons.CircleX, p.Danger, dangerWash, p.DangerBorder
		case uikit.ToneWarning:
			glyph, ink, fill, edge = icons.TriangleAlert, p.Warning, warningWash, p.WarningBorder
		}
		ui.Row().Style(style.Width(style.Fill), style.Padding(7, 10), style.Gap(8), style.Align(style.Start), style.Radius(theme.RadiusMD), style.Background(fill), style.BorderWidth(1), style.BorderColor(edge)).Children(func() {
			if n.busy {
				uikit.Spinner(13, ink).Style(style.Margin(2, 0, 0, 0))
			} else {
				leadGlyph(glyph, 13, 2, ink)
			}
			ui.Text(n.text).Style(style.FontSize(theme.FontSM), style.LineHeight(1.4), style.TextColor(p.TextPrimary), style.Grow(1), style.MinWidth(0)).Selectable()
			if onClose != nil {
				uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 18, GlyphSize: 11, Title: "Dismiss message"}).OnClick(onClose)
			}
		})
	})
}

// renderComposerState says why the chat cannot take a message, and why
// the last message or choice was refused.
func (v *view) renderComposerState() {
	s := v.s
	f := &s.f
	strip(follow(s, func() notice {
		switch {
		case f.ended && len(s.tl.rows) == 0:
			// The empty timeline says it.
		case f.ended:
			return notice{tone: uikit.ToneNeutral, text: "This chat is no longer on the host. " + endedReason(f)}
		case f.offline:
			return notice{tone: uikit.ToneWarning, text: "Not connected to the host. You can send again once it is back."}
		case f.link == linkLost:
			return notice{tone: uikit.ToneNeutral, busy: true, text: "Reconnecting to the chat…"}
		case f.next != nil && !f.next.Runnable() && len(s.tl.rows) > 0:
			return notice{tone: uikit.ToneWarning, text: unavailableReason(f.next)}
		}
		return notice{}
	}).Get, v.p, nil)
	targetErr := follow(s, func() string { return f.targetErr })
	strip(func() notice {
		// The picker says it itself while it shows.
		if s.picker.open.Get() {
			return notice{}
		}
		return notice{tone: uikit.ToneDanger, text: targetErr.Get()}
	}, v.p, s.clearTargetErr)
	strip(follow(s, func() notice {
		if f.notice == sendUnconfirmed {
			// Not a failure: the message may well be in the chat.
			return notice{tone: uikit.ToneWarning, text: f.notice}
		}
		return notice{tone: uikit.ToneDanger, text: f.notice}
	}).Get, v.p, s.clearNotice)
}

// messageLine is a one-line preview for the queue and prompt navigation.
func messageLine(body *orcarpc.ChatBody) string {
	text, _ := messagePreview(body)
	return text
}

func messagePreview(body *orcarpc.ChatBody) (text string, mail bool) {
	if body.AutomationRun != nil {
		return automationRunHeading(body), false
	}
	if orcarpc.IsAgentMailBody(body) {
		if summary := orcarpc.AgentMailChipSummary(body); summary != "" {
			return summary, true
		}
		return "Agent mail", true
	}
	_, words := splitReply(body.ShownText())
	if line := firstLine(words); line != "" {
		return line, false
	}
	switch n := len(pictures(body.Blocks)); n {
	case 0:
		return "Empty message", false
	case 1:
		return "1 attachment", false
	default:
		return fmt.Sprintf("%d attachments", n), false
	}
}

type queuedLine struct {
	id, text string
	mail     bool
}

// renderWaiting shows the host queue separately from the outgoing draft:
// folding the queue must never hide a send in progress.
func (v *view) renderWaiting() {
	s, p := v.s, v.p
	queue := ui.NewMemoFunc(func() []queuedLine {
		s.shown.Track()
		if len(s.f.queued) == 0 {
			return nil
		}
		out := make([]queuedLine, 0, len(s.f.queued))
		for i := range s.f.queued {
			q := &s.f.queued[i]
			if q.Body.Origin == "card-answer" {
				continue
			}
			text, mail := messagePreview(&q.Body)
			out = append(out, queuedLine{id: q.MessageID, text: text, mail: mail})
		}
		return out
	}, slices.Equal)
	ui.Show(func() bool { return len(queue.Get()) > 0 }, func() {
		open := ui.NewSignal(true)
		label := func() string {
			if open.Get() {
				return "Queued"
			}
			return fmt.Sprintf("%d queued", len(queue.Get()))
		}
		ui.Column().Style(style.Width(style.Fill), style.Padding(theme.Space1), style.Radius(theme.RadiusLG),
			style.Background(p.FillQuaternary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
			ui.ButtonBase().Label(func() string {
				if open.Get() {
					return "Collapse queued messages"
				}
				return "Expand queued messages"
			}).Style(style.Width(style.Fill), style.Height(theme.ControlXS), style.Justify(style.Start), style.Align(style.Center),
				style.PaddingX(theme.Space2), style.Gap(rowGap), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer),
				style.Hover(style.Background(p.FillTertiary)), style.FocusVisible(style.Background(p.FillSecondary)), theme.ButtonTransition).
				OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
				ui.Text(label).Style(style.FontSize(theme.FontSM), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary))
				ui.Icon(icons.ChevronDown).Style(style.Width(12), style.Height(12), style.TextColor(p.TextMuted), style.When(open, style.Rotate(180)), turnTransition)
			})
			ui.Show(open, func() {
				ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(4*theme.ControlMD)).Children(func() {
					ui.For(queue, func(q queuedLine) string { return q.id }, v.renderQueuedLine)
				})
			})
		})
	})
	sending := follow(s, func() string {
		d := s.f.sending
		if d == nil {
			return ""
		}
		if text := firstLine(d.text); text != "" {
			return text
		}
		return fmt.Sprintf("%d attachments", len(d.attachments))
	})
	ui.Show(func() bool { return sending.Get() != "" }, func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(theme.ControlXS), style.Gap(rowGap), style.Align(style.Center)).Children(func() {
			uikit.Spinner(rowGlyph, p.TextMuted)
			ui.Text("Sending").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.NoShrink(true))
			ui.Text(sending).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextSecondary), style.SingleLine(true), style.MinWidth(0), style.Ellipsis("…"))
		})
	})
}

func (v *view) renderQueuedLine(q queuedLine) {
	p := v.p
	glyph := icons.ChatQueued
	if q.mail {
		glyph = icons.Mail
	}
	ui.Row().Style(style.Width(style.Fill), style.Height(theme.ControlMD), style.NoShrink(true), style.Padding(0, theme.Space1, 0, theme.Space2),
		style.Align(style.Center), style.Gap(rowGap), style.Radius(theme.RadiusSM), style.Hover(style.Background(p.FillTertiary))).Children(func() {
		ui.Icon(glyph).Style(style.Width(rowGlyph), style.Height(rowGlyph), style.TextColor(p.TextMuted), style.NoShrink(true))
		ui.Text(q.text).Style(style.FontSize(theme.FontBase), style.TextColor(p.ChatText), style.SingleLine(true),
			style.Grow(1), style.MinWidth(0), style.Ellipsis("…")).Tooltip(q.text)
		if v.cb.OnDeleteQueued != nil {
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{
				Size: theme.SizeSM, Title: "Remove queued message: " + q.text, Tooltip: "Remove from queue",
			}).OnClick(func() { v.cb.OnDeleteQueued(v.s.SessionID, q.id) })
		}
	})
}

// dropTransition fades the drop target in and out, as a popup does.
var dropTransition = style.Of(ui.Animate(&ui.Transition{
	Animation: ui.Animation{Duration: 150 * time.Millisecond, Ease: theme.EaseOut}, Opacity: true, Colors: true,
	ExitDuration: 80 * time.Millisecond, ExitEase: theme.ExitEase,
}), style.Enter(style.Opacity(0)), style.Exit(style.Opacity(0)))

// dropVeil is what the drop target covers the pane with.
var dropVeil = theme.Colors.BgPanel.Alpha(0.8)

// renderDropTarget covers the pane while files are dragged over it, to
// say that letting go attaches them.
func renderDropTarget(p theme.Palette) {
	ui.Column().Style(style.Position(style.Absolute), style.Top(0), style.Right(0), style.Bottom(0), style.Left(0), style.Padding(theme.Space6), style.Align(style.Center), style.Justify(style.Center), style.Background(dropVeil), dropTransition).
		PassThrough(true).Children(func() {
		ui.Column().Style(style.MaxWidth(360), style.Padding(theme.Space5, theme.Space7), style.Gap(theme.Space2), style.Align(style.Center), style.Radius(theme.RadiusLG), style.Background(p.BgElevated), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.BorderStyle(style.Dashed)).
			Children(func() {
				ui.Row().Style(style.Width(theme.ControlLG), style.Height(theme.ControlLG), style.Radius(theme.RadiusPill), style.Background(p.FillSecondary), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					ui.Icon(icons.Paperclip).Style(style.Width(16), style.Height(16), style.TextColor(p.TextPrimary))
				})
				ui.Text("Drop to attach to this chat").Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.TextAlign(style.Center))
				ui.Text("Files are added to your message as paths the agent can read.").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.TextAlign(style.Center), style.Balance(true))
			})
	})
}

// renderComposerCard makes the message field over the bar of choices, and
// returns the bar's size.
func (v *view) renderComposerCard() (bar ui.Reader[ui.Size]) {
	p := v.p
	// The card's edge stays as it is with the focus in it: the caret says
	// where the keys go.
	ui.Column().Style(style.Width(style.Fill), style.Padding(6), style.Radius(theme.RadiusXL), style.Background(p.ChatComposer), style.BorderWidth(1), style.BorderColor(p.ChatComposerBorder), p.Elevate(theme.ElevationCard)).Children(func() {
		v.renderReplyStrip()
		v.renderAttachments()
		v.renderMessageField()

		actions := ui.Row().Style(style.Width(style.Fill), style.PaddingTop(2), style.Gap(4), style.Align(style.Center))
		// The bar's width is the pane's to give, whatever it holds; before
		// its first layout it is taken to have room.
		size := actions.Size()
		bar = size
		v.compactBar = ui.NewMemo(func() bool { w := size.Get().Width; return w > 0 && w < compactBarWidth })
		actions.Children(func() {
			// Start: what the message carries and how freely the agent runs.
			// End: the model, how full its context is, then Send or Stop.
			v.renderAttachButton()
			if v.cb.RenderBarStart != nil {
				v.cb.RenderBarStart(p, v.canSend.Get)
			} else {
				ui.DynamicOn(func() bool { return v.bot.Get() != "" }, func(bot bool) {
					if !bot {
						v.renderModeOptions()
					}
				})
			}
			ui.Box().Style(style.Grow(1))
			if v.cb.Member != nil {
				v.renderMemberPicker()
			} else {
				v.renderPicker()
			}
			v.renderContextRing()
			// The filled circle is its own edge: it stands a little apart.
			ui.Box().Style(style.Width(2))
			v.renderPrimaryAction()
		})
	})
	return bar
}

func (v *view) renderMessageField() {
	s, p, cb := v.s, v.p, v.cb
	name := follow(s, func() string {
		// A chat without messages starts with the agent it is about to switch to.
		if len(s.tl.rows) == 0 {
			return s.agentLabel(s.nextAgent())
		}
		return s.agentLabel(s.f.agentID)
	})
	var picker *uikit.MentionPicker
	pane := v.root.Size()
	window := v.c.Size()
	withFiles := follow(s, func() bool { return len(s.attachments) > 0 })
	// Measure the pane, not the transcript: growing the field must not shrink its own limit.
	type bounds struct{ low, high float32 }
	height := ui.NewMemo(func() bounds {
		h := pane.Get().Height
		if h == 0 {
			h = window.Get().Height
		}
		chrome := float32(100)
		low := float32(48)
		if withFiles.Get() {
			chrome += 70
		} else if !rx.On(cb.LegacySidebar) {
			low = min(64, max(48, .6*h-chrome))
		}
		// Eight to twenty lines plus vertical padding, yielding sooner in short splits.
		high := min(408, max(168, .5*h-100), max(48, .6*h-chrome))
		return bounds{low, high}
	})
	field := ui.TextAreaBufferBase(s.composer).Placeholder(func() string {
		bot := v.bot.Get()
		switch {
		case cb.Placeholder != "":
			return cb.Placeholder
		case v.working.Get():
			return "Send a message to run after this turn…"
		case bot != "":
			if cb.Mentions != nil {
				return "Ask anything or @mention a bot"
			}
			return "Ask anything"
		}
		return "Ask " + name.Get() + " anything"
	}).
		Lines(1, 20)
	field.OnTextKey(func(k ui.TextKey) bool {
		if picker != nil && picker.Key(k.Key, k.Mods) {
			return true
		}
		s.picks.Key(k.Key, k.Mods)
		if k.Key == ui.KeyEscape && k.Mods == 0 && s.reply != nil {
			s.reply = nil
			s.Rev.Touch()
			return true
		}
		if uikit.InsertAltNewline(field, k) {
			return true
		}
		if k.Key != ui.KeyEnter || (k.Mods != 0 && k.Mods != ui.Cmd) {
			return false
		}
		if s.submit(k.Text(), cb) {
			k.SetText("")
		}
		return true
	}).
		OnPaste(func(text string) bool { return text == "" && s.f.takesFiles && v.pasteFiles() }).
		OnChange(func() {
			if s.f.notice != "" {
				s.clearNotice()
			}
		})
	field.Label("Message").
		Style(style.Width(style.Fill), style.Padding(4, 8), style.FontSize(theme.FontBase), style.FixedLineHeight(20),
			style.MinHeight(func() float32 { return height.Get().low }), style.MaxHeight(func() float32 { return height.Get().high }),
			style.TextColor(p.TextPrimary), style.PlaceholderColor(p.TextPlaceholder)).
		FocusRing(false).Disabled(rx.Not(v.canSend.Get))
	if cb.Mentions != nil {
		picker = v.mentionPicker(field)
	}
	if s.focusComposer {
		field.AutoFocus()
	}
	v.afterSync(func() {
		if s.caretToEnd {
			s.caretToEnd = false
			field.SetTextSelection(math.MaxInt, math.MaxInt)
		}
		if s.focusComposer {
			s.focusComposer = false
			field.Focus()
		}
	})
}

// pasteFiles attaches the files or the picture on the clipboard, and
// reports whether there was one.
func (v *view) pasteFiles() bool {
	s := v.s
	data := v.c.Clipboard().Data(transfer.FileList, transfer.PNG)
	if files, _ := data.Files(); len(files) > 0 {
		s.attachPaths(files)
		return true
	}
	picture, err := data.Read(transfer.PNG)
	if err != nil || len(picture) == 0 {
		return false
	}
	s.attach(PendingAttachment{
		Name:     fmt.Sprintf("pasted-%d.png", len(s.attachments)+1),
		MimeType: "image/png",
		Data:     picture,
	})
	return true
}

// renderMemberPicker is the model picker of the group member that would answer, in place of
// the pane's own; it shows none while several or no member would.
func (v *view) renderMemberPicker() {
	ui.DynamicOn(func() *SessionState {
		v.s.shown.Track()
		return v.cb.Member()
	}, func(chat *SessionState) {
		if chat == nil {
			return
		}
		member := &view{
			s: chat, p: v.p, c: v.c, root: v.root,
			cb:         Callbacks{Palette: v.p, Offline: v.cb.Offline, OnSetOption: v.cb.OnSetMemberOption, bareModel: true},
			compactBar: ui.NewMemo(func() bool { return false }),
		}
		member.follow()
		member.renderPicker()
	})
}

// primarySize is the composer's round button across, both ways (Orca's size-8).
const primarySize float32 = 32

// Orca's neutral grey for a Send that cannot send, not a faded accent.
var sendOff = theme.Colors.TextPrimary.Alpha(.12)

// renderPrimaryAction is the composer's round button: Send, or Stop while
// the agent works and there is nothing to send.
func (v *view) renderPrimaryAction() {
	s, p, cb := v.s, v.p, v.cb
	drafting := follow(s, s.drafting)
	sending := follow(s, func() bool { return s.f.sending != nil })
	// round makes the button; click gets which press in a row it was.
	round := func(label, tip string, click func(presses int)) ui.Element {
		// A press leaves the focus in the message being written.
		return ui.ButtonBase().Label(label).Tooltip(tip).
			Style(style.Width(primarySize), style.Height(primarySize), style.Radius(theme.RadiusPill), style.NoShrink(true),
				style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer), theme.ButtonTransition).
			KeepFocus().
			ObserveInput(func(ev ui.InputEvent) {
				if ev.Kind == ui.InputPointerDown {
					s.primaryPresses = ev.Clicks
				}
			}).
			OnClick(func() {
				presses := s.primaryPresses
				s.primaryPresses = 0
				click(presses)
			})
	}
	glyph := func(svg *ui.SVG, size float32) {
		ui.Icon(svg).Style(style.Width(size), style.Height(size), style.NoShrink(true))
	}
	ui.DynamicOn(func() bool { return v.working.Get() && !drafting.Get() }, func(stops bool) {
		if !stops {
			send := round("Send", "Send (Enter)", func(int) {
				if s.submit(s.composer.String(), cb) {
					s.composer.Set("")
				}
			})
			send.Disabled(func() bool { return sending.Get() || !drafting.Get() || !v.canSend.Get() }).DimDisabled(false).
				Style(style.Background(p.Solid), style.TextColor(p.SolidText),
					style.Hover(style.Background(p.SolidHover)), style.Pressed(style.Background(p.SolidActive)),
					style.Disabled(style.Background(sendOff), style.TextColor(p.TextMuted), style.Cursor(style.CursorNotAllowed))).
				Children(func() {
					ui.Show(sending.Get, func() { uikit.Spinner(16, p.TextMuted) }, func() { glyph(icons.ArrowUp, 16) })
				})
			return
		}
		// A step above the filled button's own fill, to read on the card.
		lit := style.Background(p.Fill)
		round("Stop", "Stop the agent (Esc)", func(presses int) {
			// The second press of a double click on Send lands on Stop: it
			// must not stop the turn the first one started.
			if cb.OnStop != nil && presses < 2 {
				cb.OnStop(s.SessionID)
			}
		}).KeyShortcuts(0, ui.KeyEscape).
			Style(style.Background(p.FillSecondary), style.TextColor(p.SecondaryText), style.Hover(lit), style.Focused(lit)).
			Children(func() { glyph(icons.ChatStop, 14) })
	})
}

// FocusComposer moves keyboard focus into the message field, at once or as the chat next shows.
func (s *SessionState) FocusComposer() {
	s.focusComposer = true
	s.Rev.Touch()
}

// AddDraft inserts a suggested request for review without sending or replacing typed text.
func (s *SessionState) AddDraft(text string) {
	if prev := s.composer.String(); prev != "" {
		text = prev + "\n" + text
	}
	s.composer.Set(text)
	s.caretToEnd = true
	s.FocusComposer()
}
