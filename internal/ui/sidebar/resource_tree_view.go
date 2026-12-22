package sidebar

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	resourceCPUWidth = 40
	resourceMemWidth = 56
)

// The colors of the memory's owners, and of a live terminal's dot.
var (
	memoryApp       = style.LightDark(style.Hex("#3b82f6"), style.Hex("#51a2ff"))
	memoryAgents    = style.LightDark(style.Hex("#0d9488"), style.Hex("#2dd4bf"))
	memoryTerminals = style.Hex("#808084")
	liveTerminal    = style.LightDark(theme.Light.Success, style.Hex("#86efac"))
)

func (v resourceView) resources() {
	r, p := v.r, v.p
	v.memorySummary()
	ui.Show(v.is(func() bool { return r.tree.orphans > 0 }), func() {
		ui.Row().Style(fillWidth, style.Padding(2, 12, 8, 12), style.NoShrink(true)).Children(func() {
			ui.Row().Style(fillWidth, style.Padding(4, 6, 4, 8), style.Gap(4), style.Align(style.Center),
				style.BorderWidth(1), style.BorderColor(p.WarningBorder), style.Radius(6), style.Background(p.WarningSoft)).Children(func() {
				ui.Text(v.text(func() string {
					if r.tree.orphans == 1 {
						return "1 orphan terminal"
					}
					return fmt.Sprintf("%d orphan terminals", r.tree.orphans)
				})).Style(grow, oneLine, style.FontSize(12), weight(theme.WeightMedium), style.TextColor(p.Warning))
				uikit.Button("Cleanup", p, uikit.ButtonProps{Label: "Open Cleanup", Variant: uikit.BtnGhost, Size: theme.SizeSM, TrailingIcon: icons.ChevronRight}).OnClick(func() {
					r.tab.Set(tabCleanup)
					r.refresh(v.cb, nil)
				})
			})
		})
	})
	theme.HDivider(p.BorderSubtle)
	ui.Row().Style(fillWidth, style.Height(28), style.PaddingX(12), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		v.sortHeader("Name", resourceSortName, 0)
		v.sortHeader("CPU", resourceSortCPU, resourceCPUWidth)
		v.sortHeader("Mem", resourceSortMem, resourceMemWidth)
	})
	theme.HDivider(p.BorderSubtle)
	v.tree(false)
}

// memoryOwner is one of the three owners the memory bar tells apart.
type memoryOwner int

func (v resourceView) memoryOf(owner memoryOwner) uint64 {
	switch owner {
	case 0:
		return v.r.tree.app.metric.memory
	case 1:
		return v.r.tree.agents
	}
	return v.r.tree.terminals
}

func (v resourceView) memorySummary() {
	r, p := v.r, v.p
	owners := [...]struct {
		title string
		color style.Color
	}{{"GOrca", memoryApp}, {"Agents", memoryAgents}, {"Other terminals", memoryTerminals}}
	number := style.Of(style.FontSize(12), tabularNums)
	ui.Column().Style(fillWidth, style.Padding(10, 12), style.Gap(8), style.NoShrink(true)).Children(func() {
		ui.Row().Style(fillWidth, style.Align(style.Center), style.Gap(4)).Children(func() {
			ui.Text("Memory").Style(style.Grow(1), style.FontSize(12), weight(theme.WeightMedium), style.TextColor(p.TextPrimary))
			ui.Text(v.text(func() string {
				return resourceMemoryLabel(v.memoryOf(0) + v.memoryOf(1) + v.memoryOf(2))
			})).Style(number, style.TextColor(p.TextPrimary))
			ui.Show(v.is(func() bool { return r.data.TotalMemoryKiB > 0 }), func() {
				ui.Text(v.text(func() string {
					return "/ " + strings.Replace(resourceMemoryLabel(r.data.TotalMemoryKiB), ".0 GB", " GB", 1)
				})).Style(number, style.TextColor(p.TextMuted))
			})
		})
		ui.Row().Style(fillWidth, style.Gap(6)).Children(func() {
			for i, owner := range owners {
				align := style.Start
				if i == len(owners)-1 {
					align = style.End
				}
				ui.Column().Style(grow, style.Basis(0), style.Gap(2), style.Align(align)).Children(func() {
					ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
						ui.Box().Style(size(8, 8), style.NoShrink(true), style.Radius(theme.RadiusPill), style.Background(owner.color))
						ui.Text(owner.title).Style(style.MinWidth(0), oneLine, style.FontSize(11), style.TextColor(p.TextMuted))
					})
					ui.Text(v.text(func() string { return resourceMemoryLabel(v.memoryOf(memoryOwner(i))) })).Style(number, style.TextColor(p.TextPrimary))
				})
			}
		})
		// Keep the full bar as machine capacity and cap shared RSS sums at the edge.
		ui.Row().Style(fillWidth, style.Height(4), style.Radius(2), style.Overflow(style.Clip), style.Background(p.Fill)).Children(func() {
			for i, owner := range owners {
				share := func() style.Length {
					r.rev.Track()
					capacity := r.data.TotalMemoryKiB
					if capacity == 0 {
						return style.Percent(0)
					}
					remaining := capacity
					for before := range i {
						remaining -= min(remaining, v.memoryOf(memoryOwner(before)))
					}
					return style.Percent(float32(100 * float64(min(remaining, v.memoryOf(memoryOwner(i)))) / float64(capacity)))
				}
				ui.Box().Style(style.Width(share), style.Height(style.Fill), style.NoShrink(true), style.Background(owner.color))
			}
		})
	})
}

