package explorer

import (
	"io/fs"
	"path"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type treeAction struct {
	open          bool
	kind          string
	parent, item  string
	input         string
	workspacePath bool
}

func (t *TreeState) createMenu(m *ui.Menu, parent string, workspacePath, disabled bool) {
	for _, title := range [...]string{"New File", "New Folder"} {
		if m.Item(title).Disabled(disabled).Chosen() {
			t.action = treeAction{open: true, kind: title, parent: parent, workspacePath: workspacePath}
		}
	}
}

func (t *TreeState) pathMenu(c *ui.Context, m *ui.Menu, view treeView, item treeItem, cb TreeCallbacks) {
	parent := item.path
	if item.kind == fileItem {
		parent = path.Dir(item.path)
	}
	if !cb.BrowseOnly {
		t.createMenu(m, parent, false, !isUnambiguousRPCPath(parent))
		m.Separator()
	}
	if m.Item("Copy Path").Disabled(view.path == "").Chosen() {
		c.WriteClipboard(workspacePath(view.path, item.path))
	}
	rel := item.path
	if rel == "" {
		rel = "."
	}
	if m.Item("Copy Relative Path").Chosen() {
		c.WriteClipboard(rel)
	}
	if m.Item(revealLabel()).Disabled(!cb.CanReveal || cb.OnRevealPath == nil || view.path == "").Chosen() {
		cb.OnRevealPath(workspacePath(view.path, item.path))
	}
	if item.path == "" || cb.BrowseOnly {
		return
	}
	m.Separator()
	canMutate := isUnambiguousRPCPath(item.path)
	renameLabel := "Rename"
	if cb.OnRenamePath == nil {
		renameLabel += " (requires a compatible server)"
	}
	if m.Item(renameLabel).Disabled(!canMutate || cb.OnRenamePath == nil).Chosen() {
		t.action = treeAction{open: true, kind: "Rename", parent: path.Dir(item.path), item: item.path, input: path.Base(item.path)}
	}
	if m.Item("Delete").Danger().Disabled(!canMutate || cb.OnDeletePath == nil).Chosen() {
		t.action = treeAction{open: true, kind: "Delete", item: item.path}
	}
	if item.kind == folderItem && cb.CanAddAsWorkspace != nil && cb.OnAddAsWorkspace != nil && cb.CanAddAsWorkspace(view.worktreeID, item.path) {
		m.Separator()
		if m.Item("Add as Workspace").Chosen() {
			cb.OnAddAsWorkspace(view.worktreeID, item.path)
		}
	}
}

func (t *TreeState) renderPathDialog(c *ui.Context, wtID string, cb TreeCallbacks) {
	a := &t.action
	if !a.open {
		return
	}
	p := cb.Palette
	if a.kind == "Delete" {
		if uikit.Modal(c, &a.open, p, uikit.ModalProps{
			Title: "Delete " + path.Base(a.item) + "?", Width: 420, OkText: "Delete", DangerOk: true,
		}, func() {
			ui.Text(c, "This permanently deletes the item and any contents: "+a.item).TextColor(p.TextSecondary).Wrap()
		}) {
			a.open = false
			cb.OnDeletePath(wtID, a.item)
		}
		return
	}

	label, okText := "Name", "Create"
	title := a.kind
	if a.workspacePath {
		label = "Relative path"
	}
	if a.kind == "Rename" {
		okText = "Rename"
		title += " " + path.Base(a.item)
	}
	var submitted bool
	if uikit.Modal(c, &a.open, p, uikit.ModalProps{
		Title: title, Width: 420, OkText: okText, OkDisabled: a.targetPath() == "",
	}, func() {
		uikit.Field(c, label, "", "", p, func() {
			submitted = uikit.Input(c, &a.input, p, uikit.InputProps{Label: label}).AutoFocus().Submitted()
		})
	}) || submitted {
		if rel := a.targetPath(); rel != "" {
			a.open = false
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
	}
}

// Existing file RPCs normalize surrounding whitespace and backslashes. Never
// send an explorer target that would be interpreted as a different entry.
func isUnambiguousRPCPath(rel string) bool {
	return rel == strings.TrimSpace(rel) && !strings.ContainsRune(rel, '\\')
}

// IsUnambiguousRPCPath reports whether an RPC-relative path keeps its meaning
// through host-side normalization.
func IsUnambiguousRPCPath(rel string) bool { return isUnambiguousRPCPath(rel) }

func (a treeAction) targetPath() string {
	name := strings.TrimSpace(a.input)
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
