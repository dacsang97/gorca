package sidebar

import (
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
// workspaces, and any other Space is a git worktree with its own folder.
func spaceRemoveKind(project state.Project, wt state.Worktree) removeKind {
	switch {
	case wt.ID == "":
		return removeNone
	case strings.HasPrefix(wt.ID, "folder:"):
		return removeWorkspace
	case wt.IsMain:
		return removeNone
	case project.Path != "" && wt.Path != "" && workspace.PathsEqual(wt.Path, project.Path):
		return removeWorkspace
	default:
		return removeWorktree
	}
}

// menuOpen returns the persistent open flag for the context menu at key.
func (s *State) menuOpen(key string) *bool {
	if s.projectMenus == nil {
		s.projectMenus = make(map[string]*bool)
	}
	open := s.projectMenus[key]
	if open == nil {
		open = new(bool)
		s.projectMenus[key] = open
	}
	return open
}

func (s *State) askRemove(t removeTarget) {
	s.removeTarget = t
	s.removeOpen = true
}

// projectContextMenu gives target (a project header or rail button) a
// right-click menu: the project's color, written to Orca's repo badgeColor so
// it follows the profile to every machine, and Remove Project. Every machine's
// projects get it; the actions run on machineID, the machine that holds them.
func projectContextMenu(c *ui.Context, s *State, target ui.Element, menuKey, machineID string, project state.Project, autoIdx int, cb Callbacks) {
	if project.ID == "" {
		return
	}
	projectMenuItems(c, s, ui.ContextMenuBase(c, target, s.menuOpen(menuKey)), machineID, project, autoIdx, cb)
}

func projectMenuItems(c *ui.Context, s *State, menu ui.MenuParts, machineID string, project state.Project, autoIdx int, cb Callbacks) {
	p := cb.Palette
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 248, p)
		if cb.OnProjectAction != nil {
			if project.Kind == "folder" && uikit.MenuRow(c, menu, icons.Folder, "Manage Workspaces…", "", false, false, p).Clicked() {
				cb.OnProjectAction(machineID, project, "manage")
			}
			if project.Kind == "folder" && uikit.MenuRow(c, menu, icons.Refresh, "Scan for Repositories…", "", false, false, p).Clicked() {
				cb.OnProjectAction(machineID, project, "scan")
			}
			if uikit.MenuRow(c, menu, icons.Rename, "Rename Project…", "", false, false, p).Clicked() {
				cb.OnProjectAction(machineID, project, "rename")
			}
			if project.ProjectGroupID != "" && uikit.MenuRow(c, menu, icons.ArrowRight, "Detach from Project", "", false, false, p).Clicked() {
				cb.OnProjectAction(machineID, project, "detach")
			}
		}
		if cb.OnOpenMachineProject != nil || cb.OnCreateSpace != nil {
			if uikit.MenuRow(c, menu, icons.Plus, "New workspace…", "", false, false, p).Clicked() {
				if cb.OnOpenMachineProject != nil {
					cb.OnOpenMachineProject(machineID, project)
				} else {
					s.OpenNewSpace(project)
				}
			}
		}
		if project.Path != "" && uikit.MenuRow(c, menu, icons.Copy, "Copy project path", "", false, false, p).Clicked() {
			c.WriteClipboard(project.Path)
		}
		if cb.OnUpdateWorkspace != nil {
			for _, m := range cb.Machines {
				if m.ID != machineID {
					continue
				}
				for _, wt := range m.Spaces {
					if wt.Archived && wt.RepoID == project.ID && uikit.MenuRow(c, menu, icons.Folder, "Restore "+WorkspaceTitle(project, wt), "", false, false, p).Clicked() {
						cb.OnUpdateWorkspace(machineID, wt.ID, "isArchived", false)
					}
				}
			}
		}
		if cb.OnSetProjectColor != nil {
			ui.Text(c, "Color").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
				TextColor(p.TextMuted).SingleLine().Padding(4, 9)
			current := theme.ProjectBadgeColor(project.BadgeColor)
			colorRow(c, menu, "Auto", theme.SpaceColor(autoIdx), current == "", p, func() {
				cb.OnSetProjectColor(machineID, project.ID, theme.DefaultBadgeColor)
			})
			for _, choice := range theme.SpaceColorChoices {
				colorRow(c, menu, choice.Name, ui.Hex(choice.Hex), current == choice.Hex, p, func() {
					cb.OnSetProjectColor(machineID, project.ID, choice.Hex)
				})
			}
		}
		if cb.OnRemoveProject != nil {
			if cb.OnSetProjectColor != nil {
				menuSeparator(c, p)
			}
			if uikit.MenuRow(c, menu, icons.Trash, "Remove Project", "", true, false, p).Clicked() {
				s.askRemove(removeTarget{kind: removeProject, machine: machineID, id: project.ID, name: ProjectLabel(project), path: project.Path})
			}
		}
	})
}

