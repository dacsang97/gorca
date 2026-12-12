package orcad

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const privateReplaceAttempts = 6

var errPrivateReplaceTargetChanged = errors.New("destination changed during atomic replace retry")

func replacePrivateFile(source, target string) error {
	return retryPrivateFileReplace(source, target, os.Rename, time.Sleep)
}

func retryPrivateFileReplace(source, target string, rename func(string, string) error, sleep func(time.Duration)) error {
	name, nameErr := windows.UTF16PtrFromString(target)
	if nameErr != nil {
		return rename(source, target)
	}
	// Capture the destination before the first rename. Registry rotation and
	// import can replace it outside the registry mutex while a retry waits.
	original, known := privateReplaceTargetSnapshot(name)
	for attempt := 1; ; attempt++ {
		err := rename(source, target)
		// ACCESS_DENIED is ambiguous (e.g. a real ACL denial); retry only
		// explicit sharing and lock violations, never arbitrary permission errors.
		if err == nil || !known || attempt == privateReplaceAttempts ||
			(!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION)) {
			return err
		}
		sleep(time.Duration(attempt) * 50 * time.Millisecond)
		current, ok := privateReplaceTargetSnapshot(name)
		if !ok {
			return err
		}
		if current != original {
			return &os.LinkError{Op: "rename", Old: source, New: target, Err: errPrivateReplaceTargetChanged}
		}
	}
}

type privateReplaceTarget struct {
	exists          bool
	volume          uint32
	index           uint64
	size            uint64
	created, edited windows.Filetime
}

func privateReplaceTargetSnapshot(path *uint16) (privateReplaceTarget, bool) {
	// A metadata-only handle with all share flags does not require or block
	// delete access. Don't follow a reparse point: rename replaces the entry.
	handle, err := windows.CreateFile(path, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return privateReplaceTarget{}, errors.Is(err, windows.ERROR_FILE_NOT_FOUND)
	}
	defer windows.CloseHandle(handle)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return privateReplaceTarget{}, false
	}
	index := uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	if index == 0 {
		return privateReplaceTarget{}, false
	}
	return privateReplaceTarget{
		exists:  true,
		volume:  info.VolumeSerialNumber,
		index:   index,
		size:    uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow),
		created: info.CreationTime,
		edited:  info.LastWriteTime,
	}, true
}
