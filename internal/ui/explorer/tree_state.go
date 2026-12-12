package explorer

import (
	"cmp"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcarpc"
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
	err     string
}

// TreeState owns the directory cache. Outline state is confined to the UI thread.
type TreeState struct {
	mu                      sync.RWMutex
	worktreeID, label, path string
	scope, revision         uint64
	nextRequest             uint64
	dirs                    map[string]directory
	gitMarks                map[string]string

	renderedScope uint64
	outline       ui.OutlineState[treeItem]
	selected      int
	revealFolder  string
	action        treeAction
}

func NewTreeState() *TreeState { return &TreeState{selected: -1} }

func (t *TreeState) CurrentWorktreeID() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.worktreeID
}

func (t *TreeState) ResetForWorktree(wtID, label, rootPath string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.worktreeID, t.label, t.path = wtID, label, rootPath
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
	t.revealFolder = folder
	for ; folder != "" && folder != "."; folder = path.Dir(folder) {
		t.outline.Open.Add(treeItem{path: folder, kind: folderItem})
	}
	return true
}

func (t *TreeState) syncOutline(scope uint64) {
	if t.renderedScope != scope {
		t.outline = ui.OutlineState[treeItem]{}
		t.selected = -1
		t.action = treeAction{}
		t.revealFolder = ""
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

// LoadDirectory loads one directory on the caller's goroutine. Reload supersedes any
// older request for that directory; switching worktrees invalidates all requests.
func (t *TreeState) LoadDirectory(wtID, dirPath string, reload bool, read func() ([]orcarpc.DirEntry, error), repaint func()) {
	if dirPath == "." {
		dirPath = ""
	}
	t.mu.Lock()
	dir := t.dirs[dirPath]
	if wtID == "" || wtID != t.worktreeID || (dir.loading && !reload) {
		t.mu.Unlock()
		return
	}
	t.nextRequest++
	scope, request := t.scope, t.nextRequest
	dir.request, dir.loading, dir.err = request, true, ""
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
	if t.scope != scope || t.dirs[dirPath].request != request {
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
