//go:build !darwin

package macosperm

import "errors"

// Preflight reports whether the current process holds the given permission.
func Preflight(Step) bool { return true }

// ProbeTarget inspects macOS permissions for targetPath. Unsupported on non-macOS.
func ProbeTarget(targetPath string) Status {
	return Status{Supported: false, TargetPath: targetPath}
}

// LaunchGuide opens the floating drag-to-grant permission guide on macOS.
func LaunchGuide(string) error {
	return errors.New("macosperm: permission guide is only available on macOS")
}

// RunGuide runs the floating permission guide window (used by the detached child process).
func RunGuide(string, Step) int { return 1 }

// OpenSystemSettingsPane opens System Settings to the specified permission pane.
func OpenSystemSettingsPane(Step) error {
	return errors.New("macosperm: only available on macOS")
}

// RevealInFinder reveals path in Finder on macOS.
func RevealInFinder(string) error {
	return errors.New("macosperm: only available on macOS")
}
