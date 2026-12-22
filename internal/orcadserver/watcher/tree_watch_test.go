//go:build darwin || linux

package watcher

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

type watchProbe struct {
	t   *testing.T
	sub *Subscription
}

func watchForTest(t *testing.T, root string, filter Filter) watchProbe {
	t.Helper()
	shared := NewSharedSidecar(NativeWatcherSentinel)
	t.Cleanup(func() { _ = shared.Close() })
	sub, err := shared.Subscribe(t.Context(), root, filter)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Backend() != treeBackend {
		t.Fatalf("backend = %q, want %q", sub.Backend(), treeBackend)
	}
	return watchProbe{t, sub}
}

// until returns the events up to the first that matches.
func (w watchProbe) until(what string, match func(Event) bool) []Event {
	w.t.Helper()
	var seen []Event
	timeout := time.After(10 * time.Second)
	for {
		select {
		case batch, ok := <-w.sub.Batches():
			if !ok {
				w.t.Fatalf("watch closed before %s; saw %v", what, seen)
			}
			seen = append(seen, batch...)
			for _, event := range batch {
				if match(event) {
					return seen
				}
			}
		case <-timeout:
			w.t.Fatalf("no %s; saw %v", what, seen)
		}
	}
}

func (w watchProbe) wants(kind EventKind, path string) []Event {
	w.t.Helper()
	return w.until(fmt.Sprintf("%s of %s", kind, path), func(e Event) bool { return e.Kind == kind && e.Path == path })
}

