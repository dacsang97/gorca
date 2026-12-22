package explorer

import (
	"cmp"
	"context"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/egoist/mygo/ui"
)

type itemKind uint8

const (
	folderItem itemKind = iota
	fileItem
	statusItem
)

type treeItem struct {
	path string
	kind itemKind
}

type directory struct {
	entries []treeItem // immutable after publication
	request uint64
	loading bool
	loaded  bool
	dirty   bool
	err     string
}

func (d directory) needsLoad() bool {
	return !d.loading && (d.dirty || (!d.loaded && d.err == ""))
}

// TreeState owns the directory cache. What is expanded, chosen or typed is confined to the UI thread.
type TreeState struct {
	mu                      sync.RWMutex
	client                  *orcarpc.Client
	worktreeID, label, path string
	activeFolder            string
	activeWorkspaceScope    bool
	scope, revision         uint64
	nextRequest             uint64
	dirs                    map[string]directory
	gitMarks                map[string]string

	// Rev tells the view of changes to the fields above. The UI thread
	// touches it, after any goroutine changed them.
	Rev rx.Rev

	renderedScope uint64
	open          *ui.Set[treeItem]    // Folders expanded
	selected      *ui.Signal[treeItem] // The zero item is none
	revealFolder  *ui.Signal[string]   // Scrolled to once its row exists
	action        treeAction
}

func NewTreeState() *TreeState {
	return &TreeState{
		open:         ui.NewSet[treeItem](),
		selected:     ui.NewSignal(treeItem{}),
		revealFolder: ui.NewSignal(""),
		action:       treeAction{open: ui.NewSignal(false), input: ui.NewSignal("")},
	}
}

func (t *TreeState) CurrentWorktreeID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.worktreeID
}

func (t *TreeState) ActiveFolder() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.activeFolder
}

func (t *TreeState) ActiveWorkspaceScope() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.activeWorkspaceScope
}

func (t *TreeState) SetActiveWorkspaceScope(active bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.activeWorkspaceScope == active {
		return false
	}
	t.activeWorkspaceScope = active
	return true
}

// ConfigureWorkspaceScope changes the file root without disturbing a parent
// tree when a sibling child workspace becomes active. Client identity fences
// same-ID worktrees on different hosts.
func (t *TreeState) ConfigureWorkspaceScope(client *orcarpc.Client, wtID, label, rootPath, activeFolder string) bool {
	if activeFolder == "." {
		activeFolder = ""
	}
	t.mu.Lock()
	changed := t.client != client || t.worktreeID != wtID || t.path != rootPath
	folderChanged := t.activeFolder != activeFolder
	if changed {
		t.client, t.worktreeID, t.label, t.path = client, wtID, label, rootPath
		t.scope++
		t.revision++
		t.dirs = make(map[string]directory)
		t.gitMarks = nil
	} else if t.label != label {
		t.label = label
	}
	t.activeFolder = activeFolder
	scope := t.scope
	t.mu.Unlock()

	if changed {
		t.syncOutline(scope)
	}
	if (changed || folderChanged) && activeFolder != "" {
		t.RevealDirectory(wtID, activeFolder)
	}
	return changed
}

func (t *TreeState) ResetForWorktree(wtID, label, rootPath string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.client = nil
	t.worktreeID, t.label, t.path = wtID, label, rootPath
	t.activeFolder = ""
	t.scope++
	t.revision++
	t.dirs = make(map[string]directory)
	t.gitMarks = nil
}

// RevealDirectory expands a workspace-relative folder and its parents on the UI thread.
// The empty path reveals the workspace root.
func (t *TreeState) RevealDirectory(wtID, folder string) bool {
	view := t.view()
	if wtID == "" || wtID != view.worktreeID || (folder != "" && (folder == "." || !fs.ValidPath(folder))) {
		return false
	}
	t.syncOutline(view.scope)
	t.revealFolder.Set(folder)
	for ; folder != "" && folder != "."; folder = path.Dir(folder) {
		t.open.Add(treeItem{path: folder, kind: folderItem})
	}
	return true
}

func (t *TreeState) syncOutline(scope uint64) {
	if t.renderedScope != scope {
		t.open.Clear()
		t.selected.Set(treeItem{})
		t.action.open.Set(false)
		t.revealFolder.Set("")
		t.renderedScope = scope
	}
}

type treeView struct {
	worktreeID, label, path string
	scope, revision         uint64
	root                    directory
}

func (t *TreeState) view() treeView {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return treeView{t.worktreeID, t.label, t.path, t.scope, t.revision, t.dirs[""]}
}

func (t *TreeState) directory(scope uint64, path string) (directory, string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.scope != scope {
		return directory{}, ""
	}
	return t.dirs[path], t.gitMarks[path]
}

// dirLoad is a directory to list. The request before it tells two listings of one directory apart.
type dirLoad struct {
	path    string
	request uint64
}

