package terminalpane

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Render draws the live libghostty-vt terminal view with a Herdr-style inline scrollback find bar.
func Render(c *ui.Context, sess *PaneSession, pal theme.Palette) {
	if sess == nil || sess.Term == nil {
		ui.Column(c).Fill().Padding(20).Gap(6).Background(pal.BgPanel).Children(func() {
			ui.Text(c, "Connecting to terminal stream…").FontSize(12).TextColor(pal.TextMuted)
		})
		return
	}

	if c.Shortcut(ui.Cmd, ui.KeyF) {
		sess.SearchOpen = !sess.SearchOpen
		if !sess.SearchOpen {
			sess.SearchText = ""
			sess.Term.Search("")
		}
	}

	ui.Column(c).Fill().Background(pal.BgPanel).Children(func() {
		if sess.SearchOpen {
			ui.Column(c).FillWidth().Background(pal.BgSurface).Children(func() {
				ui.Row(c).FillWidth().Height(36).PaddingX(10).Gap(6).Children(func() {
					inp := ui.TextInput(c, &sess.SearchText).Placeholder("Find in terminal…").Width(240)
					if inp.Changed() {
						sess.Term.Search(sess.SearchText)
					}
					if sess.SearchInfo.Total > 0 {
						ui.Text(c, fmt.Sprintf("%d / %d", sess.SearchInfo.Selected+1, sess.SearchInfo.Total)).
							FontSize(11).TextColor(pal.TextSecondary)
					}
					ui.Box(c).FillWidth()
					if findActionBtn(c, "↑", pal) {
						sess.Term.SearchPrevious()
					}
					if findActionBtn(c, "↓", pal) {
						sess.Term.SearchNext()
					}
					if findActionBtn(c, "×", pal) {
						sess.SearchOpen = false
						sess.SearchText = ""
						sess.Term.Search("")
					}
				})
				theme.HDivider(c, pal.BorderSubtle)
			})
		}

		terminal.View(c, sess.Term).Fill()
	})
}

func findActionBtn(c *ui.Context, label string, p theme.Palette) bool {
	b := ui.ButtonBase(c).PaddingX(7).PaddingY(3).Radius(5)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() {
		ui.Text(c, label).FontSize(12).TextColor(p.TextSecondary)
	})
	return b.Clicked()
}
