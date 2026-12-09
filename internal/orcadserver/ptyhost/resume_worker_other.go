//go:build !darwin && !linux

package ptyhost

import "os"

const resumeReadFlags = 0

func resumeUnelevated() bool                { return false }
func resumeBootScope() (string, string)     { return "", "" }
func resumeOwnerCWD(resumeProcessID) string { return "" }
func resumeOwnedFile(os.FileInfo, int) bool { return false }
func resumeProbeProcess(int, int) (resumeProcess, resumePresence) {
	return resumeProcess{}, resumeUnknown
}
