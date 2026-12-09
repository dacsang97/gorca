//go:build darwin

package macosperm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ebitengine/purego"
)

var (
	tccOnce            sync.Once
	axIsProcessTrusted func() bool
	cgPreflightScreen  func() bool
)

func initTCC() {
	tccOnce.Do(func() {
		appSvc, err1 := purego.Dlopen("/System/Library/Frameworks/ApplicationServices.framework/ApplicationServices", purego.RTLD_LAZY)
		if err1 == nil {
			purego.RegisterLibFunc(&axIsProcessTrusted, appSvc, "AXIsProcessTrusted")
		}
		cg, err2 := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY)
		if err2 == nil {
			purego.RegisterLibFunc(&cgPreflightScreen, cg, "CGPreflightScreenCaptureAccess")
		}
	})
}

// Preflight reports whether the current process holds the given macOS permission.
func Preflight(step Step) bool {
	initTCC()
	switch step {
	case StepAccessibility:
		if axIsProcessTrusted != nil {
			return axIsProcessTrusted()
		}
	case StepScreenRecording:
		if cgPreflightScreen != nil {
			return cgPreflightScreen()
		}
	}
	return false
}

// ProbeTarget checks macOS Accessibility and Screen Recording permissions for targetPath.
// Each probe runs in a fresh child process so Screen Recording reflects live grants.
func ProbeTarget(targetPath string) Status {
	st := Status{Supported: true, TargetPath: targetPath}
	if targetPath != "" {
		if info, err := os.Stat(targetPath); err == nil && !info.IsDir() {
			st.Accessibility = probeChild(targetPath, "accessibility")
			st.ScreenRecording = probeChild(targetPath, "screen-recording")
			return st
		}
	}
	st.Accessibility = Preflight(StepAccessibility)
	st.ScreenRecording = Preflight(StepScreenRecording)
	return st
}

func probeChild(binary, kind string) bool {
	if ok, err := runDisclaimed(binary, []string{"--permission-probe", kind}, 3*time.Second); err == nil {
		return ok
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--permission-probe", kind)
	return cmd.Run() == nil
}

// OpenSystemSettingsPane opens macOS System Settings directly to the requested Privacy pane.
func OpenSystemSettingsPane(step Step) error {
	pane := "Privacy_Accessibility"
	if step == StepScreenRecording {
		pane = "Privacy_ScreenCapture"
	}
	url := "x-apple.systempreferences:com.apple.settings.PrivacySecurity.extension?" + pane
	return exec.Command("open", url).Start()
}

// RevealInFinder opens Finder with path selected.
func RevealInFinder(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("macosperm: empty path")
	}
	return exec.Command("open", "-R", path).Start()
}

// LaunchGuide starts the floating drag-to-grant permission guide as a detached accessory process.
func LaunchGuide(targetPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if strings.TrimSpace(targetPath) == "" {
		targetPath = exe
	}
	if resolved, err := filepath.EvalSymlinks(targetPath); err == nil {
		targetPath = resolved
	}
	cmd := exec.Command(exe, "--permission-guide", targetPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}
