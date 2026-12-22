package chatpane

import (
	"fmt"
	"math"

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
			// The context line sits under the card, close enough to read as its caption.
			ui.Column(c.Key("card-and-context")).FillWidth().Gap(4).Children(func() {
				renderContextLine(c, s, renderComposerCard(c, s, cb), cb)
			})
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
	case f.next != nil && !f.next.Runnable() && len(s.tl.rows) > 0:
		strip(c, uikit.ToneWarning, false, unavailableReason(f.next), p, nil)
	}
	// The picker says it itself while it shows.
	if f.targetErr != "" && !s.picker.open {
		strip(c, uikit.ToneDanger, false, f.targetErr, p, s.clearTargetErr)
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
	_, words := splitReply(body.MessageText())
	if line := firstLine(words); line != "" {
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

// dropTransition fades the drop target in and out, as a popup does.
var dropTransition = ui.ElementTransition{
	Duration:     theme.PopupTransition.Duration,
	Ease:         theme.PopupTransition.Ease,
	ExitDuration: theme.PopupTransition.ExitDuration,
	ExitEase:     theme.PopupTransition.ExitEase,
	Colors:       true,
	Enter:        &ui.Motion{},
	Exit:         &ui.Motion{},
}

// renderDropTarget covers the pane while files are dragged over it, to
// say that letting go attaches them.
func renderDropTarget(c *ui.Context, p theme.Palette) {
	ui.Column(c.Key("drop")).Absolute().Top(0).Right(0).Bottom(0).Left(0).Padding(theme.Space6).
		AlignItems(ui.Center).Justify(ui.Center).Background(p.BgPanel.Alpha(0.8)).
		PassThrough().Transition(dropTransition).Children(func() {
		ui.Column(c).MaxWidth(360).Padding(theme.Space5, theme.Space7).Gap(theme.Space2).AlignItems(ui.Center).
			Radius(theme.RadiusLG).Background(p.BgElevated).Border(1, p.BorderStrong).BorderStyle(ui.BorderDashed).
			Children(func() {
				ui.Row(c).Size(theme.ControlLG, theme.ControlLG).Radius(theme.RadiusPill).Background(p.FillSecondary).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, icons.Paperclip).Size(16, 16).TextColor(p.TextPrimary)
				})
				ui.Text(c, "Drop to attach to this chat").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).
					TextColor(p.TextPrimary).TextAlign(ui.Center)
				ui.Text(c, "Files are added to your message as paths the agent can read.").FontSize(theme.FontSM).
					TextColor(p.TextMuted).TextAlign(ui.Center).Balance()
			})
	})
}

