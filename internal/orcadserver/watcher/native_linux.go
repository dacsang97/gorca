//go:build linux

package watcher

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	treeBackend     = "inotify"
	createdIsSticky = false

	// maxInotifyDirs bounds the kernel memory, about 1 KiB each, and the
	// share of the user's watch limit that one tree may take.
	maxInotifyDirs = 8192

	inotifyMask = unix.IN_CREATE | unix.IN_DELETE | unix.IN_MOVED_FROM | unix.IN_MOVED_TO |
		unix.IN_MODIFY | unix.IN_ATTRIB | unix.IN_DELETE_SELF | unix.IN_MOVE_SELF |
		unix.IN_ONLYDIR | unix.IN_DONT_FOLLOW | unix.IN_EXCL_UNLINK
)

func bornBefore(os.FileInfo, time.Time) bool { return false }

var errTooManyDirs = fmt.Errorf("more than %d directories", maxInotifyDirs)

// inotifyTree watches every directory that is not ignored, as inotify does
// not cover what is below one.
type inotifyTree struct {
	file    *os.File
	conn    syscall.RawConn // keeps the descriptor open while it is used
	filter  compiledFilter
	changes *changeQueue
	dirs    map[int32]string // by watch descriptor; only read uses it once started
}

func watchTree(cf compiledFilter, changes *changeQueue) (stop func(), err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(cf.root, &fs); err != nil {
		return nil, err
	}
	switch uint32(fs.Type) {
	case unix.NFS_SUPER_MAGIC, unix.SMB_SUPER_MAGIC, unix.SMB2_SUPER_MAGIC, unix.CIFS_SUPER_MAGIC, unix.V9FS_MAGIC, unix.FUSE_SUPER_MAGIC:
		return nil, errors.New("inotify does not see changes others make on a network file system")
	}
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		return nil, fmt.Errorf("inotify: %w", err)
	}
	file := os.NewFile(uintptr(fd), "inotify")
	conn, err := file.SyscallConn()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("inotify: %w", err)
	}
	t := &inotifyTree{file: file, conn: conn, filter: cf, changes: changes, dirs: make(map[int32]string)}
	if err := t.watch(cf.root, false); err != nil {
		_ = t.file.Close()
		return nil, fmt.Errorf("inotify: %w", err)
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t.read()
	}()
	return func() {
		_ = t.file.Close() // interrupts read
		<-finished
	}, nil
}

// watch adds dir and the directories below it. A directory that appears while
// the tree is watched can have entries from before it was, which are reported.
func (t *inotifyTree) watch(dir string, report bool) error {
	pending := []string{dir}
	for len(pending) > 0 {
		dir := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		var wd int
		var err error
		if closed := t.conn.Control(func(fd uintptr) { wd, err = unix.InotifyAddWatch(int(fd), dir, inotifyMask) }); closed != nil {
			return closed
		}
		if err != nil {
			if dir != t.filter.root && (errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.EACCES)) {
				continue // gone again, or not ours to read
			}
			return err
		}
		t.dirs[int32(wd)] = dir
		if len(t.dirs) > maxInotifyDirs {
			return errTooManyDirs
		}
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			if report {
				t.changes.add(path, changeCreated)
			}
			if entry.IsDir() && t.filter.shouldDescend(t.filter.relSlash(path)) {
				pending = append(pending, path)
			}
		}
	}
	return nil
}

// unwatch drops dir and what is below it after it moved away: its watches
// follow the directories, not the paths they were found at.
func (t *inotifyTree) unwatch(dir string) {
	for wd, path := range t.dirs {
		if path == dir || strings.HasPrefix(path, dir+"/") {
			_ = t.conn.Control(func(fd uintptr) { _, _ = unix.InotifyRmWatch(int(fd), uint32(wd)) })
			delete(t.dirs, wd)
		}
	}
}

func (t *inotifyTree) read() {
	buf := make([]byte, 64*1024)
	for {
		n, err := t.file.Read(buf)
		if err != nil {
			if !errors.Is(err, os.ErrClosed) {
				t.changes.fail()
			}
			return
		}
		for data := buf[:n]; len(data) >= unix.SizeofInotifyEvent; {
			wd := int32(binary.NativeEndian.Uint32(data))
			mask := binary.NativeEndian.Uint32(data[4:])
			end := unix.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(data[12:]))
			name := unix.ByteSliceToString(data[unix.SizeofInotifyEvent:end])
			data = data[end:]
			if !t.event(wd, mask, name) {
				t.changes.fail()
				return
			}
		}
	}
}

// event handles one event and reports whether the tree is still covered.
func (t *inotifyTree) event(wd int32, mask uint32, name string) bool {
	if mask&unix.IN_Q_OVERFLOW != 0 {
		// A new directory may be among what was lost. Watching one twice
		// returns the watch it has.
		t.changes.rescan()
		return t.watch(t.filter.root, false) == nil
	}
	dir, ok := t.dirs[wd]
	if !ok {
		return true
	}
	if mask&unix.IN_IGNORED != 0 {
		delete(t.dirs, wd)
		return dir != t.filter.root
	}
	if name == "" {
		// The directory itself; its parent reports it, except for the root.
		return dir != t.filter.root || mask&(unix.IN_DELETE_SELF|unix.IN_MOVE_SELF) == 0
	}
	path := filepath.Join(dir, name)
	var change changeFlags
	if mask&(unix.IN_CREATE|unix.IN_MOVED_TO) != 0 {
		change |= changeCreated
	} else {
		change |= changeModified
	}
	if mask&unix.IN_ISDIR == 0 {
		t.changes.add(path, change)
		return true
	}
	t.changes.add(path, change|changeIsDir)
	if mask&unix.IN_MOVED_FROM != 0 {
		t.unwatch(path)
	}
	if change&changeCreated != 0 && t.filter.shouldDescend(t.filter.relSlash(path)) {
		return t.watch(path, true) == nil
	}
	return true
}
