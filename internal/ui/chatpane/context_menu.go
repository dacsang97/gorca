package chatpane

import (
	"fmt"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// OrcaSessionIDPrefix formats an Orca session mailbox ID matching orcad and Orca CLI.
const OrcaSessionIDPrefix = "orca_session_id:"

// maxCopiedContextBytes bounds FormatContext so very long chats stay fast to copy and hand off.
const maxCopiedContextBytes = 32 << 10

// ProviderSessionID returns the provider's own conversation ID when the host reported one.
func (s *SessionState) ProviderSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.journal.ProviderSessionID
}

// FormatContext renders a concise Markdown excerpt of the conversation for Copy Context
// and agent handoff. It works without a host RPC for chats and bot group rooms.
func (s *SessionState) FormatContext() string {
	if s.room.Posts != nil {
		return formatGroupContext(s.room)
	}
	s.mu.Lock()
	rows := make([]*orcarpc.ChatItem, len(s.journal.Rows()))
	copy(rows, s.journal.Rows())
	s.mu.Unlock()

	var parts []string
	for _, it := range rows {
		b := &it.Body
		switch b.Kind {
		case "message":
			switch b.Role {
			case "user":
				if botCreated(b) {
					continue
				}
				if text := strings.TrimSpace(b.ShownText()); text != "" {
					parts = append(parts, "## User\n"+text)
				}
			case "assistant":
				if text := strings.TrimSpace(withoutVisualDirectiveLines(b.ShownText())); text != "" {
					parts = append(parts, "## Assistant\n"+text)
				}
			}
		case "tool-call":
			sum := summarizeTool(b.Name, b.Input)
			line := "- Tool: " + sum.verb(b.State)
			if sum.target != "" {
				line += " `" + firstLine(sum.target) + "`"
			}
			if b.State == "failed" {
				line += " (failed)"
			}
			parts = append(parts, line)
		case "diff":
			if b.Path != "" {
				parts = append(parts, "- Diff: `"+b.Path+"`")
			}
		case "status":
			if b.Tone == "error" || b.Tone == "warning" {
				if text := strings.TrimSpace(b.Text); text != "" {
					parts = append(parts, fmt.Sprintf("- %s: %s", b.Tone, text))
				}
			}
		}
	}
	return joinContextTail(parts, maxCopiedContextBytes)
}

func formatGroupContext(room GroupRoom) string {
	var parts []string
	for _, post := range room.Posts {
		switch {
		case post.Caption:
			if text := strings.TrimSpace(post.Text); text != "" {
				parts = append(parts, "- "+text)
			}
		case post.Bot != "":
			if text := strings.TrimSpace(strings.Join(post.Parts, "\n\n")); text != "" {
				parts = append(parts, "## "+post.Bot+"\n"+text)
			}
		default:
			if text := strings.TrimSpace(post.Text); text != "" {
				parts = append(parts, "## User\n"+text)
			}
		}
	}
	return joinContextTail(parts, maxCopiedContextBytes)
}

func joinContextTail(parts []string, limit int) string {
	if len(parts) == 0 {
		return ""
	}
	out := strings.Join(parts, "\n\n")
	if len(out) <= limit {
		return out
	}
	// Keep the most recent turns within limit, cutting cleanly on a section boundary.
	start := len(out) - limit
	if nl := strings.Index(out[start:], "\n\n"); nl >= 0 {
		start += nl + 2
	}
	return "…(earlier context omitted)\n\n" + out[start:]
}

func (v *view) attachContextMenu() {
	open := ui.NewSignal(false)
	at := ui.NewSignal(ui.Point{})
	v.root.ObserveInput(func(ev ui.InputEvent) {
		if ev.Kind == ui.InputPointerDown && ev.Button == 1 {
			at.Set(ui.Point{X: ev.X, Y: ev.Y})
			open.Set(true)
		}
	})
	v.renderContextMenu(open, at)
}

func (v *view) toast(msg string) {
	if v.cb.OnToast != nil && msg != "" {
		v.cb.OnToast(msg)
	}
}

