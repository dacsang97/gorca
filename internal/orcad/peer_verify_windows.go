//go:build windows

package orcad

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var (
	modKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeServerProcessId = modKernel32.NewProc("GetNamedPipeServerProcessId")
)

type pipeAddr string

func (p pipeAddr) Network() string { return "pipe" }
func (p pipeAddr) String() string  { return string(p) }

type verifiedPipeConn struct {
	io.ReadWriteCloser
	addr string
}

func (c *verifiedPipeConn) LocalAddr() net.Addr  { return pipeAddr(c.addr) }
func (c *verifiedPipeConn) RemoteAddr() net.Addr { return pipeAddr(c.addr) }

func (c *verifiedPipeConn) SetDeadline(t time.Time) error {
	// winio.NewOpenFile returns a file, not a pipe: it implements the
	// individual deadline methods but not net.Conn's combined one.
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

func (c *verifiedPipeConn) SetReadDeadline(t time.Time) error {
	if d, ok := c.ReadWriteCloser.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}

func (c *verifiedPipeConn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.ReadWriteCloser.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}

func normalizeWindowsPipePath(raw string) string {
	if rest, ok := strings.CutPrefix(raw, `\\?\pipe\`); ok {
		return `\\.\pipe\` + rest
	}
	return raw
}

func getNamedPipeServerPID(pipeHandle windows.Handle) (uint32, error) {
	var serverPID uint32
	r1, _, e1 := procGetNamedPipeServerProcessId.Call(uintptr(pipeHandle), uintptr(unsafe.Pointer(&serverPID)))
	if r1 == 0 {
		if e1 != nil && !errors.Is(e1, windows.ERROR_SUCCESS) {
			return 0, e1
		}
		return 0, errors.New("GetNamedPipeServerProcessId failed")
	}
	return serverPID, nil
}

func processUserSIDString(pid uint32) (string, error) {
	procHandle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(procHandle)
	var tok windows.Token
	if err := windows.OpenProcessToken(procHandle, windows.TOKEN_QUERY, &tok); err != nil {
		return "", err
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	return tu.User.Sid.String(), nil
}

func dialVerifiedLocalEndpoint(ctx context.Context, pipePath string, expected PeerExpectation) (net.Conn, error) {
	pipePath = normalizeWindowsPipePath(pipePath)
	if !strings.HasPrefix(strings.ToLower(pipePath), `\\.\pipe\`) {
		return nil, &PeerIdentityMismatchError{Reason: fmt.Sprintf("refusing non-local named pipe path %q", pipePath)}
	}
	pathUTF16, err := windows.UTF16PtrFromString(pipePath)
	if err != nil {
		return nil, err
	}
	wantSID, err := CurrentUserSIDString()
	if err != nil {
		return nil, fmt.Errorf("resolve current user SID: %w", err)
	}

	const flags = windows.FILE_FLAG_OVERLAPPED | windows.SECURITY_SQOS_PRESENT | windows.SECURITY_ANONYMOUS
	var handle windows.Handle
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, openErr := windows.CreateFile(
			pathUTF16,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			flags,
			0,
		)
		if openErr == nil {
			handle = h
			break
		}
		if errors.Is(openErr, windows.ERROR_PIPE_BUSY) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(15 * time.Millisecond):
				continue
			}
		}
		return nil, openErr
	}

	serverPID, err := getNamedPipeServerPID(handle)
	if err != nil || serverPID == 0 {
		_ = windows.CloseHandle(handle)
		return nil, &PeerIdentityMismatchError{Reason: fmt.Sprintf("query pipe server PID failed: %v", err)}
	}
	peerSID, err := processUserSIDString(serverPID)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, &PeerIdentityMismatchError{Reason: fmt.Sprintf("query pipe server SID (pid=%d) failed: %v", serverPID, err)}
	}
	if !strings.EqualFold(peerSID, wantSID) {
		_ = windows.CloseHandle(handle)
		return nil, &PeerIdentityMismatchError{
			Reason: fmt.Sprintf("pipe server pid=%d owned by SID %s, want %s", serverPID, peerSID, wantSID),
		}
	}
	if expected.PID > 0 && int(serverPID) != expected.PID {
		_ = windows.CloseHandle(handle)
		return nil, &PeerIdentityMismatchError{
			Reason: fmt.Sprintf("pipe server pid=%d does not match expected pid=%d", serverPID, expected.PID),
		}
	}
	if expected.StartedAtMS > 0 {
		actualMS, ok := ProcessStartTimeMS(int(serverPID))
		if !ok || !StartTimesWithinTolerance(actualMS, expected.StartedAtMS) {
			_ = windows.CloseHandle(handle)
			return nil, &PeerIdentityMismatchError{
				Reason: fmt.Sprintf("pipe server pid=%d creation time %d does not match expected %d", serverPID, actualMS, expected.StartedAtMS),
			}
		}
	}

	rwc, err := winio.NewOpenFile(handle)
	if err != nil {
		_ = windows.CloseHandle(handle)
		return nil, err
	}
	return &verifiedPipeConn{ReadWriteCloser: rwc, addr: pipePath}, nil
}
