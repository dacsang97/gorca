package orcadserver

import (
	"errors"
	"testing"
)

func TestHostDiskNamesTheOneThatIsAlmostFull(t *testing.T) {
	const gb = 1 << 30
	read := func(path string) (free, total uint64, err error) {
		switch path {
		case "data":
			return 200 * gb, 500 * gb, nil
		case "work":
			return 9 * gb, 500 * gb, nil
		}
		return 0, 0, errors.New("gone")
	}
	if d := fullestDisk([]string{"unplugged", "data", "work"}, read); d == nil || d.FreeBytes != 9*gb {
		t.Fatalf("disk: %+v", d)
	}
	if d := fullestDisk([]string{"unplugged", "data"}, read); d == nil || d.FreeBytes != 200*gb || d.AlmostFull() {
		t.Fatalf("disk: %+v", d)
	}
	if d := fullestDisk([]string{"unplugged"}, read); d != nil {
		t.Fatalf("disk: %+v", d)
	}
	s := &runtimeServer{root: t.TempDir()}
	if d := s.hostDisk(); d == nil || d.TotalBytes == 0 || d.FreeBytes > d.TotalBytes {
		t.Fatalf("this computer's disk: %+v", d)
	}
}
