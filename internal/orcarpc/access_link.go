package orcarpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"golang.org/x/text/unicode/norm"
)

// Serialize catalog mutations within this process. Other writers are detected by
// comparing both catalog files immediately before publishing.
var addRemoteMu sync.Mutex

type remoteAccessOffer struct {
	Version        int             `json:"v"`
	Endpoint       string          `json:"endpoint"`
	DeviceToken    string          `json:"deviceToken"`
	PublicKeyB64   string          `json:"publicKeyB64"`
	PairedDeviceID string          `json:"pairedDeviceId"`
	Scope          string          `json:"scope"`
	Relay          json.RawMessage `json:"relay"`
}

func parseRemoteAccessLink(input string) (remoteAccessOffer, []byte, error) {
	invalid := errors.New("Invalid or incompatible Orca runtime access link. Generate a new link on the other host.")
	var offer remoteAccessOffer
	if len(input) > 129*1024 {
		return offer, nil, invalid
	}
	code := strings.TrimSpace(input)
	if code == "" {
		return offer, nil, errors.New("Enter an Orca access link or bare pairing code.")
	}
	if strings.Index(strings.ToLower(code), "orca://pair") > 0 || strings.Trim(code, "'\"`<>") != code {
		return offer, nil, errors.New("Remove surrounding quotes or extra text and paste only the Orca access link.")
	}
	if strings.HasPrefix(strings.ToLower(code), "orca://") {
		u, err := url.Parse(code)
		if err != nil || !strings.EqualFold(u.Scheme, "orca") || !strings.EqualFold(u.Host, "pair") || u.User != nil || (u.Path != "" && u.Path != "/") {
			return offer, nil, invalid
		}
		code = u.Query().Get("code")
		if code == "" {
			code = u.Fragment
		}
	}
	if len(code) > 128*1024 {
		return offer, nil, invalid
	}
	if code == "" {
		return offer, nil, errors.New("This Orca access link is missing its pairing code. Copy the full link and try again.")
	}
	if strings.ContainsAny(code, " \t\r\n") {
		return offer, nil, errors.New("Copy the pairing code as a single unbroken line.")
	}
	var raw []byte
	var err error
	for _, encoding := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		raw, err = encoding.DecodeString(code)
		if err == nil {
			break
		}
	}
	if err != nil || json.Unmarshal(raw, &offer) != nil {
		return remoteAccessOffer{}, nil, errors.New("This pairing code could not be read. Copy the full link and try again.")
	}
	if offer.Scope == "mobile" {
		return remoteAccessOffer{}, nil, errors.New("This link grants mobile-only access. Generate a link for another Orca client.")
	}
	if offer.Version != 0 && offer.Version != 2 {
		return remoteAccessOffer{}, nil, errors.New("This access link uses an unsupported version. Update both devices and generate a new link.")
	}
	if offer.Version != 2 || offer.Endpoint == "" || len(offer.Endpoint) > 16*1024 || offer.DeviceToken == "" || len(offer.DeviceToken) > 64*1024 || offer.PublicKeyB64 == "" || len(offer.PublicKeyB64) > 4096 || len(offer.PairedDeviceID) > 128 || (offer.Scope != "" && offer.Scope != "runtime") || presentJSON(offer.Relay) {
		return remoteAccessOffer{}, nil, invalid
	}
	u, err := url.Parse(offer.Endpoint)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.User != nil || u.Fragment != "" || u.Hostname() == "" || u.Port() == "0" {
		return remoteAccessOffer{}, nil, invalid
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsUnspecified() {
		return remoteAccessOffer{}, nil, invalid
	}
	pin, err := DecodeBase64Key32(offer.PublicKeyB64)
	if err != nil {
		return remoteAccessOffer{}, nil, invalid
	}
	return offer, pin, nil
}

// RemoteAccessLinkEndpoint validates a link and returns its sensitive endpoint
// for selecting an HTTP transport. Do not log or display the returned URL.
func RemoteAccessLinkEndpoint(link string) (string, error) {
	offer, _, err := parseRemoteAccessLink(link)
	return offer.Endpoint, err
}

// AddRemoteAccessLink verifies the pinned host and its authenticated runtime
// status before atomically adding a private, Orca-compatible catalog record.
// If supported by the host, a fresh device token replaces the shared ticket.
func AddRemoteAccessLink(ctx context.Context, root, link string, opts ConnectOptions) (SavedRemoteSummary, error) {
	return AddRemoteAccessLinkWithName(ctx, root, link, "", opts)
}

// AddRemoteAccessLinkWithName saves a verified runtime access link under an
// explicit local name. An empty name preserves the runtime-reported name.
func AddRemoteAccessLinkWithName(ctx context.Context, root, link, name string, opts ConnectOptions) (SavedRemoteSummary, error) {
	return addRemoteAccessLink(ctx, root, link, name, "", opts)
}

// AddTunneledRemote is AddRemoteAccessLinkWithName for a server reached at endpoint, the local end
// of a tunnel, instead of at the address its link names.
func AddTunneledRemote(ctx context.Context, root, link, name, endpoint string) (SavedRemoteSummary, error) {
	return addRemoteAccessLink(ctx, root, link, name, endpoint, ConnectOptions{})
}

