//go:build !windows

package watcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	nativePollInterval = 120 * time.Millisecond
	nativeCrawlTimeout = time.Minute
	nativeReadDirBatch = 256
)

type entryMeta struct {
	modNano int64
	size    int64
	isDir   bool
}

func startNativeSubscription(ctx context.Context, sub *Subscription) error {
	info, err := os.Stat(sub.path)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}
	if !info.IsDir() {
		return &SidecarError{Op: "subscribe", Message: "watch path is not a directory"}
	}
	cf := compileFilter(sub.path, sub.filter)
	prev, err := snapshotTree(ctx, sub.done, cf)
	if err != nil {
		return fmt.Errorf("initialize watcher snapshot: %w", err)
	}

	go func() {
		defer close(sub.batches)
		defer sub.Close()
		ticker := time.NewTicker(nativePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sub.done:
				return
			case <-ticker.C:
				curr, err := snapshotTree(ctx, sub.done, cf)
				if err != nil {
					// A partial tree is not a baseline. Signal lost precision and stop
					// instead of reporting false deletes or repeatedly timing out.
					if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
						deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
					}
					return
				}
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

func snapshotTree(ctx context.Context, done <-chan struct{}, cf compiledFilter) (map[string]entryMeta, error) {
	ctx, cancel := context.WithTimeout(ctx, nativeCrawlTimeout)
	defer cancel()
	check := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return context.Canceled
		default:
			return nil
		}
	}

	if err := check(); err != nil {
		return nil, err
	}
	// Like WalkDir, don't follow a root that has been replaced by a symlink.
	if info, err := os.Lstat(cf.root); err != nil || !info.IsDir() {
		return nil, check()
	}

	out := make(map[string]entryMeta)
	dirs := []string{cf.root}
	crawlDir := func(dir string) error {
		file, err := os.Open(dir)
		if err != nil {
			return nil
		}
		defer file.Close()

		// WalkDir loads and sorts an entire directory before visiting its
		// entries. Read in chunks so large directories also honor the deadline.
		for {
			if err := check(); err != nil {
				return err
			}
			entries, readErr := file.ReadDir(nativeReadDirBatch)
			for _, d := range entries {
				if err := check(); err != nil {
					return err
				}
				p := filepath.Join(dir, d.Name())
				rel := cf.relSlash(p)
				isDir := d.IsDir()
				if isDir {
					if !cf.shouldDescend(rel) {
						continue
					}
					dirs = append(dirs, p)
				}
				if cf.allowEvent(rel) {
					if info, err := d.Info(); err == nil {
						out[p] = entryMeta{modNano: info.ModTime().UnixNano(), size: info.Size(), isDir: isDir}
					}
				}
			}
			if readErr != nil {
				return nil
			}
		}
	}
	for len(dirs) > 0 {
		if err := check(); err != nil {
			return nil, err
		}
		i := len(dirs) - 1
		dir := dirs[i]
		dirs[i] = ""
		dirs = dirs[:i]
		if err := crawlDir(dir); err != nil {
			return nil, err
		}
	}
	if err := check(); err != nil {
		return nil, err
	}
	return out, nil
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
