//go:build darwin

package watcher

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"
)

// macOS reports changes through FSEvents: one stream covers a whole tree, so
// an idle watch costs nothing however large the tree is.

const (
	treeBackend = "FSEvents"
	// createdIsSticky: FSEvents repeats the created flag on later writes.
	createdIsSticky = true

	fseLatency = 0.05 // seconds

	fseCreateNoDefer    = 0x02
	fseCreateWatchRoot  = 0x04
	fseCreateFileEvents = 0x10

	fseMustScanSubDirs = 0x00000001
	fseUserDropped     = 0x00000002
	fseKernelDropped   = 0x00000004
	fseEventIDsWrapped = 0x00000008
	fseHistoryDone     = 0x00000010
	fseRootChanged     = 0x00000020
	fseMount           = 0x00000040
	fseUnmount         = 0x00000080
	fseItemCreated     = 0x00000100
	fseItemRemoved     = 0x00000200
	fseItemInodeMeta   = 0x00000400
	fseItemRenamed     = 0x00000800
	fseItemModified    = 0x00001000
	fseItemIsDir       = 0x00020000

	fseMissedChanges = fseMustScanSubDirs | fseUserDropped | fseKernelDropped | fseEventIDsWrapped |
		fseRootChanged | fseMount | fseUnmount

	cfStringUTF8 = 0x08000100
)

var fse struct {
	once sync.Once
	err  error

	create         func(alloc, callback uintptr, context *fseContext, paths uintptr, since uint64, latency float64, flags uint32) uintptr
	setQueue       func(stream, queue uintptr)
	start          func(stream uintptr) uint8
	stop           func(stream uintptr)
	invalidate     func(stream uintptr)
	release        func(stream uintptr)
	cfString       func(alloc uintptr, s *byte, encoding uint32) uintptr
	cfArray        func(alloc uintptr, values *uintptr, n int, callbacks uintptr) uintptr
	cfRelease      func(ref uintptr)
	arrayCallbacks uintptr
	queueCreate    func(label *byte, attr uintptr) uintptr
	syncF          func(queue, context, work uintptr)
	realpath       func(path, resolved *byte) uintptr

	callback, flush uintptr // never freed; one of each serves every stream
	queue           uintptr // serial queue that all callbacks run on

	mu      sync.Mutex
	nextID  uintptr
	streams map[uintptr]*fseStream
}

// fseContext mirrors FSEventStreamContext; FSEvents copies it. info is a key
// into fse.streams, not a Go pointer.
type fseContext struct {
	_    uintptr // version, 0
	info uintptr
	_    [3]uintptr // retain, release and copyDescription callbacks
}

type fseStream struct {
	root     string // as the caller spells it
	diskRoot string // as FSEvents does
	filter   compiledFilter
	changes  *changeQueue
}

func loadFSEvents() error {
	fse.once.Do(func() {
		services, err := purego.Dlopen("/System/Library/Frameworks/CoreServices.framework/CoreServices", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			fse.err = err
			return
		}
		cf, err := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_GLOBAL|purego.RTLD_NOW)
		if err != nil {
			fse.err = err
			return
		}
		if fse.arrayCallbacks, fse.err = purego.Dlsym(cf, "kCFTypeArrayCallBacks"); fse.err != nil {
			return
		}
		purego.RegisterLibFunc(&fse.create, services, "FSEventStreamCreate")
		purego.RegisterLibFunc(&fse.setQueue, services, "FSEventStreamSetDispatchQueue")
		purego.RegisterLibFunc(&fse.start, services, "FSEventStreamStart")
		purego.RegisterLibFunc(&fse.stop, services, "FSEventStreamStop")
		purego.RegisterLibFunc(&fse.invalidate, services, "FSEventStreamInvalidate")
		purego.RegisterLibFunc(&fse.release, services, "FSEventStreamRelease")
		purego.RegisterLibFunc(&fse.cfString, cf, "CFStringCreateWithCString")
		purego.RegisterLibFunc(&fse.cfArray, cf, "CFArrayCreate")
		purego.RegisterLibFunc(&fse.cfRelease, cf, "CFRelease")
		purego.RegisterLibFunc(&fse.queueCreate, purego.RTLD_DEFAULT, "dispatch_queue_create")
		purego.RegisterLibFunc(&fse.syncF, purego.RTLD_DEFAULT, "dispatch_sync_f")
		// Intel's plain realpath is an older variant; Apple silicon has one.
		realpath := "realpath$DARWIN_EXTSN"
		if _, err := purego.Dlsym(purego.RTLD_DEFAULT, realpath); err != nil {
			realpath = "realpath"
		}
		purego.RegisterLibFunc(&fse.realpath, purego.RTLD_DEFAULT, realpath)

		label := []byte("io.gnas.gorca.watch\x00")
		if fse.queue = fse.queueCreate(&label[0], 0); fse.queue == 0 {
			fse.err = errors.New("could not create a dispatch queue")
			return
		}
		fse.streams = make(map[uintptr]*fseStream)
		fse.callback = purego.NewCallback(fseEvents)
		fse.flush = purego.NewCallback(func(uintptr) {})
	})
	return fse.err
}

