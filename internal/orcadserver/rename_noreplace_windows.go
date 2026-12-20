package orcadserver

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func exchangeSkillDirsAt(_ *os.File, _ string, _ *os.File, _ string) error {
	return errSkillExchangeUnsupported
}

func renameNoClobberAt(fromDir *os.File, fromName string, toDir *os.File, toName string) error {
	if !isWindowsRenameChild(fromName) || !isWindowsRenameChild(toName) {
		return syscall.EINVAL
	}
	objectName, err := windows.NewNTUnicodeString(fromName)
	if err != nil {
		return err
	}
	name, err := windows.UTF16FromString(toName)
	if err != nil {
		return err
	}
	// Match the legacy FILE_RENAME_INFORMATION layout, including handle
	// alignment on 32- and 64-bit Windows. Leave ReplaceIfExists clear.
	var info struct {
		ReplaceIfExists byte
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [windows.MAX_PATH]uint16
	}
	if len(name) > len(info.FileName) {
		return syscall.ENAMETOOLONG
	}
	info.FileNameLength = uint32((len(name) - 1) * 2)
	copy(info.FileName[:], name)

	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(fromDir.Fd()),
		ObjectName:    objectName,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var source windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&source, windows.DELETE|windows.SYNCHRONIZE,
		&attrs, &iosb, nil, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0)
	runtime.KeepAlive(fromDir)
	if err != nil {
		return windowsRenameError(err)
	}
	defer windows.CloseHandle(source)

	info.RootDirectory = windows.Handle(toDir.Fd())
	err = windows.NtSetInformationFile(source, &iosb, (*byte)(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)), windows.FileRenameInformation)
	runtime.KeepAlive(toDir)
	return windowsRenameError(err)
}

func isWindowsRenameChild(name string) bool {
	return name != "." && !strings.ContainsAny(name, "/\\:\x00") && filepath.IsLocal(name)
}

func windowsRenameError(err error) error {
	var status windows.NTStatus
	if errors.As(err, &status) {
		if status == windows.STATUS_OBJECT_NAME_COLLISION {
			return windows.ERROR_ALREADY_EXISTS
		}
		return status.Errno()
	}
	return err
}
