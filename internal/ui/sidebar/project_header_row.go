package sidebar

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// attention is the mark a space shows for its agents.
type attention uint8

const (
	attentionNone attention = iota
	attentionBlocked
	attentionWorking
	attentionUnread
)

func worktreeAttention(wt state.Worktree) attention {
	switch {
	case wt.RolledUrgency == state.UrgencyBlocked:
		return attentionBlocked
	case wt.RolledUrgency == state.UrgencyWorking:
		return attentionWorking
	case wt.RolledUnread:
		return attentionUnread
	}
	return attentionNone
}

func attentionMark(a attention, p theme.Palette) {
	switch a {
	case attentionBlocked:
		ui.Box().Style(dot, style.Background(p.UrgencyBlocked))
	case attentionWorking:
		uikit.Spinner(11, p.UrgencyWorking)
	case attentionUnread:
		ui.Icon(icons.BellFilled).Style(size(11, 11), style.TextColor(p.Warning), style.NoShrink(true))
	}
}

// avatarKey is what decides a project's color.
type avatarKey struct {
	badge string
	index int
}

func (k avatarKey) color() style.Color { return theme.ProjectColor(k.badge, k.index) }

// headerEnd is what closes a header row.
type headerEnd uint8

const (
	endFold  headerEnd = iota // the whole row folds its section
	endTree                   // a button folds it, as the row opens a space
	endSpace                  // the row opens the project's only space
)

// headerView is what a project or group header shows.
type headerView struct {
	name, host  string
	avatar      avatarKey
	left        float32
	end         headerEnd
	attention   attention
	active      bool
	pinned      bool
	open        bool
	folder      bool
	discoveries int
}

func (l *projectList) headerView(key string) headerView {
	r, ok := l.model.Get().rows[key]
	if !ok {
		return headerView{}
	}
	direct := r.worktree.ID != ""
	h := headerView{
		name: ProjectLabel(r.project), avatar: avatarKey{r.project.BadgeColor, r.colorIdx}, left: 6,
		attention: worktreeAttention(r.worktree), active: workspaceVisible(l.cb) && direct && r.worktree.Active, pinned: direct && r.worktree.IsPinned,
		open:   !l.s.collapsedProjects[key] || l.s.workspaceFilterActive(),
		folder: r.project.Kind == "folder",
	}
	if r.isProjectTree {
		h.left += float32(14 * r.projectDepth)
	}
	switch {
	case r.isProjectTree && r.hasChildren:
		h.end = endTree
	case direct:
		h.end = endSpace
	}
	if r.project.HostKind != "local" {
		h.host = strings.ToUpper(r.project.HostKind)
	}
	if r.project.ID != "" && r.machine.Active {
		h.discoveries = get(l.cb.ProjectDiscoveries)[r.project.ID]
	}
	return h
}

func (l *projectList) headerRow(key string) {
	st, p, cb := l.s, l.p, l.cb
	now := ui.NewMemo(func() headerView { return l.headerView(key) })
	first := ui.Untrack(func() projectRow { return l.model.Get().rows[key] })
	isProject := first.project.ID != ""
	name := func() string { return now.Get().name }
	actionsOpen, addOpen, contextOpen := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(false)

	ui.Row().Style(fillWidth, style.PaddingX(5), style.PaddingY(1)).Children(func() {
		btn := ui.ButtonBase()
		hovered := hot(btn)
		// Keep the whole button group mounted while either popup owns the pointer.
		held := func() bool { return actionsOpen.Get() || addOpen.Get() }
		showActions := func() bool { return held() || hovered() }
		active := func() bool { return now.Get().active }
		btn.Label(name).Selected(active).Style(fillWidth, style.Height(28), style.PaddingLeft(func() float32 { return now.Get().left }), style.PaddingRight(6),
			style.Radius(theme.RadiusMD), pointer, theme.ButtonTransition, hoverFill(p.BgHover),
			style.When(func() bool { return held() || l.cursor.Is(key) && now.Get().end != endFold }, fill(p.BgHover)),
			chosen(active, p))
		btn.OnClick(func() {
			if r, ok := l.row(key); ok && r.worktree.ID != "" {
				selectProjectRow(cb, r)
			} else {
				st.toggleProjectSection(key)
			}
		})
		btn.Children(func() {
			ui.Row().Style(fillWidth, style.Gap(8), style.Align(style.Center)).Children(func() {
				if first.groupKey == "" {
					ui.DynamicOn(func() avatarKey { return now.Get().avatar }, func(k avatarKey) { uikit.SpaceAvatar(k.color(), 16) })
				}
				ui.Text(name).Style(style.FontSize(13), weight(theme.WeightSemibold), style.TextColor(p.TextSecondary), grow, oneLine)
				ui.Show(func() bool { return now.Get().host != "" }, func() {
					uikit.Tag(func() string { return now.Get().host }, p, uikit.TagProps{Tone: uikit.ToneAccent})
				})
				ui.Show(func() bool { return now.Get().pinned }, func() { pinMark(p) })
				if isProject {
					ui.Show(showActions, func() {
						menu := rowMenuTrigger(actionsOpen, func() string { return "Project actions for " + name() }, func() string { return "Project actions" }, icons.MoreHorizontal, 14, p)
						l.projectMenuItems(menu, l.menuProject(key))
					})
					ui.Show(func() bool { return now.Get().discoveries > 0 }, func() {
						uikit.Tag(func() string { return strconv.Itoa(now.Get().discoveries) }, p, uikit.TagProps{Tone: uikit.ToneAccent})
					})
					ui.Show(showActions, func() {
						ui.Show(func() bool { return now.Get().folder && cb.OnProjectAction != nil }, func() {
							l.projectRootActionMenu(addOpen, name, l.menuProject(key))
						}, func() {
							if cb.OnOpenMachineProject == nil && cb.OnCreateSpace == nil {
								return
							}
							uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{
								BoxSize: 20, GlyphSize: 12, TitleFunc: func() string { return "New workspace in " + name() },
							}).OnClick(func() {
								if r, ok := l.row(key); ok {
									l.openNewSpace(r.machine.ID, r.project)
								}
							})
						})
					})
				}
				open := func() bool { return now.Get().open }
				ui.DynamicOn(func() headerEnd { return now.Get().end }, func(end headerEnd) {
					switch end {
					case endTree:
						uikit.ActionIcon(nil, p, uikit.ActionIconProps{
							BoxSize: 18, GlyphSize: 12, Glyph: chevronGlyph(open),
							TitleFunc: func() string { return "Toggle child projects and workspaces of " + name() },
						}).OnClick(func() { st.toggleProjectSection(key) })
					case endSpace:
						ui.DynamicOn(func() attention { return now.Get().attention }, func(a attention) { attentionMark(a, p) })
					default:
						ui.Show(func() bool { return !open() || showActions() }, func() { uikit.Chevron(open, 12, p.TextMuted) })
					}
				})
			})
		})
		if isProject {
			l.projectContextMenu(btn, contextOpen, l.menuProject(key))
		}
	})
}

