package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

type persistedLocalCredential struct {
	DeviceID     string `json:"deviceId"`
	DeviceToken  string `json:"deviceToken"`
	PublicKeyB64 string `json:"publicKeyB64"`
	UserDataDir  string `json:"userDataDir"`
}

// Client is Gorca's narrow Strangler Fig wire client speaking Orca's official dual transport:
// Local owner Unix/Named Pipe NDJSON + single-mode E2EE v2 (aes-256-gcm) WebSocket + terminal.multiplex.
type Client struct {
	Local        *LocalClient
	WS           *WSClient
	Mux          *TerminalMultiplexer
	PortForwards *PortForwardSession
	// Loopback forwards a paired server's localhost ports here on demand;
	// nil for this computer's own runtime.
	Loopback *LoopbackForwards

	RuntimeID     string
	UserDataDir   string
	DeviceID      string
	WSEndpoint    string
	Capabilities  []string
	InitialStatus *StatusResult
}

type ConnectOptions struct {
	RuntimeInfo      *orcad.RuntimeInfo
	CredentialDir    string // Gorca-local dir (mygo.PathUserData) for persisted local desktop runtime cred
	ClientID         string
	EnsureRuntime    func(context.Context) (*orcad.RuntimeMetadata, error)
	RemoteHTTPClient *http.Client // optional transport for a saved remote, not the local runtime
	DisableReconnect bool
	ConnectTimeout   time.Duration
	OnConnected      func()
	OnDisconnected   func(err error)
	Logger           func(format string, args ...any)
}

