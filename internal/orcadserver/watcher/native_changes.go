//go:build !windows

package watcher

import (
	"os"
	"sync"
	"time"
)

const (
	changeCoalesceWindow = 50 * time.Millisecond
	maxPendingChanges    = 4096
	maxReportedCreates   = 4096
)

// changeFlags is what the system said about a path. It is a hint: changes
// merge while they wait, so what is on disk decides what gets reported.
type changeFlags uint8

const (
	changeCreated  changeFlags = 1 << iota
	changeMoved                // moved to or from this path
	changeModified             // content or metadata
	changeIsDir
)

// changeQueue collects the paths a system watch reports until they are
// delivered as one batch. Reporting never blocks, so it may be done from a
// system callback.
type changeQueue struct {
	filter  compiledFilter
	started time.Time
	limit   int
	wake    chan struct{}

	mu       sync.Mutex
	paths    map[string]changeFlags
	overflow bool
	lost     bool

	// reported holds paths delivered as created. Only deliver uses it.
	reported map[string]struct{}
}

func newChangeQueue(cf compiledFilter) *changeQueue {
	limit := maxPendingChanges
	if cf.maxBatch > 0 {
		limit = min(limit, cf.maxBatch)
	}
	return &changeQueue{
		filter: cf, started: time.Now(), limit: limit, wake: make(chan struct{}, 1),
		paths: make(map[string]changeFlags), reported: make(map[string]struct{}),
	}
}

func (q *changeQueue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// add reports a change to path, which must be spelled below the filter's root.
func (q *changeQueue) add(path string, flags changeFlags) {
	if !q.filter.allowEvent(q.filter.relSlash(path)) {
		return
	}
	q.mu.Lock()
	if !q.overflow {
		q.paths[path] |= flags
		if len(q.paths) > q.limit {
			q.overflow = true
			clear(q.paths)
		}
	}
	q.mu.Unlock()
	q.signal()
}

// rescan reports that changes were missed, so a reader must look at everything.
func (q *changeQueue) rescan() {
	q.mu.Lock()
	q.overflow = true
	clear(q.paths)
	q.mu.Unlock()
	q.signal()
}

// fail reports that the system watch no longer covers the tree.
func (q *changeQueue) fail() {
	q.mu.Lock()
	q.lost = true
	q.mu.Unlock()
	q.signal()
}

// deliver sends batches to sub until it closes. It returns true when the
// system watch failed first and the tree must be watched another way.
func (q *changeQueue) deliver(sub *Subscription) (lost bool) {
	timer := time.NewTimer(changeCoalesceWindow)
	defer timer.Stop()
	for {
		select {
		case <-sub.done:
			return false
		case <-q.wake:
		}
		timer.Reset(changeCoalesceWindow)
		select {
		case <-sub.done:
			return false
		case <-timer.C:
		}
		q.mu.Lock()
		paths, overflow, lost := q.paths, q.overflow, q.lost
		q.paths, q.overflow = make(map[string]changeFlags), false
		q.mu.Unlock()
		if lost {
			return true
		}
		if overflow {
			deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
			continue
		}
		if batch := q.filter.finalizeBatch(q.classify(paths)); len(batch) > 0 {
			deliverNativeBatch(sub, batch)
		}
	}
}

func (q *changeQueue) classify(paths map[string]changeFlags) []Event {
	events := make([]Event, 0, len(paths))
	for path, flags := range paths {
		event := Event{Path: path}
		isDir := flags&changeIsDir != 0
		info, err := os.Lstat(path)
		switch {
		case err != nil:
			event.Kind = EventDelete
			delete(q.reported, path)
		case flags&(changeCreated|changeMoved) != 0 && q.isNew(path, flags, info):
			event.Kind = EventCreate
			isDir = info.IsDir()
		case info.IsDir():
			// A directory's own time changes with its entries, which are
			// reported themselves.
			continue
		default:
			event.Kind = EventUpdate
			isDir = false
		}
		if q.filter.dirMeta {
			event.IsDirectory = &isDir
		}
		events = append(events, event)
	}
	return events
}

// isNew tells a creation from a later write to a file the system still calls
// created, as FSEvents does for some time after the fact. What was moved here
// can be older than the watch, and a moved directory brings other entries.
func (q *changeQueue) isNew(path string, flags changeFlags, info os.FileInfo) bool {
	moved := flags&changeMoved != 0
	if !createdIsSticky || moved && info.IsDir() {
		return true
	}
	if _, ok := q.reported[path]; ok || !moved && bornBefore(info, q.started) {
		return false
	}
	if len(q.reported) >= maxReportedCreates {
		clear(q.reported)
	}
	q.reported[path] = struct{}{}
	return true
}
