package sidebar

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

const (
	resourceCPUWidth = 40
	resourceMemWidth = 56
)

func (r *resourceManager) renderResources(c *ui.Context, p theme.Palette, cb Callbacks) {
	r.memorySummary(c, p)
	if r.tree.orphans > 0 {
		ui.Row(c).FillWidth().Padding(2, 12, 8, 12).Shrink(0).Children(func() {
			ui.Row(c).FillWidth().Padding(4, 6, 4, 8).Gap(4).AlignItems(ui.Center).
				Border(1, p.WarningBorder).Radius(6).Background(p.WarningSoft).Children(func() {
				label := fmt.Sprintf("%d orphan terminals", r.tree.orphans)
				if r.tree.orphans == 1 {
					label = "1 orphan terminal"
				}
				ui.Text(c, label).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").FontSize(12).
					FontWeight(theme.WeightMedium).TextColor(p.Warning)
				if uikit.Button(c, "Cleanup", p, uikit.ButtonProps{
					Label: "Open Cleanup", Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ChevronRight,
				}).Clicked() {
					r.tab = 2
					r.refresh(cb, nil)
				}
			})
		})
	}
	theme.HDivider(c, p.BorderSubtle)
	ui.Row(c).FillWidth().Height(28).PaddingX(12).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		r.sortHeader(c, p, "Name", resourceSortName, 0)
		r.sortHeader(c, p, "CPU", resourceSortCPU, resourceCPUWidth)
		r.sortHeader(c, p, "Mem", resourceSortMem, resourceMemWidth)
	})
	theme.HDivider(c, p.BorderSubtle)
	ui.Scroll(c.Key("resources-tree")).Fill().MinHeight(0).Padding(4).Children(func() {
		for _, group := range r.tree.projects {
			r.treeRow(c, group, 0, false, p, cb)
		}
		r.treeRow(c, &r.tree.app, 0, false, p, cb)
	})
}

func (r *resourceManager) memorySummary(c *ui.Context, p theme.Palette) {
	owners := [...]struct {
		title  string
		memory uint64
		color  ui.Color
	}{
		{"GOrca", r.tree.app.metric.memory, ui.Hex("#51a2ff")},
		{"Agents", r.tree.agents, ui.Hex("#2dd4bf")},
		{"Other terminals", r.tree.terminals, ui.Hex("#808084")},
	}
	if !p.IsDark {
		owners[0].color, owners[1].color = ui.Hex("#3b82f6"), ui.Hex("#0d9488")
	}
	total := owners[0].memory + owners[1].memory + owners[2].memory
	capacity := r.data.TotalMemoryKiB
	ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Children(func() {
			ui.Text(c, "Memory").Grow(1).FontSize(12).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, resourceMemoryLabel(total)).FontSize(12).FontFeatures("tnum").TextColor(p.TextPrimary)
			if capacity > 0 {
				capLabel := strings.Replace(resourceMemoryLabel(capacity), ".0 GB", " GB", 1)
				ui.Text(c, "/ "+capLabel).FontSize(12).FontFeatures("tnum").TextColor(p.TextMuted)
			}
		})
		ui.Row(c).FillWidth().Gap(6).Children(func() {
			for i, owner := range owners {
				align := ui.Start
				if i == len(owners)-1 {
					align = ui.End
				}
				ui.Column(c.Key(owner.title)).Grow(1).Basis(0).MinWidth(0).Gap(2).AlignItems(align).Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(8, 8).Shrink(0).Radius(theme.RadiusPill).Background(owner.color)
						ui.Text(c, owner.title).MinWidth(0).SingleLine().Ellipsis("…").FontSize(11).TextColor(p.TextMuted)
					})
					ui.Text(c, resourceMemoryLabel(owner.memory)).FontSize(12).FontFeatures("tnum").TextColor(p.TextPrimary)
				})
			}
		})
		// Keep the full bar as machine capacity and cap shared RSS sums at the edge.
		ui.Row(c).FillWidth().Height(4).Radius(2).Clip().Background(p.Fill).Children(func() {
			if capacity == 0 {
				return
			}
			remaining := capacity
			for _, owner := range owners {
				part := min(remaining, owner.memory)
				if part != 0 {
					ui.Box(c).WidthPercent(float32(100 * float64(part) / float64(capacity))).FillHeight().Shrink(0).Background(owner.color)
					remaining -= part
				}
			}
		})
	})
}

func (r *resourceManager) sortHeader(c *ui.Context, p theme.Palette, name string, order resourceSort, width float32) {
	b := ui.ButtonBase(c.Key(name)).Label("Sort by " + name).Cursor(ui.CursorPointer).FillHeight()
	if width == 0 {
		b.Grow(1).MinWidth(0)
	} else {
		b.Width(width).Shrink(0)
	}
	fg := p.TextMuted
	if r.tree.order == order || b.Hovered() {
		fg = p.TextPrimary
	}
	b.Children(func() {
		align := ui.Start
		if width != 0 {
			align = ui.End
		}
		ui.Row(c).Fill().Justify(align).Gap(3).AlignItems(ui.Center).Children(func() {
			if r.tree.order == order {
				glyph := icons.ArrowDown
				if r.tree.inverted {
					glyph = icons.ArrowUp
				}
				ui.Icon(c, glyph).Size(10, 10).TextColor(fg)
			}
			ui.Text(c, name).FontSize(11).TextColor(fg)
		})
	})
	if b.Clicked() {
		r.tree.changeSort(order)
	}
}

func (r *resourceManager) renderPTYs(c *ui.Context, p theme.Palette, cb Callbacks) {
	ui.Scroll(c.Key("resource-pty-list")).Fill().MinHeight(0).Padding(4).Children(func() {
		if len(r.data.PTYs) == 0 && r.err == nil {
			ui.Text(c, "No running PTYs").FontSize(12).TextColor(p.TextMuted).Padding(8)
		}
		for _, group := range r.tree.projects {
			if group.ptyCount != 0 {
				r.treeRow(c, group, 0, true, p, cb)
			}
		}
	})
}

