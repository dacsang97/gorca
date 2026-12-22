//go:build !windows

package ptyhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/sys/unix"
)

type nativePTYSession struct {
	id      uint32
	cmd     *exec.Cmd
	ptmx    *os.File
	ttyName string
	pid     uint32

	mu       sync.Mutex
	disposed bool
	exited   bool
}

// SupportsKittyGraphics reports true on Unix PTYs, which pass APC sequences through verbatim.
func SupportsKittyGraphics() bool { return true }

func (b *NativePTYBackend) Spawn(_ context.Context, req BridgeSpawnRequest) (BridgeSpawnResponse, error) {
	if req.File == "" {
		return BridgeSpawnResponse{}, errors.New("pty: missing executable")
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return BridgeSpawnResponse{}, errors.New("pty: backend is closed")
	}
	if _, exists := b.sessions[req.PtyID]; exists {
		b.mu.Unlock()
		return BridgeSpawnResponse{}, fmt.Errorf("pty: id %d already exists", req.PtyID)
	}
	b.mu.Unlock()

	cmd := exec.Command(req.File, req.Args...)
	if req.CWD != "" {
		cmd.Dir = req.CWD
	}
	if len(req.Env) > 0 {
		env := make([]string, 0, len(req.Env))
		for _, kv := range req.Env {
			env = append(env, kv[0]+"="+kv[1])
		}
		cmd.Env = env
	}

	cols := req.Cols
	if cols == 0 {
		cols = 80
	}
	rows := req.Rows
	if rows == 0 {
		rows = 24
	}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{
		Rows: rows,
		Cols: cols,
	})
	if err != nil {
		return BridgeSpawnResponse{}, fmt.Errorf("pty: start %s: %w", req.File, err)
	}

	pid := uint32(cmd.Process.Pid)
	ttyName := ptmx.Name()
	sess := &nativePTYSession{
		id:      req.PtyID,
		cmd:     cmd,
		ptmx:    ptmx,
		ttyName: ttyName,
		pid:     pid,
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = ptmx.Close()
		_ = syscall.Kill(-int(pid), syscall.SIGKILL)
		_ = cmd.Wait()
		return BridgeSpawnResponse{}, errors.New("pty: backend is closed")
	}
	b.sessions[req.PtyID] = sess
	b.mu.Unlock()

	go b.pumpSession(sess)

	resp := BridgeSpawnResponse{
		PtyID: req.PtyID,
		PID:   pid,
	}
	if ttyName != "" {
		resp.PtsName = &ttyName
	}
	if startMS, ok := orcad.ProcessStartTimeMS(int(pid)); ok && startMS > 0 {
		v := uint64(startMS)
		resp.PIDStartIdentity = &v
	}
	return resp, nil
}

func (b *NativePTYBackend) pumpSession(sess *nativePTYSession) {
	buf := make([]byte, 32*1024)
	for {
		n, err := sess.ptmx.Read(buf)
		if n > 0 && b.onData != nil {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			var fgPgid int32
			if pgid, pErr := unix.IoctlGetInt(int(sess.ptmx.Fd()), unix.TIOCGPGRP); pErr == nil && pgid > 0 {
				fgPgid = int32(pgid)
			}
			b.onData(sess.id, fgPgid, chunk)
		}
		if err != nil {
			// On Linux/macOS, EOF or EIO is normal when the slave side closes.
			break
		}
	}

	waitErr := sess.cmd.Wait()
	_ = sess.ptmx.Close()

	var exitCode uint32
	var sigPtr *uint32
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok {
				if ws.Signaled() {
					sig := uint32(ws.Signal())
					sigPtr = &sig
					exitCode = 128 + sig
				} else {
					exitCode = uint32(ws.ExitStatus())
				}
			} else {
				exitCode = uint32(exitErr.ExitCode())
			}
		}
	}

	sess.mu.Lock()
	sess.exited = true
	sess.mu.Unlock()

	b.mu.Lock()
	if b.sessions[sess.id] == sess {
		delete(b.sessions, sess.id)
	}
	b.mu.Unlock()

	// Dispose requests termination. Only Wait proves it, and fenced closes
	// retain the worker record until they receive this event.
	if b.onEvent != nil {
		b.onEvent(BridgeEvent{
			Event:    "exit",
			PtyID:    sess.id,
			ExitCode: exitCode,
			Signal:   sigPtr,
		})
	}
}

func (b *NativePTYBackend) Write(ptyID uint32, data []byte) error {
	return b.WriteFenced(ptyID, 0, data)
}

func (b *NativePTYBackend) WriteFenced(ptyID uint32, expectedFgPgid int32, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	sess := b.session(ptyID)
	if sess == nil {
		return fmt.Errorf("pty: session %d not found", ptyID)
	}
	if expectedFgPgid > 0 {
		actual, err := unix.IoctlGetInt(int(sess.ptmx.Fd()), unix.TIOCGPGRP)
		if err != nil || int32(actual) != expectedFgPgid {
			return nil
		}
	}
	for len(data) > 0 {
		n, err := sess.ptmx.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (b *NativePTYBackend) Resize(_ context.Context, ptyID uint32, cols, rows uint16) error {
	sess := b.session(ptyID)
	if sess == nil {
		return fmt.Errorf("pty: session %d not found", ptyID)
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	return pty.Setsize(sess.ptmx, &pty.Winsize{Rows: rows, Cols: cols})
}

func (b *NativePTYBackend) Clear(_ context.Context, ptyID uint32) error {
	sess := b.session(ptyID)
	if sess == nil {
		return fmt.Errorf("pty: session %d not found", ptyID)
	}
	return nil
}

func (b *NativePTYBackend) Inspect(_ context.Context, ptyID uint32) (BridgeInspectResponse, error) {
	sess := b.session(ptyID)
	if sess == nil {
		return BridgeInspectResponse{PtyID: ptyID, Alive: false}, nil
	}
	sess.mu.Lock()
	alive := !sess.exited && !sess.disposed
	pid := sess.pid
	tty := sess.ttyName
	fd := int(sess.ptmx.Fd())
	sess.mu.Unlock()

	resp := BridgeInspectResponse{
		PtyID: ptyID,
		PID:   &pid,
		Alive: alive,
	}
	if tty != "" {
		resp.TTY = &tty
	}
	if alive {
		if pgid, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err == nil && pgid > 0 {
			fg := int32(pgid)
			resp.FgPgid = &fg
			hasChildren := uint32(pgid) != pid
			resp.HasChildren = &hasChildren
		}
	}
	return resp, nil
}

func (b *NativePTYBackend) Dispose(_ context.Context, ptyID uint32) error {
	b.mu.Lock()
	sess := b.sessions[ptyID]
	delete(b.sessions, ptyID)
	b.mu.Unlock()
	if sess == nil {
		return nil
	}
	sess.mu.Lock()
	if sess.disposed || sess.exited {
		sess.mu.Unlock()
		return nil
	}
	sess.disposed = true
	pid := int(sess.pid)
	sess.mu.Unlock()

	_ = syscall.Kill(-pid, syscall.SIGHUP)
	// A blocking master read can delay Close until the slave exits.
	go func() {
		time.Sleep(150 * time.Millisecond)
		sess.mu.Lock()
		exited := sess.exited
		sess.mu.Unlock()
		if !exited {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}
	}()
	_ = sess.ptmx.Close()
	return nil
}
