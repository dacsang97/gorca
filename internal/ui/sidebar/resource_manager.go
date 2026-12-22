package sidebar

import (
	"fmt"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

// The Resource Manager's tabs.
const (
	tabResources = iota
	tabPTYs
	tabCleanup
)

// resourceManager is the state of the Resource Manager. rev is touched after a
// change of its plain fields.
type resourceManager struct {
	rev  rx.Rev
	open *ui.Signal[bool]
	// confirm asks before something ends for good, and confirmRestart before
	// the daemon restarts, which ends nothing.
	confirm, confirmRestart   *ui.Signal[bool]
	tab                       *ui.Signal[int]
	busy                      bool
	data                      ResourceSnapshot
	err                       error
	action, id, title, detail string
	tree                      resourceTree
	machine, shown            string
	pinned                    bool
	generation                uint64
}

func newResourceManager() resourceManager {
	return resourceManager{open: ui.NewSignal(false), confirm: ui.NewSignal(false), confirmRestart: ui.NewSignal(false), tab: ui.NewSignal(tabResources)}
}

func (r *resourceManager) refresh(cb Callbacks, actionErr error) {
	r.busy, r.err = true, actionErr
	r.generation++
	generation := r.generation
	r.rev.Touch()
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
		r.rev.Touch()
	}
	if r.shown != "" && cb.LoadRemoteResources != nil {
		cb.LoadRemoteResources(r.shown, done)
	} else {
		cb.LoadResources(r.tab.Peek() == tabCleanup, done)
	}
}

func (r *resourceManager) ask(action, id, title, detail string) {
	r.action, r.id, r.title, r.detail = action, id, title, detail
	r.rev.Touch()
	r.open.Set(false)
	if action == "restart" {
		r.confirmRestart.Set(true)
	} else {
		r.confirm.Set(true)
	}
}

// pin shows one machine whatever machine is active.
func (r *resourceManager) pin(machine string) {
	r.pinned, r.machine = true, machine
	r.rev.Touch()
}

// show makes shown the machine whose resources are listed.
func (r *resourceManager) show(shown string, cb Callbacks) {
	if r.shown == shown {
		return
	}
	r.shown = shown
	r.data = ResourceSnapshot{}
	r.generation++
	r.busy = false
	r.rev.Touch()
	if r.open.Peek() {
		r.refresh(cb, nil)
	}
}

// resourceView is the mounted Resource Manager.
type resourceView struct {
	*view
	r *resourceManager
}

// is follows a condition over the manager's plain fields.
func (v resourceView) is(fn func() bool) func() bool {
	return func() bool {
		v.r.rev.Track()
		return fn()
	}
}

func (v resourceView) text(fn func() string) func() string {
	return func() string {
		v.r.rev.Track()
		return fn()
	}
}

// resourceBody is what fills the panel under its tabs.
type resourceBody struct {
	busy, elsewhere bool
	tab             int
}

func (v *view) resourceManager() {
	r, p, cb := &v.s.resources, v.p, v.cb
	rv := resourceView{v, r}
	trigger := uikit.ActionIcon(icons.Activity, p, uikit.ActionIconProps{BoxSize: 28, GlyphSize: 14, Title: "Resource Manager", Active: r.open.Get})
	ui.Watch(func() string {
		r.rev.Track()
		if !r.pinned && cb.LoadRemoteResources != nil {
			for _, machine := range v.machines() {
				if machine.Active && machineOnline(machine) {
					return machine.ID
				}
			}
		}
		return r.machine
	}, func(shown, _ string) { r.show(shown, cb) })
	trigger.OnClick(func() {
		r.open.Set(!r.open.Peek())
		v.s.scopeOpen.Set(false)
		if r.open.Peek() && !r.busy {
			r.refresh(cb, nil)
		}
	})
	ui.PopoverBase(trigger, r.open, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 416, p)
		panel.Style(style.MaxWidth(style.Percent(98)), style.MaxHeight(style.Percent(99)), style.Direction(style.Vertical), style.Height(640), style.Padding(0),
			style.Radius(8), style.BorderWidth(1), style.BorderColor(p.Border), style.Overflow(style.Clip))
		rv.header()
		theme.HDivider(p.BorderSubtle)
		ui.Show(rv.is(func() bool { return r.err != nil }), func() {
			ui.Text(rv.text(func() string {
				if r.err == nil {
					return ""
				}
				return r.err.Error()
			})).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger), style.Padding(6, 12))
		})
		ui.DynamicOn(func() resourceBody {
			r.rev.Track()
			tab := r.tab.Get()
			return resourceBody{r.busy, r.shown != "" && tab != tabResources, tab}
		}, rv.body)
	}, ui.Placement{Side: ui.SideTop, Align: style.End, Offset: 4})
}

