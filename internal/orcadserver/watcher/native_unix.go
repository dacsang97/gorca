//go:build !windows

package watcher

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const nativePollInterval = 120 * time.Millisecond

type entryMeta struct {
	modNano int64
	size    int64
	isDir   bool
}

func startNativeSubscription(sub *Subscription) error {
	info, err := os.Stat(sub.path)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}
	if !info.IsDir() {
		return &SidecarError{Op: "subscribe", Message: "watch path is not a directory"}
	}
	cf := compileFilter(sub.path, sub.filter)
	prev := snapshotTree(cf)

	go func() {
		defer close(sub.batches)
		ticker := time.NewTicker(nativePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sub.done:
				return
			case <-ticker.C:
				curr := snapshotTree(cf)
				batch := diffTrees(cf, prev, curr)
				prev = curr
				if len(batch) > 0 {
					deliverNativeBatch(sub, batch)
				}
			}
		}
	}()
	return nil
}

func (cf compiledFilter) shouldDescend(rel string) bool {
	if rel == "" {
		return true
	}
	if cf.ignored(rel) {
		return false
	}
	if !cf.includeMode || len(cf.includeSet) == 0 {
		return true
	}
	for _, inc := range cf.includeSet {
		if rel == inc || strings.HasPrefix(rel, inc+"/") || strings.HasPrefix(inc, rel+"/") {
			return true
		}
	}
	return false
}

func snapshotTree(cf compiledFilter) map[string]entryMeta {
	out := make(map[string]entryMeta)
	_ = filepath.WalkDir(cf.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel := cf.relSlash(p)
		if rel == "" {
			return nil
		}
		if d.IsDir() {
			if !cf.shouldDescend(rel) {
				return filepath.SkipDir
			}
			if cf.allowEvent(rel) {
				info, iErr := d.Info()
				if iErr == nil {
					out[p] = entryMeta{modNano: info.ModTime().UnixNano(), isDir: true}
				}
			}
			return nil
		}
		if !cf.allowEvent(rel) {
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return nil
		}
		out[p] = entryMeta{
			modNano: info.ModTime().UnixNano(),
			size:    info.Size(),
			isDir:   false,
		}
		return nil
	})
	return out
}

func diffTrees(cf compiledFilter, prev, curr map[string]entryMeta) []Event {
	var events []Event
	makeDirPtr := func(isDir bool) *bool {
		if !cf.dirMeta {
			return nil
		}
		v := isDir
		return &v
	}
	for p, cm := range curr {
		pm, ok := prev[p]
		if !ok {
			events = append(events, Event{Kind: EventCreate, Path: p, IsDirectory: makeDirPtr(cm.isDir)})
		} else if !cm.isDir && (cm.modNano != pm.modNano || cm.size != pm.size) {
			events = append(events, Event{Kind: EventUpdate, Path: p, IsDirectory: makeDirPtr(false)})
		}
	}
	for p, pm := range prev {
		if _, ok := curr[p]; !ok {
			events = append(events, Event{Kind: EventDelete, Path: p, IsDirectory: makeDirPtr(pm.isDir)})
		}
	}
	return cf.finalizeBatch(events)
}

func deliverNativeBatch(sub *Subscription, batch []Event) {
	if sub.closed.Load() {
		return
	}
	select {
	case sub.batches <- batch:
	case <-sub.done:
	default:
		select {
		case <-sub.batches:
		default:
		}
		select {
		case sub.batches <- []Event{{Kind: EventOverflow, Path: sub.path}}:
		case <-sub.done:
		default:
		}
	}
}
