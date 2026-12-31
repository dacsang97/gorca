package sidebar

import (
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// removeKind says what a sidebar Remove action takes away.
type removeKind int

const (
	removeNone removeKind = iota
	// removeProject drops the project from the list; its files stay on disk.
	removeProject
	// removeWorktree runs `git worktree remove`, deleting the worktree folder.
	removeWorktree
	// removeWorkspace drops a Space that has no checkout of its own (a folder
	// workspace or a Space at the project path); files stay on disk.
	removeWorkspace
)

// removeTarget is the item a Remove menu action is waiting to confirm.
type removeTarget struct {
	kind removeKind
	// machine holds the item: "" is this computer.
	machine string
	id      string // repo id for removeProject, worktree id otherwise
	name    string
	path    string
}

// spaceRemoveKind reports how a Space row can be removed: the main checkout
// cannot be, folder workspaces and Spaces sharing the project path are
// workspaces, and any other Space is a git worktree with its own folder. It
// may read the disk: views use spaceRemoveKindBy.
func spaceRemoveKind(project state.Project, wt state.Worktree) removeKind {
	return spaceRemoveKindBy(project, wt, workspace.PathsEqual)
}

// spaceRemoveKindBy is spaceRemoveKind with same comparing two paths.
func spaceRemoveKindBy(project state.Project, wt state.Worktree, same func(a, b string) bool) removeKind {
	switch {
	case wt.ID == "":
		return removeNone
	case strings.HasPrefix(wt.ID, "folder:"):
		return removeWorkspace
	case wt.IsMain:
		return removeNone
	case project.Path != "" && wt.Path != "" && same(wt.Path, project.Path):
		return removeWorkspace
	default:
		return removeWorktree
	}
}

func (s *State) askRemove(t removeTarget) {
	s.removeTarget = t
	s.Rev.Touch()
	s.removeOpen.Set(true)
}

// menuProject is the project a menu acts on, as it is when it is asked for.
type menuProject struct {
	machineID string
	project   state.Project
	colorIdx  int
}

// projectContextMenu gives target (a project header or rail button) a
// right-click menu: the project's color, written to Orca's repo badgeColor so
// it follows the profile to every machine, and Remove Project. Every machine's
// projects get it; the actions run on the machine that holds them.
func (v *view) projectContextMenu(target ui.Element, open *ui.Signal[bool], now func() (menuProject, bool)) {
	ui.Watch(open.Get, func(on, _ bool) {
		if at, ok := now(); on && (!ok || at.project.ID == "") {
			open.Set(false) // a Space of no known project has nothing to offer
		}
	})
	v.projectMenuItems(ui.ContextMenuBase(target, open), now)
}

func (v *view) projectMenuItems(menu *ui.MenuParts, now func() (menuProject, bool)) {
	st, p, cb := v.s, v.p, v.cb
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 248, p)
		at, ok := now()
		if !ok {
			return
		}
		project, machineID := at.project, at.machineID
		// Items act on the project as it is when they are chosen.
		item := func(icon *ui.SVG, label string, danger bool, act func(menuProject)) {
			uikit.MenuRow(menu, icon, label, "", danger, nil, p).OnClick(func() {
				if at, ok := now(); ok {
					act(at)
				}
			})
		}
		action := func(icon *ui.SVG, label, name string) {
			item(icon, label, false, func(at menuProject) { cb.OnProjectAction(at.machineID, at.project, name) })
		}
		if cb.OnProjectAction != nil {
			if project.Kind == "folder" {
				action(icons.Folder, "Manage Workspaces…", "manage")
				action(icons.Refresh, "Scan for Repositories…", "scan")
			}
			action(icons.Rename, "Rename Project…", "rename")
			if project.ProjectGroupID != "" {
				action(icons.ArrowRight, "Detach from Project", "detach")
			}
		}
		if cb.OnOpenMachineProject != nil || cb.OnCreateSpace != nil {
			item(icons.Plus, "New workspace…", false, func(at menuProject) { v.openNewSpace(at.machineID, at.project) })
		}
		if project.Path != "" {
			item(icons.Copy, "Copy project path", false, func(at menuProject) { ui.Current().WriteClipboard(at.project.Path) })
		}
		if cb.OnUpdateWorkspace != nil {
			for _, m := range v.now().machines {
				if m.ID != machineID {
					continue
				}
				for _, wt := range m.Spaces {
					if wt.Archived && wt.RepoID == project.ID {
						id := wt.ID
						item(icons.Folder, "Restore "+WorkspaceTitle(project, wt), false, func(at menuProject) {
							cb.OnUpdateWorkspace(at.machineID, id, "isArchived", false)
						})
					}
				}
			}
		}
		if cb.OnSetProjectColor != nil {
			ui.Text("Color").Style(style.FontSize(theme.FontXS), weight(theme.WeightSemibold), style.TextColor(p.TextMuted), style.SingleLine(true), style.Padding(4, 9))
			current := theme.ProjectBadgeColor(project.BadgeColor)
			chosen := ui.NewSignal(current)
			pick := func(value, stored string) func() {
				return func() {
					if value != current {
						cb.OnSetProjectColor(machineID, project.ID, stored)
					}
				}
			}
			colorRow(menu, chosen, "", "Auto", theme.SpaceColor(at.colorIdx), p).OnClick(pick("", theme.DefaultBadgeColor))
			for _, choice := range theme.SpaceColorChoices {
				colorRow(menu, chosen, choice.Hex, choice.Name, style.Hex(choice.Hex), p).OnClick(pick(choice.Hex, choice.Hex))
			}
		}
		if cb.OnRemoveProject != nil {
			if cb.OnSetProjectColor != nil {
				menuSeparator(menu, p)
			}
			item(icons.Trash, "Remove Project", true, func(at menuProject) {
				st.askRemove(removeTarget{kind: removeProject, machine: at.machineID, id: at.project.ID, name: ProjectLabel(at.project), path: at.project.Path})
			})
		}
	})
}