func (v resourceView) sortHeader(name string, order resourceSort, width float32) {
	r, p := v.r, v.p
	on := v.is(func() bool { return r.tree.order == order })
	ink := style.Of(style.TextColor(p.TextMuted), style.GroupHover(style.TextColor(p.TextPrimary)), style.When(on, style.TextColor(p.TextPrimary)))
	b := ui.ButtonBase().Group().Label("Sort by "+name).Style(pointer, style.Height(style.Fill))
	align := style.Start
	if width == 0 {
		b.Style(grow)
	} else {
		b.Style(style.Width(width), style.NoShrink(true))
		align = style.End
	}
	b.OnClick(func() {
		r.tree.changeSort(order)
		r.rev.Touch()
	}).Children(func() {
		ui.Row().Style(fillBoth, style.Justify(align), style.Gap(3), style.Align(style.Center)).Children(func() {
			ui.Show(on, func() {
				ui.Icon(func() *ui.SVG {
					r.rev.Track()
					if r.tree.inverted {
						return icons.ArrowUp
					}
					return icons.ArrowDown
				}).Style(size(10, 10), ink)
			})
			ui.Text(name).Style(style.FontSize(11), ink)
		})
	})
}

func (v resourceView) ptys() {
	ui.Show(v.is(func() bool { return len(v.r.data.PTYs) == 0 && v.r.err == nil }), func() {
		ui.Text("No running PTYs").Style(style.FontSize(12), style.TextColor(v.p.TextMuted), style.Margin(4), style.Padding(8))
	})
	v.tree(true)
}

// resourceRef is a row of the resource tree: its path of keys from the root.
type resourceRef struct {
	path  string
	level int
	press resourcePress
}

// resourcePress is what pressing a row does.
type resourcePress uint8

const (
	pressNothing resourcePress = iota
	pressFold
	pressPTY
	pressSurface
)

// resourceRows is one reading of the open rows of the tree.
type resourceRows struct {
	order  []resourceRef
	groups map[string]*resourceGroup
}

func (v resourceView) press(g *resourceGroup) resourcePress {
	switch {
	case g.isGroup && len(g.children) != 0:
		return pressFold
	case v.r.shown != "":
		// Another machine's terminals and tabs do not open here.
	case g.pty != nil:
		if g.pty.WorktreeID != "" && g.pty.Incarnation != "" && v.cb.OnOpenResourcePTY != nil {
			return pressPTY
		}
	case g.surface != nil && v.cb.OnOpenResourceSurface != nil:
		return pressSurface
	}
	return pressNothing
}

func foldKey(g *resourceGroup, ptysOnly bool) string {
	if ptysOnly {
		return "pty-group:" + g.key
	}
	return g.key
}

