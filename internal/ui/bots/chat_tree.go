package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderChatWorkersTree draws the workers nested under one chat in the Chats tab.
func renderChatWorkersTree(c *ui.Context, s *State, b Bot, ch ChatTreeChat, p theme.Palette, cb Callbacks) {
	workers := VisibleWorkers(ch)
	if len(workers) == 0 {
		return
	}
	ui.Column(c).FillWidth().Padding(4, 14).Gap(2).Children(func() {
		ui.Text(c, "Workers").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
		for _, w := range workers {
			renderWorkerRow(c, s, b, ch, w, p, cb)
		}
	})
}

// renderWorkersList shows a bot's workers from bots.work.list (opening their workspace) plus any
// workers only in the chat tree (already drawn under their chats).
func renderWorkersList(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		if p6.WorkErr != "" {
			ui.Text(c, p6.WorkErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		if len(p6.WorkRows) == 0 {
			ui.Text(c, "No workers yet.").FontSize(theme.FontXS).TextColor(p.TextMuted)
			return
		}
		for _, w := range p6.WorkRows {
			w := w
			row := ui.ButtonBase(c.Key("work-row-"+b.ID+"-"+w.DispatchID)).FillWidth().Padding(6, 8).Radius(theme.RadiusSM).
				Label(w.TitleOr()).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
						ui.Text(c, w.TitleOr()).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
						detail := "Worker"
						if w.WorkerStatus != "" {
							detail = w.WorkerStatus
						}
						if w.Status != "" {
							detail += " · " + w.Status
						}
						if w.Branch != "" {
							detail += " · " + w.Branch
						}
						ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					})
					if w.PR != "" {
						uikit.Tag(c, w.PR, p, uikit.TagProps{Tone: uikit.ToneInfo})
					}
				})
			})
			if row.Clicked() && w.WorktreeID != "" && cb.OnOpenWorktree != nil {
				cb.OnOpenWorktree(w.WorktreeID)
			}
		}
	})
}

// TitleOr is the worker row's title, falling back to its dispatch/task id.
func (w WorkRow) TitleOr() string {
	if w.TaskID != "" {
		return w.TaskID
	}
	if w.ChatTitle != "" {
		return w.ChatTitle
	}
	if w.DispatchID != "" {
		return w.DispatchID
	}
	return "Worker"
}