func (v *view) copyWithToast(text, okMsg string) {
	if text == "" {
		return
	}
	v.c.WriteClipboardThen(text, func(err error) {
		if err != nil {
			v.toast("Unable to copy to clipboard")
			return
		}
		v.toast(okMsg)
	})
}

func (v *view) renderContextMenu(open *ui.Signal[bool], at *ui.Signal[ui.Point]) {
	s, p, cb := v.s, v.p, v.cb
	anchor := ui.Box().Style(style.Position(style.Absolute), style.Width(1), style.Height(1),
		style.Left(func() float32 { return at.Get().X }), style.Top(func() float32 { return at.Get().Y }))
	menu := ui.ContextMenuBase(anchor, open)
	menu.Popup(func(panel ui.Element) {
		agent, provID := s.Agent(), s.ProviderSessionID()
		canFork := cb.OnContinueInTerminal != nil && provID != "" && orcarpc.TerminalForkPrefix(agent) != ""
		// Text keycaps and the fork label need more room than Mac symbols.
		width := float32(248)
		if runtime.GOOS == "darwin" && !canFork {
			width = 216
		}
		uikit.StyleMenuPopup(panel, width, p)

		divider := func() {
			ui.Box().Style(style.Width(style.Fill), style.Height(1), style.Margin(3, 0, 3, 0), style.Background(p.BorderSubtle))
		}

		// Group 1: chat actions (Find in chat, Hand off, Copy Context, Continue in terminal).
		// Copy Context is always shown, so subsequent groups always need a leading divider.
		if v.post == nil {
			hasRows := func() bool {
				s.shown.Track()
				return len(s.tl.rows) > 0
			}
			uikit.MenuRow(menu, icons.Search, "Find in chat", "mod+f", false, func() bool { return !hasRows() }, p).OnClick(func() {
				s.outline.show()
			})
		}
		if cb.OnHandOff != nil {
			uikit.MenuRow(menu, icons.MessageSquare, "Hand off to agent", "", false, nil, p).OnClick(func() {
				ctx := s.FormatContext()
				if ctx == "" {
					v.toast("No chat context to hand off")
					return
				}
				cb.OnHandOff(s.SessionID, ctx)
			})
		}
		uikit.MenuRow(menu, icons.Copy, "Copy Context", "", false, nil, p).OnClick(func() {
			ctx := s.FormatContext()
			if ctx == "" {
				v.toast("No chat context to copy")
				return
			}
			v.copyWithToast(ctx, "Context copied")
		})
		if canFork || cb.OnContinueInTerminal != nil && provID != "" && agent == "claude" {
			label := "Continue in terminal"
			if canFork {
				label = "Continue with Terminal Agent"
			}
			uikit.MenuRow(menu, icons.Terminal, label, "", false, nil, p).OnClick(func() {
				if s.Agent() == agent && s.ProviderSessionID() == provID {
					cb.OnContinueInTerminal(s.SessionID, agent, provID)
				}
			})
		}

		// Group 2: split pane actions.
		if cb.OnSplitRight != nil || cb.OnSplitDown != nil {
			divider()
			if cb.OnSplitRight != nil {
				uikit.MenuRow(menu, icons.SplitRight, "Split Right", "mod+d", false, nil, p).OnClick(cb.OnSplitRight)
			}
			if cb.OnSplitDown != nil {
				uikit.MenuRow(menu, icons.SplitDown, "Split Down", "mod+shift+d", false, nil, p).OnClick(cb.OnSplitDown)
			}
		}

		// Group 3: session IDs.
		showOrcaID := v.post == nil && s.SessionID != ""
		if provID != "" || showOrcaID {
			divider()
			if provID != "" {
				uikit.MenuRow(menu, icons.Copy, "Copy Session ID", "", false, nil, p).OnClick(func() {
					v.copyWithToast(provID, "Session ID copied")
				})
			}
			if showOrcaID {
				uikit.MenuRow(menu, icons.Copy, "Copy GOrca Session ID", "", false, nil, p).OnClick(func() {
					v.copyWithToast(OrcaSessionIDPrefix+s.SessionID, "GOrca session ID copied")
				})
			}
		}
	})
}
