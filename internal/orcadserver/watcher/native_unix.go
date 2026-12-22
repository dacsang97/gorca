//go:build !windows

package watcher

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	minPollInterval    = time.Second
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

	changes := newChangeQueue(cf)
	stop, err := watchTree(cf, changes)
	if err == nil {
		sub.backend = treeBackend
		go func() {
			defer close(sub.batches)
			defer sub.Close()
			lost := changes.deliver(sub)
			stop()
			if !lost {
				return
			}
			log.Printf("orcad: watching %s by scanning: %s stopped covering it", sub.path, treeBackend)
			deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
			if prev, _, err := timedSnapshot(ctx, sub.done, cf); err == nil {
				// What changed since the reload is already in prev.
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				pollTree(ctx, sub, cf, prev, minPollInterval)
			}
		}()
		return nil
	}

	sub.backend = "scan"
	log.Printf("orcad: watching %s by scanning: %v", sub.path, err)
	prev, pause, err := timedSnapshot(ctx, sub.done, cf)
	if err != nil {
		return fmt.Errorf("initialize watcher snapshot: %w", err)
	}
	go func() {
		defer close(sub.batches)
		defer sub.Close()
		pollTree(ctx, sub, cf, prev, pause)
	}()
	return nil
}

// timedSnapshot also returns how long to wait before the next scan. Reading a
// large tree takes seconds, so the wait grows with it and scanning stays under
// a tenth of one core.
func timedSnapshot(ctx context.Context, done <-chan struct{}, cf compiledFilter) (map[string]entryMeta, time.Duration, error) {
	start := time.Now()
	tree, err := snapshotTree(ctx, done, cf)
	return tree, max(minPollInterval, 10*time.Since(start)), err
}

// pollTree finds changes by scanning, for trees the system cannot report on.
func pollTree(ctx context.Context, sub *Subscription, cf compiledFilter, prev map[string]entryMeta, pause time.Duration) {
	timer := time.NewTimer(pause)
	defer timer.Stop()
	for {
		select {
		case <-sub.done:
			return
		case <-timer.C:
		}
		curr, pause, err := timedSnapshot(ctx, sub.done, cf)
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
		timer.Reset(pause)
	}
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
