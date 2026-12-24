// Package sidebar draws the window's sidebar: projects and their workspaces,
// the agents' activity, threads, and the filters over them.
package sidebar

import (
	"runtime"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Render shows one full-height sidebar body, or its narrow rail while
// collapsed, with its dialogs.
func Render(s *State, collapsed func() bool, cb Callbacks) {
	ui.Show(func() bool { return get(collapsed) }, func() { RenderRail(s, cb) }, func() { RenderFull(s, cb) })
	RenderDialogs(s, cb)
}

// RenderRail shows the narrow rail of a collapsed sidebar, for a window that
// lays it out apart from the full one.
func RenderRail(s *State, cb Callbacks) { newView(s, cb, false).collapsedRail() }

// RenderFull shows the sidebar at the width it is given.
func RenderFull(s *State, cb Callbacks) {
	v := newView(s, cb, true)
	v.full()
	renderResourceConfirmation(&s.resources, v.p, cb)
}

// RenderDialogs makes the dialogs the sidebar opens, once for a window: they
// stay while it collapses.
func RenderDialogs(s *State, cb Callbacks) {
	v := &view{s: s, cb: cb, p: cb.Palette}
	v.renderNewSpaceDialog()
	v.renderRemoveDialog()
	v.renderRenameDialog()
	uikit.MachineRenameDialog(s.machineRename, cb.Palette, cb.OnRenameMachine)
}

// section is the list the sidebar shows and what its filter field searches.
type section struct {
	list   searchKind
	search searchKind
	// inbox shows Activity as the inbox of a window with the app rail, as Orca does.
	inbox bool
}

func (v *view) section() section {
	v.s.Rev.Track()
	at := section{search: v.s.searches()}
	switch {
	case v.s.ThreadsSelected && get(v.cb.ThreadsEnabled):
		at.list = searchThreads
	case v.s.Activity:
		at.list, at.inbox = searchActivity, get(v.cb.RailVisible)
	}
	return at
}

func (v *view) full() {
	st, p := v.s, v.p
	ui.Column().Style(fillBoth, style.MinWidth(0), style.Overflow(style.Clip), style.Background(p.BgSidebar)).Children(func() {
		v.titleBar()
		// Only the list that shows reads the window's state.
		ui.DynamicOn(v.section, func(at section) {
			focused := ui.NewSignal(false)
			search := func(targets func() int, open func()) {
				ui.Show(track(v, func() bool { return !st.Activity || !st.HideSearch }), func() { v.searchRow(at.search, focused, targets, open) })
			}
			switch at.list {
			case searchThreads:
				l := v.newThreadList(focused.Get)
				search(func() int { return len(l.model.Peek().order) }, l.openTarget)
				l.render()
			case searchActivity:
				shown := func() state.Snapshot {
					d := v.data.Get()
					shown, _ := st.activityAgents(d.snap, d.machines, v.cb)
					return shown
				}
				if at.inbox {
					l := v.newInboxList(focused.Get, shown)
					search(func() int { return len(l.model.Peek().order) }, l.openTarget)
					l.render()
					break
				}
				l := v.newAgentList(focused.Get, shown)
				search(func() int { return len(l.model.Peek().targets) }, l.openTarget)
				l.render()
			default:
				l := v.newProjectList(focused.Get)
				search(func() int { return len(l.model.Peek().targets) }, l.openTarget)
				ui.Show(v.botsShown, v.botsSplit)
				l.render()
			}
		})
		theme.HDivider(p.BorderSubtle)
		v.footer()
	})
}

func (v *view) titleBar() {
	st, p, cb := v.s, v.p, v.cb
	ui.Row().Style(fillWidth, style.Height(theme.HeaderH), style.PaddingRight(5), style.PaddingLeft(func() float32 {
		switch {
		case runtime.GOOS != "darwin":
			return 8
		case v.railVisible():
			return 36
		}
		return 76
	}), style.Gap(8), style.Align(style.Center), style.NoShrink(true)).DragWindow().Children(func() {
		if runtime.GOOS != "darwin" {
			ui.Text("GOrca").Style(style.FontSize(theme.FontBase), weight(theme.WeightSemibold), style.TextColor(p.TextPrimary), style.SingleLine(true), style.NoShrink(true))
		}
		ui.Box().Style(grow)
		ui.Show(track(v, func() bool { return get(cb.ThreadsEnabled) }), func() {
			uikit.ActionIcon(icons.MessageSquare, p, uikit.ActionIconProps{
				BoxSize: theme.ControlSM, GlyphSize: 15, Title: "Threads",
				Active: track(v, func() bool { return st.ThreadsSelected }), Tooltip: "Show or hide Threads",
			}).OnClick(func() {
				selected := !st.ThreadsSelected
				st.SetActivity(false)
				st.ThreadsSelected = selected
				st.Rev.Touch()
				saveOptions(cb)
			})
		})
		uikit.ActionIcon(icons.PanelLeftClose, p, uikit.ActionIconProps{BoxSize: theme.ControlSM, GlyphSize: 16, Title: "Toggle sidebar", Tooltip: "Fold sidebar (⌘B)"}).
			OnClick(func() { run(cb.OnToggleCollapse) })
	})
}

func (v *view) footer() {
	p, cb := v.p, v.cb
	ui.Row().Style(fillWidth, style.Height(theme.FooterH), style.PaddingX(5), style.Gap(4), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgSidebar)).Children(func() {
		ui.Show(track(v, func() bool { return v.s.ThreadsSelected }), func() { ui.Box().Style(style.Grow(1)) }, v.scopeButton)
		if cb.LoadResources != nil {
			v.resourceManager()
		}
		ui.Show(func() bool { return !v.railVisible() }, func() { v.appButtons(theme.ControlSM, 14, false) })
	})
}

// appButtons are the window's own buttons, for a window without the app rail.
func (v *view) appButtons(box, glyph float32, tooltipRight bool) {
	p, cb := v.p, v.cb
	uikit.ActionIcon(icons.QrCode, p, uikit.ActionIconProps{
		BoxSize: box, GlyphSize: glyph, Title: "Pair Orca Mobile", TooltipRight: tooltipRight,
		BadgeCount: func() int { return v.data.Get().snap.Runtime.PairedMobiles },
	}).OnClick(func() { run(cb.OnOpenPairing) })
	uikit.ActionIcon(icons.Gear, p, uikit.ActionIconProps{BoxSize: box, GlyphSize: glyph, Title: "Open Settings", Tooltip: "Settings (⌘,)", TooltipRight: tooltipRight}).
		OnClick(func() { run(cb.OnOpenSettings) })
}

// activeMachineID is the ID of the machine whose workspace is open; the
// collapsed rail lists only its projects.
func activeMachineID(machines []MachineCatalog) string {
	for _, m := range machines {
		if m.Active {
			return m.ID
		}
	}
	return ""
}
