package sidebar

import (
	"path/filepath"
	"slices"
	"sync"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/egoist/mygo/ui"
)

// pathIndex knows where the catalog's paths lead once their symlinks are
// followed, so that views compare paths without touching the disk. Paths are
// followed on one goroutine at a time: a mount that hangs holds one, not one
// for each change of the catalog.
type pathIndex struct {
	// follow replaces filepath.EvalSymlinks in tests.
	follow func(string) (string, error)

	mu      sync.Mutex
	real    map[string]string // path → its normalized target, "" when it has none
	busy    bool
	waiting [][]string
}

// lexicalSame reports whether two paths are spelled alike under Orca's rules.
func lexicalSame(a, b string) bool {
	if a == b {
		return true
	}
	na := workspace.NormalizePathForComparison(a)
	return na != "" && na == workspace.NormalizePathForComparison(b)
}

// same is workspace.PathsEqual from memory: a path not followed yet equals
// only its own spellings.
func (x *pathIndex) same(a, b string) bool {
	if lexicalSame(a, b) {
		return true
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	target := x.real[a]
	return target != "" && target == x.real[b]
}

// samePath compares two paths of a machine from memory. The paths of another
// machine mean nothing on this disk, so those compare as they are spelled.
func (s *State) samePath(machineID string) func(a, b string) bool {
	if machineID != "" {
		return lexicalSame
	}
	return s.paths.same
}

// samePathNow is samePath asking the disk, for an action about to run.
func (s *State) samePathNow(machineID string) func(a, b string) bool {
	if machineID != "" {
		return lexicalSame
	}
	return workspace.PathsEqual
}

// followPaths follows paths off the UI thread and touches s.Rev if what is
// known of them changed. Call it on the UI thread.
func (s *State) followPaths(paths []string) {
	if len(paths) == 0 {
		return
	}
	x := &s.paths
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.busy {
		if !slices.ContainsFunc(x.waiting, func(w []string) bool { return slices.Equal(w, paths) }) {
			x.waiting = append(x.waiting, paths)
		}
		return
	}
	x.busy = true
	follow := x.follow
	if follow == nil {
		follow = filepath.EvalSymlinks
	}
	c := ui.Current()
	go func() {
		for paths := paths; paths != nil; {
			found := make(map[string]string, len(paths))
			for _, path := range paths {
				if target, err := follow(path); err == nil {
					found[path] = workspace.NormalizePathForComparison(target)
				} else {
					found[path] = ""
				}
			}
			x.mu.Lock()
			changed := false
			if x.real == nil {
				x.real = make(map[string]string, len(found))
			}
			for path, target := range found {
				changed = changed || x.real[path] != target
				x.real[path] = target
			}
			paths = nil
			if len(x.waiting) > 0 {
				paths, x.waiting = x.waiting[0], x.waiting[1:]
			}
			x.busy = paths != nil
			x.mu.Unlock()
			if changed {
				c.Post(s.Rev.Touch)
			}
		}
	}()
}

// linkablePaths lists the paths of this computer whose spelling alone does
// not tell whether a Space sits in its project's own folder, sorted.
func linkablePaths(machines []MachineCatalog) []string {
	var out []string
	for _, m := range machines {
		if m.ID != "" {
			continue
		}
		roots := make(map[string]string, len(m.Projects))
		for _, project := range m.Projects {
			roots[project.ID] = project.Path
		}
		for _, wt := range m.Spaces {
			root := roots[wt.RepoID]
			if wt.IsMain || root == wt.Path || !filepath.IsAbs(root) || !filepath.IsAbs(wt.Path) {
				continue
			}
			out = append(out, root, wt.Path)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