func renderComposerCard(c *ui.Context, s *SessionState, cb Callbacks) (barWidth float32) {
	p := cb.Palette
	f := &s.f

	// The notices and chips above come and go: keys keep the card and its
	// field, with their focus and text, the same elements. Its edge stays
	// as it is with the focus in it: the caret says where the keys go.
	card := ui.Column(c.Key("composer")).FillWidth().Padding(10, 12, 8, 12).Gap(6).Radius(theme.RadiusXL).
		Background(p.ChatComposer).Border(1, p.ChatComposerBorder)
	p.Elevate(card, theme.ElevationCard)
	card.Children(func() {
		if s.reply != nil {
			renderReplyStrip(c, s, p)
		}
		renderAttachments(c, s, p)

		// A chat without messages starts with the agent it is about to switch to.
		agent := f.agentID
		if len(s.tl.rows) == 0 {
			agent = s.nextAgent()
		}
		placeholder := "Ask " + s.agentLabel(agent) + " anything"
		// Orca's bot placeholder also offers "@ or /"; this composer has neither menu.
		if cb.BotName != "" {
			placeholder = "Ask anything"
		}
		if f.working {
			placeholder = "Send a message to run after this turn…"
		}
		if cb.Placeholder != "" {
			placeholder = cb.Placeholder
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
		if f.takesFiles {
			field.OnPaste(func(text string) bool {
				if text != "" {
					return false
				}
				data := svc.ReadClipboardData(transfer.FileList, transfer.PNG)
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
			})
		}
		if s.caretToEnd {
			s.caretToEnd = false
			field.SetTextSelection(math.MaxInt, math.MaxInt)
		}
		if s.focusComposer {
			s.focusComposer = false
			field.Focus()
		}
		if field.Changed() && f.notice != "" {
			s.clearNotice()
		}

		actions := ui.Row(c.Key("actions")).FillWidth().Gap(4).AlignItems(ui.Center)
		// The bar's width is the pane's to give, whatever it holds; before
		// its first layout it is taken to have room.
		w := actions.LayoutBounds().W
		barWidth = w
		bar := optionBar{p: p, enabled: f.canSend, compact: w > 0 && w < compactBarWidth}
		actions.Children(func() {
			// Start: what the message carries and how freely the agent runs.
			// End: the model, how full its context is, then Send or Stop.
			renderAttachButton(c, s, bar, cb)
			if cb.RenderBarStart != nil {
				cb.RenderBarStart(c, bar.p, bar.enabled)
			} else if cb.BotName == "" {
				renderModeOptions(c, s, bar, cb)
			}
			ui.Box(c.Key("gap")).Grow(1)
			if m := cb.Member; m != nil {
				m.Chat.sync(cb.Offline)
				m.Chat.bounds = s.bounds
				renderPicker(c, m.Chat, bar, Callbacks{Palette: cb.Palette, OnSetOption: m.OnSetOption, bareModel: true})
			} else {
				renderPicker(c, s, bar, cb)
			}
			renderContextRing(c, s, bar.p)
			// The filled circle is its own edge: it stands a little apart.
			ui.Box(c.Key("apart")).Width(2)
			renderPrimaryAction(c, s, cb)
		})
	})
	return barWidth
}

// primarySize is the composer's round button across, both ways (Orca's size-8).
const primarySize float32 = 32

// renderPrimaryAction is the composer's round button: Send, or Stop while
// the agent works and there is nothing to send.
func renderPrimaryAction(c *ui.Context, s *SessionState, cb Callbacks) {
	p := cb.Palette
	f := &s.f
	stops := f.working && !s.drafting()
	label, tip, glyph, glyphSize := "Send", "Send (Enter)", icons.ArrowUp, float32(16)
	sending := !stops && f.sending != nil
	disabled := !stops && (sending || !s.drafting() || !f.canSend)
	if stops {
		label, tip, glyph, glyphSize = "Stop", "Stop the agent (Esc)", icons.ChatStop, 14
	}
	// A press leaves the focus in the message being written.
	action := ui.ButtonBase(c.Key("primary")).Label(label).Tooltip(tip).
		Size(primarySize, primarySize).Radius(theme.RadiusPill).Shrink(0).KeepFocus().
		AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).
		Disabled(disabled).DimDisabled(false).Transition(theme.ButtonTransition)
	bg, fg := p.Solid, p.SolidText
	switch {
	case stops:
		action.KeyShortcuts(0, ui.KeyEscape)
		bg, fg = p.FillSecondary, p.SecondaryText
		if action.Hovered() || action.Focused() {
			bg = p.Fill
		}
	case disabled:
		// Orca's neutral grey, not a faded accent.
		bg, fg = p.TextPrimary.Alpha(.12), p.TextMuted
		action.Cursor(ui.CursorNotAllowed)
	case action.Pressed():
		bg = p.SolidActive
	case action.Hovered():
		bg = p.SolidHover
	}
	action.Background(bg).TextColor(fg)
	action.Children(func() {
		if sending {
			uikit.Spinner(c, glyphSize, fg)
			return
		}
		ui.Icon(c, glyph).Size(glyphSize, glyphSize).TextColor(fg).Shrink(0)
	})
	action.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown {
			s.primaryPresses = ev.Clicks
		}
	})
	if !action.Clicked() {
		return
	}
	presses := s.primaryPresses
	s.primaryPresses = 0
	if !stops {
		if s.submit(s.composer.String(), cb) {
			s.composer.Set("")
		}
		return
	}
	// The second press of a double click on Send lands on Stop: it must
	// not stop the turn the first one started.
	if cb.OnStop != nil && presses < 2 {
		cb.OnStop(s.SessionID)
	}
}

// Context says where the chat's agent works. A value the host does not
// know stays empty and has no place on the line.
type Context struct {
	// Machine names the computer the workspace runs on.
	Machine string
	// Folder labels the workspace; FolderPath is where it is on Machine.
	Folder     string
	FolderPath string
	Branch     string
}