// watchTree starts reporting changes below cf.root to changes. stop returns
// once no callback can touch changes any more.
func watchTree(cf compiledFilter, changes *changeQueue) (stop func(), err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(cf.root, &fs); err != nil {
		return nil, err
	}
	if fs.Flags&unix.MNT_LOCAL == 0 {
		return nil, errors.New("FSEvents does not see changes others make on a network volume")
	}
	if err := loadFSEvents(); err != nil {
		return nil, err
	}

	s := &fseStream{root: cf.root, diskRoot: diskPath(cf.root), filter: cf, changes: changes}
	path := append([]byte(s.diskRoot), 0)
	cfPath := fse.cfString(0, &path[0], cfStringUTF8)
	if cfPath == 0 {
		return nil, errors.New("watch path is not valid UTF-8")
	}
	defer fse.cfRelease(cfPath)
	paths := fse.cfArray(0, &cfPath, 1, fse.arrayCallbacks)
	if paths == 0 {
		return nil, errors.New("could not create the watch path list")
	}
	defer fse.cfRelease(paths)

	fse.mu.Lock()
	fse.nextID++
	id := fse.nextID
	fse.streams[id] = s
	fse.mu.Unlock()
	forget := func() {
		fse.mu.Lock()
		delete(fse.streams, id)
		fse.mu.Unlock()
	}

	context := fseContext{info: id}
	const sinceNow = ^uint64(0)
	stream := fse.create(0, fse.callback, &context, paths, sinceNow, fseLatency,
		fseCreateNoDefer|fseCreateWatchRoot|fseCreateFileEvents)
	runtime.KeepAlive(&context)
	if stream == 0 {
		forget()
		return nil, errors.New("could not create an FSEvents stream")
	}
	fse.setQueue(stream, fse.queue)
	started := fse.start(stream) != 0
	stop = func() {
		if started {
			fse.stop(stream)
		}
		fse.invalidate(stream)
		// The queue is serial, so this returns after any running callback.
		fse.syncF(fse.queue, 0, fse.flush)
		forget()
		fse.release(stream)
	}
	if !started {
		stop()
		return nil, errors.New("could not start an FSEvents stream")
	}
	return stop, nil
}

// diskPath spells path as it is on disk, without symlinks.
func diskPath(path string) string {
	in := append([]byte(path), 0)
	var out [unix.PathMax]byte
	if fse.realpath(&in[0], &out[0]) == 0 {
		return path
	}
	return unix.ByteSliceToString(out[:])
}

// fseEvents is the FSEventStreamCallback: paths is a C array of C strings and
// flags one of uint32.
func fseEvents(_, info, count, paths, flags, _ uintptr) {
	fse.mu.Lock()
	s := fse.streams[info]
	fse.mu.Unlock()
	if s == nil || count == 0 {
		return
	}
	eventPaths := unsafe.Slice((**byte)(cPointer(paths)), count)
	eventFlags := unsafe.Slice((*uint32)(cPointer(flags)), count)
	for i, path := range eventPaths {
		s.event(unix.BytePtrToString(path), eventFlags[i])
	}
}

// cPointer is the pointer at a C address, which Go's collector does not manage.
func cPointer(address uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&address))
}

func (s *fseStream) event(path string, flags uint32) {
	if flags&fseHistoryDone != 0 {
		return
	}
	rel, ok := strings.CutPrefix(path, s.diskRoot)
	if !ok || rel != "" && rel[0] != '/' {
		if flags&fseMissedChanges != 0 {
			s.changes.rescan()
		}
		return
	}
	rel = strings.Trim(rel, "/")
	if flags&fseMissedChanges != 0 {
		if s.filter.shouldDescend(rel) {
			s.changes.rescan()
		}
		return
	}
	var change changeFlags
	if flags&fseItemCreated != 0 {
		change |= changeCreated
	}
	if flags&fseItemRenamed != 0 {
		change |= changeMoved
	}
	if flags&(fseItemModified|fseItemInodeMeta|fseItemRemoved) != 0 {
		change |= changeModified
	}
	if change == 0 || rel == "" {
		return
	}
	if flags&fseItemIsDir != 0 {
		change |= changeIsDir
		// Entries of a directory that was moved are not reported. Only the
		// parent of an included path matters without being reported itself.
		if flags&fseItemRenamed != 0 && !s.filter.allowEvent(rel) && s.filter.shouldDescend(rel) {
			s.changes.rescan()
			return
		}
	}
	s.changes.add(s.root+"/"+rel, change)
}

// respelled reports whether path only exists under a name that differs in
// case, as the old name does after such a rename on most volumes.
func respelled(path string, info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return false // diskPath would resolve it
	}
	name, onDisk := filepath.Base(path), filepath.Base(diskPath(path))
	return name != onDisk && strings.EqualFold(name, onDisk)
}