// Connect establishes both local NDJSON and E2EE v2 WebSocket connections to orcad.
// It reuses a persisted loopback `reach: "this-computer"` credential across restarts
// so orca-devices.json never bloats and loopback-pinned orcad never widens to 0.0.0.0.
func Connect(ctx context.Context, opts ConnectOptions) (*Client, error) {
	if opts.RuntimeInfo == nil || opts.RuntimeInfo.Metadata == nil {
		return nil, errors.New("orcarpc: missing RuntimeInfo metadata")
	}
	meta := opts.RuntimeInfo.Metadata
	local, err := NewLocalClientFromMetadata(meta)
	if err != nil {
		return nil, errors.New("orcarpc: orca-runtime.json has no unix or named-pipe transport")
	}
	local.SetUserDataRoot(opts.RuntimeInfo.UserDataDir)
	if opts.EnsureRuntime != nil {
		local.SetEnsureRuntime(opts.EnsureRuntime)
	}

	wsEndpoint := ""
	if wsTr, ok := meta.FindTransport("websocket"); ok {
		wsEndpoint = wsTr.Endpoint
	} else if opts.RuntimeInfo.Readiness != nil && opts.RuntimeInfo.Readiness.BoundEndpoint != "" {
		wsEndpoint = opts.RuntimeInfo.Readiness.BoundEndpoint
	}
	wsEndpoint = normalizeLocalWSEndpoint(wsEndpoint)
	if wsEndpoint == "" {
		return nil, errors.New("orcarpc: could not determine websocket endpoint from runtime metadata")
	}

	allowUnpatchedFallback := !opts.RuntimeInfo.Owned
	credDir := opts.CredentialDir
	if credDir == "" {
		credDir = filepath.Join(opts.RuntimeInfo.UserDataDir, ".gorca")
	}
	cred, err := loadOrProvisionLocalCredential(ctx, local, credDir, opts.RuntimeInfo.UserDataDir, wsEndpoint, allowUnpatchedFallback)
	if err != nil {
		return nil, err
	}

	pinnedPub, err := DecodeBase64Key32(cred.PublicKeyB64)
	if err != nil {
		return nil, fmt.Errorf("orcarpc: invalid desktop public key: %w", err)
	}

	resolveWSEndpoint := func() string {
		if opts.RuntimeInfo != nil && opts.RuntimeInfo.UserDataDir != "" {
			if m, mErr := orcad.ReadRuntimeMetadata(opts.RuntimeInfo.UserDataDir); mErr == nil && m != nil {
				if tr, ok := m.FindTransport("websocket"); ok && tr.Endpoint != "" {
					if norm := normalizeLocalWSEndpoint(tr.Endpoint); norm != "" {
						return norm
					}
				}
			}
		}
		return wsEndpoint
	}

	clientCaps := desktopClientCapabilities(isLoopbackEndpoint(wsEndpoint))

	// The runtime can drop this credential while the desktop stays connected, e.g. when it takes
	// over Orca's identity and paired devices; reconnects then pair again over the owner socket.
	reauthorize := func(ctx context.Context) (string, []byte, error) {
		_ = os.Remove(credentialPath(credDir))
		fresh, err := provisionLocalCredential(ctx, local, credDir, opts.RuntimeInfo.UserDataDir, resolveWSEndpoint(), allowUnpatchedFallback)
		if err != nil {
			return "", nil, err
		}
		pub, err := DecodeBase64Key32(fresh.PublicKeyB64)
		if err != nil {
			return "", nil, fmt.Errorf("orcarpc: invalid desktop public key: %w", err)
		}
		return fresh.DeviceToken, pub, nil
	}
	newWS := func(token string, pub []byte) *WSClient {
		return NewWSClient(WSClientConfig{
			Endpoint:           wsEndpoint,
			ResolveEndpoint:    resolveWSEndpoint,
			DeviceToken:        token,
			PinnedDesktopPub:   pub,
			ClientCapabilities: clientCaps,
			OnConnected:        opts.OnConnected,
			OnDisconnected:     opts.OnDisconnected,
			Logger:             opts.Logger,
			Reauthorize:        reauthorize,
		})
	}

	ws := newWS(cred.DeviceToken, pinnedPub)
	if err := ws.Connect(ctx); err != nil {
		// If stored credential was revoked or key rotated, re-provision once cleanly.
		if removeErr := os.Remove(credentialPath(credDir)); removeErr == nil {
			cred, perr := provisionLocalCredential(ctx, local, credDir, opts.RuntimeInfo.UserDataDir, wsEndpoint, allowUnpatchedFallback)
			if perr != nil {
				return nil, fmt.Errorf("orcarpc: ws connect failed (%w); reprovision failed: %v", err, perr)
			}
			pinnedPub, _ = DecodeBase64Key32(cred.PublicKeyB64)
			ws = newWS(cred.DeviceToken, pinnedPub)
			if err2 := ws.Connect(ctx); err2 != nil {
				return nil, err2
			}
		} else {
			return nil, err
		}
	}

	clientID := opts.ClientID
	if clientID == "" {
		clientID = "gorca-" + cred.DeviceID
	}
	mux := NewTerminalMultiplexer(ws, clientID)

	var caps []string
	var initialStatus *StatusResult
	statusCtx, cancelStatus := context.WithTimeout(ctx, 5*time.Second)
	var status StatusResult
	if err := ws.Call(statusCtx, "status.get", map[string]any{}, &status); err == nil {
		caps = slices.Clone(status.Capabilities)
		stCopy := status
		initialStatus = &stCopy
	}
	cancelStatus()

	return &Client{
		Local:         local,
		WS:            ws,
		Mux:           mux,
		RuntimeID:     meta.RuntimeID,
		UserDataDir:   opts.RuntimeInfo.UserDataDir,
		DeviceID:      cred.DeviceID,
		WSEndpoint:    wsEndpoint,
		Capabilities:  caps,
		InitialStatus: initialStatus,
	}, nil
}

func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	if c.PortForwards != nil {
		_ = c.PortForwards.Close()
	}
	if c.Loopback != nil {
		_ = c.Loopback.Close()
	}
	if c.Mux != nil {
		c.Mux.Close()
	}
	if c.Local != nil {
		_ = c.Local.Close()
	}
	if c.WS != nil {
		return c.WS.Close()
	}
	return nil
}

func isLocalOwnerOnlyMethod(method string) bool {
	if strings.HasPrefix(method, "pairing.") {
		switch method {
		case "pairing.delegatedMobileDevice.sync",
			"pairing.delegatedMobileDevices.sync",
			"pairing.delegatedMobileDevice.createOffer",
			"pairing.registerDeviceKey",
			"pairing.exchangeTicket",
			"pairing.declareOrcaAccount":
			return false
		}
		return true
	}
	if strings.HasPrefix(method, "profile.") && method != "profile.list" {
		return true
	}
	if strings.HasPrefix(method, "gorca.agentHooks.") || strings.HasPrefix(method, "gorca.orchestrationSkill.") || method == "orcad.control.stop" || isTailnetOwnerMethod(method) || isDeveloperOwnerMethod(method) {
		return true
	}
	return false
}

