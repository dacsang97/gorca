package explorer

import (
	"io/fs"
	"path"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type treeAction struct {
	open          *ui.Signal[bool]
	kind          string // This and the paths are set before open
	parent, item  string
	input         *ui.Signal[string]
	workspacePath bool
}

// ask opens the dialog of an action.
func (a *treeAction) ask(kind, parent, item, input string, workspacePath bool) {
	a.kind, a.parent, a.item, a.workspacePath = kind, parent, item, workspacePath
	a.input.Set(input)
	a.open.Set(true)
}

func (t *TreeState) createMenu(m *ui.Menu, parent string, workspacePath, disabled bool) {
	for _, title := range [...]string{"New File", "New Folder"} {
		m.Item(title).Disabled(disabled).OnClick(func() {
			t.action.ask(title, parent, "", "", workspacePath)
		})
	}
}

func (t *TreeState) pathMenu(m *ui.Menu, item treeItem, cb TreeCallbacks) {
	c, view := ui.Current(), t.view()
	parent := item.path
	if item.kind == fileItem {
		parent = path.Dir(item.path)
	}
	if !cb.BrowseOnly {
		t.createMenu(m, parent, false, !isUnambiguousRPCPath(parent))
		m.Separator()
	}
	m.Item("Copy Path").Disabled(view.path == "").OnClick(func() {
		c.WriteClipboard(workspacePath(view.path, item.path))
	})
	rel := item.path
	if rel == "" {
		rel = "."
	}
	m.Item("Copy Relative Path").OnClick(func() {
		c.WriteClipboard(rel)
	})
	m.Item(revealLabel()).Disabled(!rx.On(cb.CanReveal) || cb.OnRevealPath == nil || view.path == "").OnClick(func() {
		cb.OnRevealPath(workspacePath(view.path, item.path))
	})
	if item.path == "" || cb.BrowseOnly {
		return
	}
	m.Separator()
	canMutate := isUnambiguousRPCPath(item.path)
	renameLabel := "Rename"
	canRename := cb.OnRenamePath != nil && (cb.CanRename == nil || cb.CanRename())
	if !canRename {
		renameLabel += " (requires a compatible server)"
	}
	m.Item(renameLabel).Disabled(!canMutate || !canRename).OnClick(func() {
		t.action.ask("Rename", path.Dir(item.path), item.path, path.Base(item.path), false)
	})
	m.Item("Delete").Danger().Disabled(!canMutate || cb.OnDeletePath == nil).OnClick(func() {
		t.action.ask("Delete", "", item.path, "", false)
	})
	if item.kind == folderItem && cb.CanAddAsWorkspace != nil && cb.OnAddAsWorkspace != nil && cb.CanAddAsWorkspace(view.worktreeID, item.path) {
		m.Separator()
		m.Item("Add as Workspace").OnClick(func() {
			cb.OnAddAsWorkspace(view.worktreeID, item.path)
		})
	}
}

// renderPathDialog mounts the dialog for the action asked for. Its texts are
// set before it opens, which is what they follow.
func (t *TreeState) renderPathDialog(cb TreeCallbacks) {
	p, a := cb.Palette, &t.action
	deleting := func() bool { a.open.Get(); return a.kind == "Delete" }
	apply := func() {
		wtID := t.CurrentWorktreeID()
		if a.kind == "Delete" {
			a.open.Set(false)
			cb.OnDeletePath(wtID, a.item)
			return
		}
		rel := a.targetPath(a.input.Peek())
		if rel == "" {
			return
		}
		a.open.Set(false)
		switch a.kind {
		case "Rename":
			if cb.OnRenamePath != nil {
				cb.OnRenamePath(wtID, a.item, rel)
			}
		case "New File":
			if cb.OnCreateFile != nil {
				cb.OnCreateFile(wtID, rel)
			}
		case "New Folder":
			if cb.OnCreateDir != nil {
				cb.OnCreateDir(wtID, rel)
			}
		}
	}
	ui.DynamicOn(deleting, func(deleting bool) {
		if deleting {
			uikit.Modal(a.open, p, uikit.ModalProps{
				TitleFunc: func() string { a.open.Get(); return "Delete " + path.Base(a.item) + "?" },
				Width:     420, OkText: "Delete", DangerOk: true, OnOk: apply,
			}, func() {
				ui.Text("This permanently deletes the item and any contents: " + a.item).Style(s.TextColor(p.TextSecondary))
			})
			return
		}
		uikit.Modal(a.open, p, uikit.ModalProps{
			TitleFunc: func() string {
				a.open.Get()
				if a.kind == "Rename" {
					return a.kind + " " + path.Base(a.item)
				}
				return a.kind
			},
			OkTextFunc: func() string {
				a.open.Get()
				if a.kind == "Rename" {
					return "Rename"
				}
				return "Create"
			},
			Width: 420, OnOk: apply,
			OkDisabled: func() bool { return a.targetPath(a.input.Get()) == "" },
		}, func() {
			label := "Name"
			if a.workspacePath {
				label = "Relative path"
			}
			uikit.Field(label, "", nil, p, func() {
				uikit.Input(a.input, p, uikit.InputProps{Label: label}).OnSubmit(apply).AutoFocus()
			})
		})
	})
}

// Existing file RPCs normalize surrounding whitespace and backslashes. Never
// send an explorer target that would be interpreted as a different entry.
func isUnambiguousRPCPath(rel string) bool {
	return rel == strings.TrimSpace(rel) && !strings.ContainsRune(rel, '\\')
}

// IsUnambiguousRPCPath reports whether an RPC-relative path keeps its meaning
// through host-side normalization.
func IsUnambiguousRPCPath(rel string) bool { return isUnambiguousRPCPath(rel) }

func (a *treeAction) targetPath(input string) string {
	name := strings.TrimSpace(input)
	if a.workspacePath {
		name = strings.ReplaceAll(name, `\`, "/")
	} else if strings.ContainsAny(name, `/\`) {
		return ""
	}
	if name == "." || !fs.ValidPath(name) || strings.ContainsRune(name, 0) || (len(name) >= 2 && name[1] == ':') {
		return ""
	}
	return path.Join(a.parent, name)
}

// The daemon can be remote: use the workspace path's separators, not the GUI host's.
func workspacePath(root, rel string) string {
	if rel == "" {
		return root
	}
	if strings.HasPrefix(root, `\\`) || (len(root) >= 3 && root[1:3] == `:\`) {
		return strings.TrimRight(root, `/\`) + `\` + strings.ReplaceAll(rel, "/", `\`)
	}
	return strings.TrimRight(root, "/") + "/" + rel
}

// WorkspacePath returns an absolute path using the workspace host's path separators.
func WorkspacePath(root, rel string) string { return workspacePath(root, rel) }

func revealLabel() string {
	switch runtime.GOOS {
	case "darwin":
		return "Reveal in Finder"
	case "windows":
		return "Reveal in Explorer"
	default:
		return "Reveal in File Manager"
	}
}
