package chatpane

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// attachmentLimit is how many files one message carries.
const attachmentLimit = 20

func renderComposer(c *ui.Context, s *SessionState, cb Callbacks) {
	ui.Row(c).FillWidth().Shrink(0).Padding(4, 16, 14, 16).Justify(ui.Center).Children(func() {
		ui.Column(c).FillWidth().MaxWidth(contentWidth).Gap(8).Children(func() {
			renderComposerState(c, s, cb)
			renderWaiting(c, s, cb)
			renderComposerCard(c, s, cb)
		})
	})
}

// strip is a one-line notice above the composer.
func strip(c *ui.Context, tone uikit.Tone, busy bool, text string, p theme.Palette, onClose func()) {
	glyph, ink, fill, edge := icons.Info, p.TextMuted, p.FillTertiary, p.BorderSubtle
	switch tone {
	case uikit.ToneDanger:
		glyph, ink, fill, edge = icons.CircleX, p.Danger, theme.Mix(p.BgPanel, p.Danger, 0.08), p.DangerBorder
	case uikit.ToneWarning:
		glyph, ink, fill, edge = icons.TriangleAlert, p.Warning, theme.Mix(p.BgPanel, p.Warning, 0.08), p.WarningBorder
	}
	ui.Row(c).FillWidth().Padding(7, 10).Gap(8).AlignItems(ui.Start).Radius(theme.RadiusMD).
		Background(fill).Border(1, edge).Children(func() {
		if busy {
			uikit.Spinner(c, 13, ink).MarginTop(2)
		} else {
			ui.Icon(c, glyph).Size(13, 13).MarginTop(2).TextColor(ink).Shrink(0)
		}
		ui.Text(c, text).FontSize(theme.FontSM).LineHeight(1.4).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Selectable()
		if onClose != nil && uikit.ActionIcon(c, icons.Close, p, uikit.ActionIconProps{
			BoxSize: 18, GlyphSize: 11, Title: "Dismiss message",
		}).Clicked() {
			onClose()
		}
	})
}

// renderComposerState says why the chat cannot take a message, and why
// the last message or choice was refused.
func renderComposerState(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	f := &s.f
	switch {
	case f.ended && len(s.tl.rows) == 0:
		// The empty timeline says it.
	case f.ended:
		strip(c, uikit.ToneNeutral, false, "This chat is no longer on the host. "+endedReason(f), p, nil)
	case cb.Offline:
		strip(c, uikit.ToneWarning, false, "Not connected to the host. You can send again once it is back.", p, nil)
	case f.link == linkLost:
		strip(c, uikit.ToneNeutral, true, "Reconnecting to the chat…", p, nil)
	case f.agent != nil && !f.agent.Runnable() && len(s.tl.rows) > 0:
		strip(c, uikit.ToneWarning, false, unavailableReason(f.agent), p, nil)
	}
	if f.notice != "" {
		tone := uikit.ToneDanger
		if f.notice == sendUnconfirmed {
			// Not a failure: the message may well be in the chat.
			tone = uikit.ToneWarning
		}
		strip(c, tone, false, f.notice, p, s.clearNotice)
	}
}

// messageLine is a message in one line, for a chip.
func messageLine(body *orcarpc.ChatBody) string {
	if line := firstLine(body.MessageText()); line != "" {
		return line
	}
	switch n := len(pictures(body.Blocks)); n {
	case 0:
		return "Empty message"
	case 1:
		return "1 attachment"
	default:
		return fmt.Sprintf("%d attachments", n)
	}
}

// renderWaiting shows the message on its way to the host and those the
// host keeps until the running turn ends.
func renderWaiting(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	f := &s.f
	if f.sending == nil && len(f.queued) == 0 {
		return
	}
	ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
		for i := range f.queued {
			q := &f.queued[i]
			text := messageLine(&q.Body)
			waitingChip(c.Key(q.MessageID), text, false, p, func() {
				if cb.OnDeleteQueued != nil {
					cb.OnDeleteQueued(s.SessionID, q.MessageID)
				}
			})
		}
		if f.sending != nil {
			text := firstLine(f.sending.text)
			if text == "" {
				text = fmt.Sprintf("%d attachments", len(f.sending.attachments))
			}
			waitingChip(c.Key("sending"), text, true, p, nil)
		}
	})
}

func waitingChip(c *ui.Context, text string, sending bool, p theme.Palette, onRemove func()) {
	ui.Row(c).Height(26).MaxWidth(300).PaddingLeft(9).PaddingRight(5).Gap(6).Radius(theme.RadiusPill).
		Background(p.FillTertiary).Border(1, p.BorderSubtle).Children(func() {
		if sending {
			uikit.Spinner(c, 11, p.TextMuted)
		} else {
			ui.Icon(c, icons.ChatQueued).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
		}
		caption := "Queued"
		if sending {
			caption = "Sending"
		}
		ui.Text(c, caption).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).
			SingleLine().Shrink(0)
		ui.Text(c, text).FontSize(theme.FontSM).TextColor(p.TextSecondary).SingleLine().Shrink(1).MinWidth(0)
		if onRemove == nil {
			ui.Box(c).Width(4)
			return
		}
		remove := ui.ButtonBase(c).Size(18, 18).Radius(theme.RadiusPill).Shrink(0).
			Label("Remove queued message: " + text).Cursor(ui.CursorPointer)
		ink := p.TextMuted
		if remove.Hovered() || remove.Focused() {
			remove.Background(p.FillSecondary)
			ink = p.TextPrimary
		}
		remove.Children(func() { ui.Icon(c, icons.Close).Size(10, 10).TextColor(ink) })
		if remove.Clicked() {
			onRemove()
		}
	})
}

