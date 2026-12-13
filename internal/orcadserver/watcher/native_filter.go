package watcher

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// NativeWatcherSentinel selects the in-process pure-Go file watcher explicitly.
const NativeWatcherSentinel = "native"

// ErrFilesystemRoot indicates that a watch would cover an entire filesystem.
var ErrFilesystemRoot = errors.New("refusing recursive watch on filesystem root")

func validateWatchRoot(path string) error {
	abs := filepath.Clean(path)
	if !filepath.IsAbs(abs) {
		var err error
		abs, err = filepath.Abs(abs)
		if err != nil {
			return err
		}
	}
	if isFilesystemRoot(abs) {
		return fmt.Errorf("%w: %s", ErrFilesystemRoot, abs)
	}
	// Use the original path so symlinks are resolved before any ".." after them.
	// This catches aliases such as a directory symlink or junction to a drive root.
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != abs {
		if !filepath.IsAbs(resolved) {
			resolved, err = filepath.Abs(resolved)
		}
		if err == nil && isFilesystemRoot(resolved) {
			return fmt.Errorf("%w: %s", ErrFilesystemRoot, resolved)
		}
	}
	return nil
}

func isFilesystemRoot(abs string) bool {
	rest := abs[len(filepath.VolumeName(abs)):]
	// UNC share roots can have no trailing separator.
	return rest == "" || rest == string(filepath.Separator)
}

type compiledFilter struct {
	root        string
	ignoreNames map[string]struct{}
	ignorePaths []string
	ignoreGlobs []string
	includeMode bool
	includeSet  []string
	dirMeta     bool
	maxBatch    int
}

func compileFilter(root string, f Filter) compiledFilter {
	cf := compiledFilter{
		root:        filepath.Clean(root),
		ignoreNames: make(map[string]struct{}, len(f.Ignore)),
		ignorePaths: make([]string, 0, len(f.IgnorePaths)),
		ignoreGlobs: append([]string(nil), f.IgnoreGlobs...),
		includeMode: f.Mode == "include" || f.Mode == "shallow",
		includeSet:  make([]string, 0, len(f.Include)),
		dirMeta:     f.IncludeDirectoryMetadata,
		maxBatch:    f.MaxEventsPerBatch,
	}
	for _, name := range f.Ignore {
		name = strings.Trim(filepath.ToSlash(name), "/")
		if name != "" {
			cf.ignoreNames[name] = struct{}{}
		}
	}
	for _, p := range f.IgnorePaths {
		p = strings.Trim(filepath.ToSlash(p), "/")
		if p != "" {
			cf.ignorePaths = append(cf.ignorePaths, p)
		}
	}
	for _, inc := range f.Include {
		inc = strings.Trim(filepath.ToSlash(inc), "/")
		if inc != "" {
			cf.includeSet = append(cf.includeSet, inc)
		}
	}
	return cf
}

func (cf compiledFilter) relSlash(absPath string) string {
	rel, err := filepath.Rel(cf.root, absPath)
	if err != nil || rel == "." {
		return ""
	}
	return filepath.ToSlash(rel)
}

func (cf compiledFilter) ignored(rel string) bool {
	if rel == "" {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, seg := range parts {
		if _, ok := cf.ignoreNames[seg]; ok {
			return true
		}
	}
	for _, p := range cf.ignorePaths {
		if rel == p || strings.HasPrefix(rel, p+"/") {
			return true
		}
	}
	base := parts[len(parts)-1]
	for _, g := range cf.ignoreGlobs {
		if ok, _ := path.Match(g, rel); ok {
			return true
		}
		if ok, _ := path.Match(g, base); ok {
			return true
		}
	}
	return false
}

func (cf compiledFilter) allowEvent(rel string) bool {
	if rel == "" || cf.ignored(rel) {
		return false
	}
	if !cf.includeMode || len(cf.includeSet) == 0 {
		return true
	}
	for _, inc := range cf.includeSet {
		if rel == inc || strings.HasPrefix(rel, inc+"/") {
			return true
		}
	}
	return false
}

func (cf compiledFilter) finalizeBatch(events []Event) []Event {
	if len(events) == 0 {
		return nil
	}
	if cf.maxBatch > 0 && len(events) > cf.maxBatch {
		return []Event{{Kind: EventOverflow, Path: cf.root}}
	}
	return events
}
