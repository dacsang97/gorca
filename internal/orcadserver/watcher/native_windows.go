//go:build windows

package watcher

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winCoalesceWindow = 50 * time.Millisecond

func startNativeSubscription(sub *Subscription) error {
	info, err := os.Stat(sub.path)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}
	if !info.IsDir() {
		return &SidecarError{Op: "subscribe", Message: "watch path is not a directory"}
	}
	pathPtr, err := windows.UTF16PtrFromString(sub.path)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}
	dirHandle, err := windows.CreateFile(
		pathPtr,
		windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED,
		0,
	)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}

	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(dirHandle)
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}
	stopEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(ioEvent)
		_ = windows.CloseHandle(dirHandle)
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}

	cf := compileFilter(sub.path, sub.filter)
	go func() {
		<-sub.done
		_ = windows.SetEvent(stopEvent)
		_ = windows.CancelIoEx(dirHandle, nil)
	}()

	var (
		pendingMu sync.Mutex
		pending   []Event
		flushCh   = make(chan struct{}, 1)
	)
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		timer := time.NewTimer(winCoalesceWindow)
		if !timer.Stop() {
			<-timer.C
		}
		armed := false
		for {
			select {
			case <-sub.done:
				timer.Stop()
				return
			case <-flushCh:
				if !armed {
					timer.Reset(winCoalesceWindow)
					armed = true
				}
			case <-timer.C:
				armed = false
				pendingMu.Lock()
				batch := pending
				pending = nil
				pendingMu.Unlock()
				if finalized := cf.finalizeBatch(batch); len(finalized) > 0 {
					deliverNativeBatch(sub, finalized)
				}
			}
		}
	}()

	go func() {
		defer func() {
			<-flushDone
			close(sub.batches)
		}()
		defer windows.CloseHandle(dirHandle)
		defer windows.CloseHandle(ioEvent)
		defer windows.CloseHandle(stopEvent)

		const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
			windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_SIZE |
			windows.FILE_NOTIFY_CHANGE_LAST_WRITE
		// DWORD-aligned 64 KiB buffer required by ReadDirectoryChangesW.
		alignedBuf := make([]uint32, 16*1024)
		bufPtr := (*byte)(unsafe.Pointer(&alignedBuf[0]))
		bufLen := uint32(len(alignedBuf) * 4)
		handles := []windows.Handle{ioEvent, stopEvent}

		for {
			if sub.closed.Load() {
				return
			}
			_ = windows.ResetEvent(ioEvent)
			ov := windows.Overlapped{HEvent: ioEvent}
			var returned uint32
			err := windows.ReadDirectoryChanges(dirHandle, bufPtr, bufLen, true, notifyFilter, &returned, &ov, 0)
			if err != nil && !errors.Is(err, windows.ERROR_IO_PENDING) {
				if sub.closed.Load() {
					return
				}
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				return
			}

			waitRes, waitErr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			if waitErr != nil || waitRes == windows.WAIT_OBJECT_0+1 || sub.closed.Load() {
				_ = windows.CancelIoEx(dirHandle, &ov)
				return
			}

			var n uint32
			if err := windows.GetOverlappedResult(dirHandle, &ov, &n, false); err != nil {
				if sub.closed.Load() {
					return
				}
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				continue
			}
			if n == 0 {
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				continue
			}

			rawBytes := unsafe.Slice(bufPtr, n)
			var events []Event
			var offset uint32
			for offset < n {
				raw := (*windows.FileNotifyInformation)(unsafe.Pointer(&rawBytes[offset]))
				nameSlice := unsafe.Slice(&raw.FileName, raw.FileNameLength/2)
				rel := windows.UTF16ToString(nameSlice)
				abs := filepath.Join(sub.path, rel)
				relSlash := cf.relSlash(abs)
				if cf.allowEvent(relSlash) {
					kind := EventUpdate
					switch raw.Action {
					case windows.FILE_ACTION_ADDED, windows.FILE_ACTION_RENAMED_NEW_NAME:
						kind = EventCreate
					case windows.FILE_ACTION_REMOVED, windows.FILE_ACTION_RENAMED_OLD_NAME:
						kind = EventDelete
					}
					var isDirPtr *bool
					if cf.dirMeta {
						if st, sErr := os.Stat(abs); sErr == nil {
							v := st.IsDir()
							isDirPtr = &v
						}
					}
					events = append(events, Event{Kind: kind, Path: abs, IsDirectory: isDirPtr})
				}
				if raw.NextEntryOffset == 0 {
					break
				}
				offset += raw.NextEntryOffset
			}
			if len(events) > 0 {
				pendingMu.Lock()
				pending = append(pending, events...)
				pendingMu.Unlock()
				select {
				case flushCh <- struct{}{}:
				default:
				}
			}
		}
	}()
	return nil
}

func deliverNativeBatch(sub *Subscription, batch []Event) {
	if sub.closed.Load() {
		return
	}
	select {
	case sub.batches <- batch:
	case <-sub.done:
	default:
		select {
		case <-sub.batches:
		default:
		}
		select {
		case sub.batches <- []Event{{Kind: EventOverflow, Path: sub.path}}:
		case <-sub.done:
		default:
		}
	}
}
