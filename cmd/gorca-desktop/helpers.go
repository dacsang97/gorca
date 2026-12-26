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
	"github.com/egoist/mygo"
)

var errRuntimeUpdateBusy = errors.New("Orcad deferred the update")

// restartOverdueAfter is how long an update may wait for Orcad before the main window says so.
// Shorter waits stay quiet: they end by themselves.
const restartOverdueAfter = 10 * time.Minute

func helperGeneration(set orcahelpers.Set) string {
	if set.WebRoot != "" {
		return filepath.Base(filepath.Dir(set.WebRoot))
	}
	if set.PtyHost != "" {
		return filepath.Base(filepath.Dir(set.PtyHost))
	}
	return ""
}

type desktopHelpers struct {
	manager *orcahelpers.Manager
	profile string
	image   string
	publish func(settings.HelperStatus)
	mu      sync.Mutex
	status  settings.HelperStatus
	// Pin the failed stop, not whichever daemon happens to publish next.
	stopTarget *orcad.RuntimeMetadata
	// busySince is when Orcad first deferred the update that still waits.
	busySince time.Time
}

func (h *desktopHelpers) refresh() {
	set, err := h.manager.Current()
	h.publishCurrent(set, err)
}

func (h *desktopHelpers) publishCurrent(set orcahelpers.Set, err error) {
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
	if err == nil {
		h.status.Installed = set.Version
		h.status.HelpersOutdated = meta != nil && !runtimeUsesHelpers(meta, set)
		h.status.RestartRequired = h.status.HelpersOutdated || h.status.CoreOutdated
	} else {
		h.status.RestartRequired = h.status.CoreOutdated
	}
	if !h.status.RestartRequired {
		h.status.BusyRefused, h.status.BusyReason, h.busySince = false, "", time.Time{}
	}
	h.status.RestartOverdue = !h.busySince.IsZero() && time.Since(h.busySince) >= restartOverdueAfter
	h.status.ForceTargetPID = 0
	if target := h.stopTarget; target != nil && (h.status.RestartFailed || h.status.BusyRefused) && orcad.IsSameLiveProcess(target.PID, target.StartedAt) {
		h.status.ForceTargetPID = target.PID
	}
	h.publish(h.status)
}

func (h *desktopHelpers) startup(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.status.Busy = true
	h.publish(h.status)
	// Ensure already verified the entire generation. Do not hash it again
	// just to populate the status shown in Settings.
	set, err := h.manager.Ensure(ctx)
	h.status.Busy, h.status.Error = false, ""
	if err != nil {
		h.status.Error = err.Error()
	}
	h.publishCurrent(set, err)
	return err
}

func (h *desktopHelpers) complete(err error) {
	h.status.Busy, h.status.Error = false, ""
	h.status.Operation = ""
	if errors.Is(err, errRuntimeUpdateBusy) {
		h.status.BusyRefused = true
		h.status.BusyReason = strings.TrimSpace(strings.TrimPrefix(err.Error(), errRuntimeUpdateBusy.Error()+":"))
		if h.busySince.IsZero() {
			h.busySince = time.Now()
		}
	} else if err != nil {
		h.status.Error = err.Error()
	} else {
		h.status.BusyRefused = false
		if !h.status.RestartFailed {
			h.stopTarget = nil
		}
	}
	h.refresh()
}

func (h *desktopHelpers) connectionFailed(sup *orcad.Supervisor, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.stopTarget = sup.UnconfirmedRuntime()
	if h.stopTarget == nil {
		h.stopTarget, _ = liveHelperRuntime(h.profile)
	}
	h.status.RestartFailed = true
	h.complete(err)
}

func (h *desktopHelpers) run(parent context.Context, action string, restart func(context.Context) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if parent.Err() != nil || (action == "auto-restart" && !h.status.RestartRequired) {
		return
	}
	if action == "force-restart" && h.status.ForceTargetPID == 0 {
		return // a queued click must not stop a replacement runtime
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	h.status.Busy, h.status.Error = true, ""
	h.status.BusyRefused = false
	if action == "restart" || action == "force-restart" || action == "auto-restart" {
		h.status.RestartFailed = false
	}
	h.status.Operation = action
	if action == "install" && h.status.Installed != "" {
		switch {
		case h.status.Available != "" && h.status.Available != h.status.Installed:
			h.status.Operation = "download"
		default:
			h.status.Operation = "repair"
		}
	}
	h.publish(h.status)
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
			h.publish(h.status)
			err = restart(ctx)
			h.status.RestartFailed = err != nil && !errors.Is(err, errRuntimeUpdateBusy)
		}
	case "auto-restart", "restart", "force-restart":
		err = restart(ctx)
		h.status.RestartFailed = err != nil && !errors.Is(err, errRuntimeUpdateBusy)
	default:
		err = errors.New("unknown helper action")
	}
	h.complete(err)
}