func (v resourceView) body(b resourceBody) {
	r, p := v.r, v.p
	switch {
	case b.busy:
		ui.Text("Updating local resources…").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted), style.Padding(8, 12))
	case b.elsewhere:
		ui.Column().Style(fillBoth, centered, style.Gap(8)).Children(func() {
			ui.Text("This tab is available on the local machine only").Style(style.FontSize(12), style.TextColor(p.TextMuted))
			uikit.Button("Show local machine", p, uikit.ButtonProps{Icon: icons.Desktop, Size: theme.SizeSM}).OnClick(func() { r.pin("") })
		})
	case b.tab == tabPTYs:
		v.ptys()
	case b.tab == tabCleanup:
		ui.ScrollView().Style(fillBoth, style.MinHeight(0), style.Padding(12), style.Gap(8)).Children(v.cleanup)
	default:
		v.resources()
	}
}

func (v resourceView) header() {
	r, p, cb := v.r, v.p, v.cb
	busy := v.is(func() bool { return r.busy })
	ui.Row().Style(fillWidth, style.Height(39), style.PaddingX(8), style.Align(style.Center), style.Gap(2), style.NoShrink(true)).Children(func() {
		for i, item := range [...]struct {
			label string
			icon  *ui.SVG
		}{{"Resources", icons.Activity}, {"PTYs", icons.Terminal}, {"Cleanup", icons.Sparkles}} {
			v.tabButton(i, item.label, item.icon, busy)
		}
		ui.Box().Style(grow)
		uikit.ActionIcon(icons.Refresh, p, uikit.ActionIconProps{Title: "Refresh resources", BoxSize: 24, GlyphSize: 12, Disabled: busy}).
			OnClick(func() { r.refresh(cb, nil) })
		uikit.ActionIcon(icons.Desktop, p, uikit.ActionIconProps{Title: "Resource machine", BoxSize: 24, GlyphSize: 13}).PopoverMenuButton(func(m *ui.Menu) {
			m.Item("Follow active workspace").Radio(!r.pinned).OnClick(func() {
				r.pinned, r.machine = false, ""
				r.rev.Touch()
			})
			m.Item("Local machine").Radio(r.pinned && r.machine == "").OnClick(func() { r.pin("") })
			for _, machine := range v.now().machines {
				if machine.ID != "" && machineOnline(machine) && cb.LoadRemoteResources != nil {
					m.Item(machine.Name).ID(machine.ID).Radio(r.pinned && r.machine == machine.ID).OnClick(func() { r.pin(machine.ID) })
				}
			}
		})
		uikit.ActionIcon(icons.MoreHorizontal, p, uikit.ActionIconProps{Title: "More actions", BoxSize: 24, GlyphSize: 14, Disabled: busy}).PopoverMenuButton(func(m *ui.Menu) {
			resourceMenuItem(m.Item("Restart local daemon…"), "Restart local daemon…", icons.Refresh, false, p).Disabled(!get(cb.CanRestartDaemon)).OnClick(func() {
				r.ask("restart", "", "Restart local daemon?", "Local connections will reconnect. Running terminals and agents stay alive.")
			})
			kill := "Kill all sessions…"
			if r.shown != "" {
				kill = "Kill all local sessions…"
			}
			resourceMenuItem(m.Item(kill), kill, icons.Trash, true, p).Danger().OnClick(func() {
				r.ask("all", "", "Kill all local sessions?", "This ends every running local terminal and its processes. Paired machines are not affected.")
			})
		})
	})
}

func (v resourceView) tabButton(i int, label string, icon *ui.SVG, busy func() bool) {
	r, p := v.r, v.p
	on := func() bool { return r.tab.Get() == i }
	ink := style.Of(style.TextColor(p.TextSecondary), style.GroupHover(style.TextColor(p.TextPrimary)), style.When(on, style.TextColor(p.TextPrimary)))
	ui.ButtonBase().Group().Label(label).Disabled(busy).Style(style.Height(39), style.PaddingX(4), pointer).OnClick(func() {
		if r.tab.Peek() == i {
			return
		}
		r.tab.Set(i)
		if i == tabCleanup && r.shown == "" {
			r.refresh(v.cb, nil)
		}
	}).Children(func() {
		ui.Column().Style(style.Height(style.Fill)).Children(func() {
			ui.Row().Style(style.Grow(1), style.Align(style.Center), style.Gap(5)).Children(func() {
				ui.Icon(icon).Style(size(12, 12), ink)
				ui.Text(label).Style(style.FontSize(12), ink, style.SingleLine(true))
				switch i {
				case tabPTYs:
					ui.Show(v.is(func() bool { return len(r.data.PTYs) > 0 }), func() {
						ui.Text(v.text(func() string { return strconv.Itoa(len(r.data.PTYs)) })).Style(style.FontSize(11), style.TextColor(p.TextMuted), tabularNums)
					})
				case tabCleanup:
					ui.Show(v.is(func() bool { return r.tree.orphans > 0 }), func() {
						ui.Text(v.text(func() string { return strconv.Itoa(r.tree.orphans) })).Style(style.PaddingX(4), style.Radius(theme.RadiusPill),
							style.Background(p.WarningSoft), style.FontSize(10), style.TextColor(p.Warning), tabularNums)
					})
				}
			})
			ui.Box().Style(style.Height(2), fillWidth, style.NoShrink(true), style.When(on, style.Background(p.TextPrimary)))
		})
	})
}