// RemoteAlreadySavedError is a link to a server the catalog holds already.
type RemoteAlreadySavedError struct {
	ID string // of the saved server
}

func (*RemoteAlreadySavedError) Error() string { return "This Orca server is already saved" }

// ErrRemoteNameTaken: a saved server has the name asked for.
var ErrRemoteNameTaken = errors.New("A saved Orca server already uses that name")

func addRemoteAccessLink(ctx context.Context, root, link, name, endpointOverride string, opts ConnectOptions) (SavedRemoteSummary, error) {
	explicitName := strings.TrimSpace(name) != ""
	offer, pin, err := parseRemoteAccessLink(link)
	if err != nil {
		return SavedRemoteSummary{}, err
	}
	if endpointOverride != "" {
		offer.Endpoint = endpointOverride
	}
	addRemoteMu.Lock()
	defer addRemoteMu.Unlock()
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return SavedRemoteSummary{}, errors.New("Cannot open Orca server catalog")
	}
	defer rootDir.Close()
	registry, err := readRemoteFile(rootDir, "orca-environments.json")
	if err != nil {
		return SavedRemoteSummary{}, err
	}
	sidecar, err := readRemoteFile(rootDir, "orca-environment-sidecar.json")
	if err != nil {
		return SavedRemoteSummary{}, err
	}
	catalog, err := decodeSavedRemotes(registry, sidecar)
	if err != nil {
		return SavedRemoteSummary{}, err
	}
	var doc map[string]json.RawMessage
	if registry == nil {
		doc = map[string]json.RawMessage{"version": json.RawMessage("1"), "environments": json.RawMessage("[]")}
	} else if json.Unmarshal(registry, &doc) != nil {
		return SavedRemoteSummary{}, errors.New("Unreadable Orca server catalog")
	}
	var records []json.RawMessage
	if json.Unmarshal(doc["environments"], &records) != nil {
		return SavedRemoteSummary{}, errors.New("Unreadable Orca server catalog")
	}
	// Examine even records that this version cannot otherwise interpret.
	for _, raw := range records {
		var record struct {
			ID        string `json:"id"`
			Endpoints []struct {
				Key string `json:"publicKeyB64"`
			} `json:"endpoints"`
		}
		if json.Unmarshal(raw, &record) == nil {
			for _, endpoint := range record.Endpoints {
				other, err := DecodeBase64Key32(endpoint.Key)
				if err == nil && bytes.Equal(other, pin) {
					return SavedRemoteSummary{}, &RemoteAlreadySavedError{ID: record.ID}
				}
			}
		}
	}
	if local, err := readRemoteFile(rootDir, "orca-e2ee-keypair.json"); err != nil {
		return SavedRemoteSummary{}, errors.New("Cannot read local Orca identity")
	} else if local != nil {
		var identity struct {
			PublicKey string `json:"publicKeyB64"`
		}
		if json.Unmarshal(local, &identity) != nil {
			return SavedRemoteSummary{}, errors.New("Cannot read local Orca identity")
		}
		if key, err := DecodeBase64Key32(identity.PublicKey); err != nil {
			return SavedRemoteSummary{}, errors.New("Cannot read local Orca identity")
		} else if bytes.Equal(key, pin) {
			return SavedRemoteSummary{}, errors.New("Cannot add this computer as a remote Orca server")
		}
	}
	ws := NewWSClient(WSClientConfig{Endpoint: offer.Endpoint, DeviceToken: offer.DeviceToken, PinnedDesktopPub: pin, HTTPClient: opts.RemoteHTTPClient})
	defer ws.Close()
	if err := ws.Connect(ctx); err != nil {
		return SavedRemoteSummary{}, errors.New("Could not authenticate to the Orca server")
	}
	var status StatusResult
	if err := ws.Call(ctx, "status.get", map[string]any{}, &status); err != nil || status.RuntimeID == "" || (status.DeviceScope != "" && status.DeviceScope != "runtime") || (offer.PairedDeviceID != "" && status.PairedDeviceID != "" && offer.PairedDeviceID != status.PairedDeviceID) {
		return SavedRemoteSummary{}, errors.New("Orca server returned an invalid or incompatible authenticated status")
	}
	serverVersion := status.RuntimeProtocolVersion
	if serverVersion == 0 {
		serverVersion = status.ProtocolVersion
	}
	minClient := status.MinCompatibleRuntimeClientVersion
	if minClient == 0 {
		minClient = status.MinCompatibleMobileVersion
	}
	if serverVersion < 0 || minClient < 0 || (serverVersion != 0 && serverVersion < 2) || minClient > 3 {
		return SavedRemoteSummary{}, errors.New("Orca server protocol is incompatible")
	}
	id, err := orcad.NewUUIDv4()
	if err != nil {
		return SavedRemoteSummary{}, errors.New("Could not generate Orca server identity")
	}
	endpointID, err := orcad.NewUUIDv4()
	if err != nil {
		return SavedRemoteSummary{}, errors.New("Could not generate Orca endpoint identity")
	}
	if offer.PairedDeviceID == "" {
		offer.PairedDeviceID = status.PairedDeviceID
	}
	u, _ := url.Parse(offer.Endpoint)
	name = strings.TrimSpace(name)
	if name == "" {
		name = strings.TrimSpace(status.MachineName)
		if name == "" {
			name = u.Hostname()
		}
	}
	if explicitName {
		for _, existing := range catalog.Summaries() {
			if normalizeRemoteName(existing.Name) == normalizeRemoteName(name) {
				return SavedRemoteSummary{}, ErrRemoteNameTaken
			}
		}
	}
	now := time.Now().UnixMilli()
	endpoint := map[string]any{"id": endpointID, "kind": "websocket", "label": "WebSocket", "endpoint": offer.Endpoint, "deviceToken": offer.DeviceToken, "publicKeyB64": offer.PublicKeyB64}
	record := map[string]any{"id": id, "name": name, "createdAt": now, "updatedAt": now, "pairingRevision": now, "lastUsedAt": nil, "runtimeId": nil, "preferredEndpointId": endpointID, "endpoints": []any{endpoint}}
	if offer.PairedDeviceID != "" {
		record["pairedDeviceId"] = offer.PairedDeviceID
	}
	platform := knownHostPlatform(status.HostPlatform)
	if platform != "" {
		record["hostPlatform"] = platform
	}
	records = append(records, nil)
	save := func() error {
		raw, err := json.Marshal(record)
		if err != nil {
			return errors.New("Could not encode Orca server")
		}
		records[len(records)-1] = raw
		doc["environments"], err = json.Marshal(records)
		if err != nil {
			return errors.New("Could not encode Orca server catalog")
		}
		data, err := json.Marshal(doc)
		if err != nil || len(data) > remoteCatalogLimit {
			return errors.New("Orca server catalog is too large")
		}
		registryAfter, err := readRemoteFile(rootDir, "orca-environments.json")
		if err != nil {
			return err
		}
		sidecarAfter, err := readRemoteFile(rootDir, "orca-environment-sidecar.json")
		if err != nil {
			return err
		}
		if !bytes.Equal(registry, registryAfter) || !bytes.Equal(sidecar, sidecarAfter) {
			return errors.New("Orca server catalog changed while adding; try again")
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(root, "orca-environments.json"), data); err != nil {
			return errors.New("Could not save Orca server catalog")
		}
		registry = data
		return nil
	}
	// Keep the original link recoverable if exchange fails after the save.
	if err := save(); err != nil {
		return SavedRemoteSummary{}, err
	}
	summary := SavedRemoteSummary{ID: id, Name: name, Host: u.Host, HostPlatform: platform, HostKeyFingerprint: HostKeyFingerprint(offer.PublicKeyB64)}
	if slices.Contains(status.Capabilities, "pairing.ticket-exchange.v1") {
		var token [24]byte
		if _, err := rand.Read(token[:]); err != nil {
			return summary, errors.New("Orca server saved, but could not generate a device credential")
		}
		newToken := hex.EncodeToString(token[:])
		var result struct {
			DeviceID string `json:"deviceId"`
		}
		if err := ws.Call(ctx, "pairing.exchangeTicket", map[string]any{"deviceToken": newToken}, &result); err != nil {
			return summary, errors.New("Orca server saved, but could not exchange the access ticket")
		}
		if result.DeviceID != "" && offer.PairedDeviceID != "" && result.DeviceID != offer.PairedDeviceID {
			return summary, errors.New("Orca server saved, but the access ticket identity did not match")
		}
		if offer.PairedDeviceID == "" && result.DeviceID != "" {
			offer.PairedDeviceID = result.DeviceID
			record["pairedDeviceId"] = result.DeviceID
		}
		endpoint["deviceToken"] = newToken
		if err := save(); err != nil {
			return summary, errors.New("Orca server saved, but could not save the exchanged credential")
		}
		promoted := NewWSClient(WSClientConfig{Endpoint: offer.Endpoint, DeviceToken: newToken, PinnedDesktopPub: pin, HTTPClient: opts.RemoteHTTPClient})
		err := promoted.Connect(ctx)
		if err == nil {
			var promotedStatus StatusResult
			err = promoted.Call(ctx, "status.get", map[string]any{}, &promotedStatus)
			if err == nil && (promotedStatus.RuntimeID != status.RuntimeID || (offer.PairedDeviceID != "" && promotedStatus.PairedDeviceID != "" && promotedStatus.PairedDeviceID != offer.PairedDeviceID)) {
				err = errors.New("identity mismatch")
			}
		}
		_ = promoted.Close()
		if err != nil {
			return summary, errors.New("Orca server saved, but the exchanged credential could not be confirmed; reconnect to finish pairing")
		}
	}
	return summary, nil
}

func normalizeRemoteName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) >= 2 && (name[0] == '\'' || name[0] == '"') && name[len(name)-1] == name[0] {
		name = name[1 : len(name)-1]
	}
	return norm.NFC.String(strings.ToLower(strings.TrimSpace(name)))
}
