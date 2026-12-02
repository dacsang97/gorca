package terminalpane

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Render draws the live libghostty-vt terminal view with an optional inline scrollback search bar.
func Render(c *ui.Context, sess *PaneSession, pal theme.Palette) {
	if sess == nil || sess.Term == nil {
		ui.Column(c).Fill().Padding(16).Gap(8).Background(pal.BgPanel).Children(func() {
			ui.Text(c, "Connecting to terminal stream...").FontSize(13).TextColor(pal.TextMuted)
		})
		return
	}

	ui.Column(c).Fill().Background(pal.BgPanel).Children(func() {
		if sess.SearchOpen {
			ui.Row(c).FillWidth().Height(32).PaddingX(8).Gap(6).Background(pal.BgSurface).Border(1, pal.Border).Children(func() {
				inp := ui.TextInput(c, &sess.SearchText).Placeholder("Search scrollback...").Width(240)
				if inp.Changed() {
					sess.Term.Search(sess.SearchText)
				}
				if sess.SearchInfo.Total > 0 {
					ui.Text(c, fmt.Sprintf("%d/%d", sess.SearchInfo.Selected+1, sess.SearchInfo.Total)).
						FontSize(11).TextColor(pal.TextSecondary)
				}
				if ui.Button(c, "Prev").Clicked() {
					sess.Term.SearchPrevious()
				}
				if ui.Button(c, "Next").Clicked() {
					sess.Term.SearchNext()
				}
				if ui.Button(c, "×").Clicked() {
					sess.SearchOpen = false
					sess.SearchText = ""
					sess.Term.Search("")
				}
			})
		}

		terminal.View(c, sess.Term).Fill()
	})
}
