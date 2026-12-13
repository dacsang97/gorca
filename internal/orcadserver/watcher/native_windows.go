//go:build windows

package watcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const winCoalesceWindow = 50 * time.Millisecond

func startNativeSubscription(ctx context.Context, sub *Subscription) error {
	if err := ctx.Err(); err != nil {
		return err
	}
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

	const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	// DWORD-aligned 64 KiB buffer required by ReadDirectoryChangesW.
	alignedBuf := make([]uint32, 16*1024)
	bufPtr := (*byte)(unsafe.Pointer(&alignedBuf[0]))
	bufLen := uint32(len(alignedBuf) * 4)
	var ov windows.Overlapped
	arm := func() error {
		if err := windows.ResetEvent(ioEvent); err != nil {
			return err
		}
		ov = windows.Overlapped{HEvent: ioEvent}
		err := windows.ReadDirectoryChanges(dirHandle, bufPtr, bufLen, true, notifyFilter, nil, &ov, 0)
		if errors.Is(err, windows.ERROR_IO_PENDING) {
			return nil
		}
		return err
	}
	// Windows only starts buffering changes on the first read, not when the
	// directory handle opens. Arm before returning a live subscription.
	if err := arm(); err != nil {
		_ = windows.CloseHandle(stopEvent)
		_ = windows.CloseHandle(ioEvent)
		_ = windows.CloseHandle(dirHandle)
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}

	cf := compileFilter(sub.path, sub.filter)
	var workers sync.WaitGroup
	workers.Go(func() {
		<-sub.done
		_ = windows.SetEvent(stopEvent)
	})

	var (
		pendingMu sync.Mutex
		pending   []Event
		flushCh   = make(chan struct{}, 1)
	)
	workers.Go(func() {
		timer := time.NewTimer(winCoalesceWindow)
		if !timer.Stop() {
			<-timer.C
		}
		defer timer.Stop()
		armed := false
		for {
			select {
			case <-sub.done:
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
	})

	go func() {
		defer windows.CloseHandle(dirHandle)
		defer windows.CloseHandle(ioEvent)
		defer windows.CloseHandle(stopEvent)
		defer func() {
			_ = sub.Close()
			workers.Wait()
			close(sub.batches)
		}()

		handles := []windows.Handle{ioEvent, stopEvent}
		var armErr error
		for ; armErr == nil; armErr = arm() {
			waitRes, waitErr := windows.WaitForMultipleObjects(handles, false, windows.INFINITE)
			var n uint32
			if waitErr != nil || waitRes == windows.WAIT_OBJECT_0+1 || sub.closed.Load() {
				_ = windows.CancelIoEx(dirHandle, &ov)
				// Cancellation is asynchronous; keep the buffer and OVERLAPPED
				// valid until the kernel finishes the request.
				_ = windows.GetOverlappedResult(dirHandle, &ov, &n, true)
				runtime.KeepAlive(bufPtr)
				return
			}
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
		deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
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