// projectRootActionMenu exposes the folder's workspace and repository actions
// from its plus button.
func projectRootActionMenu(c *ui.Context, s *State, machineID string, project state.Project, cb Callbacks, key string) bool {
	if cb.OnProjectAction == nil {
		return false
	}
	p := cb.Palette
	menu := ui.MenuBase(c, s.menuOpen(key))
	trigger := menu.Trigger.Size(20, 20).Radius(4).Label("Add to " + ProjectLabel(project)).Tooltip("Add to " + ProjectLabel(project)).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
	if trigger.Hovered() || *s.menuOpen(key) {
		trigger.Background(p.FillSecondary)
	}
	trigger.Children(func() { ui.Icon(c, icons.Plus).Size(13, 13).TextColor(p.TextSecondary) })
	clicked := trigger.Clicked()
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 248, p)
		if uikit.MenuRow(c, menu, icons.FolderPlus, "Add Existing Workspace…", "", false, false, p).Clicked() {
			clicked = true
			cb.OnProjectAction(machineID, project, "add")
		}
		if uikit.MenuRow(c, menu, icons.Plus, "Create New Workspace…", "", false, false, p).Clicked() {
			clicked = true
			cb.OnProjectAction(machineID, project, "create")
		}
		if uikit.MenuRow(c, menu, icons.GitCommit, "Clone Repository…", "", false, false, p).Clicked() {
			clicked = true
			cb.OnProjectAction(machineID, project, "clone")
		}
		if uikit.MenuRow(c, menu, icons.Refresh, "Scan for Repositories…", "", false, false, p).Clicked() {
			clicked = true
			cb.OnProjectAction(machineID, project, "scan")
		}
	})
	return clicked
}

// machineContextMenu gives a saved machine's header a right-click menu to
// rename it, as Orca's host header menu does. This computer keeps its name.
func machineContextMenu(c *ui.Context, s *State, target ui.Element, m MachineCatalog, cb Callbacks) {
	if m.ID == "" || cb.OnRenameMachine == nil {
		return
	}
	p := cb.Palette
	menu := ui.ContextMenuBase(c, target, s.menuOpen("machine-menu:"+m.ID))
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 188, p)
		if uikit.MenuRow(c, menu, icons.Rename, "Rename Machine…", "", false, false, p).Clicked() {
			s.BeginMachineRename(m)
		}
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
func spaceNoun(project state.Project, wt state.Worktree) string {
	if project.Kind == "folder" || spaceRemoveKind(project, wt) == removeWorkspace {
		return "Workspace"
	}
	return "Worktree"
}

// spaceContextMenu gives a Space row a right-click menu to rename it, as
// Orca's sidebar does, and to remove it, named for what removing does
// (worktree or workspace). The main checkout can be renamed, not removed.
func spaceContextMenu(c *ui.Context, s *State, target ui.Element, menuKey, machineID, machineStatus string, project state.Project, wt state.Worktree, title string, cb Callbacks) {
	kind := spaceRemoveKind(project, wt)
	unreachable := machineID != "" && (machineStatus == "Offline" || machineStatus == "Unavailable")
	canRemove := kind != removeNone && cb.OnRemoveWorktree != nil && !unreachable
	canRename := wt.ID != "" && cb.OnRenameWorkspace != nil
	canEdit := wt.ID != "" && cb.OnUpdateWorkspace != nil && !unreachable
	if !canRemove && !canRename && !canEdit && wt.Path == "" && wt.Branch == "" {
		return
	}
	noun := spaceNoun(project, wt)
	p := cb.Palette
	menu := ui.ContextMenuBase(c, target, s.menuOpen(menuKey))
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 216, p)
		if canEdit {
			label := "Pin workspace"
			if wt.IsPinned {
				label = "Unpin workspace"
			}
			if uikit.MenuRow(c, menu, icons.Pin, label, "", false, false, p).Clicked() {
				cb.OnUpdateWorkspace(machineID, wt.ID, "isPinned", !wt.IsPinned)
			}
		}
		if canRename && uikit.MenuRow(c, menu, icons.Rename, "Rename "+noun+"…", "", false, false, p).Clicked() {
			s.askRename(renameTarget{machine: machineID, id: wt.ID, title: "Rename " + noun, current: title})
		}
		if wt.Path != "" && uikit.MenuRow(c, menu, icons.Copy, "Copy path", "", false, false, p).Clicked() {
			c.WriteClipboard(wt.Path)
		}
		if wt.Branch != "" && uikit.MenuRow(c, menu, icons.Branch, "Copy branch name", "", false, false, p).Clicked() {
			c.WriteClipboard(wt.Branch)
		}
		if canEdit {
			menuSeparator(c, p)
			ui.Text(c, "Workspace status").FontSize(theme.FontXS).TextColor(p.TextMuted).Padding(4, 9)
			for _, choice := range workspaceStatuses {
				var icon *ui.SVG
				if wt.WorkspaceStatus == choice.value {
					icon = icons.CircleCheck
				}
				if uikit.MenuRow(c, menu, icon, choice.label, "", false, false, p).Clicked() && wt.WorkspaceStatus != choice.value {
					cb.OnUpdateWorkspace(machineID, wt.ID, "workspaceStatus", choice.value)
				}
			}
			if project.ID != "" && !wt.IsMain && uikit.MenuRow(c, menu, icons.Folder, "Archive workspace", "", false, false, p).Clicked() {
				cb.OnUpdateWorkspace(machineID, wt.ID, "isArchived", true)
			}
		}
		if canRemove {
			if canRename || canEdit {
				menuSeparator(c, p)
			}
			if uikit.MenuRow(c, menu, icons.Trash, "Remove "+noun, "", true, false, p).Clicked() {
				s.askRemove(removeTarget{kind: kind, machine: machineID, id: wt.ID, name: title, path: wt.Path})
			}
		}
	})
}