// menuProject finds the project of a row as a menu opens or one of its items runs.
func (l *projectList) menuProject(key string) func() (menuProject, bool) {
	return func() (menuProject, bool) {
		r, ok := l.row(key)
		if !ok {
			return menuProject{}, false
		}
		return menuProject{r.machine.ID, r.project, r.colorIdx}, true
	}
}

func pinMark(p theme.Palette) {
	ui.Icon(icons.Pin).Style(size(12, 12), style.TextColor(p.TextMuted))
}

// rowMenuTrigger makes the small button of a row that opens a menu.
func rowMenuTrigger(open *ui.Signal[bool], label, tip func() string, icon *ui.SVG, glyph float32, p theme.Palette) *ui.MenuParts {
	menu := ui.MenuBase(open)
	menu.Trigger.Label(label).Tooltip(tip).Style(size(20, 20), style.Radius(4), centered, pointer,
		style.Hover(style.Background(p.FillSecondary)), style.When(open, fill(p.FillSecondary))).
		Children(func() { ui.Icon(icon).Style(size(glyph, glyph), style.TextColor(p.TextSecondary)) })
	return menu
}

// machineView is what a machine's header shows.
type machineView struct {
	name, status string
	active, open bool
}

func (l *projectList) machineRow(key string) {
	st, p, cb := l.s, l.p, l.cb
	now := ui.NewMemo(func() machineView {
		r, ok := l.model.Get().rows[key]
		if !ok {
			return machineView{}
		}
		return machineView{r.machine.Name, r.machine.Status, r.machine.Active, !st.collapsedProjects[key]}
	})
	id := ui.Untrack(func() string { return l.model.Get().rows[key].machine.ID })
	name := func() string { return now.Get().name }
	ui.Row().Style(fillWidth, style.PaddingX(5), style.Gap(4), style.Align(style.Center)).Children(func() {
		btn := ui.ButtonBase().Label(name).Tooltip(func() string {
			m := now.Get()
			if m.status == "" {
				m.status = "Reachable"
			}
			return m.name + " · " + m.status
		}).Style(grow, style.PaddingX(7), style.Height(theme.ControlMD), style.Radius(theme.RadiusMD), pointer, hoverFill(p.BgHover))
		btn.OnClick(func() { st.toggleProjectSection(key) })
		btn.Children(func() {
			ui.Row().Style(fillWidth, style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(icons.Server).Style(size(14, 14), style.TextColor(p.TextMuted), style.NoShrink(true))
				ui.Text(name).Style(weight(theme.WeightSemibold), style.TextColor(p.TextPrimary), grow, oneLine)
				ui.Box().Style(dot, style.Background(func() style.Color {
					switch now.Get().status {
					case "", "Connected":
						return p.Success
					case "Unavailable":
						return p.Warning
					}
					return p.TextMuted
				}))
				if cb.OnConnectMachine != nil {
					ui.Show(func() bool { return !now.Get().active }, func() {
						uikit.ActionIcon(icons.ArrowRight, p, uikit.ActionIconProps{
							BoxSize: 22, GlyphSize: 13, TitleFunc: func() string { return "Connect to " + name() },
						}).OnClick(func() { cb.OnConnectMachine(id) })
					})
				}
				uikit.Chevron(func() bool { return now.Get().open }, 12, p.TextMuted)
			})
		})
		if id != "" && cb.OnRenameMachine != nil {
			l.machineContextMenu(btn, key)
		}
	})
}