// projectRootActionMenu exposes the folder's workspace and repository actions
// from its plus button.
func (v *view) projectRootActionMenu(open *ui.Signal[bool], name func() string, now func() (menuProject, bool)) {
	p, cb := v.p, v.cb
	label := func() string { return "Add to " + name() }
	menu := rowMenuTrigger(open, label, label, icons.Plus, 13, p)
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 248, p)
		for _, item := range []struct {
			icon          *ui.SVG
			label, action string
		}{
			{icons.FolderPlus, "Add Existing Workspace…", "add"},
			{icons.Plus, "Create New Workspace…", "create"},
			{icons.GitCommit, "Clone Repository…", "clone"},
			{icons.Refresh, "Scan for Repositories…", "scan"},
		} {
			uikit.MenuRow(menu, item.icon, item.label, "", false, nil, p).OnClick(func() {
				if at, ok := now(); ok {
					cb.OnProjectAction(at.machineID, at.project, item.action)
				}
			})
		}
	})
}

// machineContextMenu gives a saved machine's header a right-click menu to
// rename it, as Orca's host header menu does. This computer keeps its name.
func (l *projectList) machineContextMenu(target ui.Element, key string) {
	menu := ui.ContextMenuBase(target, ui.NewSignal(false))
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 188, l.p)
		uikit.MenuRow(menu, icons.Rename, "Rename Machine…", "", false, nil, l.p).OnClick(func() {
			if r, ok := l.row(key); ok {
				l.s.BeginMachineRename(*r.machine)
			}
		})
	})
}

// BeginMachineRename opens the Rename Machine dialog for m.
func (s *State) BeginMachineRename(m MachineCatalog) {
	saved := m.SavedName
	if saved == "" {
		saved = m.Name
	}
	custom := ""
	if m.Name != saved {
		custom = m.Name
	}
	detail := "Orca link"
	if m.Host != "" && m.Host != saved {
		detail = m.Host + " · " + detail
	}
	s.machineRename.Begin(m.ID, saved, detail, custom)
}

// renameTarget is the Space a Rename menu action is renaming.
type renameTarget struct {
	machine string // "" is this computer
	id      string // worktree id; folder workspaces are "folder:<id>"
	title   string // "Rename Worktree" or "Rename Workspace"
	current string // the name the row shows
}