func (v resourceView) tree(ptysOnly bool) {
	r := v.r
	rows := ui.NewMemoFunc(func() resourceRows {
		r.rev.Track()
		out := resourceRows{groups: make(map[string]*resourceGroup)}
		var add func(g *resourceGroup, under string, level int)
		add = func(g *resourceGroup, under string, level int) {
			if ptysOnly && g.ptyCount == 0 {
				return
			}
			path := under + "\n" + g.key
			if _, taken := out.groups[path]; taken {
				return
			}
			out.groups[path] = g
			out.order = append(out.order, resourceRef{path, level, v.press(g)})
			if !r.tree.collapsed[foldKey(g, ptysOnly)] {
				for _, child := range g.children {
					add(child, path, level+1)
				}
			}
		}
		for _, g := range r.tree.projects {
			add(g, "", 0)
		}
		if !ptysOnly {
			add(&r.tree.app, "", 0)
		}
		return out
	}, never)
	order := ui.NewMemoFunc(func() []resourceRef { return rows.Get().order }, slices.Equal)
	ui.ScrollView().Style(fillBoth, style.MinHeight(0), style.Padding(4)).Children(func() {
		ui.For(order, func(ref resourceRef) string { return ref.path }, func(ref resourceRef) { v.treeRow(ref, rows, ptysOnly) })
	})
}

// resourceIcon is the mark before a row's title.
type resourceIcon struct {
	kind     uint8 // 'v' and '>' fold, 'b' browser, 'a' agent, 's' chat, 'd' terminal, 'o' orphan
	provider string
}

// resourceRowView is what a row of the tree shows.
type resourceRowView struct {
	title, label, detail, host string
	cpu, memory                string
	ptys                       string
	icon                       resourceIcon
	group, browser, terminal   bool
	canEnd                     bool
}

func (v resourceView) rowView(g *resourceGroup, ref resourceRef, ptysOnly bool) resourceRowView {
	if g == nil {
		return resourceRowView{}
	}
	closed := v.r.tree.collapsed[foldKey(g, ptysOnly)]
	row := resourceRowView{title: g.title, group: g.isGroup, browser: g.surface != nil && g.surface.Kind == "browser", terminal: g.pty != nil}
	switch ref.press {
	case pressFold:
		row.label = "Collapse " + g.title
		if closed {
			row.label = "Expand " + g.title
		}
	case pressPTY, pressSurface:
		row.label = "Open " + g.title
	}
	if g.pty != nil {
		if g.pty.Cwd != nil {
			row.detail = *g.pty.Cwd
		}
		if g.pty.Process != "" {
			if row.detail != "" {
				row.detail = g.pty.Process + " · " + row.detail
			} else {
				row.detail = g.pty.Process
			}
		}
		row.canEnd = g.pty.Incarnation != ""
	}
	if ptysOnly && g.pty != nil && g.pty.HostPID != 0 {
		status := "Current"
		if g.pty.HostDraining {
			status = "Draining"
		}
		row.host = fmt.Sprintf("%s · %d", status, g.pty.HostPID)
	}
	if !ptysOnly || g.pty != nil {
		row.cpu, row.memory = resourceCPULabel(g.metric), resourceMemoryLabel(g.metric.memory)
	} else if g.isGroup {
		row.ptys = fmt.Sprintf("%d PTYs", g.ptyCount)
	}
	switch {
	case g.isGroup && len(g.children) != 0:
		row.icon.kind = 'v'
		if closed {
			row.icon.kind = '>'
		}
	case row.browser:
		row.icon.kind = 'b'
	case g.provider != "":
		row.icon = resourceIcon{'a', g.provider}
	case g.surface != nil:
		row.icon.kind = 's'
	case g.pty != nil && g.pty.Orphan:
		row.icon.kind = 'o'
	case g.pty != nil:
		row.icon.kind = 'd'
	}
	return row
}

