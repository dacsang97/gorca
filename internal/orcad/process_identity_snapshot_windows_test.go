package orcad

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestAccessDeniedPIDSnapshot(t *testing.T) {
	const absentPID = ^uint32(0)
	if alive, unknown := probeAccessDeniedPID(absentPID, windows.Process32Next); alive || unknown {
		t.Fatalf("absent PID: alive=%v unknown=%v", alive, unknown)
	}
	if alive, unknown := probeAccessDeniedPID(uint32(os.Getpid()), windows.Process32Next); !alive || !unknown {
		t.Fatalf("present PID: alive=%v unknown=%v", alive, unknown)
	}
	truncated := func(windows.Handle, *windows.ProcessEntry32) error { return windows.ERROR_ACCESS_DENIED }
	if alive, unknown := probeAccessDeniedPID(absentPID, truncated); !alive || !unknown {
		t.Fatalf("truncated snapshot: alive=%v unknown=%v", alive, unknown)
	}
}
