package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// RenderPhoneAccessNote explains where an access decision can also be answered when this computer
// is being driven from a paired phone. Phone accept/decline updates the same waiting request and
// grant as the desktop confirm.
func RenderPhoneAccessNote(c *ui.Context, s *State, p theme.Palette) {
	if s != nil && s.IsDesktop {
		return
	}
	ui.Text(c, "You can also answer this access request from your paired phone; it updates the same Who can ask list.").
		FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
}
