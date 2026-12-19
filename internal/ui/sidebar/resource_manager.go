package sidebar

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type ResourceSnapshot struct {
	orcarpc.ResourceUsage
	Worktrees    []orcarpc.ResourceWorktree
	WorkspaceErr error
}

type resourceManager struct {
	open, menu, confirm, busy bool
	tab                       int
	data                      ResourceSnapshot
	err                       error
	action, id, title, detail string
}

func (r *resourceManager) refresh(cb Callbacks, actionErr error) {
	r.busy, r.err = true, actionErr
	cb.LoadResources(r.tab == 2, func(data ResourceSnapshot, err error) {
		r.data, r.busy = data, false
		if actionErr == nil {
			r.err = err
		}
	})
}

func (r *resourceManager) ask(action, id, title, detail string) {
	r.action, r.id, r.title, r.detail = action, id, title, detail
	r.open, r.menu, r.confirm = false, false, true
}

func renderResourceManager(c *ui.Context, r *resourceManager, scopeOpen *bool, p theme.Palette, cb Callbacks) {
	trigger := uikit.ActionIcon(c, icons.Activity, p, uikit.ActionIconProps{
		BoxSize: 28, GlyphSize: 15, Title: "Resource Manager", Active: r.open,
	})
	if trigger.Clicked() {
		r.open = !r.open
		*scopeOpen = false
		r.menu = false
		if r.open && !r.busy {
			r.refresh(cb, nil)
		}
	}
	ui.PopoverBase(c, trigger, &r.open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 440, p)
		panel.AttachTo(trigger, ui.AnchorTopEnd, ui.AnchorBottomEnd).MarginBottom(6).
			MaxWidthPercent(96).MaxHeightPercent(80).Column().Height(340).Padding(0)
		panel.Children(func() {
			ui.Row(c).FillWidth().Padding(6, 8).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
				for i, label := range [...]string{"Resources", "PTYs", "Cleanup"} {
					if uikit.Button(c.Key(label), label, p, uikit.ButtonProps{
						Variant: uikit.BtnGhost, Active: r.tab == i, Size: theme.SizeSM, Disabled: r.busy,
					}).Clicked() {
						r.tab, r.menu = i, false
						if i == 2 {
							r.refresh(cb, nil)
						}
					}
				}
				ui.Box(c).Grow(1)
				if uikit.ActionIcon(c, icons.Refresh, p, uikit.ActionIconProps{
					Title: "Refresh resources", BoxSize: 24, Disabled: r.busy,
				}).Clicked() {
					r.refresh(cb, nil)
				}
				if uikit.ActionIcon(c, icons.MoreHorizontal, p, uikit.ActionIconProps{
					Title: "More actions", BoxSize: 24, Active: r.menu, Disabled: r.busy,
				}).Clicked() {
					r.menu = !r.menu
				}
			})
			theme.HDivider(c, p.BorderSubtle)
			if r.menu {
				ui.Column(c).FillWidth().Padding(6).Gap(2).Background(p.FillQuaternary).Children(func() {
					if uikit.Button(c, "Restart local daemon…", p, uikit.ButtonProps{
						Variant: uikit.BtnGhost, Icon: icons.Refresh, Block: true, AlignStart: true, Disabled: !cb.CanRestartDaemon,
					}).Clicked() {
						r.ask("restart", "", "Restart local daemon?", "Local connections will reconnect. Running terminals and agents stay alive.")
					}
					if uikit.Button(c, "Kill all sessions…", p, uikit.ButtonProps{
						Variant: uikit.BtnGhost, Icon: icons.Trash, Block: true, AlignStart: true,
					}).Clicked() {
						r.ask("all", "", "Kill all local sessions?", "This ends every running local terminal and its processes. Paired machines are not affected.")
					}
				})
			}
			ui.Scroll(c.Key(fmt.Sprintf("resource-tab:%d", r.tab))).Fill().MinHeight(0).Padding(10).Gap(6).Children(func() {
				if r.err != nil {
					ui.Text(c, r.err.Error()).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
				}
				if r.busy {
					ui.Text(c, "Updating local resources…").FontSize(theme.FontSM).TextColor(p.TextMuted)
					return
				}
				switch r.tab {
				case 0:
					resourceRow(c, "Local daemon", "Resident memory", resourceMemoryLabel(r.data.DaemonRSSKiB), p, nil)
					resourceRow(c, "Terminal processes", fmt.Sprintf("%d running PTYs · resident memory by process tree", len(r.data.PTYs)), "", p, nil)
					for _, row := range r.data.PTYs {
						resourceRow(c.Key(row.ID), resourceTitle(row), row.Process, resourceMemoryLabel(row.RSSKiB), p, nil)
					}
				case 1:
					if len(r.data.PTYs) == 0 && r.err == nil {
						resourceRow(c, "No running PTYs", "Local terminal sessions will appear here", "", p, nil)
					}
					for _, row := range r.data.PTYs {
						detail := row.Process
						if row.PID != nil {
							detail = fmt.Sprintf("PID %d · %s", *row.PID, detail)
						}
						if row.Cwd != nil {
							detail = strings.TrimSuffix(detail, " · ") + " · " + *row.Cwd
						}
						resourceRow(c.Key(row.ID), resourceTitle(row), strings.Trim(detail, " ·"), "", p, func() {
							if uikit.Button(c, "End", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: row.Incarnation == "",
								Label: "End " + resourceTitle(row)}).Clicked() {
								r.ask("end", row.ID, "End "+resourceTitle(row)+"?", "The terminal and its running processes will stop.")
							}
						})
					}
				case 2:
					r.cleanup(c, p)
				}
			})
		})
	})
}