func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if c == nil {
		return errors.New("orcarpc: client is nil")
	}
	if isLocalOwnerOnlyMethod(method) {
		if c.Local != nil {
			return c.Local.Call(ctx, method, params, out)
		}
		return ErrOwnerLocalUnavailable
	}
	if c.WS != nil && c.WS.IsConnected() {
		return c.WS.Call(ctx, method, params, out)
	}
	if c.Local != nil {
		return c.Local.Call(ctx, method, params, out)
	}
	return errors.New("orcarpc: no connected transport")
}

func credentialPath(credDir string) string {
	return filepath.Join(credDir, "gorca-local-cred.json")
}

// normalizeLocalWSEndpoint rewrites wildcard bind addresses (0.0.0.0, ::) into 127.0.0.1
// so local WebSocket dials succeed reliably on both macOS and Windows.
func normalizeLocalWSEndpoint(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := u.Hostname()
	if host == "0.0.0.0" || host == "::" || host == "" {
		port := u.Port()
		if port != "" {
			u.Host = "127.0.0.1:" + port
		} else {
			u.Host = "127.0.0.1"
		}
		return u.String()
	}
	return raw
}

func isLoopbackEndpoint(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func loadOrProvisionLocalCredential(
	ctx context.Context,
	local *LocalClient,
	credDir, userDataDir, wsEndpoint string,
	allowUnpatchedFallback bool,
) (*persistedLocalCredential, error) {
	if b, err := os.ReadFile(credentialPath(credDir)); err == nil {
		var cred persistedLocalCredential
		if json.Unmarshal(b, &cred) == nil &&
			cred.DeviceToken != "" &&
			cred.PublicKeyB64 != "" &&
			cred.UserDataDir == userDataDir {
			return &cred, nil
		}
	}
	return provisionLocalCredential(ctx, local, credDir, userDataDir, wsEndpoint, allowUnpatchedFallback)
}

func provisionLocalCredential(
	ctx context.Context,
	local *LocalClient,
	credDir, userDataDir, wsEndpoint string,
	allowUnpatchedFallback bool,
) (*persistedLocalCredential, error) {
	// Always request loopback reach='this-computer' first so Gorca-owned patched orcad
	// never widens a loopback listener to 0.0.0.0.
	grantDesktop := true
	res, err := local.CreatePairingOffer(ctx, CreatePairingOfferParams{
		Scope:               "runtime",
		Address:             "127.0.0.1",
		Reach:               "this-computer",
		GrantDesktopControl: &grantDesktop,
	})
	if err != nil && allowUnpatchedFallback {
		// Attached to an externally running unpatched stock Orca Desktop whose strict Zod schema
		// does not yet declare the `reach` field: retry without `reach`.
		res, err = local.CreatePairingOffer(ctx, CreatePairingOfferParams{
			Scope:               "runtime",
			Address:             "127.0.0.1",
			GrantDesktopControl: &grantDesktop,
		})
		if err != nil || (res != nil && !res.Available) {
			if res2, err2 := local.CreatePairingOffer(ctx, CreatePairingOfferParams{
				Scope:               "runtime",
				GrantDesktopControl: &grantDesktop,
			}); err2 == nil && res2 != nil && res2.Available {
				res, err = res2, nil
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("orcarpc: provision local desktop credential: %w", err)
	}
	if !res.Available || res.PairingURL == "" {
		return nil, fmt.Errorf("orcarpc: local runtime pairing unavailable (%s): %s", res.Reason, res.Guidance)
	}
	offer, err := DecodePairingOffer(res.PairingURL)
	if err != nil {
		return nil, err
	}
	cred := &persistedLocalCredential{
		DeviceID:     firstNonEmpty(res.DeviceID, offer.PairedDeviceID, "gorca-local"),
		DeviceToken:  offer.DeviceToken,
		PublicKeyB64: offer.PublicKeyB64,
		UserDataDir:  userDataDir,
	}
	if b, merr := json.MarshalIndent(cred, "", "  "); merr == nil {
		_ = orcad.WritePrivateFileAtomic(credentialPath(credDir), b)
	}
	return cred, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// desktopClientCapabilities is what GOrca's own UI connects with: the web runtime client's, plus
// the one that keeps its chat on the item/delta/end frames it reads.
func desktopClientCapabilities(loopback bool) []string {
	caps := WebRuntimeClientCapabilities
	if loopback {
		caps = LoopbackRuntimeClientCapabilities
	}
	return append(slices.Clone(caps), LegacyAgentSessionFramesCapability)
}
