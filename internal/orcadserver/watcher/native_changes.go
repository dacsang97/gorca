//go:build !windows

package watcher

import (
	"maps"
	"os"
	"slices"
	"strings"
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
	filter compiledFilter
	limit  int
	wake   chan struct{}

	mu       sync.Mutex
	paths    map[string]changeFlags
	overflow bool
	lost     bool

	// reported holds files delivered as created. Only deliver uses it.
	reported map[string]struct{}
}

func newChangeQueue(cf compiledFilter) *changeQueue {
	limit := maxPendingChanges
	if cf.maxBatch > 0 {
		limit = min(limit, cf.maxBatch)
	}
	return &changeQueue{
		filter: cf, limit: limit, wake: make(chan struct{}, 1),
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
			clear(q.reported) // deletions may be among what was missed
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
	// Sorted, a directory comes before what is in it.
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		flags := paths[path]
		event := Event{Path: path}
		isDir := flags&changeIsDir != 0
		info, err := os.Lstat(path)
		switch {
		case err != nil || flags&changeMoved != 0 && respelled(path, info):
			event.Kind = EventDelete
			delete(q.reported, path)
			if isDir {
				q.forgetBelow(path)
			}
		case info.IsDir():
			// A directory's own time changes with its entries, which are
			// reported themselves.
			if flags&(changeCreated|changeMoved) == 0 {
				continue
			}
			event.Kind = EventCreate
			isDir = true
			q.forgetBelow(path)
		case flags&(changeCreated|changeMoved) != 0 && q.isNew(path):
			event.Kind = EventCreate
			isDir = false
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

// isNew tells the creation of a file from a later write to one the system
// still calls created, as FSEvents does for some time after the fact. Birth
// times cannot tell: tools that preserve times move them back.
func (q *changeQueue) isNew(path string) bool {
	if !createdIsSticky {
		return true
	}
	if _, ok := q.reported[path]; ok {
		return false
	}
	if len(q.reported) >= maxReportedCreates {
		clear(q.reported)
	}
	q.reported[path] = struct{}{}
	return true
}

// forgetBelow drops the files reported in dir, which are not reported as
// deleted when dir itself is moved away.
func (q *changeQueue) forgetBelow(dir string) {
	maps.DeleteFunc(q.reported, func(path string, _ struct{}) bool {
		return strings.HasPrefix(path, dir+"/")
	})
}
