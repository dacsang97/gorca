//go:build windows

package ptyhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/sys/windows"
)

const (
	procThreadAttributePseudoConsole = 0x00020016
	extendedStartupinfoPresent       = 0x00080000
)

var (
	kernel32                 = windows.NewLazySystemDLL("kernel32.dll")
	procCreatePseudoConsole  = kernel32.NewProc("CreatePseudoConsole")
	procResizePseudoConsole  = kernel32.NewProc("ResizePseudoConsole")
	procClosePseudoConsole   = kernel32.NewProc("ClosePseudoConsole")
	procInitProcThreadAttr   = kernel32.NewProc("InitializeProcThreadAttributeList")
	procUpdateProcThreadAttr = kernel32.NewProc("UpdateProcThreadAttribute")
	procDeleteProcThreadAttr = kernel32.NewProc("DeleteProcThreadAttributeList")
)

type startupInfoEx struct {
	StartupInfo   windows.StartupInfo
	AttributeList *byte
}

type winPTYSession struct {
	id      uint32
	hpc     windows.Handle
	inPipe  *os.File
	outPipe *os.File
	proc    windows.Handle
	job     windows.Handle
	pid     uint32

	mu       sync.Mutex
	disposed bool
	exited   bool
}

// NativePTYBackend manages Windows ConPTY sessions directly in-process (CGO_ENABLED=0).
type NativePTYBackend struct {
	onData  func(ptyID uint32, fgPgid int32, data []byte)
	onEvent func(evt BridgeEvent)

	mu       sync.Mutex
	sessions map[uint32]*winPTYSession
	closed   bool
	done     chan struct{}
}

// NewNativePTYBackend constructs an in-process Windows ConPTY backend.
func NewNativePTYBackend(onData func(ptyID uint32, fgPgid int32, data []byte), onEvent func(evt BridgeEvent)) *NativePTYBackend {
	return &NativePTYBackend{
		onData:   onData,
		onEvent:  onEvent,
		sessions: make(map[uint32]*winPTYSession),
		done:     make(chan struct{}),
	}
}

func (b *NativePTYBackend) Done() <-chan struct{} { return b.done }

func packCoord(cols, rows uint16) uintptr {
	return uintptr(uint32(cols) | (uint32(rows) << 16))
}

func buildWinCmdLine(file string, args []string) string {
	parts := make([]string, 0, 1+len(args))
	parts = append(parts, syscall.EscapeArg(file))
	for _, a := range args {
		parts = append(parts, syscall.EscapeArg(a))
	}
	return strings.Join(parts, " ")
}

func buildWinEnvBlock(env [][2]string) ([]uint16, error) {
	if len(env) == 0 {
		return nil, nil
	}
	var out []uint16
	for _, kv := range env {
		s, err := windows.UTF16FromString(kv[0] + "=" + kv[1])
		if err != nil {
			return nil, err
		}
		out = append(out, s...)
	}
	out = append(out, 0)
	return out, nil
}

