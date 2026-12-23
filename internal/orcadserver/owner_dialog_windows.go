//go:build windows

package orcadserver

import (
	"context"
	"log"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	whCBT        = 5
	hcbtActivate = 5
	idOK         = 1
	wmQuit       = 0x0012
)

var (
	modUser32               = windows.NewLazySystemDLL("user32.dll")
	procSetWindowsHookEx    = modUser32.NewProc("SetWindowsHookExW")
	procUnhookWindowsHookEx = modUser32.NewProc("UnhookWindowsHookEx")
	procCallNextHookEx      = modUser32.NewProc("CallNextHookEx")
	procSetDlgItemText      = modUser32.NewProc("SetDlgItemTextW")
	procPostThreadMessage   = modUser32.NewProc("PostThreadMessageW")
)

// allowLabelHook names the message box's OK button "Allow" as the box is activated. One callback
// for the process: Go never frees them.
var allowLabelHook = sync.OnceValue(func() uintptr {
	allow := windows.StringToUTF16Ptr("Allow")
	return windows.NewCallback(func(code, wParam, lParam uintptr) uintptr {
		if int32(code) == hcbtActivate {
			_, _, _ = procSetDlgItemText.Call(wParam, idOK, uintptr(unsafe.Pointer(allow)))
		}
		next, _, _ := procCallNextHookEx.Call(0, code, wParam, lParam)
		return next
	})
})

// nativeOwnerDialog shows the confirmation in a message box with Allow and Cancel (the default).
// Nothing then checks who pressed Allow (no Windows Hello): a program running as the same user
// could press it. When ctx ends first the box closes and the answer is no.
func nativeOwnerDialog(ctx context.Context, title, detail string) error {
	// Session 0 (a service, an SSH login) has no screen: a box there would wait for nobody.
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil || session == 0 {
		return errNoOwnerDialog
	}
	caption, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return errNoOwnerDialog
	}
	text, err := windows.UTF16PtrFromString(detail)
	if err != nil {
		return errNoOwnerDialog
	}
	type answer struct {
		button int32
		err    error
	}
	thread, answered := make(chan uint32, 1), make(chan answer, 1)
	go func() {
		// Never unlocked: the thread ends with the goroutine, and with it any quit message left.
		runtime.LockOSThread()
		id := windows.GetCurrentThreadId()
		thread <- id
		// Without the hook the button reads OK; the question is the same.
		hook, _, _ := procSetWindowsHookEx.Call(whCBT, allowLabelHook(), 0, uintptr(id))
		button, err := windows.MessageBox(0, text, caption,
			windows.MB_OKCANCEL|windows.MB_ICONWARNING|windows.MB_DEFBUTTON2|windows.MB_SETFOREGROUND|windows.MB_TOPMOST)
		if hook != 0 {
			_, _, _ = procUnhookWindowsHookEx.Call(hook)
		}
		answered <- answer{button, err}
	}()
	id := <-thread

	var a answer
	select {
	case a = <-answered:
	case <-ctx.Done():
		// A quit message ends the box. It is lost while the thread has no message queue yet, so
		// it is sent until the box is gone.
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			_, _, _ = procPostThreadMessage.Call(uintptr(id), wmQuit, 0, 0)
			select {
			case <-answered:
				return errOwnerDeclined
			case <-tick.C:
			}
		}
	}
	switch {
	case a.button == 0:
		log.Printf("orcad: owner confirmation could not be shown: %v", a.err)
		return errNoOwnerDialog
	case a.button != idOK || ctx.Err() != nil:
		return errOwnerDeclined
	}
	return nil
}
