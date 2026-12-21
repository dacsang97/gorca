package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

func resolveRemoteCatalogRoot(goProfile string) (string, error) {
	if strings.TrimSpace(goProfile) != "" {
		if !orcad.HasCommittedMigration(goProfile) {
			return "", errors.New("gorca: complete profile migration in GOrca before connecting to saved remote servers")
		}
		return goProfile, nil
	}
	return orcad.ResolveUserDataDir()
}

func localLANAddress() (string, error) {
	if ip := orcad.DetectPrivateLANIPv4(); ip != "" {
		return ip, nil
	}
	return "", errors.New("no private LAN address available")
}

func savedForwards(root string) []byte {
	if !orcad.HasCommittedMigration(root) {
		return nil
	}
	raw, _ := orcad.ReadMirroredPairedPortForwards(root)
	return raw
}

// Only a workbench connection requests a binding and restores saved forwards.
// Background catalog probes never open listeners.
func connectSavedRemote(ctx context.Context, sup *orcad.Supervisor, goProfile, remoteID string, opts orcarpc.ConnectOptions, binding *remoteBinding) (*orcarpc.Client, state.RuntimeStatus, error) {
	var status state.RuntimeStatus
	status.BindMode = "paired"
	catalogRoot, err := resolveRemoteCatalogRoot(goProfile)
	if err != nil {
		return nil, status, err
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(catalogRoot)
	if err != nil {
		return nil, status, err
	}
	resolved, err := catalog.Resolve(remoteID)
	if err != nil {
		return nil, status, err
	}
	opts.RemoteHTTPClient = orcarpc.TailnetHTTPClient(resolved.URL, catalogRoot, func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
		info, err := sup.Start(ctx)
		if err != nil {
			return nil, err
		}
		return info.Metadata, nil
	})
	resolved.HTTPClient = opts.RemoteHTTPClient
	for _, remote := range catalog.Summaries() {
		if remote.ID == strings.TrimPrefix(remoteID, "id:") {
			status.BindHost = remote.Host
			break
		}
	}
	client, err := catalog.ConnectResolved(ctx, resolved, opts)
	if err != nil {
		// Never silently fall back to local runtime when a saved Remote Orca Server fails!
		return nil, status, err
	}
	status.RuntimeID = client.RuntimeID
	if binding != nil {
		rawPF := savedForwards(catalogRoot)
		*binding = bindingFor(resolved, rawPF)
		if len(rawPF) > 0 {
			if pfSess, pfErr := orcarpc.RestoreSavedPortForwards(ctx, resolved, client.Capabilities, rawPF); pfErr == nil {
				client.PortForwards = pfSess
			}
		}
	}
	return client, status, nil
}

func localRuntimeStatus(info *orcad.RuntimeInfo) state.RuntimeStatus {
	return state.RuntimeStatus{
		Owned:       info.Owned,
		Bundled:     info.Bundled,
		PID:         info.PID,
		RuntimeID:   info.Metadata.RuntimeID,
		UserDataDir: info.UserDataDir,
		BindHost:    info.BindHost,
		BindMode:    string(info.BindMode),
	}
}

func connectRuntime(ctx context.Context, sup *orcad.Supervisor, goProfile, remoteID string, opts orcarpc.ConnectOptions, binding *remoteBinding) (*orcarpc.Client, state.RuntimeStatus, error) {
	if remoteID != "" {
		return connectSavedRemote(ctx, sup, goProfile, remoteID, opts, binding)
	}
	info, err := startLocalRuntime(ctx, sup.Start)
	if err != nil {
		return nil, state.RuntimeStatus{}, err
	}
	status := localRuntimeStatus(info)
	opts.RuntimeInfo = info
	if opts.EnsureRuntime == nil && sup != nil {
		opts.EnsureRuntime = func(ensureCtx context.Context) (*orcad.RuntimeMetadata, error) {
			restarted, sErr := sup.Start(ensureCtx)
			if sErr != nil || restarted == nil {
				return nil, sErr
			}
			return restarted.Metadata, nil
		}
	}
	client, err := orcarpc.Connect(ctx, opts)
	return client, status, err
}

// A live incumbent can outlast one startup probe while finishing an update.
// Wait for that owner, not for arbitrary exit-78 configuration failures.
func startLocalRuntime(ctx context.Context, start func(context.Context) (*orcad.RuntimeInfo, error)) (*orcad.RuntimeInfo, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := start(ctx)
		if !errors.Is(err, orcad.ErrInstanceLockHeld) || ctx.Err() != nil {
			return info, err
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, errors.Join(err, ctx.Err())
		case <-timer.C:
		}
	}
}
