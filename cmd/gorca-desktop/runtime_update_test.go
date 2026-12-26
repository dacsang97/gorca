package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcahelpers"
	"github.com/dacsang97/gorca/internal/ui/settings"
)

func TestRuntimeImagePendingDetectsLegacyAndMismatchedOrcad(t *testing.T) {
	if runtimeImagePending(nil, "abc") {
		t.Fatal("nil metadata should not be pending")
	}
	if runtimeImagePending(&orcad.RuntimeMetadata{RuntimeImageSHA256: "abc"}, "") {
		t.Fatal("empty packaged image should not be pending")
	}
	if runtimeImagePending(&orcad.RuntimeMetadata{RuntimeImageSHA256: "abc"}, "abc") {
		t.Fatal("matching image hash should not be pending")
	}
	if !runtimeImagePending(&orcad.RuntimeMetadata{RuntimeImageSHA256: ""}, "abc") {
		t.Fatal("legacy orcad without RuntimeImageSHA256 should be detected as pending")
	}
	if !runtimeImagePending(&orcad.RuntimeMetadata{RuntimeImageSHA256: "old"}, "new") {
		t.Fatal("mismatched image hash should be detected as pending")
	}
}

func TestNativeFirstLaunchNeedsRestartOnlyAfterWebShellInstallation(t *testing.T) {
	meta := &orcad.RuntimeMetadata{HelperPTY: "native"}
	if !runtimeUsesHelpers(meta, orcahelpers.Set{}) {
		t.Fatal("native-only startup reported a spurious pending generation")
	}
	set := orcahelpers.Set{WebRoot: "/helpers/set-web/mobile-web"}
	if runtimeUsesHelpers(meta, set) {
		t.Fatal("newly provisioned Web Shell was not staged for guarded restart")
	}
	meta.HelperGeneration = "set-web"
	if !runtimeUsesHelpers(meta, set) {
		t.Fatal("activated Web Shell requested another restart")
	}
}

func TestRuntimeUsesHelpersAcceptsPendingNativePTY(t *testing.T) {
	set := orcahelpers.Set{
		Version: "orcad-v1.4.302-gorca.2",
		WebRoot: "/tmp/helpers/set-1785575859/mobile-web",
		PtyHost: "/tmp/helpers/set-1785575859/orca-terminal-host",
	}
	for _, pending := range []string{"native", "/Users/dev/gorca/native", `C:\gorca\native`} {
		meta := &orcad.RuntimeMetadata{
			HelperGeneration: "set-1785575859",
			HelperPTY:        "/tmp/helpers/set-old/orca-terminal-host",
			PendingHelperPTY: pending,
		}
		if !runtimeUsesHelpers(meta, set) {
			t.Fatalf("expected runtimeUsesHelpers=true for PendingHelperPTY=%q", pending)
		}
	}
	staleGen := &orcad.RuntimeMetadata{
		HelperGeneration: "set-old",
		PendingHelperPTY: "native",
	}
	if runtimeUsesHelpers(staleGen, set) {
		t.Fatal("expected runtimeUsesHelpers=false when HelperGeneration differs")
	}
}

func TestAutoRestartDeferralAndFailure(t *testing.T) {
	config := t.TempDir()
	t.Setenv("HOME", config)
	t.Setenv("APPDATA", config)
	manager, err := orcahelpers.New()
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	started, ok := orcad.ProcessStartTimeMS(os.Getpid())
	if !ok {
		t.Skip("process start time unavailable")
	}
	meta, err := json.Marshal(orcad.RuntimeMetadata{
		RuntimeID: "test", PID: os.Getpid(), StartedAt: started, RuntimeImageSHA256: "old",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orcad.RuntimeMetadataPath(profile), meta, 0o600); err != nil {
		t.Fatal(err)
	}
	var shown settings.HelperStatus
	h := &desktopHelpers{
		publish: func(st settings.HelperStatus) { shown = st }, manager: manager,
		profile: profile, image: "new", status: settings.HelperStatus{Managed: true},
	}
	h.refresh()
	h.run(t.Context(), "auto-restart", func(context.Context) error {
		h.stopTarget = &orcad.RuntimeMetadata{PID: os.Getpid(), StartedAt: started, RuntimeID: "test"}
		return fmt.Errorf("%w: %s", errRuntimeUpdateBusy, "A bot is looking around.")
	})
	if !shown.BusyRefused || shown.Error != "" || shown.RestartFailed || !shown.RestartRequired {
		t.Fatalf("busy update state = %+v", shown)
	}
	if shown.BusyReason != "A bot is looking around." || shown.RestartOverdue {
		t.Fatalf("a short wait = %+v", shown)
	}
	h.busySince = time.Now().Add(-restartOverdueAfter)
	h.run(t.Context(), "auto-restart", func(context.Context) error { return errRuntimeUpdateBusy })
	if !shown.RestartOverdue {
		t.Fatalf("a retry started the wait over: %+v", shown)
	}
	h.run(t.Context(), "auto-restart", func(context.Context) error {
		return errors.New("runtime did not stop")
	})
	if shown.BusyRefused || !shown.RestartFailed || shown.ForceTargetPID != os.Getpid() || shown.Error != "runtime did not stop" {
		t.Fatalf("failed update state = %+v", shown)
	}
	h.run(t.Context(), "force-restart", func(context.Context) error {
		if !shown.Busy || shown.Operation != "force-restart" {
			t.Fatalf("force action was not visible: %+v", shown)
		}
		return nil
	})
	if shown.BusyRefused || shown.RestartFailed || shown.Error != "" || shown.ForceTargetPID != 0 {
		t.Fatalf("recovered update state = %+v", shown)
	}
	h.run(t.Context(), "force-restart", func(context.Context) error {
		t.Fatal("a repeated force request would stop the recovered runtime")
		return nil
	})
	h.stopTarget = &orcad.RuntimeMetadata{PID: os.Getpid(), StartedAt: started, RuntimeID: "failed"}
	if target, err := h.restartIncumbent(true); err != nil || target.RuntimeID != "failed" {
		t.Fatalf("force retargeted the published runtime: %+v, %v", target, err)
	}
	h.stopTarget.StartedAt -= 60_000
	if _, err := h.restartIncumbent(true); err == nil {
		t.Fatal("force selected a replacement after the failed runtime exited")
	}
}