func (s *State) askRename(t renameTarget) {
	s.renameTarget, s.renameName, s.renameOpen = t, t.current, true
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

// renderRenameDialog asks for a Space's new name.
func renderRenameDialog(c *ui.Context, s *State, cb Callbacks) {
	t := s.renameTarget
	if t.id == "" || !s.renameOpen {
		s.renameTarget, s.renameOpen = renameTarget{}, false
		return
	}
	p := cb.Palette
	name, ok := renameCommit(t.current, s.renameName)
	var submitted bool
	confirmed := uikit.Modal(c, &s.renameOpen, p, uikit.ModalProps{
		Title:      t.title,
		Subtitle:   t.current,
		Width:      380,
		OkText:     "Rename",
		OkDisabled: !ok,
		OnClose:    func() { s.renameTarget = renameTarget{} },
	}, func() {
		input := uikit.Input(c, &s.renameName, p, uikit.InputProps{Label: "Name", Placeholder: t.current})
		submitted = input.Submitted()
	})
	if (confirmed || submitted) && ok {
		if cb.OnRenameWorkspace != nil {
			cb.OnRenameWorkspace(t.machine, t.id, name)
		}
		s.renameTarget, s.renameOpen = renameTarget{}, false
	}
}

// renderRemoveDialog asks before a Remove menu action runs.
func renderRemoveDialog(c *ui.Context, s *State, cb Callbacks) {
	t := s.removeTarget
	if t.kind == removeNone {
		s.removeOpen = false
		return
	}
	var title, okText, body string
	switch t.kind {
	case removeProject:
		title, okText = "Remove Project", "Remove Project"
		body = "“" + t.name + "” is removed from the project list on every machine that shares this profile. Its files stay on disk."
	case removeWorktree:
		title, okText = "Remove Worktree", "Remove Worktree"
		body = "This runs git worktree remove and deletes the folder " + t.path + ". Git refuses if it has uncommitted changes."
	case removeWorkspace:
		title, okText = "Remove Workspace", "Remove Workspace"
		body = "“" + t.name + "” is removed from the sidebar. Its files stay on disk."
	}
	p := cb.Palette
	if uikit.Modal(c, &s.removeOpen, p, uikit.ModalProps{
		Title:    title,
		Subtitle: t.name,
		Width:    420,
		OkText:   okText,
		DangerOk: true,
		OnClose:  func() { s.removeTarget = removeTarget{} },
	}, func() {
		ui.Text(c, body).FontSize(theme.FontSM + 0.5).TextColor(p.TextSecondary).Wrap()
	}) {
		switch t.kind {
		case removeProject:
			if cb.OnRemoveProject != nil {
				cb.OnRemoveProject(t.machine, t.id)
			}
		case removeWorktree, removeWorkspace:
			if cb.OnRemoveWorktree != nil {
				cb.OnRemoveWorktree(t.machine, t.id)
			}
		}
		s.removeTarget = removeTarget{}
		s.removeOpen = false
	}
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

func menuSeparator(c *ui.Context, p theme.Palette) {
	ui.Box(c).FillWidth().Height(1).MarginY(3).Background(p.BorderSubtle)
}

// colorRow is one radio item of the color menu: swatch, name, check when chosen.
func colorRow(c *ui.Context, m ui.MenuParts, label string, fill ui.Color, selected bool, p theme.Palette, pick func()) {
	item := m.RadioItem(selected).Label(label).
		Height(28).PaddingX(9).Radius(theme.RadiusSM - 1).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
	if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		item.Background(p.FillTertiary)
	}
	item.Children(func() {
		uikit.SpaceAvatar(c, fill, 16)
		ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).SingleLine().Grow(1)
		if selected {
			ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
		}
	})
	if item.Clicked() && !selected {
		pick()
	}
}
