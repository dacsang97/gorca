package sidebar

import (
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// rowKind is the shape of a sidebar list row.
type rowKind uint8

const (
	rowMachine rowKind = iota
	rowHeader
	rowSpace
)

// rowRef is a row of the Projects list as the list sees it: it stays equal
// while only what the row shows changes.
type rowRef struct {
	key  string
	kind rowKind
}

// projectsModel is one reading of the Projects section.
type projectsModel struct {
	order []rowRef
	rows  map[string]projectRow
	// targets are the rows the filter field's arrows and Enter move through:
	// every row that opens a space.
	targets []string
	// folds are the keys of the sections that fold.
	folds        []string
	count, total int
	filtered     bool // the filter narrows the list
	narrowed     bool // the filter or the machine scope does
	fresh        bool // this computer has no projects yet
}

func (v *view) projectsModel() projectsModel {
	st, d := v.s, v.data.Get()
	scoped := len(st.MachineScope) > 0
	machines := scopedMachines(st.MachineScope, d.machines)
	if len(machines) == 0 && !scoped {
		_, name := machineSection(d.snap)
		machines = []MachineCatalog{{Name: name, Active: true, Projects: d.snap.Projects, Spaces: d.snap.Worktrees}}
	}
	f := st.filter()
	f.scope = f.scope.resolved(d.machines)
	botHomes := get(v.cb.BotHomes)
	botWorkspaces := get(v.cb.BotWorkspaces)
	hideBots := st.HideBotWorkspaces && v.botsShown()
	model := projectsModel{rows: make(map[string]projectRow), filtered: f.active(), narrowed: f.active() || scoped}
	add := func(r projectRow) {
		key, kind := rowKey(r), rowSpace
		for n, base := 2, key; ; n++ {
			if _, taken := model.rows[key]; !taken {
				break
			}
			key = base + "#" + strconv.Itoa(n)
		}
		switch {
		case r.isMachine:
			kind = rowMachine
		case r.isHeader:
			kind = rowHeader
			if r.worktree.ID == "" {
				model.folds = append(model.folds, key)
			}
		}
		if model.filtered && !r.isMachine && r.worktree.ID != "" {
			model.targets = append(model.targets, key)
		}
		model.rows[key] = r
		model.order = append(model.order, rowRef{key, kind})
	}
	for i := range machines {
		m := &machines[i]
		if len(botHomes) > 0 || hideBots {
			parentOf := make(map[string]string, len(m.Spaces))
			botOwned := make(map[string]bool)
			for _, w := range m.Spaces {
				if w.ParentWorktreeID != "" {
					parentOf[w.ID] = w.ParentWorktreeID
				}
				if w.BotID != "" || botWorkspaces[agentMachineKey(m.ID, w.ID)] {
					botOwned[w.ID] = true
				}
			}
			isBotOwned := func(w state.Worktree) bool {
				if w.IsMain {
					return false
				}
				if botOwned[w.ID] {
					return true
				}
				for cur, depth := w.ParentWorktreeID, 0; cur != "" && depth < 16; cur, depth = parentOf[cur], depth+1 {
					if botHomes[agentMachineKey(m.ID, cur)] || botOwned[cur] {
						return true
					}
				}
				return false
			}
			visible := *m
			visible.Spaces = slices.DeleteFunc(slices.Clone(m.Spaces), func(w state.Worktree) bool {
				if botHomes[agentMachineKey(m.ID, w.ID)] {
					return true
				}
				return hideBots && isBotOwned(w)
			})
			m = &visible
		}
		children, shown, all := st.workspaceRows(m, d.snap.HostFilter, f)
		model.count += shown
		model.total += all
		if model.filtered && shown == 0 {
			continue
		}
		add(projectRow{machine: m, isMachine: true})
		for _, row := range children {
			row.machine = m
			add(row)
		}
	}
	model.fresh = model.count == 0 && len(machines) == 1 && machines[0].ID == "" && machineOnline(machines[0]) && !model.narrowed
	return model
}

// projectList is the mounted Projects section.
type projectList struct {
	*view
	model *ui.Memo[projectsModel]
	// cursor tells which row the filter field's arrows are on.
	cursor *ui.Selector[string]
}

// newProjectList makes the section's memos. searching reports whether the
// filter field has the focus.
func (v *view) newProjectList(searching func() bool) *projectList {
	l := &projectList{view: v}
	l.model = ui.NewMemoFunc(v.projectsModel, never)
	l.cursor = ui.NewSelector(ui.NewMemo(func() string {
		targets := l.model.Get().targets
		if len(targets) == 0 || !searching() {
			return ""
		}
		return targets[clampCursor(v.s.filterCursor.Get(), len(targets))]
	}))
	return l
}

func clampCursor(at, n int) int { return max(min(at, n-1), 0) }

// row is a row as it is now, for a handler. ok is false once it went.
func (l *projectList) row(key string) (projectRow, bool) {
	r, ok := l.model.Peek().rows[key]
	return r, ok
}

// openTarget opens the space the filter's cursor is on.
func (l *projectList) openTarget() {
	targets := l.model.Peek().targets
	if len(targets) == 0 {
		return
	}
	if r, ok := l.row(targets[clampCursor(l.s.filterCursor.Peek(), len(targets))]); ok {
		selectProjectRow(l.cb, r)
	}
}

type projectsState uint8

const (
	showList projectsState = iota
	showFolded
	showFresh
	showNoMatch
)

var (
	sectionFolded = style.Of(fillWidth, style.NoShrink(true))
	// It grows from no size into what Bots and Threads leave, as flex-1 does: a full-column height here
	// would make flex shrink squeeze Bots below the height its seam was dragged to. Its
	// minimum makes the Bots section above shrink first when the column runs short.
	sectionBelowBots = style.Of(fillWidth, style.Grow(1), style.MinHeight(sectionHeaderHeight+projectsMinListHeight))
	sectionAlone     = style.Of(fillBoth, style.MinHeight(0))
)

func (l *projectList) render() {
	st, p := l.s, l.p
	l.projectsBody = ui.Column().Style(style.MinWidth(0), style.Overflow(style.Clip), style.Background(p.BgSidebar), style.Dynamic(func() style.Attr {
		switch {
		case l.projectsFolded():
			return sectionFolded
		case l.botsShown() || l.cb.LoadThreads != nil:
			return sectionBelowBots
		}
		return sectionAlone
	}))
	body := ui.NewMemo(func() projectsState {
		m := l.model.Get()
		switch {
		case l.projectsFolded():
			return showFolded
		case m.fresh:
			return showFresh
		case m.narrowed && len(m.order) == 0:
			return showNoMatch
		}
		return showList
	})
	order := ui.NewMemoFunc(func() []rowRef { return l.model.Get().order }, slices.Equal)
	l.projectsBody.Children(func() {
		l.header()
		ui.DynamicOn(body.Get, func(shown projectsState) {
			switch shown {
			case showFresh:
				noticeCard(p, "No projects yet", func() {
					ui.Text("Open a local folder or git repository to start working.").Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.Pretty(true))
					uikit.Button("Open Project Folder…", p, uikit.ButtonProps{
						Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.FolderPlus, Block: true,
					}).OnClick(func() { run(l.cb.OnBrowseProject) })
				})
			case showNoMatch:
				noticeCard(p, track(l.view, func() string {
					if q := strings.TrimSpace(st.FilterQuery); q != "" {
						return "No projects match \u201c" + q + "\u201d"
					}
					return "No projects match the filter"
				}), func() {
					uikit.Button("Clear filter", p, uikit.ButtonProps{Size: theme.SizeSM, Block: true}).OnClick(func() { st.resetFilters(l.cb) })
				})
			case showList:
				ui.List(order, func(r rowRef) string { return r.key }, func(r rowRef, _ ui.ListRow) {
					switch r.kind {
					case rowMachine:
						l.machineRow(r.key)
					case rowHeader:
						l.headerRow(r.key)
					default:
						l.workspaceCard(r.key)
					}
				}).KeepOffset(true).Style(listFill)
			}
		})
	})
}

