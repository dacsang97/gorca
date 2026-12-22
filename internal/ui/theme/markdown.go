package theme

import (
	"github.com/egoist/mygo/ui/markdown"
)

var (
	darkMarkdownTheme  = buildMarkdownTheme(Dark)
	lightMarkdownTheme = buildMarkdownTheme(Light)
)

// buildMarkdownTheme sets only links and task boxes, to the brand Accent; everything else follows
// the window theme in effect, the editor's font size included. MyGo's default takes those two from
// the window theme's Accent, which GOrca keeps as a selected-row fill (BgAccent): a link would then
// be #404040 on a #0a0a0a chat, and #f5f5f5 on white in the light theme.
func buildMarkdownTheme(p Palette) *markdown.Theme {
	return &markdown.Theme{Link: p.Accent, Checkbox: p.Accent}
}

// MarkdownTheme is the Markdown theme every chat, run output and document view uses; its links
// keep at least 4.5:1 against the chat canvas and the user's bubble in both themes.
func (p Palette) MarkdownTheme() *markdown.Theme {
	if p.IsDark {
		return darkMarkdownTheme
	}
	return lightMarkdownTheme
}
