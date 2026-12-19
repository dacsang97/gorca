package sidebar

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type ResourceSnapshot struct {
	orcarpc.ResourceUsage
	Projects     map[string]ResourceProject // keyed by worktree ID
	Surfaces     []ResourceSurface
	Worktrees    []orcarpc.ResourceWorktree
	WorkspaceErr error
}

type ResourceProject struct {
	ProjectID, ProjectName, WorktreeName string
}

type ResourceSurface struct {
	WorktreeID, PaneID, TabID, Title, Kind, Provider, SessionID string
}

type resourceManager struct {
	open, confirm, busy       bool
	tab                       int
	data                      ResourceSnapshot
	err                       error
	action, id, title, detail string
	tree                      resourceTree
	machine, shown            string
	pinned                    bool
	generation                uint64
}

func (r *resourceManager) refresh(cb Callbacks, actionErr error) {
	r.busy, r.err = true, actionErr
	r.generation++
	generation := r.generation
	done := func(data ResourceSnapshot, err error) {
		if generation != r.generation {
			return
		}
		r.data, r.busy = data, false
		r.tree.replace(data)
		if r.shown != "" {
			r.tree.app.title = "Application"
		}
		if actionErr == nil {
			r.err = err
		}
	}
	if r.shown != "" && cb.LoadRemoteResources != nil {
		cb.LoadRemoteResources(r.shown, done)
	} else {
		cb.LoadResources(r.tab == 2, done)
	}
}

func (r *resourceManager) ask(action, id, title, detail string) {
	r.action, r.id, r.title, r.detail = action, id, title, detail
	r.open, r.confirm = false, true
}

func renderResourceManager(c *ui.Context, r *resourceManager, scopeOpen *bool, p theme.Palette, cb Callbacks) {
	trigger := uikit.ActionIcon(c, icons.Activity, p, uikit.ActionIconProps{
		BoxSize: 28, GlyphSize: 14, Title: "Resource Manager", Active: r.open,
	})
	shown := r.machine
	if !r.pinned && cb.LoadRemoteResources != nil {
		for _, machine := range cb.Machines {
			if machine.Active && machineOnline(machine) {
				shown = machine.ID
				break
			}
		}
	}
	if r.shown != shown {
		r.shown = shown
		r.data = ResourceSnapshot{}
		r.generation++
		r.busy = false
		if r.open {
			r.refresh(cb, nil)
		}
	}
	if trigger.Clicked() {
		r.open = !r.open
		*scopeOpen = false
		if r.open && !r.busy {
			r.refresh(cb, nil)
		}
	}
	if p.IsDark {
		p.BgElevated = ui.Hex("#080809")
		p.TextPrimary = ui.Hex("#f4f4f5")
		p.TextSecondary = ui.Hex("#b4b4b8")
		p.TextMuted = ui.Hex("#a1a1aa")
		p.BorderSubtle = ui.Hex("#202023")
		p.Border = ui.Hex("#303036")
		p.BgHover = ui.Hex("#19191c")
	}
	ui.PopoverBase(c, trigger, &r.open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 416, p)
		panel.AttachTo(trigger, ui.AnchorTopEnd, ui.AnchorBottomEnd).MarginBottom(4).
			MaxWidthPercent(98).MaxHeightPercent(99).Column().Height(640).Padding(0).
			Radius(8).Border(1, p.Border).Clip()
		panel.Children(func() {
			r.header(c, p, cb)
			theme.HDivider(c, p.BorderSubtle)
			if r.err != nil {
				ui.Text(c, r.err.Error()).FontSize(theme.FontSM).TextColor(p.Danger).Wrap().Padding(6, 12)
			}
			if r.busy {
				ui.Text(c, "Updating local resources…").FontSize(theme.FontSM).TextColor(p.TextMuted).Padding(8, 12)
				return
			}
			if r.shown != "" {
				cb.OnOpenResourcePTY, cb.OnOpenResourceSurface = nil, nil
				if r.tab != 0 {
					ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(8).Children(func() {
						ui.Text(c, "This tab is available on the local machine only").FontSize(12).TextColor(p.TextMuted)
						if uikit.Button(c, "Show local machine", p, uikit.ButtonProps{Icon: icons.Desktop, Size: theme.SizeSM}).Clicked() {
							r.pinned, r.machine = true, ""
						}
					})
					return
				}
			}
			switch r.tab {
			case 0:
				r.renderResources(c, p, cb)
			case 1:
				r.renderPTYs(c, p, cb)
			case 2:
				ui.Scroll(c.Key("cleanup-list")).Fill().MinHeight(0).Padding(12).Gap(8).Children(func() {
					r.cleanup(c, p)
				})
			}
		})
	})
}