// retryDeferredUpdates retries only a genuine busy refusal, at a bounded rate.
// Other failures remain available in Settings for an explicit retry or force.
func (h *desktopHelpers) retryDeferredUpdates(ctx context.Context, restart func(string)) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.mu.Lock()
			retry := h.status.BusyRefused && h.status.RestartRequired && !h.status.Busy
			h.mu.Unlock()
			if retry {
				restart("auto-restart")
			}
		}
	}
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
	// Check reads the release feed only. Never hold up a user-requested
	// restart on a background HTTP request.
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	available, err := h.manager.Check(ctx)
	if err != nil || available == "" || !h.mu.TryLock() {
		return
	}
	defer h.mu.Unlock()
	if available == h.status.Available {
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

func (h *desktopHelpers) restartIncumbent(force bool) (*orcad.RuntimeMetadata, error) {
	live, err := liveHelperRuntime(h.profile)
	if !force || h.stopTarget == nil {
		return live, err
	}
	target := h.stopTarget
	if orcad.IsSameLiveProcess(target.PID, target.StartedAt) {
		return target, nil // supervisor independently verifies it before signaling
	}
	if live != nil {
		return nil, errors.New("Orcad was replaced after the failed restart; retry the update to reconnect")
	}
	return nil, err
}

func runtimeImagePending(meta *orcad.RuntimeMetadata, image string) bool {
	return meta != nil && image != "" && meta.RuntimeImageSHA256 != image
}

func connectHelperRuntime(ctx context.Context, start func(context.Context) (*orcad.RuntimeInfo, error), set orcahelpers.Set, image string, opts orcarpc.ConnectOptions) (*orcarpc.Client, state.RuntimeStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	startExpected := func(ctx context.Context) (*orcad.RuntimeInfo, error) {
		return start(context.WithValue(ctx, helperRestartGenerationKey{}, helperGeneration(set)))
	}
	info, err := startExpected(ctx)
	if err != nil {
		return nil, state.RuntimeStatus{}, err
	}
	status := localRuntimeStatus(info)
	opts.RuntimeInfo = info
	var mismatch error
	if !runtimeUsesHelpers(info.Metadata, set) || runtimeImagePending(info.Metadata, image) {
		mismatch = errors.New("live Orcad does not match the requested runtime image and helpers")
	}
	opts.EnsureRuntime = func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
		info, err := startExpected(ctx)
		if err != nil {
			return nil, err
		}
		return info.Metadata, nil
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
	// PendingHelperPTY is only published by legacy single-host runtimes.
	if isNativePTYMarker(meta.HelperPTY) || isNativePTYMarker(meta.PendingHelperPTY) {
		return true
	}
	return meta.HelperPTY == set.PtyHost || meta.PendingHelperPTY == set.PtyHost
}

func isNativePTYMarker(v string) bool {
	return v == "native" || strings.HasSuffix(v, "/native") || strings.HasSuffix(v, `\native`)
}

// requestRuntimeUpdateRestart asks Orcad to stop so a new build can start.
// Only the guarded RPC may stop a runtime automatically.
func requestRuntimeUpdateRestart(ctx context.Context, meta *orcad.RuntimeMetadata) error {
	client, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		return err
	}
	defer client.Close()
	// Allow the admission drain (3s) and terminal inventory (2s) to both
	// finish, including time to deliver the acknowledgement.
	requestCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	if err := client.Call(requestCtx, "gorca.update.restartIfIdle", nil, nil); err != nil {
		var rpcErr *orcarpc.RPCError
		if errors.As(err, &rpcErr) {
			if rpcErr.Code == "update_busy" {
				return fmt.Errorf("%w: %s", errRuntimeUpdateBusy, rpcErr.Message)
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