const (
	contextLineHeight float32 = 22
	contextGlyph      float32 = 12
	// The widest a segment grows, so one long name leaves the others room.
	contextMachineWidth float32 = 160
	contextNameWidth    float32 = 224
	// contextBranchBarWidth is the bar's width under which the line keeps
	// the folder alone. The machine already left at compactBarWidth.
	contextBranchBarWidth = 300
)

// The line's copies say so the way a copied message does, under these
// names in SessionState.copied.
const (
	copiedFolder = "context:folder"
	copiedBranch = "context:branch"
)

// renderContextLine is the caption under the composer: the machine, folder
// and branch the chat works in. barWidth is the options bar's, which is
// about as wide as this row.
func renderContextLine(c *ui.Context, s *SessionState, barWidth float32, cb Callbacks) {
	ctx := cb.Context
	machine, branch := ctx.Machine, ctx.Branch
	// A bot chat's line is its machine alone, so a narrow pane keeps it.
	if barWidth > 0 && barWidth < compactBarWidth && cb.BotName == "" {
		machine = ""
	}
	if barWidth > 0 && barWidth < contextBranchBarWidth {
		branch = ""
	}
	if machine == "" && ctx.Folder == "" && branch == "" {
		return
	}
	// MinWidth(0) keeps long names from widening the card: they are cut instead.
	ui.Row(c.Key("context")).FillWidth().MinWidth(0).Height(contextLineHeight).Shrink(0).Gap(6).PaddingX(12).
		AlignItems(ui.Center).Children(func() {
		if machine != "" {
			ui.Row(c.Key("machine")).MaxWidth(contextMachineWidth).MinWidth(0).Shrink(1).Gap(4).
				AlignItems(ui.Center).Tooltip(machine).Children(func() {
				contextSegmentBody(c, icons.Server, machine, false, cb.Palette.TextMuted)
			})
		}
		if ctx.Folder != "" {
			contextCopy(c.Key("folder"), s, copiedFolder, icons.Folder, ctx.Folder, ctx.FolderPath, "Copy path", false, cb.Palette)
		}
		if branch != "" {
			contextCopy(c.Key("branch"), s, copiedBranch, icons.Branch, branch, branch, "Copy branch name", true, cb.Palette)
		}
	})
}

func contextSegmentBody(c *ui.Context, glyph *ui.SVG, text string, mono bool, ink ui.Color) {
	ui.Icon(c, glyph).Size(contextGlyph, contextGlyph).TextColor(ink).Shrink(0)
	label := ui.Text(c, text).FontSize(theme.FontXS).TextColor(ink).SingleLine().Shrink(1).MinWidth(0)
	if mono {
		label.Font("monospace")
	}
}

// contextCopy is a segment that copies value when clicked, and says so for
// a moment. With nothing to copy it only shows its text.
func contextCopy(c *ui.Context, s *SessionState, id string, glyph *ui.SVG, text, value, title string, mono bool, p theme.Palette) {
	if value == "" {
		ui.Row(c).MaxWidth(contextNameWidth).MinWidth(0).Shrink(1).Gap(4).AlignItems(ui.Center).Children(func() {
			contextSegmentBody(c, glyph, text, mono, p.TextMuted)
		})
		return
	}
	tip := value
	if s.copied == id && c.Now().Before(s.copiedUntil) {
		glyph, title, tip = icons.Check, "Copied", "Copied"
		c.After(s.copiedUntil.Sub(c.Now()))
	}
	b := ui.ButtonBase(c).Label(title).Tooltip(tip).MaxWidth(contextNameWidth).MinWidth(0).Shrink(1).
		Height(contextLineHeight).Gap(4).Justify(ui.Start).Cursor(ui.CursorPointer)
	ink := p.TextMuted
	if b.Hovered() || b.Focused() {
		ink = p.TextSecondary
	}
	b.Children(func() {
		contextSegmentBody(c, glyph, text, mono, ink)
	})
	if b.Clicked() {
		until := c.Now().Add(copiedFor)
		c.WriteClipboardThen(value, func(err error) {
			if err == nil {
				s.copied, s.copiedUntil = id, until
			}
		})
	}
}

// FocusComposer moves keyboard focus into the message field on the next render.
func (s *SessionState) FocusComposer() { s.focusComposer = true }

// AddDraft inserts a suggested request for review without sending or replacing typed text.
func (s *SessionState) AddDraft(text string) {
	if prev := s.composer.String(); prev != "" {
		text = prev + "\n" + text
	}
	s.composer.Set(text)
	s.focusComposer = true
	s.caretToEnd = true
}