// attach adds files to the next message, up to the limit.
func (s *SessionState) attach(files ...PendingAttachment) {
	room := attachmentLimit - len(s.attachments)
	if room <= 0 {
		return
	}
	s.attachments = append(s.attachments, files[:min(room, len(files))]...)
}

func renderComposerCard(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	f := &s.f
	takesFiles := f.canSend && f.agent != nil && f.agent.Capabilities.Attachments

	// The notices and chips above come and go: keys keep the card and its
	// field, with their focus and text, the same elements.
	card := ui.Column(c.Key("composer")).FillWidth().Padding(10, 12, 8, 12).Gap(6).Radius(theme.RadiusXL).
		Background(p.BgElevated).Transition(theme.FieldTransition)
	p.Elevate(card, theme.ElevationCard)
	if takesFiles {
		for _, path := range card.DroppedFiles() {
			s.attach(PendingAttachment{Name: filepath.Base(path), Path: path})
		}
	}

	focused := false
	card.Children(func() {
		if len(s.attachments) > 0 {
			ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
				for i, att := range s.attachments {
					uikit.Tag(c.Key(fmt.Sprintf("%d:%s", i, att.Name)), att.Name, p, uikit.TagProps{
						Outlined: true,
						Icon:     icons.Paperclip,
						Closable: true,
						OnClose: func() {
							s.attachments = append(s.attachments[:i:i], s.attachments[i+1:]...)
						},
					})
				}
			})
		}

		placeholder := "Ask " + agentName(s) + "…"
		if f.working {
			placeholder = "Send a message to run after this turn…"
		}
		svc := c.Services()
		field := ui.TextAreaBufferBase(c.Key("message"), s.composer).Label("Message").Placeholder(placeholder).
			FillWidth().PaddingX(6).PaddingY(2).Lines(2, 10).FocusRing(false).
			FontSize(theme.FontMD).LineHeight(1.45).TextColor(p.TextPrimary).PlaceholderColor(p.TextPlaceholder).
			Disabled(!f.canSend).
			OnTextKey(func(k ui.TextKey) bool {
				// Shift+Enter breaks the line; plain Enter sends.
				if k.Key != ui.KeyEnter || k.Mods != 0 {
					return false
				}
				if s.submit(k.Text(), cb) {
					k.SetText("")
				}
				return true
			})
		if takesFiles {
			field.OnPaste(func(text string) bool {
				if text != "" {
					return false
				}
				data := svc.ReadClipboardData(transfer.FileList, transfer.PNG)
				if files, _ := data.Files(); len(files) > 0 {
					for _, path := range files {
						s.attach(PendingAttachment{Name: filepath.Base(path), Path: path})
					}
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
			})
		}
		if s.caretToEnd {
			s.caretToEnd = false
			field.SetTextSelection(math.MaxInt, math.MaxInt)
		}
		focused = field.Focused()
		if field.Changed() && f.notice != "" {
			s.clearNotice()
		}

		ui.Row(c.Key("actions")).FillWidth().Gap(4).Children(func() {
			renderOptions(c, s, cb)
			ui.Box(c.Key("gap")).Grow(1)
			empty := strings.TrimSpace(s.composer.String()) == "" && len(s.attachments) == 0
			if f.working && empty {
				if uikit.Button(c.Key("stop"), "Stop", p, uikit.ButtonProps{
					Size:    theme.SizeSM,
					Icon:    icons.StopSquare,
					Hotkey:  "esc",
					Tooltip: "Stop the agent",
				}).Clicked() && cb.OnStop != nil {
					cb.OnStop(s.SessionID)
				}
				return
			}
			if uikit.Button(c.Key("send"), "Send", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Icon:     icons.ArrowUp,
				Disabled: empty || !f.canSend,
				Loading:  f.sending != nil,
			}).Clicked() && s.submit(s.composer.String(), cb) {
				s.composer.Set("")
			}
		})
	})
	// The edge always takes its pixel, so showing it moves nothing.
	switch {
	case takesFiles && card.FileDragOver():
		card.Border(1, p.Accent).Shadow(0, 0, 0, 2, p.AccentSoft)
	case focused:
		card.Border(1, p.BorderFocus).Shadow(0, 0, 0, 2, p.AccentSoft)
	default:
		card.Border(1, ui.RGBA(0, 0, 0, 0))
	}
}