// spaceNoun names a Space the way its menu does: folder workspaces and Spaces
// at the project path are workspaces, every other Space is a worktree.
func spaceNoun(project state.Project, kind removeKind) string {
	if project.Kind == "folder" || kind == removeWorkspace {
		return "Workspace"
	}
	return "Worktree"
}

// menuSpace is the Space a menu acts on, as it is when it is asked for.
type menuSpace struct {
	machineID, machineStatus string
	project                  state.Project
	wt                       state.Worktree
	title                    string
}

func (m menuSpace) unreachable() bool {
	return m.machineID != "" && (m.machineStatus == "Offline" || m.machineStatus == "Unavailable")
}

// spaceContextMenu gives a Space row a right-click menu to rename it, as
// Orca's sidebar does, and to remove it, named for what removing does
// (worktree or workspace). The main checkout can be renamed, not removed.
//
// The menu names what the last look at the disk told, and follows a newer one
// it asks for as it opens; Remove asks the disk itself before it says what it
// is about to delete.
func (v *view) spaceContextMenu(target ui.Element, now func() (menuSpace, bool)) {
	st, p, cb := v.s, v.p, v.cb
	open := ui.NewSignal(false)
	offers := func(at menuSpace) (remove, rename, edit bool) {
		// Which kind of Space it is does not decide whether it can be removed.
		remove = spaceRemoveKindBy(at.project, at.wt, lexicalSame) != removeNone && cb.OnRemoveWorktree != nil && !at.unreachable()
		return remove, at.wt.ID != "" && cb.OnRenameWorkspace != nil, at.wt.ID != "" && cb.OnUpdateWorkspace != nil && !at.unreachable()
	}
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			return
		}
		at, ok := now()
		if remove, rename, edit := offers(at); !ok || !remove && !rename && !edit && at.wt.Path == "" && at.wt.Branch == "" {
			open.Set(false)
		} else if at.machineID == "" && !at.wt.IsMain && filepath.IsAbs(at.project.Path) && filepath.IsAbs(at.wt.Path) && !lexicalSame(at.project.Path, at.wt.Path) {
			st.followPaths([]string{at.project.Path, at.wt.Path})
		}
	})
	menu := ui.ContextMenuBase(target, open)
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 216, p)
		at, ok := now()
		if !ok {
			return
		}
		canRemove, canRename, canEdit := offers(at)
		noun := func() string {
			st.Rev.Track()
			return spaceNoun(at.project, spaceRemoveKindBy(at.project, at.wt, st.samePath(at.machineID)))
		}
		// Items act on the Space as it is when they are chosen.
		row := func(el ui.Element, act func(menuSpace)) {
			el.OnClick(func() {
				if at, ok := now(); ok {
					act(at)
				}
			})
		}
		item := func(icon *ui.SVG, label string, act func(menuSpace)) {
			row(uikit.MenuRow(menu, icon, label, "", false, nil, p), act)
		}
		if canEdit {
			label := "Pin workspace"
			if at.wt.IsPinned {
				label = "Unpin workspace"
			}
			pin := !at.wt.IsPinned
			item(icons.Pin, label, func(at menuSpace) { cb.OnUpdateWorkspace(at.machineID, at.wt.ID, "isPinned", pin) })
		}
		if canRename {
			row(uikit.MenuRow(menu, icons.Rename, func() string { return "Rename " + noun() + "…" }, "", false, nil, p), func(at menuSpace) {
				st.askRename(renameTarget{machine: at.machineID, id: at.wt.ID, title: "Rename " + ui.Untrack(noun), current: at.title})
			})
		}
		if cb.OnWorkspaceAction != nil && !at.unreachable() && !at.wt.Archived && at.wt.ID != "" {
			item(icons.CalendarClock, "New automation…", func(at menuSpace) { cb.OnWorkspaceAction(at.machineID, at.wt, "automate") })
			if at.wt.AutomationID != "" {
				item(icons.ExternalLink, "Open automation", func(at menuSpace) { cb.OnWorkspaceAction(at.machineID, at.wt, "automation-source") })
			}
		}
		if at.wt.Path != "" {
			item(icons.Copy, "Copy path", func(at menuSpace) { ui.Current().WriteClipboard(at.wt.Path) })
		}
		if at.wt.Branch != "" {
			item(icons.Branch, "Copy branch name", func(at menuSpace) { ui.Current().WriteClipboard(at.wt.Branch) })
		}
		if canEdit {
			menuSeparator(menu, p)
			ui.Text("Workspace status").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Padding(4, 9))
			for _, choice := range workspaceStatuses {
				var icon *ui.SVG
				if at.wt.WorkspaceStatus == choice.value {
					icon = icons.CircleCheck
				}
				item(icon, choice.label, func(at menuSpace) {
					if at.wt.WorkspaceStatus != choice.value {
						cb.OnUpdateWorkspace(at.machineID, at.wt.ID, "workspaceStatus", choice.value)
					}
				})
			}
			if at.project.ID != "" && !at.wt.IsMain {
				item(icons.Folder, "Archive workspace", func(at menuSpace) { cb.OnUpdateWorkspace(at.machineID, at.wt.ID, "isArchived", true) })
			}
		}
		if cb.OnHandToBot != nil && cb.CanHandToBot != nil && cb.CanHandToBot() && at.canHandToBot() {
			menuSeparator(menu, p)
			item(icons.Bot, "Hand to bot…", func(at menuSpace) {
				if at.canHandToBot() && cb.CanHandToBot() {
					cb.OnHandToBot(at.machineID, at.wt)
				}
			})
		}
		if canRemove {
			if canRename || canEdit {
				menuSeparator(menu, p)
			}
			row(uikit.MenuRow(menu, icons.Trash, func() string { return "Remove " + noun() }, "", true, nil, p), func(at menuSpace) {
				if kind := spaceRemoveKindBy(at.project, at.wt, st.samePathNow(at.machineID)); kind != removeNone {
					st.askRemove(removeTarget{kind: kind, machine: at.machineID, id: at.wt.ID, name: at.title, path: at.wt.Path})
				}
			})
		}
	})
}

