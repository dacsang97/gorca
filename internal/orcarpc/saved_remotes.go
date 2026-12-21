package orcarpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

const remoteCatalogLimit = 1 << 20

type SavedRemoteSummary struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Host               string `json:"host,omitempty"`
	HostPlatform       string `json:"hostPlatform,omitempty"`
	HostKeyFingerprint string `json:"hostKeyFingerprint,omitempty"`
	Unavailable        string `json:"unavailable,omitempty"`
}

// UnreadableEnvironmentRecord preserves future or schema-unknown entries from `orca-environments.json` verbatim.
type UnreadableEnvironmentRecord struct {
	ID  string          `json:"id,omitempty"`
	Raw json.RawMessage `json:"raw"`
}

// SavedRemoteCatalog holds parsed outgoing servers plus verbatim unreadable records from `orca-environments.json`
// and `orca-environment-sidecar.json` so newer-version entries never break loading or get dropped on rewrite.
type SavedRemoteCatalog struct {
	entries            []savedRemote
	Unreadable         []UnreadableEnvironmentRecord
	UnreadableSidecars map[string]json.RawMessage
}

// ResolvedRemoteEnvironment exposes connection details for an available saved remote server (used by port-forward restore).
type ResolvedRemoteEnvironment struct {
	ID                 string
	Name               string
	URL                string
	DeviceToken        string
	PinnedDesktopPub   []byte
	PublicKeyB64       string
	HostKeyFingerprint string
	PairedDeviceID     string
	HTTPClient         *http.Client
}

type savedRemote struct {
	summary      SavedRemoteSummary
	url          string
	token        string
	pin          []byte
	publicKeyB64 string
	device       string
}

type environmentBinding struct {
	CreatedAt           *float64 `json:"createdAt"`
	PairingRevision     *float64 `json:"pairingRevision"`
	PreferredEndpointID string   `json:"preferredEndpointId"`
}

type savedEnvironment struct {
	environmentBinding
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Source               string          `json:"source"`
	DeviceID             string          `json:"pairedDeviceId"`
	ConnectionDependency string          `json:"connectionDependency"`
	HostPlatform         json.RawMessage `json:"hostPlatform"`
	Endpoints            []struct {
		ID       string `json:"id"`
		Kind     string `json:"kind"`
		Endpoint string `json:"endpoint"`
		Token    string `json:"deviceToken"`
		Key      string `json:"publicKeyB64"`
	} `json:"endpoints"`
}

type environmentOverlay struct {
	Binding              environmentBinding `json:"binding"`
	PendingBinding       environmentBinding `json:"pendingBinding"`
	PairingRevisionFloor *float64           `json:"pairingRevisionFloor"`
	SSH                  json.RawMessage    `json:"sshAccess"`
	Managed              json.RawMessage    `json:"orcadDeployment"`
	PendingOperation     json.RawMessage    `json:"pendingSshAccessOperation"`
}

// HostKeyFingerprint computes `sha256(utf8(publicKeyB64)).hex[:32]` matching upstream
// `runtime-environment-host-key.ts` byte-for-byte.
func HostKeyFingerprint(publicKeyB64 string) string {
	if strings.TrimSpace(publicKeyB64) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(publicKeyB64))
	return hex.EncodeToString(sum[:])[:32]
}

// ReadSavedRemoteCatalog opens an Orca or Gorca profile root read-only and decodes `orca-environments.json`
// + `orca-environment-sidecar.json` with double-read consistency and per-record unreadable tolerance.
func ReadSavedRemoteCatalog(path string) (SavedRemoteCatalog, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return SavedRemoteCatalog{}, err
	}
	defer root.Close()
	const registryFile = "orca-environments.json"
	const sidecarFile = "orca-environment-sidecar.json"
	registry, err := readRemoteFile(root, registryFile)
	if err != nil {
		return SavedRemoteCatalog{}, err
	}
	sidecar, err := readRemoteFile(root, sidecarFile)
	if err != nil {
		return SavedRemoteCatalog{}, err
	}
	registryAfter, err := readRemoteFile(root, registryFile)
	if err != nil {
		return SavedRemoteCatalog{}, err
	}
	sidecarAfter, err := readRemoteFile(root, sidecarFile)
	if err != nil {
		return SavedRemoteCatalog{}, err
	}
	if !bytes.Equal(registry, registryAfter) || !bytes.Equal(sidecar, sidecarAfter) {
		return SavedRemoteCatalog{}, errors.New("Orca server catalog changed while reading; reopen the catalog")
	}
	return decodeSavedRemotes(registry, sidecar)
}

