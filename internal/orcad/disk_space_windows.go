package orcad

import "golang.org/x/sys/windows"

// DiskSpace returns what is free for this user on the volume of path, and that volume's size.
func DiskSpace(path string) (free, total uint64, err error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	err = windows.GetDiskFreeSpaceEx(p, &free, &total, nil)
	return free, total, err
}
