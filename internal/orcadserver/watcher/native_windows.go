//go:build windows

package watcher

import (
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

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
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return &SidecarError{Op: "subscribe", Message: err.Error()}
	}

	cf := compileFilter(sub.path, sub.filter)
	go func() {
		<-sub.done
		_ = windows.CancelIoEx(dirHandle, nil)
		_ = windows.CloseHandle(dirHandle)
	}()

	go func() {
		defer close(sub.batches)
		const notifyFilter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
			windows.FILE_NOTIFY_CHANGE_DIR_NAME |
			windows.FILE_NOTIFY_CHANGE_SIZE |
			windows.FILE_NOTIFY_CHANGE_LAST_WRITE
		buf := make([]byte, 64*1024)
		for {
			var n uint32
			err := windows.ReadDirectoryChanges(dirHandle, &buf[0], uint32(len(buf)), true, notifyFilter, &n, nil, 0)
			if err != nil {
				if sub.closed.Load() {
					return
				}
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				return
			}
			if n == 0 {
				deliverNativeBatch(sub, []Event{{Kind: EventOverflow, Path: sub.path}})
				continue
			}
			var events []Event
			var offset uint32
			for {
				raw := (*windows.FileNotifyInformation)(unsafe.Pointer(&buf[offset]))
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
			if batch := cf.finalizeBatch(events); len(batch) > 0 {
				deliverNativeBatch(sub, batch)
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
