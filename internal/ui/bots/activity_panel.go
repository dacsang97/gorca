package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderActivityPanel draws bots.activity's sections: handed agents, recorded workers, handed
// worktrees, plus the generic workers/in-progress/completed/automations/waits lists. Rows with a
// worktree id open its workspace; a clickable load button refreshes.
func renderActivityPanel(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Activity").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1)
			if uikit.Button(c.Key("activity-refresh-"+b.ID), "Refresh activity", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnLoadActivity != nil {
				cb.OnLoadActivity(b)
			}
		})
		if p6.ActivityE != "" {
			ui.Text(c, p6.ActivityE).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		act := p6.Activity
		sections := []struct {
			title string
			cards []ActivityCard
		}{
			{"Handed agents", act.HandedAgents},
			{"Recorded workers", act.RecordedWorkers},
			{"Handed worktrees", act.HandedWorktrees},
			{"Workers", act.Workers},
			{"In progress", act.InProgress},
			{"Completed", act.Completed},
			{"Automations", act.Automations},
			{"Waits", act.Waits},
		}
		any := false
		for _, sec := range sections {
			if len(sec.cards) == 0 {
				continue
			}
			any = true
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				ui.Text(c, sec.title).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
				for _, card := range sec.cards {
					card := card
					row := ui.ButtonBase(c.Key("activity-"+b.ID+"-"+sec.title+"-"+card.ID)).FillWidth().Padding(5, 8).Radius(theme.RadiusSM).
						Label(card.Title).Cursor(ui.CursorPointer)
					if row.Hovered() {
						row.Background(p.FillTertiary)
					}
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, card.Title).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
								detail := card.Detail
								if card.Agent != "" {
									detail = card.Agent + " · " + detail
								}
								if card.Branch != "" {
									detail += " · " + card.Branch
								}
								if detail != "" {
									ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
								}
							})
							if card.State != "" {
								uikit.Tag(c, card.State, p, uikit.TagProps{Tone: workerTone(card.State)})
							}
							if card.PR != "" {
								uikit.Tag(c, card.PR, p, uikit.TagProps{Tone: uikit.ToneInfo})
							}
						})
					})
					if sec.title == "Recorded workers" && card.State == "running" && card.ID != "" && cb.OnStopWorker != nil {
						if uikit.Button(c.Key("activity-stop-"+b.ID+"-"+card.ID), "Stop", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost, Label: "Stop worker " + card.Title}).Clicked() {
							cb.OnStopWorker(b, ChatTreeChat{}, ChatTreeWorker{Key: card.ID, Title: card.Title, DispatchID: card.ID, State: card.State})
						}
					}
					if row.Clicked() {
						if sec.title == "Automations" && card.ID != "" && cb.OnOpenAutomation != nil {
							cb.OnOpenAutomation(b, card.ID)
						} else if card.WorktreeID != "" && cb.OnOpenWorktree != nil {
							cb.OnOpenWorktree(card.WorktreeID)
						}
					}
				}
			})
		}
		if !any {
			ui.Text(c, "Nothing running right now.").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			ui.Text(c, "Handed agents, workers and worktrees show here when a bot starts work.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c.Key("workers-refresh-"+b.ID), "Refresh workers", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnLoadActivity != nil {
				cb.OnLoadActivity(b)
			}
		})
		renderWorkersList(c, s, b, p, cb)
	})
}

// renderGroupItemsPanel draws the group's items (loaded via bots.items.owner.list + group chat
// ids) with the group/all scope toggle.
func renderGroupItemsPanel(c *ui.Context, s *State, g BotGroup, p theme.Palette, cb Callbacks) {
	p6 := s.Phase6()
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Items").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1)
			inGroup := p6.GroupItemsScope != "all"
			if uikit.Button(c.Key("group-items-scope-group"), "This group", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(inGroup)}).Clicked() {
				p6.GroupItemsScope = "group"
			}
			if uikit.Button(c.Key("group-items-scope-all"), "Everywhere", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: btnVar(!inGroup)}).Clicked() {
				p6.GroupItemsScope = "all"
			}
			if uikit.Button(c.Key("group-items-refresh"), "Refresh items", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnLoadGroupItems != nil {
				cb.OnLoadGroupItems(g.ID)
			}
		})
		if p6.GroupItemsErr != "" {
			ui.Text(c, p6.GroupItemsErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		if len(p6.GroupItems) == 0 {
			ui.Text(c, "No items from this group yet").FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			return
		}
		for _, it := range p6.GroupItems {
			it := it
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(6, 8).Radius(theme.RadiusSM).
				Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
				ui.Text(c, it.Title).FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				uikit.StatusBadge(c, it.Status, statusTone(it.Status), p)
			})
		}
	})
}
