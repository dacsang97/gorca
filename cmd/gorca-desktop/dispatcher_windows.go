package main

import (
	"log"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

func init() {
	mygo.App.WhenReady(protectWindowDispatcher)
}

// MyGo beta.14 uses a hidden top-level MyGoApp window to dispatch UI work,
// including App.Quit after the last visible window closes. Windows tools that
// send WM_CLOSE to every top-level window can destroy that dispatcher first,
// stranding the process in GetMessage with the single-instance lock held.
// Only the visible windows should handle WM_CLOSE. MyGo destroys its own
// dispatcher with DestroyWindow on exit; session-end messages still pass through.
func protectWindowDispatcher() {
	common := windows.NewLazySystemDLL("comctl32.dll")
	set := common.NewProc("SetWindowSubclass")
	next := common.NewProc("DefSubclassProc")
	if set.Find() != nil || next.Find() != nil {
		log.Print("gorca: window subclass API unavailable")
		return
	}
	visit := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var name [64]uint16
		if _, err := windows.GetClassName(hwnd, &name[0], int32(len(name))); err != nil || windows.UTF16ToString(name[:]) != "MyGoApp" {
			return 1
		}
		proc := windows.NewCallback(func(hwnd, msg, wp, lp, _, _ uintptr) uintptr {
			const wmClose = 0x0010
			if msg == wmClose {
				return 0
			}
			result, _, _ := next.Call(hwnd, msg, wp, lp)
			return result
		})
		if ok, _, _ := set.Call(uintptr(hwnd), proc, 1, 0); ok == 0 {
			log.Print("gorca: could not protect the window dispatcher")
		}
		return 0
	})
	enum := windows.NewLazySystemDLL("user32.dll").NewProc("EnumThreadWindows")
	enum.Call(uintptr(windows.GetCurrentThreadId()), visit, 0)
}