func renderResourceConfirmation(c *ui.Context, r *resourceManager, p theme.Palette, cb Callbacks) {
	if uikit.Modal(c, &r.confirm, p, uikit.ModalProps{
		Title: r.title, Subtitle: r.detail, OkText: "Confirm", DangerOk: r.action != "restart",
	}, nil) {
		r.confirm, r.open, r.busy = false, true, true
		var scope orcarpc.EndResourcePTYs
		scope.All = r.action == "all"
		scope.OrphansOnly = r.action == "orphans"
		for _, row := range r.data.PTYs {
			if (scope.OrphansOnly && row.Orphan) || (r.action == "end" && row.ID == r.id) {
				scope.PTYs = append(scope.PTYs, orcarpc.ResourcePTYIdentity{ID: row.ID, Incarnation: row.Incarnation})
			}
		}
		cb.RunResourceAction(r.action, r.id, scope, func(err error) { r.refresh(cb, err) })
	}
}

func (r *resourceManager) cleanup(c *ui.Context, p theme.Palette) {
	orphans := 0
	for _, row := range r.data.PTYs {
		if row.Orphan {
			orphans++
		}
	}
	resourceRow(c, "Orphan terminals", fmt.Sprintf("%d standalone terminals with no workspace tab", orphans), "", p, func() {
		if uikit.Button(c, "End all", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: orphans == 0}).Clicked() {
			r.ask("orphans", "", "End orphan terminals?", "This ends the listed standalone terminals. Terminals owned by workspace tabs or agents are not included.")
		}
	})
	resourceRow(c, "Worktrees", "Remove merged or archived local worktrees without forcing Git", "", p, nil)
	if r.data.WorkspaceErr != nil {
		ui.Text(c, r.data.WorkspaceErr.Error()).TextColor(p.Danger).FontSize(theme.FontSM).Wrap()
	} else if len(r.data.Worktrees) == 0 {
		ui.Text(c, "No merged or archived worktrees").TextColor(p.TextMuted).FontSize(theme.FontSM)
	}
	for _, wt := range r.data.Worktrees {
		resourceRow(c.Key(wt.ID), wt.Label(), wt.Reason+" · "+wt.Path, "", p, func() {
			if uikit.Button(c, "Remove…", p, uikit.ButtonProps{Size: theme.SizeSM, Label: "Remove " + wt.Label()}).Clicked() {
				r.ask("remove", wt.ID, "Remove "+wt.Label()+"?", "Git will refuse to remove a worktree with local changes.")
			}
		})
	}
}

func resourceRow(c *ui.Context, title, detail, value string, p theme.Palette, action func()) {
	ui.Row(c).FillWidth().Padding(8, 10).Gap(8).AlignItems(ui.Center).Radius(theme.RadiusSM).Background(p.FillQuaternary).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
			if detail != "" {
				ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
			}
		})
		if value != "" {
			ui.Text(c, value).FontSize(theme.FontXS).TextColor(p.TextSecondary).Shrink(0)
		}
		if action != nil {
			action()
		}
	})
}

func resourceTitle(row orcarpc.ResourcePTY) string {
	for _, name := range []string{row.Title, row.Process, row.ID} {
		if name != "" {
			return name
		}
	}
	return "Terminal"
}

func resourceMemoryLabel(kib uint64) string {
	if kib == 0 {
		return "Unavailable"
	}
	return fmt.Sprintf("%.1f MiB", float64(kib)/1024)
}
