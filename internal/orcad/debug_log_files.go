package orcad

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"
)

// Log files kept in an Orcad profile. The developer MCP server reads them, so
// both the daemon and the desktop write theirs next to each other.
const (
	OrcadLogFile   = "orcad-go.log"
	DesktopLogFile = "gorca-desktop.log"
	// DefaultDebugLogMaxBytes bounds one log file before it rolls over to `<name>.1`.
	DefaultDebugLogMaxBytes = 16 << 20
)

// RotatingLog appends to one owner-only file and moves it to `<path>.1` once
// it would grow past max bytes, so a long-running process cannot fill the disk.
type RotatingLog struct {
	mu     sync.Mutex
	path   string
	max    int64
	f      *os.File
	size   int64
	closed bool
	// crashes sends the runtime's crash reports, which bypass os.Stderr, to the open file.
	crashes bool
}

// OpenRotatingLog opens path for appending, creating it owner-only.
func OpenRotatingLog(path string, max int64) (*RotatingLog, error) {
	if max <= 0 {
		max = DefaultDebugLogMaxBytes
	}
	l := &RotatingLog{path: path, max: max}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *RotatingLog) open() error {
	if err := EnsurePrivateDir(filepath.Dir(l.path)); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = restrictPathOwnerOnly(l.path, false)
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	if l.crashes {
		_ = debug.SetCrashOutput(f, debug.CrashOptions{})
	}
	return nil
}

// captureCrashes also appends this process's crash reports to the log, in the
// current file after each rollover. One log of a process can do so.
func (l *RotatingLog) captureCrashes() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.crashes = true
	if l.f != nil {
		_ = debug.SetCrashOutput(l.f, debug.CrashOptions{})
	}
}

// releaseCrashes drops the runtime's own handle on the file.
func (l *RotatingLog) releaseCrashes() {
	if l.crashes {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	}
}

func (l *RotatingLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		// A failed reopen (after rotation) is retried rather than kept closed.
		if l.closed || l.open() != nil {
			return 0, os.ErrClosed
		}
	}
	if l.size > 0 && l.size+int64(len(p)) > l.max {
		_ = l.f.Close()
		l.f = nil
		l.releaseCrashes() // Windows does not rename a file still open
		_ = os.Rename(l.path, l.path+".1")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// Close closes the underlying file.
func (l *RotatingLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	l.releaseCrashes()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}

type teeIgnoringErrors []io.Writer

func (t teeIgnoringErrors) Write(p []byte) (int, error) {
	for _, w := range t {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

// TeeStderrToLog keeps writing this process's stderr where it went before and
// also appends it to path. `ns dev` runs Orcad in a terminal, so without this
// its diagnostics would never reach the profile's log. The standard logger is
// pointed at the new stderr too. It returns a function that stops the copy.
func TeeStderrToLog(path string) (func(), error) {
	file, err := OpenRotatingLog(path, DefaultDebugLogMaxBytes)
	if err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	orig := os.Stderr
	os.Stderr = w
	log.SetOutput(w)
	file.captureCrashes()
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Each destination is written on its own and its errors ignored: if
		// this copy stopped, the pipe would fill and every stderr write in
		// Orcad would block.
		_, _ = io.Copy(teeIgnoringErrors{orig, file}, r)
	}()
	return func() {
		os.Stderr = orig
		log.SetOutput(orig)
		_ = w.Close()
		<-done
		_ = r.Close()
		_ = file.Close()
	}, nil
}

// ProfileLog appends to a log in an Orcad profile once Orcad has created that
// profile. The desktop starts before Orcad and must not create the folder
// itself (Orcad refuses an unmarked existing folder), so lines written before
// then are held in memory, up to a bound, and flushed when the file opens.
type ProfileLog struct {
	mu        sync.Mutex
	profile   string
	name      string
	file      *RotatingLog
	pending   []byte
	lastProbe time.Time
	crashes   bool
}

const profileLogPendingMax = 256 << 10

// NewProfileLog returns a writer for `<profile>/<name>`.
func NewProfileLog(profile, name string) *ProfileLog {
	return &ProfileLog{profile: profile, name: name}
}

// CaptureCrashes also appends this process's crash reports to the log: at once
// when the profile exists, otherwise from the write that opens the file.
func (l *ProfileLog) CaptureCrashes() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.crashes = true
	if l.file != nil {
		l.file.captureCrashes()
		return
	}
	l.open()
}

// open opens the file if Orcad has created the profile.
func (l *ProfileLog) open() {
	marker, err := os.Lstat(filepath.Join(l.profile, ".gorca-go-orcad"))
	if err != nil || !marker.Mode().IsRegular() {
		return
	}
	f, err := OpenRotatingLog(filepath.Join(l.profile, l.name), DefaultDebugLogMaxBytes)
	if err != nil {
		return
	}
	l.file = f
	if l.crashes {
		f.captureCrashes()
	}
	if len(l.pending) > 0 {
		_, _ = f.Write(l.pending)
		l.pending = nil
	}
}

func (l *ProfileLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil && time.Since(l.lastProbe) >= time.Second {
		l.lastProbe = time.Now()
		l.open()
	}
	if l.file != nil {
		return l.file.Write(p)
	}
	l.pending = append(l.pending, p...)
	if over := len(l.pending) - profileLogPendingMax; over > 0 {
		l.pending = append(l.pending[:0], l.pending[over:]...)
	}
	return len(p), nil
}

// Close closes the log file if it was opened.
func (l *ProfileLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	return l.file.Close()
}