func (r *resourceManager) header(c *ui.Context, p theme.Palette, cb Callbacks) {
	ui.Row(c).FillWidth().Height(39).PaddingX(8).AlignItems(ui.Center).Gap(2).Shrink(0).Children(func() {
		for i, item := range [...]struct {
			label string
			icon  *ui.SVG
		}{{"Resources", icons.Activity}, {"PTYs", icons.Terminal}, {"Cleanup", icons.Sparkles}} {
			btn := ui.ButtonBase(c.Key(item.label)).Label(item.label).Height(39).PaddingX(4).
				Disabled(r.busy).Cursor(ui.CursorPointer)
			fg := p.TextSecondary
			if r.tab == i || btn.Hovered() {
				fg = p.TextPrimary
			}
			btn.Children(func() {
				ui.Column(c).FillHeight().Children(func() {
					ui.Row(c).Grow(1).AlignItems(ui.Center).Gap(5).Children(func() {
						ui.Icon(c, item.icon).Size(12, 12).TextColor(fg)
						ui.Text(c, item.label).FontSize(12).TextColor(fg).SingleLine()
						if i == 1 && len(r.data.PTYs) > 0 {
							ui.Text(c, fmt.Sprint(len(r.data.PTYs))).FontSize(11).TextColor(p.TextMuted).FontFeatures("tnum")
						}
						if i == 2 && r.tree.orphans > 0 {
							ui.Text(c, fmt.Sprint(r.tree.orphans)).PaddingX(4).Radius(theme.RadiusPill).
								Background(p.WarningSoft).FontSize(10).TextColor(p.Warning).FontFeatures("tnum")
						}
					})
					mark := ui.Box(c).Height(2).FillWidth().Shrink(0)
					if r.tab == i {
						mark.Background(p.TextPrimary)
					}
				})
			})
			if btn.Clicked() && r.tab != i {
				r.tab = i
				if i == 2 && r.shown == "" {
					r.refresh(cb, nil)
				}
			}
		}
		ui.Box(c).Grow(1).MinWidth(0)
		if uikit.ActionIcon(c, icons.Refresh, p, uikit.ActionIconProps{
			Title: "Refresh resources", BoxSize: 24, GlyphSize: 12, Disabled: r.busy, Static: true,
		}).Clicked() {
			r.refresh(cb, nil)
		}
		uikit.ActionIcon(c, icons.Desktop, p, uikit.ActionIconProps{
			Title: "Resource machine", BoxSize: 24, GlyphSize: 13, Static: true,
		}).PopoverMenuButton(func(m *ui.Menu) {
			if m.Item("Follow active workspace").Radio(!r.pinned).Chosen() {
				r.pinned, r.machine = false, ""
			}
			if m.Item("Local machine").Radio(r.pinned && r.machine == "").Chosen() {
				r.pinned, r.machine = true, ""
			}
			for _, machine := range cb.Machines {
				if machine.ID != "" && machineOnline(machine) && cb.LoadRemoteResources != nil &&
					m.Item(machine.Name).ID(machine.ID).Radio(r.pinned && r.machine == machine.ID).Chosen() {
					r.pinned, r.machine = true, machine.ID
				}
			}
		})
		uikit.ActionIcon(c, icons.MoreHorizontal, p, uikit.ActionIconProps{
			Title: "More actions", BoxSize: 24, GlyphSize: 14, Disabled: r.busy, Static: true,
		}).PopoverMenuButton(func(m *ui.Menu) {
			if resourceMenuItem(m.Item("Restart local daemon…"), "Restart local daemon…", icons.Refresh).
				Disabled(!cb.CanRestartDaemon).Chosen() {
				r.ask("restart", "", "Restart local daemon?", "Local connections will reconnect. Running terminals and agents stay alive.")
			}
			killLabel := "Kill all sessions…"
			if r.shown != "" {
				killLabel = "Kill all local sessions…"
			}
			if resourceMenuItem(m.Item(killLabel), killLabel, icons.Trash).Danger().Chosen() {
				r.ask("all", "", "Kill all local sessions?", "This ends every running local terminal and its processes. Paired machines are not affected.")
			}
		})
	})
}

func resourceMenuItem(item *ui.MenuItem, title string, glyph *ui.SVG) *ui.MenuItem {
	return item.Content(func(row ui.MenuItemContent) {
		c := row.Context
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, glyph).Size(14, 14).TextColor(row.Text)
			ui.Text(c, title).FontSize(12).TextColor(row.Text).SingleLine()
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
	orphans := r.tree.orphans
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
	switch {
	case kib == 0:
		return "—"
	case kib < 1024:
		return fmt.Sprintf("%d KB", kib)
	case kib < 1024*1024:
		return fmt.Sprintf("%.0f MB", float64(kib)/1024)
	default:
		return fmt.Sprintf("%.1f GB", float64(kib)/(1024*1024))
	}
}
