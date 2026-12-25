package sidebar

import (
	"path/filepath"
	"runtime"
	"slices"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// railSpaces is how many Spaces the collapsed rail offers.
const railSpaces = 7

// railView is what a Space's button on the collapsed rail shows.
type railView struct {
	title  string
	avatar avatarKey
	active bool
	dot    attention
}

func railTitle(r projectRow) string {
	switch {
	case r.project.Name != "":
		return r.project.Name
	case r.worktree.Name == "" && r.worktree.Path != "":
		return filepath.Base(r.worktree.Path)
	}
	return r.worktree.Name
}

func (v *view) collapsedRail() {
	st, p, cb := v.s, v.p, v.cb
	onMac := runtime.GOOS == "darwin"
	rows := ui.NewMemoFunc(func() []projectRow { return st.cachedProjectRows(v.data.Get().snap) }, never)
	order := ui.NewMemoFunc(func() []string {
		var ids []string
		for _, r := range rows.Get() {
			if r.isHeader || r.isNestedWT || r.worktree.ID == "" || slices.Contains(ids, r.worktree.ID) {
				continue
			}
			if len(ids) == railSpaces {
				break
			}
			ids = append(ids, r.worktree.ID)
		}
		return ids
	}, slices.Equal)
	column := ui.Column().Style(style.Width(48), style.Height(style.Fill), style.NoShrink(true), style.Background(p.BgSidebar), style.PaddingTop(10),
		style.PaddingX(6), style.PaddingBottom(8), style.Gap(4), style.Align(style.Center))
	if onMac {
		column.Style(style.PaddingTop(0), style.When(func() bool { return !v.railVisible() }, style.Width(76)))
	}
	column.Children(func() {
		if onMac {
			ui.Box().Style(fillWidth, style.Height(theme.HeaderH), style.NoShrink(true)).DragWindow()
		}
		uikit.ActionIcon(icons.PanelLeftOpen, p, uikit.ActionIconProps{BoxSize: theme.ControlMD, GlyphSize: 16, Title: "Expand sidebar", Tooltip: "Expand sidebar (⌘B)", TooltipRight: true}).
			OnClick(func() { run(cb.OnToggleCollapse) })
		filtering := track(v, st.FilterActive)
		uikit.ActionIcon(icons.Search, p, uikit.ActionIconProps{BoxSize: theme.ControlMD, GlyphSize: 15, Title: "Command Palette", TooltipRight: true, Dot: func() (c style.Color) {
			if filtering() {
				c = p.Accent
			}
			return c
		}}).Tooltip(func() string {
			if filtering() {
				return "Search or run (⌘K) · Projects filter on"
			}
			return "Search or run (⌘K)"
		}).OnClick(func() { run(cb.OnOpenPalette) })
		uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{BoxSize: theme.ControlMD, GlyphSize: 15, Title: "Open Project Folder", Tooltip: "Open project folder (⌘O)", TooltipRight: true}).
			OnClick(func() { run(cb.OnBrowseProject) })
		ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
			ui.Box().Style(size(24, 1), style.Margin(3, 0), style.Background(p.BorderSubtle))
		})
		ui.For(order, func(id string) string { return id }, func(id string) { v.railSpace(id, rows) })
		ui.Show(func() bool { return !v.railVisible() }, func() {
			ui.Box().Style(style.Height(style.Fill))
			v.appButtons(theme.ControlMD, 15, true)
		})
	})
}

func (v *view) railSpace(id string, rows *ui.Memo[[]projectRow]) {
	p, cb := v.p, v.cb
	find := func(rows []projectRow) (projectRow, bool) {
		at := slices.IndexFunc(rows, func(r projectRow) bool { return !r.isHeader && !r.isNestedWT && r.worktree.ID == id })
		if at < 0 {
			return projectRow{}, false
		}
		return rows[at], true
	}
	now := ui.NewMemo(func() railView {
		r, ok := find(rows.Get())
		if !ok {
			return railView{}
		}
		return railView{railTitle(r), avatarKey{r.project.BadgeColor, r.colorIdx}, workspaceVisible(cb) && r.worktree.Active, worktreeAttention(r.worktree)}
	})
	title := func() string { return now.Get().title }
	btn := ui.ButtonBase().Style(size(32, 30), style.Radius(theme.RadiusSM), centered, pointer, theme.ButtonTransition, hoverFill(p.BgHover),
		style.When(func() bool { return now.Get().active }, fill(p.BgSidebarActive))).Label(title).Description(title).Selected(func() bool { return now.Get().active })
	ui.TooltipBase(btn, title, func(tip ui.Element) {
		tip.Style(style.Padding(4, 8), style.Radius(theme.RadiusSM), style.Background(p.BgElevated), style.TextColor(p.TextPrimary), p.Elevate(theme.ElevationTooltip))
		ui.Text(title).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
	})
	btn.TooltipPlacement(ui.Placement{Side: ui.SideRight, Align: style.Center, Offset: 6})
	btn.Children(func() {
		ui.DynamicOn(func() avatarKey { return now.Get().avatar }, func(k avatarKey) { uikit.SpaceAvatar(k.color(), 18) })
		ui.Show(func() bool { return now.Get().dot != attentionNone }, func() {
			ui.Box().Style(cornerDot, style.Background(func() style.Color {
				switch now.Get().dot {
				case attentionBlocked:
					return p.UrgencyColor(state.UrgencyBlocked)
				case attentionWorking:
					return p.UrgencyColor(state.UrgencyWorking)
				}
				return p.Warning
			}))
		})
	})
	v.projectContextMenu(btn, ui.NewSignal(false), func() (menuProject, bool) {
		r, ok := find(rows.Peek())
		return menuProject{activeMachineID(v.now().machines), r.project, r.colorIdx}, ok
	})
	btn.OnClick(func() {
		if cb.OnSelectWorktree != nil {
			cb.OnSelectWorktree(id)
		}
	})
}