func readRemoteFile(root *os.Root, name string) ([]byte, error) {
	st, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > remoteCatalogLimit {
		return nil, fmt.Errorf("invalid Orca server catalog member: %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, remoteCatalogLimit+1))
	if err == nil && (len(data) == 0 || len(data) > remoteCatalogLimit) {
		return nil, fmt.Errorf("invalid Orca server catalog member size: %s", name)
	}
	return data, err
}

func decodeSavedRemotes(registry, sidecar []byte) (SavedRemoteCatalog, error) {
	var doc struct {
		Version      int               `json:"version"`
		Environments []json.RawMessage `json:"environments"`
	}
	if registry != nil && (json.Unmarshal(registry, &doc) != nil || doc.Version != 1 || doc.Environments == nil) {
		return SavedRemoteCatalog{}, errors.New("unreadable Orca server catalog")
	}
	var overlay struct {
		Version int                        `json:"version"`
		Entries map[string]json.RawMessage `json:"entries"`
	}
	if sidecar != nil && (json.Unmarshal(sidecar, &overlay) != nil || overlay.Version != 1 || overlay.Entries == nil) {
		return SavedRemoteCatalog{}, errors.New("unreadable Orca server catalog sidecar")
	}

	catalog := SavedRemoteCatalog{
		entries:            make([]savedRemote, 0, len(doc.Environments)),
		UnreadableSidecars: make(map[string]json.RawMessage),
	}

	// Pre-classify sidecar entries so unreadable future sidecar schemas are preserved and hide/refuse their env ID!
	parsedOverlays := make(map[string]environmentOverlay, len(overlay.Entries))
	for envID, rawSide := range overlay.Entries {
		var sideMap map[string]json.RawMessage
		var entry environmentOverlay
		if json.Unmarshal(rawSide, &sideMap) != nil || sideMap == nil || hasUnknownFutureSidecarFlag(sideMap) ||
			json.Unmarshal(rawSide, &entry) != nil || !entry.Binding.valid() {
			catalog.UnreadableSidecars[envID] = append(json.RawMessage(nil), rawSide...)
			continue
		}
		parsedOverlays[envID] = entry
	}

	ids := make(map[string]int)
	for _, raw := range doc.Environments {
		var rawObj map[string]json.RawMessage
		if json.Unmarshal(raw, &rawObj) != nil || rawObj == nil {
			catalog.Unreadable = append(catalog.Unreadable, UnreadableEnvironmentRecord{Raw: append(json.RawMessage(nil), raw...)})
			continue
		}
		// Upstream `runtime-environment-store-records.ts:82-89`: any item with a top-level `"kind"` property
		// or missing required `id`/`name` is set aside in `unreadable` rather than failing the whole catalog!
		if _, hasFutureKind := rawObj["kind"]; hasFutureKind {
			var probeID struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &probeID)
			catalog.Unreadable = append(catalog.Unreadable, UnreadableEnvironmentRecord{
				ID:  probeID.ID,
				Raw: append(json.RawMessage(nil), raw...),
			})
			continue
		}
		var linked savedEnvironment
		if json.Unmarshal(raw, &linked) != nil || linked.ID == "" || linked.Name == "" {
			var probeID struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(raw, &probeID)
			catalog.Unreadable = append(catalog.Unreadable, UnreadableEnvironmentRecord{
				ID:  probeID.ID,
				Raw: append(json.RawMessage(nil), raw...),
			})
			continue
		}
		if prior, ok := ids[linked.ID]; ok {
			catalog.entries[prior] = unavailableRemote(linked, "Duplicate saved server ID")
			continue
		}
		ids[linked.ID] = len(catalog.entries)
		if _, sidecarUnreadable := catalog.UnreadableSidecars[linked.ID]; sidecarUnreadable {
			catalog.entries = append(catalog.entries, unavailableRemote(linked, "Unreadable associated server state"))
			continue
		}
		entry, hasOverlay := parsedOverlays[linked.ID]
		catalog.entries = append(catalog.entries, resolveSavedRemote(linked, entry, hasOverlay))
	}
	return catalog, nil
}

func hasUnknownFutureSidecarFlag(m map[string]json.RawMessage) bool {
	if _, ok := m["futureSidecarSchema"]; ok {
		return true
	}
	allowed := map[string]bool{
		"binding": true, "pendingBinding": true, "runtimeId": true, "pairingRevisionFloor": true,
		"sshAccess": true, "pendingSshAccessOperation": true, "orcadDeployment": true,
		"orcadMigratedAt": true, "reconciliation": true,
	}
	for k := range m {
		if !allowed[k] {
			return true
		}
	}
	return false
}

func knownHostPlatform(platform string) string {
	switch platform {
	case "aix", "android", "darwin", "freebsd", "haiku", "linux", "openbsd", "sunos", "win32", "cygwin", "netbsd":
		return platform
	default:
		return ""
	}
}

func (env savedEnvironment) hostPlatform() string {
	var platform string
	_ = json.Unmarshal(env.HostPlatform, &platform)
	return knownHostPlatform(platform)
}

func unavailableRemote(env savedEnvironment, reason string) savedRemote {
	return savedRemote{summary: SavedRemoteSummary{ID: env.ID, Name: env.Name, HostPlatform: env.hostPlatform(), Unavailable: reason}}
}

func resolveSavedRemote(env savedEnvironment, entry environmentOverlay, hasOverlay bool) savedRemote {
	if env.CreatedAt == nil || env.PreferredEndpointID == "" {
		return unavailableRemote(env, "Incomplete saved pairing")
	}
	if env.PairingRevision == nil {
		env.PairingRevision = env.CreatedAt
	}
	if hasOverlay {
		// Upstream `overlayRuntimeEnvironmentSidecar` (`runtime-environment-sidecar.ts:153-214`):
		// only a sidecar whose binding or pendingBinding matches the stored environment is current,
		// and `pairingRevisionFloor` simply raises the effective revision floor (e.g. after unlinking
		// SSH access so the server uses its direct Tailscale/LAN endpoint) rather than invalidating it.
		if entry.Binding.equal(env.environmentBinding) || entry.PendingBinding.equal(env.environmentBinding) {
			if presentJSON(entry.SSH) || presentJSON(entry.Managed) || presentJSON(entry.PendingOperation) {
				return unavailableRemote(env, "This link needs an Orca-managed transport")
			}
		}
	}
	if env.ConnectionDependency != "" || (env.Source != "" && env.Source != "manual") {
		return unavailableRemote(env, "This link needs an Orca-managed transport")
	}
	var result savedRemote
	for _, endpoint := range env.Endpoints {
		if endpoint.ID != env.PreferredEndpointID {
			continue
		}
		if result.url != "" {
			return unavailableRemote(env, "Duplicate preferred endpoint")
		}
		u, err := url.Parse(endpoint.Endpoint)
		if err != nil || endpoint.Kind != "websocket" || u.User != nil || u.Fragment != "" || u.Hostname() == "" || u.Hostname() == "0.0.0.0" || u.Hostname() == "::" || (u.Scheme != "ws" && u.Scheme != "wss") {
			return unavailableRemote(env, "Invalid preferred endpoint")
		}
		pin, err := DecodeBase64Key32(endpoint.Key)
		if err != nil || endpoint.Token == "" {
			return unavailableRemote(env, "Invalid saved pairing credential")
		}
		fp := HostKeyFingerprint(endpoint.Key)
		result = savedRemote{
			summary: SavedRemoteSummary{
				ID:                 env.ID,
				Name:               env.Name,
				Host:               u.Host,
				HostPlatform:       env.hostPlatform(),
				HostKeyFingerprint: fp,
			},
			url:          u.String(),
			token:        endpoint.Token,
			pin:          pin,
			publicKeyB64: endpoint.Key,
			device:       env.DeviceID,
		}
	}
	if result.url == "" {
		return unavailableRemote(env, "Preferred endpoint missing")
	}
	return result
}

func presentJSON(p json.RawMessage) bool { return len(p) != 0 && string(p) != "null" }
func (b environmentBinding) valid() bool {
	return b.CreatedAt != nil && b.PairingRevision != nil && b.PreferredEndpointID != ""
}

func (b environmentBinding) equal(other environmentBinding) bool {
	return b.valid() && other.valid() && *b.CreatedAt == *other.CreatedAt && *b.PairingRevision == *other.PairingRevision && b.PreferredEndpointID == other.PreferredEndpointID
}

func (c SavedRemoteCatalog) Summaries() []SavedRemoteSummary {
	out := make([]SavedRemoteSummary, 0, len(c.entries))
	for _, remote := range c.entries {
		out = append(out, remote.summary)
	}
	return out
}

// Resolve returns the validated direct WebSocket parameters for `id`, or an error if missing/unavailable.
func (c SavedRemoteCatalog) Resolve(id string) (ResolvedRemoteEnvironment, error) {
	id = strings.TrimPrefix(id, "id:")
	for _, remote := range c.entries {
		if remote.summary.ID != id {
			continue
		}
		if remote.summary.Unavailable != "" {
			return ResolvedRemoteEnvironment{}, errors.New(remote.summary.Unavailable)
		}
		return ResolvedRemoteEnvironment{
			ID:                 remote.summary.ID,
			Name:               remote.summary.Name,
			URL:                remote.url,
			DeviceToken:        remote.token,
			PinnedDesktopPub:   append([]byte(nil), remote.pin...),
			PublicKeyB64:       remote.publicKeyB64,
			HostKeyFingerprint: remote.summary.HostKeyFingerprint,
			PairedDeviceID:     remote.device,
		}, nil
	}
	return ResolvedRemoteEnvironment{}, errors.New("Saved Orca server not found")
}

// Connect attaches to exactly the chosen saved direct WebSocket server. It does
// not widen listeners, re-pair, dial arbitrary URLs, or fall back to localhost.
func (c SavedRemoteCatalog) Connect(ctx context.Context, id string, opts ConnectOptions) (*Client, error) {
	resolved, err := c.Resolve(id)
	if err != nil {
		return nil, err
	}
	return c.ConnectResolved(ctx, resolved, opts)
}

func (c SavedRemoteCatalog) ConnectResolved(ctx context.Context, resolved ResolvedRemoteEnvironment, opts ConnectOptions) (*Client, error) {
	ws := NewWSClient(WSClientConfig{
		HTTPClient:       opts.RemoteHTTPClient,
		Endpoint:         resolved.URL,
		DeviceToken:      resolved.DeviceToken,
		PinnedDesktopPub: resolved.PinnedDesktopPub,
		DisableReconnect: opts.DisableReconnect,
		ConnectTimeout:   opts.ConnectTimeout,
		OnConnected:      opts.OnConnected,
		OnDisconnected:   opts.OnDisconnected,
		Logger:           opts.Logger,
	})
	if err := ws.Connect(ctx); err != nil {
		ws.Close()
		if errors.Is(err, errE2EEHostKeyMismatch) {
			return nil, errE2EEHostKeyMismatch
		}
		if opts.RemoteHTTPClient != nil && orcad.DetectTailscaleIPv4() == "" {
			return nil, errors.New("Could not connect to the saved Orca server through embedded Tailscale; check the node's status, tailnet access, and pairing")
		}
		return nil, errors.New("Could not authenticate to the saved Orca server")
	}
	var status StatusResult
	err := ws.Call(ctx, "status.get", map[string]any{}, &status)
	if err != nil || status.RuntimeID == "" || (status.PairedDeviceID != "" && resolved.PairedDeviceID != "" && status.PairedDeviceID != resolved.PairedDeviceID) {
		ws.Close()
		return nil, errors.New("Saved Orca server identity did not match its authenticated status")
	}
	if status.DeviceScope != "" && status.DeviceScope != "runtime" {
		ws.Close()
		return nil, fmt.Errorf("orca rpc error [invalid_argument]: access-link-invalid: deviceScope=%q is not a runtime desktop link", status.DeviceScope)
	}
	clientID := opts.ClientID
	if clientID == "" {
		clientID = "gorca-" + rand.Text()
	}
	stCopy := status
	return &Client{
		WS:            ws,
		Mux:           NewTerminalMultiplexer(ws, clientID),
		RuntimeID:     status.RuntimeID,
		DeviceID:      resolved.PairedDeviceID,
		WSEndpoint:    resolved.URL,
		Capabilities:  slices.Clone(status.Capabilities),
		InitialStatus: &stCopy,
		Loopback:      newLoopbackForwards(resolved, status.Capabilities),
	}, nil
}