func (b *NativePTYBackend) Spawn(_ context.Context, req BridgeSpawnRequest) (BridgeSpawnResponse, error) {
	if req.File == "" {
		return BridgeSpawnResponse{}, errors.New("conpty: missing executable")
	}
	if err := procCreatePseudoConsole.Find(); err != nil {
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: CreatePseudoConsole unavailable: %w", err)
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return BridgeSpawnResponse{}, errors.New("conpty: backend is closed")
	}
	if _, exists := b.sessions[req.PtyID]; exists {
		b.mu.Unlock()
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: id %d already exists", req.PtyID)
	}
	b.mu.Unlock()

	cols, rows := req.Cols, req.Rows
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}

	var ptyInRead, ptyInWrite, ptyOutRead, ptyOutWrite windows.Handle
	if err := windows.CreatePipe(&ptyInRead, &ptyInWrite, nil, 0); err != nil {
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: create input pipe: %w", err)
	}
	if err := windows.CreatePipe(&ptyOutRead, &ptyOutWrite, nil, 0); err != nil {
		_ = windows.CloseHandle(ptyInRead)
		_ = windows.CloseHandle(ptyInWrite)
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: create output pipe: %w", err)
	}

	var hpc windows.Handle
	r1, _, _ := procCreatePseudoConsole.Call(
		packCoord(cols, rows),
		uintptr(ptyInRead),
		uintptr(ptyOutWrite),
		0,
		uintptr(unsafe.Pointer(&hpc)),
	)
	_ = windows.CloseHandle(ptyInRead)
	_ = windows.CloseHandle(ptyOutWrite)
	if r1 != 0 {
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: CreatePseudoConsole failed (HRESULT 0x%x)", uint32(r1))
	}

	var attrSize uintptr
	_, _, _ = procInitProcThreadAttr.Call(0, 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	attrBuf := make([]byte, attrSize)
	rInit, _, initErr := procInitProcThreadAttr.Call(uintptr(unsafe.Pointer(&attrBuf[0])), 1, 0, uintptr(unsafe.Pointer(&attrSize)))
	if rInit == 0 {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: init attr list: %w", initErr)
	}
	defer procDeleteProcThreadAttr.Call(uintptr(unsafe.Pointer(&attrBuf[0])))

	rUpd, _, updErr := procUpdateProcThreadAttr.Call(
		uintptr(unsafe.Pointer(&attrBuf[0])),
		0,
		procThreadAttributePseudoConsole,
		uintptr(hpc),
		unsafe.Sizeof(hpc),
		0,
		0,
	)
	if rUpd == 0 {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: update attr list: %w", updErr)
	}

	si := startupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:    uint32(unsafe.Sizeof(startupInfoEx{})),
			Flags: windows.STARTF_USESTDHANDLES,
		},
		AttributeList: &attrBuf[0],
	}
	cmdLinePtr, err := windows.UTF16PtrFromString(buildWinCmdLine(req.File, req.Args))
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return BridgeSpawnResponse{}, err
	}
	var cwdPtr *uint16
	if req.CWD != "" {
		cwdPtr, err = windows.UTF16PtrFromString(req.CWD)
		if err != nil {
			_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
			_ = windows.CloseHandle(ptyInWrite)
			_ = windows.CloseHandle(ptyOutRead)
			return BridgeSpawnResponse{}, err
		}
	}
	var envPtr *uint16
	var flags uint32 = extendedStartupinfoPresent
	if len(req.Env) > 0 {
		envBlock, envErr := buildWinEnvBlock(req.Env)
		if envErr != nil {
			_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
			_ = windows.CloseHandle(ptyInWrite)
			_ = windows.CloseHandle(ptyOutRead)
			return BridgeSpawnResponse{}, envErr
		}
		envPtr = &envBlock[0]
		flags |= windows.CREATE_UNICODE_ENVIRONMENT
	}

	var pi windows.ProcessInformation
	err = windows.CreateProcess(
		nil,
		cmdLinePtr,
		nil,
		nil,
		false,
		flags,
		envPtr,
		cwdPtr,
		&si.StartupInfo,
		&pi,
	)
	if err != nil {
		_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
		_ = windows.CloseHandle(ptyInWrite)
		_ = windows.CloseHandle(ptyOutRead)
		return BridgeSpawnResponse{}, fmt.Errorf("conpty: CreateProcess %s: %w", req.File, err)
	}
	_ = windows.CloseHandle(pi.Thread)

	var job windows.Handle
	hasJob := false
	if j, jErr := windows.CreateJobObject(nil, nil); jErr == nil && j != 0 {
		var limitInfo windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limitInfo.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if req.ActiveProcessLimit != nil && *req.ActiveProcessLimit > 0 {
			limitInfo.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS
			limitInfo.BasicLimitInformation.ActiveProcessLimit = *req.ActiveProcessLimit
		}
		_, _ = windows.SetInformationJobObject(
			j,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&limitInfo)),
			uint32(unsafe.Sizeof(limitInfo)),
		)
		if windows.AssignProcessToJobObject(j, pi.Process) == nil {
			job = j
			hasJob = true
		} else {
			_ = windows.CloseHandle(j)
		}
	}

	sess := &winPTYSession{
		id:      req.PtyID,
		hpc:     hpc,
		inPipe:  os.NewFile(uintptr(ptyInWrite), "conpty-in"),
		outPipe: os.NewFile(uintptr(ptyOutRead), "conpty-out"),
		proc:    pi.Process,
		job:     job,
		pid:     pi.ProcessId,
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		b.closeSession(sess)
		return BridgeSpawnResponse{}, errors.New("conpty: backend is closed")
	}
	b.sessions[req.PtyID] = sess
	b.mu.Unlock()

	go b.pumpSession(sess)

	resp := BridgeSpawnResponse{
		PtyID:  req.PtyID,
		PID:    pi.ProcessId,
		HasJob: hasJob,
	}
	if startMS, ok := orcad.ProcessStartTimeMS(int(pi.ProcessId)); ok && startMS > 0 {
		v := uint64(startMS)
		resp.PIDStartIdentity = &v
	}
	return resp, nil
}