// settle drops what is still on its way.
func (w watchProbe) settle() {
	for {
		select {
		case <-w.sub.Batches():
		case <-time.After(400 * time.Millisecond):
			return
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	must(t, os.WriteFile(path, []byte(text), 0o600))
}

func TestTreeWatchClassifiesChanges(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old")
	write(t, old, "1")
	w := watchForTest(t, root, Filter{IncludeDirectoryMetadata: true})
	w.settle()

	write(t, old, "22")
	w.until("write to a file from before the watch", func(e Event) bool { return e.Path == old && e.Kind != EventDelete })

	fresh := filepath.Join(root, "fresh")
	write(t, fresh, "1")
	w.wants(EventCreate, fresh)
	w.settle()
	write(t, fresh, "22")
	for _, event := range w.wants(EventUpdate, fresh) {
		if event.Kind == EventCreate {
			t.Errorf("a write to a known file was reported as %v", event)
		}
	}

	must(t, os.Remove(fresh))
	w.wants(EventDelete, fresh)
}

func TestTreeWatchFollowsRenames(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")
	must(t, os.MkdirAll(filepath.Join(outside, "deep"), 0o700))
	oldDir, newDir := filepath.Join(root, "a"), filepath.Join(root, "b")
	must(t, os.Mkdir(oldDir, 0o700))
	oldFile, newFile := filepath.Join(root, "f"), filepath.Join(root, "g")
	write(t, oldFile, "1")
	w := watchForTest(t, root, Filter{IncludeDirectoryMetadata: true})
	w.settle()

	must(t, os.Rename(oldFile, newFile))
	w.wants(EventCreate, newFile)
	w.settle()

	must(t, os.Rename(oldDir, newDir))
	var created, deleted bool
	w.until("both halves of a directory rename", func(e Event) bool {
		if e.Path == newDir && e.Kind == EventCreate {
			created = e.IsDirectory != nil && *e.IsDirectory
		}
		if e.Path == oldDir && e.Kind == EventDelete {
			deleted = e.IsDirectory != nil && *e.IsDirectory
		}
		return created && deleted
	})
	inside := filepath.Join(newDir, "inside")
	write(t, inside, "1")
	w.wants(EventCreate, inside)

	// The directory is older than the watch, and so is what it contains.
	moved := filepath.Join(root, "moved")
	must(t, os.Rename(outside, moved))
	w.wants(EventCreate, moved)
	inside = filepath.Join(moved, "deep", "inside")
	w.settle()
	write(t, inside, "1")
	w.wants(EventCreate, inside)
}

func TestTreeWatchReportsDirectoriesWithOldTimes(t *testing.T) {
	root := t.TempDir()
	w := watchForTest(t, root, Filter{})
	dir := filepath.Join(root, "copied")
	must(t, os.Mkdir(dir, 0o700))
	past := time.Now().Add(-24 * time.Hour)
	must(t, os.Chtimes(dir, past, past))
	w.wants(EventCreate, dir)
}

func TestTreeWatchReportsRecreatedEntries(t *testing.T) {
	root, trash := t.TempDir(), filepath.Join(t.TempDir(), "gone")
	dir := filepath.Join(root, "gen")
	sub, file := filepath.Join(dir, "sub"), filepath.Join(dir, "file")
	w := watchForTest(t, root, Filter{})
	must(t, os.Mkdir(dir, 0o700))
	w.wants(EventCreate, dir)
	must(t, os.Mkdir(sub, 0o700))
	w.wants(EventCreate, sub)
	write(t, file, "1")
	w.wants(EventCreate, file)

	must(t, os.Rename(dir, trash))
	w.wants(EventDelete, dir)
	must(t, os.Mkdir(dir, 0o700))
	w.wants(EventCreate, dir)
	must(t, os.Mkdir(sub, 0o700))
	w.wants(EventCreate, sub)
	write(t, file, "1")
	w.wants(EventCreate, file)
}

func TestTreeWatchReportsCaseOnlyRenames(t *testing.T) {
	root := t.TempDir()
	before, after := filepath.Join(root, "Name"), filepath.Join(root, "name")
	write(t, before, "1")
	w := watchForTest(t, root, Filter{})
	w.settle()
	must(t, os.Rename(before, after))
	var deleted, created bool
	w.until("both halves of a case-only rename", func(e Event) bool {
		deleted = deleted || e.Path == before && e.Kind == EventDelete
		created = created || e.Path == after && e.Kind == EventCreate
		return deleted && created
	})
}

func TestTreeWatchSpellsPathsLikeTheRoot(t *testing.T) {
	alias := filepath.Join(t.TempDir(), "alias")
	real := filepath.Join(t.TempDir(), "real")
	must(t, os.MkdirAll(filepath.Join(real, "sub"), 0o700))
	must(t, os.Symlink(real, alias))
	root := filepath.Join(alias, "sub")
	w := watchForTest(t, root, Filter{})
	path := filepath.Join(root, "tệp mới")
	write(t, path, "1")
	w.wants(EventCreate, path)
}

func TestTreeWatchReportsLostEvents(t *testing.T) {
	root := t.TempDir()
	cf := compileFilter(root, Filter{})
	q := newChangeQueue(cf)
	sub := &Subscription{path: root, batches: make(chan []Event, 4), done: make(chan struct{})}
	finished := make(chan bool)
	go func() { finished <- q.deliver(sub) }()

	q.add(filepath.Join(root, "dropped"), changeModified)
	q.rescan()
	if batch := <-sub.batches; len(batch) != 1 || batch[0].Kind != EventOverflow || batch[0].Path != root {
		t.Fatalf("lost events were reported as %v", batch)
	}
	q.fail()
	if !<-finished {
		t.Fatal("a failed system watch did not ask for another way to watch")
	}
}

func TestTreeWatchSurvivesRootReplacement(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	must(t, os.Mkdir(root, 0o700))
	write(t, filepath.Join(root, "file"), "1")
	w := watchForTest(t, root, Filter{})
	w.settle()
	must(t, os.RemoveAll(root))
	w.until("overflow after the root was deleted", func(e Event) bool { return e.Kind == EventOverflow })
	w.settle()

	must(t, os.Mkdir(root, 0o700))
	time.Sleep(1500 * time.Millisecond)
	w.settle()
	path := filepath.Join(root, "again")
	write(t, path, "1")
	w.wants(EventCreate, path)
}

func TestTreeWatchClosesDuringChanges(t *testing.T) {
	root := t.TempDir()
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				dir := filepath.Join(root, fmt.Sprint(i%50))
				_ = os.Mkdir(dir, 0o700)
				_ = os.WriteFile(filepath.Join(dir, "f"), nil, 0o600)
				_ = os.RemoveAll(dir)
			}
		}
	})
	defer writer.Wait()
	defer close(stop)

	var watches sync.WaitGroup
	for range 8 {
		watches.Go(func() {
			shared := NewSharedSidecar(NativeWatcherSentinel)
			defer shared.Close()
			for range 10 {
				sub, err := shared.Subscribe(t.Context(), root, Filter{})
				if err != nil {
					t.Error(err)
					return
				}
				<-sub.Batches()
				_ = sub.Close()
				timeout := time.After(10 * time.Second)
				for open := true; open; {
					select {
					case _, open = <-sub.Batches():
					case <-timeout:
						t.Error("watch did not close")
						return
					}
				}
			}
		})
	}
	watches.Wait()
}

func TestIdleTreeWatchUsesNoCPU(t *testing.T) {
	root := t.TempDir()
	for i := range 200 {
		dir := filepath.Join(root, fmt.Sprint(i))
		must(t, os.Mkdir(dir, 0o700))
		for j := range 50 {
			write(t, filepath.Join(dir, fmt.Sprint(j)), "")
		}
	}
	w := watchForTest(t, root, Filter{})
	w.settle()
	before := cpuTime(t)
	time.Sleep(2 * time.Second)
	// Scanning this tree even once a second takes several times as long.
	if used := cpuTime(t) - before; used > 20*time.Millisecond {
		t.Fatalf("watching an unchanged tree used %v of CPU in 2s", used)
	}
}

func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	must(t, syscall.Getrusage(syscall.RUSAGE_SELF, &usage))
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}
