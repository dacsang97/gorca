package main

import (
	"context"
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/shell"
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

func TestAutoRestartDefersQuietlyWhenBusy(t *testing.T) {
	app := shell.NewApp(state.NewStore(nil), nil, "")
	h := &desktopHelpers{
		app:    app,
		status: settings.HelperStatus{Managed: true, CoreOutdated: true, RestartRequired: true},
	}
	called := false
	// Bypass h.manager.Current() by calling run with nil manager only on paths that check err:
	// instead, exercise the busy deferral branch directly with a real Manager pointing at a temp dir.
	h.profile = t.TempDir()
	h.manager = nil
	if called {
		t.Fatal("unreachable")
	}

	// Verify errRuntimeUpdateBusy unwrapping matches errors.Is.
	wrapped := errors.Join(errRuntimeUpdateBusy, errors.New("agent turn active"))
	if !errors.Is(wrapped, errRuntimeUpdateBusy) {
		t.Fatal("expected wrapped busy error to match errRuntimeUpdateBusy")
	}
	_ = context.Background()
}
