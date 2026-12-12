package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcahelpers"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/egoist/mygo"
)

var errRuntimeUpdateBusy = errors.New("Orcad has an active agent turn in progress")

func helperGeneration(set orcahelpers.Set) string {
	if set.WebRoot != "" {
		return filepath.Base(filepath.Dir(set.WebRoot))
	}
	return filepath.Base(filepath.Dir(set.PtyHost))
}

type desktopHelpers struct {
	manager *orcahelpers.Manager
	profile string
	image   string
	app     *shell.App
	mu      sync.Mutex
	status  settings.HelperStatus
}

func (h *desktopHelpers) refresh() {
	set, err := h.manager.Current()
	h.status.Installed, h.status.RestartRequired = "", false
	h.status.CoreOutdated, h.status.HelpersOutdated = false, false
	h.status.CoreVersion, h.status.CorePID = "", 0
	if v := mygo.App.Version(); v != "" {
		h.status.DesktopVersion = v
	}
	meta, _ := liveHelperRuntime(h.profile)
	if meta != nil {
		if len(meta.RuntimeImageSHA256) >= 8 {
			h.status.CoreVersion = meta.RuntimeImageSHA256[:8]
		} else if meta.RuntimeImageSHA256 != "" {
			h.status.CoreVersion = meta.RuntimeImageSHA256
		}
		h.status.CorePID = meta.PID
		h.status.CoreOutdated = runtimeImagePending(meta, h.image)
	}
	h.status.TerminalHostStale = meta != nil && meta.StalePTYHost
	if err == nil {
		h.status.Installed = set.Version
		h.status.HelpersOutdated = meta != nil && !runtimeUsesHelpers(meta, set)
		h.status.RestartRequired = h.status.HelpersOutdated || h.status.CoreOutdated
	} else {
		h.status.RestartRequired = h.status.CoreOutdated
	}
	if !h.status.RestartRequired {
		h.status.BusyRefused = false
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
	h.status.Operation = ""
	if errors.Is(err, errRuntimeUpdateBusy) {
		h.status.BusyRefused = true
		h.status.Error = err.Error()
	} else if err != nil {
		h.status.Error = err.Error()
	} else {
		h.status.BusyRefused = false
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
	h.status.BusyRefused = false
	h.status.Operation = action
	if action == "install" && h.status.Installed != "" {
		switch {
		case h.status.Available != "" && h.status.Available != h.status.Installed:
			h.status.Operation = "download"
		default:
			h.status.Operation = "repair"
		}
	}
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
			h.status.Installed = set.Version
			h.status.Operation = "restart"
			h.app.SetHelperStatus(h.status)
			restartErr := restart(ctx)
			if errors.Is(restartErr, errRuntimeUpdateBusy) {
				// Download succeeded; defer restart cleanly until the active turn finishes.
				h.status.BusyRefused = true
			} else {
				err = restartErr
			}
		}
	case "auto-restart":
		restartErr := restart(ctx)
		if errors.Is(restartErr, errRuntimeUpdateBusy) {
			// Quietly defer auto-apply when an agent turn is in progress.
			h.status.BusyRefused = true
		} else if restartErr != nil {
			err = nil // Keep auto-restart non-intrusive on startup; pill remains visible.
		}
	case "restart", "force-restart", "restart-terminal-host":
		err = restart(ctx)
	default:
		err = errors.New("unknown helper action")
	}
	h.complete(err)
}

// helperCheckInterval is how often a running GOrca looks for a newer helper
// release, so the update notice shows without opening Settings.
const helperCheckInterval = 6 * time.Hour

// watchReleases checks for a newer helper release in the background, first
// shortly after launch and then every helperCheckInterval. It skips a round
// while another helper action runs and keeps a failed check quiet: only a
// check the user asks for reports its error.
func (h *desktopHelpers) watchReleases(ctx context.Context, first time.Duration) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		h.checkQuietly(ctx)
		timer.Reset(helperCheckInterval)
	}
}

func (h *desktopHelpers) checkQuietly(parent context.Context) {
	if !h.mu.TryLock() {
		return
	}
	defer h.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	available, err := h.manager.Check(ctx)
	if err != nil || available == "" || available == h.status.Available {
		return
	}
	h.status.Available = available
	h.refresh()
}