func resourceMenuItem(item *ui.MenuItem, title string, glyph *ui.SVG, danger bool, p theme.Palette) *ui.MenuItem {
	return item.Content(func(row ui.MenuItemContent) {
		ink := p.TextPrimary
		if danger {
			ink = p.Danger
		}
		if row.Disabled {
			ink = p.TextMuted
		}
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Icon(glyph).Style(size(14, 14), style.TextColor(ink))
			ui.Text(title).Style(style.FontSize(12), style.TextColor(ink), style.SingleLine(true))
		})
	})
}

// renderResourceConfirmation asks before a Resource Manager action runs.
func renderResourceConfirmation(r *resourceManager, p theme.Palette, cb Callbacks) {
	for _, dialog := range []struct {
		open   *ui.Signal[bool]
		danger bool
	}{{r.confirm, true}, {r.confirmRestart, false}} {
		uikit.Modal(dialog.open, p, uikit.ModalProps{
			TitleFunc:    func() string { r.rev.Track(); return r.title },
			SubtitleFunc: func() string { r.rev.Track(); return r.detail },
			OkText:       "Confirm", DangerOk: dialog.danger,
			OnOk: func() {
				if dialog.open.Peek() { // not pressed again as it fades out
					dialog.open.Set(false)
					r.run(cb)
				}
			},
		}, func() {})
	}
}

// run carries out what the user confirmed and lists the resources again.
func (r *resourceManager) run(cb Callbacks) {
	r.busy = true
	r.rev.Touch()
	r.open.Set(true)
	scope := orcarpc.EndResourcePTYs{All: r.action == "all", OrphansOnly: r.action == "orphans"}
	for _, row := range r.data.PTYs {
		if (scope.OrphansOnly && row.Orphan) || (r.action == "end" && row.ID == r.id) {
			scope.PTYs = append(scope.PTYs, orcarpc.ResourcePTYIdentity{ID: row.ID, Incarnation: row.Incarnation})
		}
	}
	cb.RunResourceAction(r.action, r.id, scope, func(err error) { r.refresh(cb, err) })
}

func (v resourceView) cleanup() {
	r, p := v.r, v.p
	resourceRow("Orphan terminals", v.text(func() string {
		return strconv.Itoa(r.tree.orphans) + " standalone terminals with no workspace tab"
	}), p, func() {
		uikit.Button("End all", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: v.is(func() bool { return r.tree.orphans == 0 })}).OnClick(func() {
			r.ask("orphans", "", "End orphan terminals?", "This ends the listed standalone terminals. Terminals owned by workspace tabs or agents are not included.")
		})
	})
	resourceRow("Worktrees", rx.Const("Remove merged or archived local worktrees without forcing Git"), p, nil)
	failure := v.text(func() string {
		if r.data.WorkspaceErr == nil {
			return ""
		}
		return r.data.WorkspaceErr.Error()
	})
	ui.Show(func() bool { return failure() != "" }, func() {
		ui.Text(failure).Style(style.TextColor(p.Danger), style.FontSize(theme.FontSM))
	}, func() {
		ui.Show(v.is(func() bool { return len(r.data.Worktrees) == 0 }), func() {
			ui.Text("No merged or archived worktrees").Style(style.TextColor(p.TextMuted), style.FontSize(theme.FontSM))
		})
	})
	type worktree struct{ id, label, detail string }
	ui.For(func() []worktree {
		r.rev.Track()
		var out []worktree
		for _, wt := range r.data.Worktrees {
			out = append(out, worktree{wt.ID, wt.Label(), wt.Reason + " · " + wt.Path})
		}
		return out
	}, func(wt worktree) string { return wt.id }, func(wt worktree) {
		resourceRow(wt.label, rx.Const(wt.detail), p, func() {
			uikit.Button("Remove…", p, uikit.ButtonProps{Size: theme.SizeSM, Label: "Remove " + wt.label}).OnClick(func() {
				r.ask("remove", wt.id, "Remove "+wt.label+"?", "Git will refuse to remove a worktree with local changes.")
			})
		})
	})
}

func resourceRow(title string, detail func() string, p theme.Palette, action func()) {
	ui.Row().Style(fillWidth, style.Padding(8, 10), style.Gap(8), style.Align(style.Center), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary)).Children(func() {
		ui.Column().Style(grow, style.Gap(2)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontSM), weight(theme.WeightSemibold), style.TextColor(p.TextPrimary), oneLine)
			ui.Text(detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), oneLine)
		})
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