func (b *NativePTYBackend) closeSession(sess *winPTYSession) {
	if sess.job != 0 {
		_ = windows.TerminateJobObject(sess.job, 1)
		_ = windows.CloseHandle(sess.job)
		sess.job = 0
	}
	if sess.hpc != 0 {
		_, _, _ = procClosePseudoConsole.Call(uintptr(sess.hpc))
		sess.hpc = 0
	}
	if sess.inPipe != nil {
		_ = sess.inPipe.Close()
	}
	if sess.outPipe != nil {
		_ = sess.outPipe.Close()
	}
	if sess.proc != 0 {
		_ = windows.CloseHandle(sess.proc)
		sess.proc = 0
	}
}

func (b *NativePTYBackend) pumpSession(sess *winPTYSession) {
	// On Windows ConPTY, conhost keeps outPipe open until ClosePseudoConsole is
	// called. Wait for the child process in a separate goroutine and close the
	// pseudo console once it exits so outPipe drains cleanly and reaches EOF.
	exitCh := make(chan uint32, 1)
	go func() {
		_, _ = windows.WaitForSingleObject(sess.proc, windows.INFINITE)
		var exitCode uint32
		_ = windows.GetExitCodeProcess(sess.proc, &exitCode)
		sess.mu.Lock()
		hpc := sess.hpc
		sess.hpc = 0
		sess.mu.Unlock()
		if hpc != 0 {
			_, _, _ = procClosePseudoConsole.Call(uintptr(hpc))
		}
		exitCh <- exitCode
	}()

	buf := make([]byte, 32*1024)
	for {
		n, err := sess.outPipe.Read(buf)
		if n > 0 && b.onData != nil {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			b.onData(sess.id, 0, chunk)
		}
		if err != nil {
			break
		}
	}

	exitCode := <-exitCh

	sess.mu.Lock()
	sess.exited = true
	disposed := sess.disposed
	b.closeSession(sess)
	sess.mu.Unlock()

	b.mu.Lock()
	delete(b.sessions, sess.id)
	b.mu.Unlock()

	if !disposed && b.onEvent != nil {
		b.onEvent(BridgeEvent{
			Event:    "exit",
			PtyID:    sess.id,
			ExitCode: exitCode,
		})
	}
}

func (b *NativePTYBackend) Write(ptyID uint32, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	b.mu.Lock()
	sess := b.sessions[ptyID]
	b.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("conpty: session %d not found", ptyID)
	}
	for len(data) > 0 {
		n, err := sess.inPipe.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (b *NativePTYBackend) WriteFenced(ptyID uint32, _ int32, data []byte) error {
	return b.Write(ptyID, data) // ConPTY does not report Unix process groups.
}

func (b *NativePTYBackend) Resize(_ context.Context, ptyID uint32, cols, rows uint16) error {
	b.mu.Lock()
	sess := b.sessions[ptyID]
	b.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("conpty: session %d not found", ptyID)
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	sess.mu.Lock()
	hpc := sess.hpc
	sess.mu.Unlock()
	if hpc == 0 {
		return nil
	}
	r1, _, _ := procResizePseudoConsole.Call(uintptr(hpc), packCoord(cols, rows))
	if r1 != 0 {
		return fmt.Errorf("conpty: ResizePseudoConsole failed (HRESULT 0x%x)", uint32(r1))
	}
	return nil
}

func (b *NativePTYBackend) Clear(_ context.Context, ptyID uint32) error {
	b.mu.Lock()
	sess := b.sessions[ptyID]
	b.mu.Unlock()
	if sess == nil {
		return fmt.Errorf("conpty: session %d not found", ptyID)
	}
	return nil
}

func (b *NativePTYBackend) Inspect(_ context.Context, ptyID uint32) (BridgeInspectResponse, error) {
	b.mu.Lock()
	sess := b.sessions[ptyID]
	b.mu.Unlock()
	if sess == nil {
		return BridgeInspectResponse{PtyID: ptyID, Alive: false}, nil
	}
	sess.mu.Lock()
	alive := !sess.exited && !sess.disposed
	pid := sess.pid
	sess.mu.Unlock()
	return BridgeInspectResponse{
		PtyID: ptyID,
		PID:   &pid,
		Alive: alive,
	}, nil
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
	if sess.disposed {
		sess.mu.Unlock()
		return nil
	}
	sess.disposed = true
	b.closeSession(sess)
	sess.mu.Unlock()
	return nil
}

func (b *NativePTYBackend) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	ids := make([]uint32, 0, len(b.sessions))
	for id := range b.sessions {
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		_ = b.Dispose(ctx, id)
	}
	close(b.done)
	return nil
}