func liveHelperRuntime(profile string) (*orcad.RuntimeMetadata, error) {
	meta, err := orcad.ReadRuntimeMetadata(profile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
		return nil, nil
	}
	return meta, nil
}

func runtimeImagePending(meta *orcad.RuntimeMetadata, image string) bool {
	return meta != nil && image != "" && meta.RuntimeImageSHA256 != image
}

func connectHelperRuntime(ctx context.Context, start func(context.Context) (*orcad.RuntimeInfo, error), set orcahelpers.Set, image, credentialDir string, logger func(string, ...any)) (*orcarpc.Client, state.RuntimeStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	startExpected := func(ctx context.Context) (*orcad.RuntimeInfo, error) {
		return start(context.WithValue(ctx, helperRestartGenerationKey{}, helperGeneration(set)))
	}
	info, err := startExpected(ctx)
	if err != nil {
		return nil, state.RuntimeStatus{}, err
	}
	status := state.RuntimeStatus{
		Owned:       info.Owned,
		Bundled:     info.Bundled,
		PID:         info.PID,
		RuntimeID:   info.Metadata.RuntimeID,
		UserDataDir: info.UserDataDir,
		BindHost:    info.BindHost,
		BindMode:    string(info.BindMode),
	}
	opts := orcarpc.ConnectOptions{RuntimeInfo: info, CredentialDir: credentialDir, Logger: logger}
	var mismatch error
	if !runtimeUsesHelpers(info.Metadata, set) || (image != "" && info.Metadata.RuntimeImageSHA256 != image) {
		mismatch = errors.New("live Orcad does not match the requested runtime image and helpers")
	} else {
		opts.EnsureRuntime = func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
			info, err := startExpected(ctx)
			if err != nil {
				return nil, err
			}
			return info.Metadata, nil
		}
	}
	// A verified runtime is safe to reattach to even if it did not apply
	// the update. Report that mismatch without requesting another restart.
	client, err := orcarpc.Connect(ctx, opts)
	if err != nil {
		return nil, status, errors.Join(mismatch, err)
	}
	return client, status, mismatch
}

func runtimeUsesHelpers(meta *orcad.RuntimeMetadata, set orcahelpers.Set) bool {
	if meta == nil {
		return false
	}
	if meta.HelperGeneration != helperGeneration(set) {
		return false
	}
	// Pure-Go native PTY mode (active or pending takeover while older busy
	// terminals finish) no longer requires matching an external Rust PTY path.
	if isNativePTYMarker(meta.HelperPTY) || isNativePTYMarker(meta.PendingHelperPTY) {
		return true
	}
	// A busy older PTY host is kept so live terminals survive the update; the
	// new host is already configured and takes over when they close.
	return meta.HelperPTY == set.PtyHost || meta.PendingHelperPTY == set.PtyHost
}

func isNativePTYMarker(v string) bool {
	return v == "native" || strings.HasSuffix(v, "/native") || strings.HasSuffix(v, `\native`)
}

// requestRuntimeUpdateRestart asks Orcad to stop so a new build can start.
// With force, a refusal falls back to orcad.control.stop, which every Orcad
// accepts while busy; the detached PTY host keeps live terminals running
// across it, but agent turns in progress inside Orcad are interrupted.
func requestRuntimeUpdateRestart(ctx context.Context, meta *orcad.RuntimeMetadata, force bool) error {
	client, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		return err
	}
	defer client.Close()
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Call(requestCtx, "gorca.update.restartIfIdle", nil, nil); err != nil {
		var rpcErr *orcarpc.RPCError
		if errors.As(err, &rpcErr) {
			if rpcErr.Code == "update_busy" && !force {
				return fmt.Errorf("%w: %s", errRuntimeUpdateBusy, rpcErr.Message)
			}
			if rpcErr.Code == "method_not_found" || (force && rpcErr.Code == "update_busy") {
				stopCtx, cancelStop := context.WithTimeout(ctx, 5*time.Second)
				defer cancelStop()
				if stopErr := client.Call(stopCtx, "orcad.control.stop", nil, nil); stopErr != nil {
					return fmt.Errorf("Orcad refused the update stop: %w", stopErr)
				}
				return nil
			}
		}
		return fmt.Errorf("Orcad refused the update restart: %w", err)
	}
	return nil
}

func awaitRuntimeUpdateExit(ctx context.Context, meta *orcad.RuntimeMetadata) error {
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

type helperRestartGenerationKey struct{}
