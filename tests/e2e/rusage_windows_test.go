//go:build windows

package e2e

import "os"

func childPeakRSSBytes(_ *os.ProcessState) int64 {
	return 0
}
