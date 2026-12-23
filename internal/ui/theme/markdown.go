package theme

import "github.com/egoist/mygo/ui/markdown"

// MarkdownTheme is the Markdown theme every chat, run output and document view uses. It sets only
// links and task boxes, to the brand Accent; everything else follows the window theme in effect,
// the editor's font size included. MyGo's default takes those two from the window theme's Accent,
// which GOrca keeps as a selected-row fill (BgAccent): a link would then be #404040 on a #0a0a0a
// chat, and #f5f5f5 on white in the light theme. Accent keeps at least 4.5:1 against the chat
// canvas and the user's bubble in both themes, and follows the theme as it paints.
var MarkdownTheme = &markdown.Theme{Link: Colors.Accent, Checkbox: Colors.Accent}
