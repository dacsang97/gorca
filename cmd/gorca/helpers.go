package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcahelpers"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/shell"
)

func helperGeneration(set orcahelpers.Set) string { return filepath.Base(filepath.Dir(set.PtyHost)) }

type desktopHelpers struct {
	manager *orcahelpers.Manager
	profile string
	app     *shell.App
	mu      sync.Mutex
	status  settings.HelperStatus
}

func (h *desktopHelpers) refresh() {
	set, err := h.manager.Current()
	h.status.Installed, h.status.RestartRequired = "", false
	if err == nil {
		h.status.Installed = set.Version
		if meta, err := orcad.ReadRuntimeMetadata(h.profile); err == nil && orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
			h.status.RestartRequired = meta.HelperGeneration != helperGeneration(set) || meta.HelperPTY != set.PtyHost
		} else {
			h.status.RestartRequired = true
		}
	}
	h.app.SetHelperStatus(h.status)
}

func (h *desktopHelpers) startup(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.Busy = true
	h.refresh()
	_, err := h.manager.Ensure(ctx)
	h.complete(err)
	return err
}

func (h *desktopHelpers) complete(err error) {
	h.status.Busy, h.status.Error = false, ""
	if err != nil {
		h.status.Error = err.Error()
	}
	h.refresh()
}

func (h *desktopHelpers) run(parent context.Context, action string, restart func(context.Context) error) {
	if !h.mu.TryLock() {
		return
	}
	defer h.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	h.status.Busy, h.status.Error = true, ""
	h.app.SetHelperStatus(h.status)
	var err error
	switch action {
	case "check":
		h.status.Available, err = h.manager.Check(ctx)
	case "install":
		set, installErr := h.manager.Install(ctx, h.status.Installed != "")
		err = installErr
		if err == nil {
			h.status.Available = set.Version
			if h.app.Client() == nil {
				err = restart(ctx)
			}
		}
	case "restart":
		if _, err = h.manager.Current(); err == nil {
			err = restart(ctx)
		}
	default:
		err = errors.New("unknown helper action")
	}
	h.complete(err)
}

func stopRuntimeForHelpers(ctx context.Context, profile string, supervisor *orcad.Supervisor) error {
	meta, err := orcad.ReadRuntimeMetadata(profile)
	if err != nil || !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
		return nil
	}
	if err := supervisor.ShutdownRuntime(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
		select {
		case <-ctx.Done():
			return errors.New("Orcad did not stop; downloaded helpers were kept")
		case <-ticker.C:
		}
	}
	return nil
}