// run calls an optional handler.
func run(fn func()) {
	if fn != nil {
		fn()
	}
}

// noticeCard says why a list is empty and what to do about it.
func noticeCard[T ui.StringValue](p theme.Palette, title T, body func()) {
	ui.Column().Style(fillBoth, style.PaddingX(5), style.PaddingY(6)).Children(func() {
		ui.Column().Style(fillWidth, style.Padding(14), style.Radius(theme.RadiusMD+2), style.Background(p.BgSurface),
			style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Gap(8)).Children(func() {
			ui.Text(title).Style(style.FontSize(theme.FontSM+0.5), weight(theme.WeightSemibold), style.TextColor(p.TextPrimary))
			body()
		})
	})
}

func (l *projectList) header() {
	st, p := l.s, l.p
	title := track(l.view, func() string {
		if st.WorkspaceGroup != "" {
			return "Workspaces"
		}
		return "Projects"
	})
	count := ui.NewMemo(func() string {
		m := l.model.Get()
		switch {
		case m.filtered:
			return strconv.Itoa(m.count) + " / " + strconv.Itoa(m.total)
		case m.count > 0:
			return strconv.Itoa(m.count)
		}
		return ""
	})
	foldLabel := func() string {
		if l.projectsFolded() {
			return "Expand " + title()
		}
		return "Collapse " + title()
	}
	heading := func() {
		ui.Text(title).Style(style.FontSize(theme.FontXS+0.5), weight(theme.WeightSemibold), style.TextColor(p.TextMuted), style.SingleLine(true))
		ui.Show(func() bool { return count.Get() != "" }, func() {
			ui.Text(count).Style(style.FontSize(theme.FontXS), weight(theme.WeightMedium), tabularNums, style.TextColor(p.TextMuted), style.Opacity(0.85), style.SingleLine(true))
		})
	}
	// uikit's section headers have a fixed title and fold for good or not at
	// all; this one keeps its buttons, and their popovers, as either changes.
	ui.Row().Group().Style(fillWidth, style.Height(sectionHeaderHeight), style.Padding(0, 5, 0, 8), style.When(l.botsShown, style.PaddingLeft(4)),
		style.Gap(6), style.Align(style.Center), style.NoShrink(true), style.Background(p.BgSidebar)).Children(func() {
		ui.Row().Style(style.Gap(5), style.Align(style.Center), grow).Children(func() {
			ui.Show(l.botsShown, func() {
				ui.ButtonBase().Label(foldLabel).Tooltip(foldLabel).OnClick(func() {
					st.ProjectsFolded = !ui.Untrack(l.projectsFolded)
					st.Rev.Touch()
					saveOptions(l.cb)
				}).Style(style.Height(22), style.Padding(0, 4), style.Radius(theme.RadiusSM), style.MinWidth(0), pointer, style.Hover(style.Background(p.FillTertiary))).Children(func() {
					ui.Row().Style(style.Gap(5), style.Align(style.Center), style.MinWidth(0)).Children(func() {
						heading()
						uikit.Chevron(func() bool { return !l.projectsFolded() }, 12, p.TextMuted).Style(style.Opacity(func() float32 {
							if l.projectsFolded() {
								return 1
							}
							return 0
						}), style.GroupHover(style.Opacity(1)))
					})
				})
			}, heading)
		})
		ui.Row().Style(style.Gap(4), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			l.options()
			l.projectActions()
		})
	})
}

