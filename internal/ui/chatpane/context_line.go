package chatpane

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Context says where the chat's agent works. A value the host does not
// know stays empty and has no place on the line.
type Context struct {
	// Machine names the computer the workspace runs on.
	Machine string
	// Bot names the bot a bot chat talks to; its line shows the machine,
	// then the bot under it, and no folder or branch.
	Bot string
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
// and branch the chat works in. bar is the options bar's size, which is
// about as wide as this row.
func (v *view) renderContextLine(bar ui.Reader[ui.Size]) {
	if v.cb.Context == nil {
		return
	}
	ui.DynamicOn(func() Context {
		ctx := v.cb.Context()
		if ctx.Bot != "" {
			return ctx
		}
		w := bar.Get().Width
		if w > 0 && w < compactBarWidth {
			ctx.Machine = ""
		}
		if w > 0 && w < contextBranchBarWidth {
			ctx.Branch = ""
		}
		return ctx
	}, func(ctx Context) {
		if ctx.Bot != "" {
			renderBotContextLine(ctx, v.p)
			return
		}
		if ctx.Machine == "" && ctx.Folder == "" && ctx.Branch == "" {
			return
		}
		// MinWidth(0) keeps long names from widening the card: they are cut instead.
		ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Height(contextLineHeight), style.NoShrink(true), style.Gap(6), style.Padding(0, 12, 0, 12), style.Align(style.Center)).Children(func() {
			if ctx.Machine != "" {
				ui.Row().Style(style.MaxWidth(contextMachineWidth), style.MinWidth(0), style.Shrink(1), style.Gap(4), style.Align(style.Center), style.TextColor(v.p.TextMuted)).Tooltip(ctx.Machine).Children(func() {
					contextSegmentBody(func() *ui.SVG { return icons.Server }, ctx.Machine, false)
				})
			}
			if ctx.Folder != "" {
				v.contextCopy(copiedFolder, icons.Folder, ctx.Folder, ctx.FolderPath, "Copy path", false)
			}
			if ctx.Branch != "" {
				v.contextCopy(copiedBranch, icons.Branch, ctx.Branch, ctx.Branch, "Copy branch name", true)
			}
		})
	})
}

// renderBotContextLine is a bot chat's caption: the machine the bot runs on, then the bot. A
// narrow pane cuts the names, whose tooltips keep them whole.
func renderBotContextLine(ctx Context, p theme.Palette) {
	ui.Column().Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.Gap(0), style.Padding(0, 12, 0, 12)).Children(func() {
		segment := func(glyph *ui.SVG, text string) {
			if text == "" {
				return
			}
			ui.Row().Style(style.Height(contextLineHeight), style.MinWidth(0), style.Shrink(1), style.Gap(4), style.Align(style.Center), style.TextColor(p.TextMuted)).
				Tooltip(text).Label(text).Children(func() { contextSegmentBody(func() *ui.SVG { return glyph }, text, false) })
		}
		segment(icons.Server, ctx.Machine)
		segment(icons.Bot, ctx.Bot)
	})
}

// contextSegmentBody is a segment's glyph and text, in the ink of what holds it.
func contextSegmentBody(glyph func() *ui.SVG, text string, mono bool) {
	ui.Icon(glyph).Style(style.Width(contextGlyph), style.Height(contextGlyph), style.NoShrink(true))
	label := ui.Text(text).Style(style.FontSize(theme.FontXS), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
	if mono {
		label.Style(style.Font("monospace"))
	}
}

// contextCopy is a segment that copies value when clicked, and says so for
// a moment. With nothing to copy it only shows its text.
func (v *view) contextCopy(id string, glyph *ui.SVG, text, value, title string, mono bool) {
	p := v.p
	if value == "" {
		ui.Row().Style(style.MaxWidth(contextNameWidth), style.MinWidth(0), style.Shrink(1), style.Gap(4), style.Align(style.Center), style.TextColor(p.TextMuted)).Children(func() {
			contextSegmentBody(func() *ui.SVG { return glyph }, text, mono)
		})
		return
	}
	copied := ui.NewMemo(func() bool { return v.s.copied.Get() == id })
	or := func(rest string) func() string {
		return func() string {
			if copied.Get() {
				return "Copied"
			}
			return rest
		}
	}
	lit := style.TextColor(p.TextSecondary)
	ui.ButtonBase().Label(or(title)).Tooltip(or(value)).
		Style(style.MaxWidth(contextNameWidth), style.MinWidth(0), style.Shrink(1), style.Height(contextLineHeight), style.Gap(4), style.Justify(style.Start), style.Cursor(style.CursorPointer), style.TextColor(p.TextMuted), style.Hover(lit), style.Focused(lit)).
		Children(func() {
			contextSegmentBody(func() *ui.SVG {
				if copied.Get() {
					return icons.Check
				}
				return glyph
			}, text, mono)
		}).
		OnClick(func() { v.copy(id, value) })
}
