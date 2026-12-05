package main

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

func resolveRemoteCatalogRoot(goProfile string) (string, error) {
	if strings.TrimSpace(goProfile) != "" {
		if !profile.HasCommittedMigration(goProfile) {
			return "", errors.New("gorca: complete profile migration in GOrca before connecting to saved remote servers")
		}
		return goProfile, nil
	}
	return orcad.ResolveUserDataDir()
}
func localLANAddress() (string, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addresses {
			ip, _, err := net.ParseCIDR(addr.String())
			if err == nil && ip.To4() != nil && ip.IsPrivate() {
				return ip.String(), nil
			}
		}
	}
	return "", errors.New("no private LAN address available")
}

func connectSavedRemote(ctx context.Context, sup *orcad.Supervisor, goProfile, remoteID string, opts orcarpc.ConnectOptions, restoreForwards bool) (*orcarpc.Client, state.RuntimeStatus, error) {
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
	resolved, rErr := catalog.Resolve(remoteID)
	if rErr == nil {
		opts.RemoteHTTPClient = orcarpc.TailnetHTTPClient(resolved.URL, catalogRoot, func(ctx context.Context) (*orcad.RuntimeMetadata, error) {
			info, err := sup.Start(ctx)
			if err != nil {
				return nil, err
			}
			return info.Metadata, nil
		})
		resolved.HTTPClient = opts.RemoteHTTPClient
	}
	for _, remote := range catalog.Summaries() {
		if remote.ID == strings.TrimPrefix(remoteID, "id:") {
			status.BindHost = remote.Host
			break
		}
	}
	client, err := catalog.Connect(ctx, remoteID, opts)
	if err != nil {
		// Never silently fall back to local runtime when a saved Remote Orca Server fails!
		return nil, status, err
	}
	status.RuntimeID = client.RuntimeID
	if restoreForwards && rErr == nil && profile.HasCommittedMigration(catalogRoot) {
		if pStore, sErr := profile.OpenCandidateStore(ctx, catalogRoot); sErr == nil {
			if rawPF, dErr := pStore.ReadRawDomain(ctx, "pairedPortForwards"); dErr == nil && len(rawPF) > 0 {
				if pfSess, pfErr := orcarpc.RestoreSavedPortForwards(ctx, resolved, client.Capabilities, rawPF); pfErr == nil {
					client.PortForwards = pfSess
				}
			}
		}
	}
	return client, status, nil
}

func connectRuntime(ctx context.Context, sup *orcad.Supervisor, goProfile, remoteID string, opts orcarpc.ConnectOptions) (*orcarpc.Client, state.RuntimeStatus, error) {
	if remoteID != "" {
		return connectSavedRemote(ctx, sup, goProfile, remoteID, opts, true)
	}
	var status state.RuntimeStatus
	info, err := sup.Start(ctx)
	if err != nil {
		return nil, status, err
	}
	status = state.RuntimeStatus{
		Owned:       info.Owned,
		Bundled:     info.Bundled,
		PID:         info.PID,
		RuntimeID:   info.Metadata.RuntimeID,
		UserDataDir: info.UserDataDir,
		BindHost:    info.BindHost,
		BindMode:    string(info.BindMode),
	}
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
