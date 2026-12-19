package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderWorkerRow draws one worker nested under its chat: title, state/branch, and a click that
// opens the worker's workspace through the shell's worktree open mechanism.
func renderWorkerRow(c *ui.Context, s *State, b Bot, ch ChatTreeChat, w ChatTreeWorker, p theme.Palette, cb Callbacks) {
	title := w.Title
	if title == "" {
		title = "Worker"
	}
	row := ui.ButtonBase(c.Key("bot-worker-"+b.ID+"-"+w.Key)).FillWidth().Padding(4, 8).Radius(theme.RadiusXS).
		Label(title).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, title).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				detail := w.State
				if w.Branch != "" {
					detail += " · " + w.Branch
				}
				if w.Summary != "" {
					detail += " · " + w.Summary
				}
				if detail != "" {
					ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				}
			})
			if w.State != "" {
				uikit.Tag(c, w.State, p, uikit.TagProps{Tone: workerTone(w.State)})
			}
		})
	})
	if row.Clicked() && cb.OnOpenWorker != nil {
		cb.OnOpenWorker(b, ch, w)
	}
	// A worker still running can be stopped from its row; the stop is its own click.
	if w.State == "running" && w.DispatchID != "" && cb.OnStopWorker != nil {
		if uikit.Button(c.Key("bot-worker-stop-"+b.ID+"-"+w.Key), "Stop", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Label: "Stop worker " + title}).Clicked() {
			cb.OnStopWorker(b, ch, w)
		}
	}
}