func (v resourceView) treeRow(ref resourceRef, rows *ui.Memo[resourceRows], ptysOnly bool) {
	r, p, cb := v.r, v.p, v.cb
	now := ui.NewMemo(func() resourceRowView { return v.rowView(rows.Get().groups[ref.path], ref, ptysOnly) })
	ui.Row().Style(fillWidth, style.Height(27), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		var row ui.Element
		if ref.press == pressNothing {
			row = ui.Row()
		} else {
			row = ui.ButtonBase().Label(func() string { return now.Get().label }).Style(pointer, hoverFill(p.BgHover)).OnClick(func() {
				g := rows.Peek().groups[ref.path]
				if g == nil {
					return
				}
				switch ref.press {
				case pressFold:
					r.tree.toggle(foldKey(g, ptysOnly))
					r.rev.Touch()
				case pressPTY:
					r.open.Set(false)
					cb.OnOpenResourcePTY(*g.pty)
				case pressSurface:
					r.open.Set(false)
					cb.OnOpenResourceSurface(*g.surface)
				}
			})
		}
		row.Style(grow, style.Height(style.Fill), style.Radius(5), style.PaddingX(8), style.Gap(8), style.Align(style.Center)).
			Tooltip(func() string { return now.Get().detail })
		row.Children(func() {
			ui.Row().Style(grow, style.PaddingLeft(float32(ref.level)*18), style.Gap(5), style.Align(style.Center)).Children(func() {
				ui.Row().Style(size(12, 14), style.NoShrink(true), centered).Children(func() {
					ui.DynamicOn(func() resourceIcon { return now.Get().icon }, func(icon resourceIcon) { resourceRowIcon(icon, p) })
				})
				ui.Text(func() string { return now.Get().title }).Style(style.FontSize(12), grow, oneLine, style.TextColor(p.TextPrimary),
					style.When(func() bool { return now.Get().browser }, style.TextColor(p.TextMuted)))
				ui.Show(func() bool { return now.Get().host != "" }, func() {
					ui.Text(func() string { return now.Get().host }).Style(style.FontSize(10), style.TextColor(p.TextMuted), style.SingleLine(true), style.NoShrink(true))
				})
			})
			metric := style.Of(style.NoShrink(true), style.TextAlign(style.End), style.SingleLine(true), style.FontSize(12), tabularNums)
			ui.Show(func() bool { return now.Get().memory != "" }, func() {
				ui.Text(func() string { return now.Get().cpu }).Style(metric, style.Width(resourceCPUWidth), style.TextColor(p.TextMuted))
				ui.Text(func() string { return now.Get().memory }).Style(metric, style.Width(resourceMemWidth), style.TextColor(p.TextSecondary),
					style.When(func() bool { return now.Get().group }, style.TextColor(p.TextPrimary)))
			}, func() {
				ui.Text(func() string { return now.Get().ptys }).Style(style.FontSize(11), tabularNums, style.TextColor(p.TextMuted))
			})
		})
		if ptysOnly {
			ui.Show(func() bool { return now.Get().terminal }, func() {
				uikit.ActionIcon(icons.Trash, p, uikit.ActionIconProps{
					TitleFunc: func() string { return "End " + now.Get().title }, BoxSize: 24, GlyphSize: 12,
					Danger: true, Disabled: func() bool { return !now.Get().canEnd },
				}).OnClick(func() {
					if g := rows.Peek().groups[ref.path]; g != nil && g.pty != nil {
						r.ask("end", g.pty.ID, "End "+g.title+"?", "The terminal and its running processes will stop.")
					}
				})
			})
		}
	})
}

func resourceRowIcon(icon resourceIcon, p theme.Palette) {
	small := func(svg *ui.SVG, side float32) { ui.Icon(svg).Style(size(side, side), style.TextColor(p.TextMuted)) }
	switch icon.kind {
	case 'v':
		small(icons.ChevronDown, 11)
	case '>':
		small(icons.ChevronRight, 11)
	case 'b':
		small(icons.Globe, 12)
	case 'a':
		icons.RenderAgent(icon.provider, 12, p.TextSecondary)
	case 's':
		small(icons.Sparkles, 12)
	case 'd':
		ui.Box().Style(dot, style.Background(liveTerminal))
	case 'o':
		ui.Box().Style(dot, style.Background(p.Warning))
	}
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