// projectActions folds every section, adds a project and creates a workspace.
func (l *projectList) projectActions() {
	st, p, cb := l.s, l.p, l.cb
	expanded := ui.NewMemo(func() bool {
		return slices.ContainsFunc(l.model.Get().folds, func(key string) bool { return !st.collapsedProjects[key] })
	})
	ui.Show(func() bool { return len(l.model.Get().folds) > 0 && !st.workspaceFilterActive() }, func() {
		uikit.ActionIcon(nil, p, uikit.ActionIconProps{BoxSize: 20, GlyphSize: 13, TitleFunc: func() string {
			if expanded.Get() {
				return "Collapse all"
			}
			return "Expand all"
		}, Glyph: chevronGlyph(expanded.Get)}).OnClick(func() {
			fold := expanded.Peek()
			for _, key := range l.model.Peek().folds {
				if st.collapsedProjects[key] != fold {
					st.toggleProjectSection(key)
				}
			}
		})
	})
	uikit.ActionIcon(icons.FolderPlus, p, uikit.ActionIconProps{Title: "Add project", Tooltip: "Open project folder (⌘O)", BoxSize: 22, GlyphSize: 14}).
		OnClick(func() { run(cb.OnBrowseProject) })
	if cb.OnOpenMachineProject == nil && cb.OnCreateSpace == nil {
		return
	}
	btn := uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{Title: "New workspace", BoxSize: 22, GlyphSize: 14})
	btn.OnClick(func() { st.newWorkspaceMenu.Set(!st.newWorkspaceMenu.Peek()) })
	ui.PopoverBase(btn, st.newWorkspaceMenu, func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 240, p)
		ui.ScrollView().Style(fillWidth, style.Height(220)).Children(func() {
			ui.For(l.projectChoices, func(c projectChoice) string { return c.key }, func(c projectChoice) {
				scopeRow(c.label, c.label, icons.Folder, nil, false, p).OnClick(func() {
					st.newWorkspaceMenu.Set(false)
					if project, ok := l.project(c.machineID, c.projectID); ok {
						l.openNewSpace(c.machineID, project)
					}
				})
			})
			if cb.OnBrowseProject != nil {
				scopeRow("Add project", "Add project folder", icons.FolderPlus, nil, false, p).OnClick(func() {
					st.newWorkspaceMenu.Set(false)
					cb.OnBrowseProject()
				})
			}
		})
	})
}

// openNewSpace starts a workspace in project, in the shell's form where it has one.
func (v *view) openNewSpace(machineID string, project state.Project) {
	if v.cb.OnOpenMachineProject != nil {
		v.cb.OnOpenMachineProject(machineID, project)
	} else {
		v.s.OpenNewSpace(project)
	}
}

// projectChoice is a project in a popover that lists every machine's.
type projectChoice struct {
	key, label, machineID, projectID string
	name, path, machine              string // what a search matches
}

func (v *view) projectChoices() []projectChoice {
	machines := v.machines()
	var out []projectChoice
	for _, m := range machines {
		for _, project := range m.Projects {
			label := project.Name
			if len(machines) > 1 {
				label += " · " + m.Name
			}
			out = append(out, projectChoice{m.key() + "/project:" + project.ID, label, m.ID, project.ID, project.Name, project.Path, m.Name})
		}
	}
	return out
}

// project finds a project as it is now, for a handler.
func (v *view) project(machineID, projectID string) (state.Project, bool) {
	for _, m := range v.now().machines {
		if m.ID != machineID {
			continue
		}
		for _, project := range m.Projects {
			if project.ID == projectID {
				return project, true
			}
		}
	}
	return state.Project{}, false
}

func chevronGlyph(open func() bool) func() *ui.SVG {
	return func() *ui.SVG {
		if open() {
			return icons.ChevronDown
		}
		return icons.ChevronRight
	}
}