func (r *resourceManager) treeRow(c *ui.Context, group *resourceGroup, level int, ptysOnly bool, p theme.Palette, cb Callbacks) {
	if ptysOnly && group.ptyCount == 0 {
		return
	}
	c = c.Key(group.key)
	collapseKey := group.key
	if ptysOnly {
		collapseKey = "pty-group:" + group.key
	}
	closed := r.tree.collapsed[collapseKey]
	var onClick func()
	var label, detail string
	switch {
	case group.isGroup && len(group.children) != 0:
		label = "Collapse " + group.title
		if closed {
			label = "Expand " + group.title
		}
		onClick = func() { r.tree.toggle(collapseKey) }
	case group.pty != nil:
		row := group.pty
		if row.WorktreeID != "" && row.Incarnation != "" && cb.OnOpenResourcePTY != nil {
			label = "Open " + group.title
			onClick = func() { r.open = false; cb.OnOpenResourcePTY(*row) }
		}
		if row.Cwd != nil {
			detail = *row.Cwd
		}
		if row.Process != "" {
			if detail == "" {
				detail = row.Process
			} else {
				detail = row.Process + " · " + detail
			}
		}
	case group.surface != nil && cb.OnOpenResourceSurface != nil:
		label = "Open " + group.title
		onClick = func() { r.open = false; cb.OnOpenResourceSurface(*group.surface) }
	}
	ui.Row(c).FillWidth().Height(27).AlignItems(ui.Center).Shrink(0).Children(func() {
		var row ui.Element
		if onClick == nil {
			row = ui.Row(c)
		} else {
			row = ui.ButtonBase(c).Label(label).Cursor(ui.CursorPointer)
			if row.Hovered() || row.Focused() {
				row.Background(p.BgHover)
			}
		}
		row.Grow(1).MinWidth(0).FillHeight().Radius(5).PaddingX(8).Gap(8).AlignItems(ui.Center)
		if detail != "" {
			row.Tooltip(detail)
		}
		row.Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).PaddingLeft(float32(level) * 18).Gap(5).AlignItems(ui.Center).Children(func() {
				renderResourceRowIcon(c, group, closed, p)
				fg := p.TextPrimary
				if group.surface != nil && group.surface.Kind == "browser" {
					fg = p.TextMuted
				}
				ui.Text(c, group.title).FontSize(12).TextColor(fg).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				if ptysOnly && group.pty != nil && group.pty.HostPID != 0 {
					status := "Current"
					if group.pty.HostDraining {
						status = "Draining"
					}
					ui.Text(c, fmt.Sprintf("%s · %d", status, group.pty.HostPID)).FontSize(10).
						TextColor(p.TextMuted).SingleLine().Shrink(0)
				}
			})
			if !ptysOnly || group.pty != nil {
				resourceMetricText(c, resourceCPULabel(group.metric), resourceCPUWidth, p.TextMuted)
				ink := p.TextSecondary
				if group.isGroup {
					ink = p.TextPrimary
				}
				resourceMetricText(c, resourceMemoryLabel(group.metric.memory), resourceMemWidth, ink)
			} else if group.isGroup {
				ui.Text(c, fmt.Sprintf("%d PTYs", group.ptyCount)).FontSize(11).FontFeatures("tnum").TextColor(p.TextMuted)
			}
		})
		if onClick != nil && row.Clicked() {
			onClick()
		}
		if ptysOnly && group.pty != nil && uikit.ActionIcon(c, icons.Trash, p, uikit.ActionIconProps{
			Title: "End " + group.title, BoxSize: 24, GlyphSize: 12, Danger: true, Disabled: group.pty.Incarnation == "", Static: true,
		}).Clicked() {
			r.ask("end", group.pty.ID, "End "+group.title+"?", "The terminal and its running processes will stop.")
		}
	})
	if !closed {
		for _, child := range group.children {
			r.treeRow(c, child, level+1, ptysOnly, p, cb)
		}
	}
}

func renderResourceRowIcon(c *ui.Context, g *resourceGroup, closed bool, p theme.Palette) {
	ui.Row(c).Size(12, 14).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		switch {
		case g.isGroup && len(g.children) != 0:
			glyph := icons.ChevronDown
			if closed {
				glyph = icons.ChevronRight
			}
			ui.Icon(c, glyph).Size(11, 11).TextColor(p.TextMuted)
		case g.surface != nil && g.surface.Kind == "browser":
			ui.Icon(c, icons.Globe).Size(12, 12).TextColor(p.TextMuted)
		case g.provider != "":
			icons.RenderAgent(c, g.provider, 12, p.TextSecondary)
		case g.surface != nil:
			ui.Icon(c, icons.Sparkles).Size(12, 12).TextColor(p.TextMuted)
		case g.pty != nil:
			dot := ui.Hex("#86efac")
			if !p.IsDark {
				dot = p.Success
			}
			if g.pty.Orphan {
				dot = p.Warning
			}
			ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(dot)
		}
	})
}

func resourceMetricText(c *ui.Context, text string, width float32, ink ui.Color) {
	ui.Text(c, text).Width(width).Shrink(0).TextAlign(ui.End).SingleLine().FontSize(12).FontFeatures("tnum").TextColor(ink)
}

func resourceCPULabel(m resourceMetric) string {
	switch {
	case !m.hasCPU:
		return "—"
	case m.cpu > 0 && m.cpu < 1:
		return "<1%"
	default:
		return fmt.Sprintf("%.0f%%", m.cpu)
	}
}