// pendingLoads returns the listings on screen that are missing or stale: the
// root's and those of folders expanded within expanded ones.
func (t *TreeState) pendingLoads() []dirLoad {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.worktreeID == "" {
		return nil
	}
	var out []dirLoad
	var visit func(path string)
	visit = func(path string) {
		dir := t.dirs[path]
		if dir.needsLoad() {
			out = append(out, dirLoad{path, dir.request})
		}
		for _, item := range dir.entries {
			if item.kind == folderItem && t.open.Has(item) {
				visit(item.path)
			}
		}
	}
	visit("")
	return out
}

// ForgetPath drops cached descendants of a folder removed or renamed on disk.
func (t *TreeState) ForgetPath(wtID, relPath string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.worktreeID != wtID {
		return
	}
	if _, ok := t.dirs[relPath]; !ok {
		return
	}
	prefix := relPath + "/"
	for dir := range t.dirs {
		if dir == relPath || strings.HasPrefix(dir, prefix) {
			delete(t.dirs, dir)
		}
	}
}

// ApplyWatch marks cached listings stale without discarding the outline or its selection.
func (t *TreeState) ApplyWatch(ctx context.Context, wtID, root string, event orcarpc.FileWatchEvent) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ctx.Err() != nil || t.worktreeID != wtID {
		return false
	}
	if root == "" {
		root = t.path
	}
	changed := false
	mark := func(p string) {
		if dir, ok := t.dirs[p]; ok && !dir.dirty {
			dir.dirty = true
			t.dirs[p] = dir
			changed = true
		}
	}
	resync := event.Type == "ready"
	for _, change := range event.Events {
		if change.Kind == "overflow" {
			resync = true
			break
		}
	}
	if resync {
		for p := range t.dirs {
			mark(p)
		}
	} else {
		for _, change := range event.Events {
			rel, ok := watchRelativePath(root, change.Path)
			if !ok {
				continue
			}
			parent := path.Dir(rel)
			if parent == "." {
				parent = ""
			}
			mark(parent)
			if rel != "" {
				mark(rel)
				if _, cached := t.dirs[rel]; cached && change.Kind != "update" {
					for p := range t.dirs {
						if strings.HasPrefix(p, rel+"/") {
							mark(p)
						}
					}
				}
			}
		}
	}
	if changed {
		t.revision++
	}
	return changed
}

func watchRelativePath(root, absolute string) (string, bool) {
	if root == "" {
		return "", false
	}
	windows := len(root) >= 2 && (root[1] == ':' || strings.HasPrefix(root, `\\`))
	if windows {
		root = strings.ReplaceAll(root, `\`, "/")
		absolute = strings.ReplaceAll(absolute, `\`, "/")
	}
	root = strings.TrimRight(root, "/")
	if absolute == root || windows && strings.EqualFold(absolute, root) {
		return "", true
	}
	prefix := root + "/"
	if len(absolute) <= len(prefix) || (absolute[:len(prefix)] != prefix && !(windows && strings.EqualFold(absolute[:len(prefix)], prefix))) {
		return "", false
	}
	return absolute[len(prefix):], true
}

// LoadDirectory loads one directory on the caller's goroutine. Reload supersedes any
// older request for that directory; switching worktrees invalidates all requests.
func (t *TreeState) LoadDirectory(wtID, dirPath string, reload bool, read func() ([]orcarpc.DirEntry, error), repaint func()) {
	if dirPath == "." {
		dirPath = ""
	}
	t.mu.Lock()
	dir := t.dirs[dirPath]
	if wtID == "" || wtID != t.worktreeID || (!reload && !dir.needsLoad()) {
		t.mu.Unlock()
		return
	}
	t.nextRequest++
	scope, request := t.scope, t.nextRequest
	dir.request, dir.loading, dir.dirty, dir.err = request, true, false, ""
	t.dirs[dirPath] = dir
	t.mu.Unlock()
	if repaint != nil {
		repaint()
	}

	entries, err := read()
	var items []treeItem
	if err == nil {
		items = make([]treeItem, 0, len(entries))
		for _, entry := range entries {
			p := entry.Path
			if p == "" {
				p = path.Join(dirPath, entry.Name)
			}
			kind := fileItem
			if entry.Directory() {
				kind = folderItem
			}
			items = append(items, treeItem{p, kind})
		}
		slices.SortFunc(items, func(a, b treeItem) int {
			if a.kind != b.kind {
				return cmp.Compare(a.kind, b.kind)
			}
			return cmp.Or(cmp.Compare(strings.ToLower(a.path), strings.ToLower(b.path)), cmp.Compare(a.path, b.path))
		})
	}

	t.mu.Lock()
	dir = t.dirs[dirPath]
	if t.scope != scope || dir.request != request {
		t.mu.Unlock()
		return
	}
	dir.entries, dir.loading, dir.loaded = items, false, err == nil
	if err != nil {
		dir.err = err.Error()
	}
	t.dirs[dirPath] = dir
	t.revision++
	t.mu.Unlock()
	if repaint != nil {
		repaint()
	}
}

// SetGitStatus updates badges without touching the outline's expansion or scroll position.
func (t *TreeState) SetGitStatus(wtID string, entries []orcarpc.GitStatusEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.worktreeID != wtID {
		return
	}
	t.gitMarks = make(map[string]string, len(entries))
	for _, entry := range entries {
		t.gitMarks[entry.Path] = entry.ShortMark()
	}
}