func (at menuSpace) canHandToBot() bool {
	_, _, suffix, git := workspace.SplitWorktreeID(at.wt.ID)
	return git && suffix == "" && at.project.Kind != "folder" && !at.wt.Archived && !at.unreachable()
}

func (s *State) askRename(t renameTarget) {
	s.renameTarget = t
	s.Rev.Touch()
	s.renameName.Set(t.current)
	s.renameOpen.Set(true)
}

// renameCommit applies the rename rule: the name is trimmed, and an
// empty or unchanged name renames nothing.
func renameCommit(current, next string) (string, bool) {
	name := strings.TrimSpace(next)
	if name == "" || name == current {
		return "", false
	}
	return name, true
}

// ProjectLabel is the name a project goes by in the sidebar.
func ProjectLabel(project state.Project) string {
	if project.Name != "" {
		return project.Name
	}
	if project.Path == "" {
		return project.ID
	}
	return filepath.Base(project.Path)
}

func menuSeparator(menu *ui.MenuParts, p theme.Palette) {
	menu.Separator().Style(fillWidth, style.Height(1), style.MarginY(3), style.Background(p.BorderSubtle))
}

// colorRow is one radio item of the color menu: swatch, name, check when chosen.
func colorRow(m *ui.MenuParts, chosen *ui.Signal[string], value, label string, color style.Color, p theme.Palette) ui.Element {
	return m.RadioItem(chosen, value).Label(label).Style(style.Height(28), style.PaddingX(9), style.Radius(theme.RadiusSM-1), style.Gap(8),
		style.Align(style.Center), style.AlignSelf(style.Stretch), theme.MenuItemTransition,
		hoverFill(p.FillTertiary), style.Pressed(style.Background(p.FillSecondary))).Children(func() {
		uikit.SpaceAvatar(color, 16)
		ui.Text(label).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1))
		ui.Show(func() bool { return chosen.Get() == value }, func() {
			ui.Icon(icons.Check).Style(size(12, 12), style.TextColor(p.TextSecondary), style.NoShrink(true))
		})
	})
}
