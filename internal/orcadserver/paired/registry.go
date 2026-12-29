package paired

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var (
	hexTicketTokenRe  = regexp.MustCompile(`^[a-f0-9]{48,128}$`)
	sha256HexDigestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type principalContextKey struct{}

// Principal represents the verified identity, scope, grants, and credential lineage of an authenticated peer.
type Principal struct {
	relayControl       *relayControl
	relayOpen          relayOpen
	ConnectionID       string
	DeviceID           string
	Name               string
	Scope              string   // "mobile" | "runtime"
	PairingReach       string   // "this-computer" | "network" | "relay"
	Grants             []string // e.g. ["desktop-control"]
	CredentialKind     string   // "" (bearer) | "device-key"
	CredentialRevision int64
	Token              string
	TokenHash          string
	TranscriptHash     [32]byte
	Transport          string // "direct" | "relay"
	SourceClass        string // "loopback" | "private" | "tailnet" | "public"
	ClientCapabilities []string
	Delegated          bool
}

func (p Principal) HasGrant(grant string) bool {
	return slices.Contains(p.Grants, grant)
}

func (p Principal) HasCapability(capName string) bool {
	return slices.Contains(p.ClientCapabilities, capName)
}

// WithPrincipal attaches p to ctx for paired transport dispatch.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext extracts the connection-bound Principal from ctx.
func PrincipalFromContext(ctx interface{ Value(any) any }) (Principal, bool) {
	if ctx == nil {
		return Principal{}, false
	}
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok && p.DeviceID != ""
}

// AuthStatus classifies authentication outcomes for exact `e2ee_error` codes.
type AuthStatus int

const (
	AuthOK AuthStatus = iota
	AuthBadAuth
	AuthBadProof
	AuthUnauthorized
	AuthDeviceRevoked
	AuthRegistryUnavailable
)

// DeviceEntry mirrors one entry in `orca-devices.json`, preserving unknown future fields in `Raw`.
type DeviceEntry struct {
	DeviceID               string          `json:"deviceId"`
	Name                   string          `json:"name"`
	Token                  string          `json:"token,omitempty"`
	TokenHash              string          `json:"tokenHash,omitempty"`
	Scope                  string          `json:"scope"`
	PairedAt               int64           `json:"pairedAt"`
	LastSeenAt             int64           `json:"lastSeenAt"`
	LastSourceClass        string          `json:"lastSourceClass,omitempty"`
	PairingReach           string          `json:"pairingReach,omitempty"`
	EmbeddedTailnet        bool            `json:"gorcaEmbeddedTailnet,omitempty"`
	Grants                 []string        `json:"grants,omitempty"`
	CredentialRevision     int64           `json:"credentialRevision,omitempty"`
	CallerFingerprint      string          `json:"callerFingerprint,omitempty"`
	CredentialKind         string          `json:"credentialKind,omitempty"`
	DevicePublicKeyB64     string          `json:"devicePublicKeyB64,omitempty"`
	ForkedFrom             string          `json:"forkedFrom,omitempty"`
	ParentDeviceID         string          `json:"parentDeviceId,omitempty"`
	CreatedByDeviceID      string          `json:"createdByDeviceId,omitempty"`
	OriginClientInstanceID string          `json:"originClientInstanceId,omitempty"`
	PhoneKey               string          `json:"phoneKey,omitempty"`
	DelegatedBrowser       bool            `json:"delegatedBrowser,omitempty"`
	OrcaAccount            json.RawMessage `json:"orcaAccount,omitempty"`
	Ticket                 bool            `json:"ticket,omitempty"`
	ExchangeToken          string          `json:"exchangeToken,omitempty"`
	ExchangeTokenHash      string          `json:"exchangeTokenHash,omitempty"`
	TicketFirstSeenAt      *int64          `json:"ticketFirstSeenAt,omitempty"`
	OfferExpiresAt         *int64          `json:"offerExpiresAt,omitempty"`
	Ephemeral              bool            `json:"ephemeral,omitempty"`
	LegacyE2EEAuthAt       *int64          `json:"legacyE2EEAuthAt,omitempty"`
	RelayBinding           json.RawMessage `json:"relayBinding,omitempty"`
	PushRegistration       json.RawMessage `json:"pushRegistration,omitempty"`

	Raw map[string]json.RawMessage `json:"-"`
}

// CreateOfferRequest configures `pairing.createOffer`.
type CreateOfferRequest struct {
	Scope               string
	Reach               string // "this-computer" | "network"
	EmbeddedTailnet     bool
	GrantDesktopControl bool
	// OwnerApp: the owner made this offer in the GOrca desktop (or on a headless server's
	// terminal); the device it makes is the owner's app (grant "owner-app").
	OwnerApp bool
	// TerminalOffer: a terminal of a computer with the desktop made it (GrantTerminalOffer).
	TerminalOffer bool
	// TTL is how long the offer can be used for the first time; defaultOfferTTL when zero.
	TTL               time.Duration
	Rotate            bool
	CreatedByDeviceID string
}

// How long an offer made in the desktop can be used, as in Orca. Others keep defaultOfferTTL.
const (
	MobileOfferTTL  = 10 * time.Minute
	RuntimeOfferTTL = time.Hour
	defaultOfferTTL = 24 * time.Hour
)

// GrantTerminalOffer marks a device paired by an offer from a terminal on a computer that has the
// desktop: it is never taken for the owner's app, whatever its scope. Its forks inherit it.
const GrantTerminalOffer = "terminal-offer"

const diskCheckInterval = time.Second

func clipStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	cp := slices.Clone(in)
	return cp[:len(cp):len(cp)]
}

// DeviceRegistry manages `orca-devices.json`, live reload on external disk changes, per-frame revalidation,
// and immediate connection/stream teardown on revocation.
type DeviceRegistry struct {
	root string
	path string

	mu               sync.RWMutex
	devices          []DeviceEntry
	sessionTokens    map[string]string // in-memory plaintext tokens for unscanned offers (`lastSeenAt == 0`)
	doubtful         bool
	lastModUnix      int64
	lastSize         int64
	lastStatUnixNano atomic.Int64
	conns            map[string]map[*Connection]struct{}
	onMutated        func(kind string)
	onPaired         func(PairedDevice)
}

// PairedDevice is a device that connected for the first time.
type PairedDevice struct {
	DeviceID, Name, Scope string
	Source                string // as Principal.SourceClass, or "relay"
}

// SetPairedObserver registers an observer of devices that connect for the first time, this
// computer's own credential and delegated devices excepted.
func (r *DeviceRegistry) SetPairedObserver(fn func(PairedDevice)) {
	r.mu.Lock()
	r.onPaired = fn
	r.mu.Unlock()
}

// SetMutationObserver registers an observer invoked after security-relevant device credential/revoke mutations.
func (r *DeviceRegistry) SetMutationObserver(fn func(kind string)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.onMutated = fn
	r.mu.Unlock()
}

// LoadDeviceRegistry loads (or initializes) `orca-devices.json` in `root`.
func LoadDeviceRegistry(root string) (*DeviceRegistry, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := orcad.EnsurePrivateDir(absRoot); err != nil {
		return nil, err
	}
	reg := &DeviceRegistry{
		root:          absRoot,
		path:          filepath.Join(absRoot, DevicesFileName),
		sessionTokens: make(map[string]string),
		conns:         make(map[string]map[*Connection]struct{}),
	}
	if err := reg.loadInitialLocked(); err != nil {
		return nil, err
	}
	return reg, nil
}

func (r *DeviceRegistry) loadInitialLocked() error {
	st, err := os.Lstat(r.path)
	if errors.Is(err, os.ErrNotExist) {
		// Upgrade legacy `candidate-host-state.json` local device token if present.
		legacyPath := filepath.Join(r.root, "candidate-host-state.json")
		if rawLeg, lErr := os.ReadFile(legacyPath); lErr == nil {
			var leg struct {
				DeviceToken string `json:"deviceToken"`
			}
			if json.Unmarshal(rawLeg, &leg) == nil && leg.DeviceToken != "" {
				nowMS := time.Now().UnixMilli()
				r.devices = []DeviceEntry{{
					DeviceID:           "gorca-local",
					Name:               "Gorca Local Desktop",
					Token:              leg.DeviceToken,
					Scope:              "runtime",
					PairedAt:           nowMS,
					LastSeenAt:         nowMS,
					PairingReach:       "this-computer",
					Grants:             []string{"desktop-control"},
					CredentialRevision: 1,
				}}
				return r.saveLocked()
			}
		}
		r.devices = []DeviceEntry{}
		return r.saveLocked()
	}
	if err != nil {
		r.doubtful = true
		return fmt.Errorf("paired: stat %s: %w", DevicesFileName, err)
	}
	if !st.Mode().IsRegular() {
		r.doubtful = true
		return fmt.Errorf("paired: %s is not a regular file", DevicesFileName)
	}
	return r.parseFromDiskLocked(st, true)
}

func (r *DeviceRegistry) parseFromDiskLocked(st os.FileInfo, dropEphemeral bool) error {
	raw, err := os.ReadFile(r.path)
	if err != nil {
		r.doubtful = true
		return err
	}
	var rawList []json.RawMessage
	if err := json.Unmarshal(raw, &rawList); err != nil {
		r.doubtful = true
		r.quarantineCorruptFileLocked(raw)
		return fmt.Errorf("paired: corrupt %s: %w", DevicesFileName, err)
	}

	parsed := make([]DeviceEntry, 0, len(rawList))
	droppedCorrupt := false
	changedEphemeral := false
	for _, itemRaw := range rawList {
		var rawMap map[string]json.RawMessage
		var entry DeviceEntry
		if json.Unmarshal(itemRaw, &rawMap) != nil || json.Unmarshal(itemRaw, &entry) != nil || strings.TrimSpace(entry.DeviceID) == "" {
			droppedCorrupt = true
			continue
		}
		if dropEphemeral && entry.Ephemeral {
			changedEphemeral = true
			continue
		}
		// Upstream `device-registry-row-validation.ts`:
		// - Missing `scope` defaults to `"mobile"` (NEVER `"runtime"`!).
		// - Missing `pairingReach` defaults to `"network"`.
		if entry.Scope != "runtime" && entry.Scope != "mobile" {
			entry.Scope = "mobile"
		}
		if entry.PairingReach != "this-computer" && entry.PairingReach != "network" && entry.PairingReach != "relay" {
			entry.PairingReach = "network"
		}
		if entry.CredentialRevision <= 0 {
			entry.CredentialRevision = 1
		}
		if entry.TokenHash != "" && !sha256HexDigestRe.MatchString(entry.TokenHash) {
			entry.TokenHash = ""
		}
		if entry.ExchangeTokenHash != "" && !sha256HexDigestRe.MatchString(entry.ExchangeTokenHash) {
			entry.ExchangeTokenHash = ""
		}
		if entry.Token != "" {
			if entry.TokenHash == "" {
				entry.TokenHash = hashPairingToken(entry.Token)
			}
			if entry.LastSeenAt == 0 && entry.CredentialKind == "" {
				if r.sessionTokens == nil {
					r.sessionTokens = make(map[string]string)
				}
				r.sessionTokens[entry.DeviceID] = entry.Token
			}
		}
		if entry.ExchangeToken != "" && entry.ExchangeTokenHash == "" {
			entry.ExchangeTokenHash = hashPairingToken(entry.ExchangeToken)
		}
		if entry.CredentialKind == "device-key" {
			pubBytes, dErr := decodeCanonicalBase64(entry.DevicePublicKeyB64, ed25519.PublicKeySize)
			if dErr != nil || len(pubBytes) != ed25519.PublicKeySize {
				// Keep row inert as `device-key` without falling back to bearer token!
				entry.DevicePublicKeyB64 = ""
				entry.Token = ""
				entry.TokenHash = ""
				entry.ExchangeToken = ""
				entry.ExchangeTokenHash = ""
			}
		}
		entry.Raw = rawMap
		parsed = append(parsed, entry)
	}
	if droppedCorrupt {
		r.doubtful = true
		r.quarantineCorruptFileLocked(raw)
	} else {
		r.doubtful = false
	}
	r.devices = parsed
	r.lastModUnix = st.ModTime().UnixNano()
	r.lastSize = st.Size()
	r.lastStatUnixNano.Store(time.Now().UnixNano())
	if changedEphemeral && !droppedCorrupt {
		_ = r.saveLocked()
	}
	return nil
}

func (r *DeviceRegistry) quarantineCorruptFileLocked(raw []byte) {
	stamp := fmt.Sprintf("%s.corrupt-%d-%d", r.path, time.Now().UnixMilli(), os.Getpid())
	_ = orcad.WritePrivateFileAtomic(stamp, raw)
}

func (r *DeviceRegistry) reloadIfChangedLocked() {
	r.lastStatUnixNano.Store(time.Now().UnixNano())
	st, err := os.Stat(r.path)
	if err != nil {
		r.doubtful = true
		return
	}
	if st.ModTime().UnixNano() == r.lastModUnix && st.Size() == r.lastSize {
		return
	}
	_ = r.parseFromDiskLocked(st, false)
}

func (r *DeviceRegistry) saveLocked() error {
	if r.doubtful {
		return errors.New("paired: refusing to overwrite doubtful or corrupted device registry")
	}
	out := make([]map[string]any, 0, len(r.devices))
	for _, d := range r.devices {
		m := make(map[string]any)
		for k, v := range d.Raw {
			m[k] = v
		}
		m["deviceId"] = d.DeviceID
		m["name"] = d.Name
		// Upstream `stripPlaintextTokensForDisk`: never persist plaintext `token` or `exchangeToken` to disk!
		delete(m, "token")
		if th := deviceTokenHashOf(d); th != "" && d.CredentialKind == "" {
			m["tokenHash"] = th
		} else {
			delete(m, "tokenHash")
		}
		m["scope"] = d.Scope
		m["pairedAt"] = d.PairedAt
		m["lastSeenAt"] = d.LastSeenAt
		if d.LastSourceClass != "" {
			m["lastSourceClass"] = d.LastSourceClass
		} else {
			delete(m, "lastSourceClass")
		}
		if d.PairingReach != "" {
			m["pairingReach"] = d.PairingReach
		}
		if d.EmbeddedTailnet {
			m["gorcaEmbeddedTailnet"] = true
		}
		if len(d.Grants) > 0 {
			m["grants"] = d.Grants
		} else {
			delete(m, "grants")
		}
		m["credentialRevision"] = max(d.CredentialRevision, int64(1))
		if d.CallerFingerprint != "" {
			m["callerFingerprint"] = d.CallerFingerprint
		} else {
			delete(m, "callerFingerprint")
		}
		if d.CredentialKind != "" {
			m["credentialKind"] = d.CredentialKind
		} else {
			delete(m, "credentialKind")
		}
		if d.DevicePublicKeyB64 != "" {
			m["devicePublicKeyB64"] = d.DevicePublicKeyB64
		} else {
			delete(m, "devicePublicKeyB64")
		}
		if d.ForkedFrom != "" {
			m["forkedFrom"] = d.ForkedFrom
		} else {
			delete(m, "forkedFrom")
		}
		if d.ParentDeviceID != "" {
			m["parentDeviceId"] = d.ParentDeviceID
		} else {
			delete(m, "parentDeviceId")
		}
		if d.CreatedByDeviceID != "" {
			m["createdByDeviceId"] = d.CreatedByDeviceID
		} else {
			delete(m, "createdByDeviceId")
		}
		if d.OriginClientInstanceID != "" {
			m["originClientInstanceId"] = d.OriginClientInstanceID
		} else {
			delete(m, "originClientInstanceId")
		}
		if d.PhoneKey != "" {
			m["phoneKey"] = d.PhoneKey
		} else {
			delete(m, "phoneKey")
		}
		if d.DelegatedBrowser {
			m["delegatedBrowser"] = true
		} else {
			delete(m, "delegatedBrowser")
		}
		if len(d.OrcaAccount) > 0 {
			m["orcaAccount"] = d.OrcaAccount
		} else {
			delete(m, "orcaAccount")
		}
		if d.Ticket {
			m["ticket"] = true
		} else {
			delete(m, "ticket")
		}
		delete(m, "exchangeToken")
		if eth := exchangeTokenHashOf(d); eth != "" && d.CredentialKind == "" {
			m["exchangeTokenHash"] = eth
		} else {
			delete(m, "exchangeTokenHash")
		}
		if d.TicketFirstSeenAt != nil {
			m["ticketFirstSeenAt"] = *d.TicketFirstSeenAt
		} else {
			delete(m, "ticketFirstSeenAt")
		}
		if d.OfferExpiresAt != nil {
			m["offerExpiresAt"] = *d.OfferExpiresAt
		} else {
			delete(m, "offerExpiresAt")
		}
		if d.Ephemeral {
			m["ephemeral"] = true
		} else {
			delete(m, "ephemeral")
		}
		if d.LegacyE2EEAuthAt != nil {
			m["legacyE2EEAuthAt"] = *d.LegacyE2EEAuthAt
		} else {
			delete(m, "legacyE2EEAuthAt")
		}
		if len(d.RelayBinding) > 0 {
			m["relayBinding"] = d.RelayBinding
		} else {
			delete(m, "relayBinding")
		}
		if len(d.PushRegistration) > 0 {
			m["pushRegistration"] = d.PushRegistration
		} else {
			delete(m, "pushRegistration")
		}
		out = append(out, m)
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(r.path, encoded); err != nil {
		return err
	}
	if st, sErr := os.Stat(r.path); sErr == nil {
		r.lastModUnix = st.ModTime().UnixNano()
		r.lastSize = st.Size()
		r.lastStatUnixNano.Store(time.Now().UnixNano())
	}
	return nil
}

// HasActiveNetworkDevices reports whether any paired device or unexpired offer uses the OS network listener.
func (r *DeviceRegistry) HasActiveNetworkDevices() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	nowMS := time.Now().UnixMilli()
	embeddedEnabled := orcad.TailnetEnabled(r.root)
	for _, d := range r.devices {
		if d.Ephemeral || d.PairingReach != "network" {
			continue
		}
		if d.EmbeddedTailnet && embeddedEnabled {
			continue
		}
		if d.LastSeenAt > 0 || (d.OfferExpiresAt != nil && *d.OfferExpiresAt > nowMS) {
			return true
		}
	}
	return false
}

// HasGrandfatheredDevice reports whether any non-ephemeral device paired at or before `guardSince`.
func (r *DeviceRegistry) HasGrandfatheredDevice(guardSince int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	for _, d := range r.devices {
		if !d.Ephemeral && d.PairedAt > 0 && d.PairedAt <= guardSince {
			return true
		}
	}
	return false
}

// RegisterConnection atomically revalidates `p` under `r.mu` and binds `conn` for immediate revocation teardown.
func (r *DeviceRegistry) RegisterConnection(p Principal, conn *Connection) bool {
	if r == nil || p.DeviceID == "" || conn == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	if !r.revalidateLocked(p) {
		return false
	}
	if r.conns[p.DeviceID] == nil {
		r.conns[p.DeviceID] = make(map[*Connection]struct{})
	}
	r.conns[p.DeviceID][conn] = struct{}{}
	return true
}

// CloseAllConnections immediately terminates all active paired WebSocket connections (used on cutover rollback).
func (r *DeviceRegistry) CloseAllConnections() {
	if r == nil {
		return
	}
	r.mu.Lock()
	var list []*Connection
	for devID, m := range r.conns {
		for conn := range m {
			list = append(list, conn)
		}
		delete(r.conns, devID)
	}
	r.mu.Unlock()
	for _, conn := range list {
		conn.closeUnauthorized()
	}
}

// UnregisterConnection removes `conn` from `deviceID`'s active set.
func (r *DeviceRegistry) UnregisterConnection(deviceID string, conn *Connection) {
	if r == nil || deviceID == "" || conn == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if m := r.conns[deviceID]; m != nil {
		delete(m, conn)
		if len(m) == 0 {
			delete(r.conns, deviceID)
		}
	}
}

func (r *DeviceRegistry) hasValidAncestorsLocked(d DeviceEntry) bool {
	if d.ParentDeviceID == "" {
		return true
	}
	visited := map[string]bool{d.DeviceID: true}
	curID := d.ParentDeviceID
	for curID != "" {
		if visited[curID] {
			return false
		}
		visited[curID] = true
		found := false
		for i := range r.devices {
			if r.devices[i].DeviceID == curID {
				curID = r.devices[i].ParentDeviceID
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func hashPairingToken(tok string) string {
	if tok == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

func deviceTokenHashOf(d DeviceEntry) string {
	if d.TokenHash != "" {
		return d.TokenHash
	}
	return hashPairingToken(d.Token)
}

func exchangeTokenHashOf(d DeviceEntry) string {
	if d.ExchangeTokenHash != "" {
		return d.ExchangeTokenHash
	}
	return hashPairingToken(d.ExchangeToken)
}

func matchesDeviceToken(d DeviceEntry, candidate string) bool {
	if candidate == "" {
		return false
	}
	if d.TokenHash != "" {
		candHash := hashPairingToken(candidate)
		return subtle.ConstantTimeCompare([]byte(d.TokenHash), []byte(candHash)) == 1
	}
	return d.Token != "" && subtle.ConstantTimeCompare([]byte(d.Token), []byte(candidate)) == 1
}

func matchesExchangeToken(d DeviceEntry, candidate string) bool {
	if candidate == "" {
		return false
	}
	if d.ExchangeTokenHash != "" {
		candHash := hashPairingToken(candidate)
		return subtle.ConstantTimeCompare([]byte(d.ExchangeTokenHash), []byte(candHash)) == 1
	}
	return d.ExchangeToken != "" && subtle.ConstantTimeCompare([]byte(d.ExchangeToken), []byte(candidate)) == 1
}

// AuthenticateBearer validates a bearer `deviceToken` (or promotes a pending `exchangeToken`).
func (r *DeviceRegistry) AuthenticateBearer(
	token string,
	transport string,
	sourceClass string,
	transcriptHash [32]byte,
	caps []string,
	legacyV1 bool,
) (Principal, AuthStatus) {
	return r.authenticateBearer(token, transport, sourceClass, transcriptHash, caps, legacyV1, nil)
}

func (r *DeviceRegistry) authenticateBearer(
	token string,
	transport string,
	sourceClass string,
	transcriptHash [32]byte,
	caps []string,
	legacyV1 bool,
	expected *relayBinding,
) (Principal, AuthStatus) {
	if token == "" {
		return Principal{}, AuthBadAuth
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	nowMS := time.Now().UnixMilli()
	matchedIdx := -1
	promotedExchange := false
	for i := range r.devices {
		d := &r.devices[i]
		if d.CredentialKind != "" {
			continue
		}
		if matchesDeviceToken(*d, token) {
			matchedIdx = i
			break
		}
		if matchesExchangeToken(*d, token) {
			matchedIdx = i
			promotedExchange = true
			break
		}
	}
	if matchedIdx < 0 {
		return Principal{}, AuthUnauthorized
	}
	d := &r.devices[matchedIdx]
	if !d.matchesRelay(expected) {
		return Principal{}, AuthUnauthorized
	}
	if d.OfferExpiresAt != nil && *d.OfferExpiresAt > 0 && d.LastSeenAt == 0 && nowMS > *d.OfferExpiresAt {
		return Principal{}, AuthUnauthorized
	}
	if !r.hasValidAncestorsLocked(*d) {
		return Principal{}, AuthUnauthorized
	}
	if promotedExchange {
		if d.CallerFingerprint == "" {
			if origHash := deviceTokenHashOf(*d); origHash != "" {
				d.CallerFingerprint = origHash
			}
		}
		d.TokenHash = hashPairingToken(token)
		d.Token = ""
		d.ExchangeToken = ""
		d.ExchangeTokenHash = ""
		d.Ticket = false
		d.TicketFirstSeenAt = nil
		d.CredentialRevision = max(d.CredentialRevision, 1) + 1
	} else {
		if d.TokenHash == "" {
			d.TokenHash = hashPairingToken(token)
		}
		d.Token = ""
		if d.Ticket && d.TicketFirstSeenAt == nil {
			d.TicketFirstSeenAt = &nowMS
		}
	}
	if d.ParentDeviceID == "" {
		delete(r.sessionTokens, d.DeviceID)
	}
	if d.LastSeenAt == 0 && d.ParentDeviceID == "" && d.PairingReach != "this-computer" && r.onPaired != nil {
		go r.onPaired(PairedDevice{DeviceID: d.DeviceID, Name: d.Name, Scope: d.Scope, Source: sourceClass})
	}
	d.LastSeenAt = nowMS
	if sourceClass != "" {
		d.LastSourceClass = sourceClass
	}
	if legacyV1 {
		d.LegacyE2EEAuthAt = &nowMS
	}
	_ = r.saveLocked()
	if promotedExchange && r.onMutated != nil {
		obs := r.onMutated
		go obs("ticket_exchange_promoted")
	}

	connID, _ := orcad.NewUUIDv4()
	return Principal{
		ConnectionID:       connID,
		DeviceID:           d.DeviceID,
		Name:               d.Name,
		Scope:              d.Scope,
		PairingReach:       d.PairingReach,
		Grants:             clipStrings(d.Grants),
		CredentialKind:     "",
		CredentialRevision: max(d.CredentialRevision, 1),
		Token:              token,
		TokenHash:          hashPairingToken(token),
		TranscriptHash:     transcriptHash,
		Transport:          transport,
		SourceClass:        sourceClass,
		ClientCapabilities: clipStrings(caps),
		Delegated:          d.ParentDeviceID != "",
	}, AuthOK
}

// AuthenticateDeviceKey validates an Ed25519 `device-key` signature over `"orca-device-proof/v1\x00auth\x00" || transcriptHash[32]`.
func (r *DeviceRegistry) AuthenticateDeviceKey(
	deviceID string,
	proofB64 string,
	transcriptHash [32]byte,
	transport string,
	sourceClass string,
	caps []string,
) (Principal, AuthStatus) {
	return r.authenticateDeviceKey(deviceID, proofB64, transcriptHash, transport, sourceClass, caps, nil)
}

func (r *DeviceRegistry) authenticateDeviceKey(
	deviceID string,
	proofB64 string,
	transcriptHash [32]byte,
	transport string,
	sourceClass string,
	caps []string,
	expected *relayBinding,
) (Principal, AuthStatus) {
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(proofB64) == "" {
		return Principal{}, AuthBadAuth
	}
	sigBytes, err := decodeCanonicalBase64(proofB64, ed25519.SignatureSize)
	if err != nil {
		return Principal{}, AuthBadAuth
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	matchedIdx := -1
	for i := range r.devices {
		if r.devices[i].DeviceID == deviceID {
			matchedIdx = i
			break
		}
	}
	if matchedIdx < 0 {
		if r.doubtful {
			return Principal{}, AuthRegistryUnavailable
		}
		return Principal{}, AuthDeviceRevoked
	}
	d := &r.devices[matchedIdx]
	if !d.matchesRelay(expected) {
		return Principal{}, AuthUnauthorized
	}
	if d.CredentialKind != "device-key" {
		return Principal{}, AuthBadAuth
	}
	if d.DevicePublicKeyB64 == "" {
		return Principal{}, AuthUnauthorized
	}
	if !r.hasValidAncestorsLocked(*d) {
		return Principal{}, AuthUnauthorized
	}
	pubBytes, err := decodeCanonicalBase64(d.DevicePublicKeyB64, ed25519.PublicKeySize)
	if err != nil {
		return Principal{}, AuthUnauthorized
	}
	msg := make([]byte, 0, len("orca-device-proof/v1\x00auth\x00")+32)
	msg = append(msg, "orca-device-proof/v1\x00auth\x00"...)
	msg = append(msg, transcriptHash[:]...)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return Principal{}, AuthBadProof
	}

	nowMS := time.Now().UnixMilli()
	d.LastSeenAt = nowMS
	if sourceClass != "" {
		d.LastSourceClass = sourceClass
	}
	// Retire single-use parent pairing ticket once its forked Ed25519 device-key authenticates (`planForkedTicketRetirement`).
	retiredForked := false
	if d.ForkedFrom != "" {
		for i := range r.devices {
			if r.devices[i].DeviceID == d.ForkedFrom && r.devices[i].Ticket && r.devices[i].ExchangeToken == "" && r.devices[i].ExchangeTokenHash == "" {
				savedDevice := *d
				d = &savedDevice
				delete(r.sessionTokens, r.devices[i].DeviceID)
				r.devices = append(r.devices[:i], r.devices[i+1:]...)
				retiredForked = true
				break
			}
		}
	}
	_ = r.saveLocked()
	if retiredForked && r.onMutated != nil {
		obs := r.onMutated
		go obs("forked_ticket_retired")
	}

	connID, _ := orcad.NewUUIDv4()
	return Principal{
		ConnectionID:       connID,
		DeviceID:           d.DeviceID,
		Name:               d.Name,
		Scope:              d.Scope,
		PairingReach:       d.PairingReach,
		Grants:             clipStrings(d.Grants),
		CredentialKind:     "device-key",
		CredentialRevision: max(d.CredentialRevision, 1),
		TranscriptHash:     transcriptHash,
		Transport:          transport,
		SourceClass:        sourceClass,
		ClientCapabilities: clipStrings(caps),
		Delegated:          d.ParentDeviceID != "",
	}, AuthOK
}

// RevalidatePrincipal rechecks `(deviceId, credentialKind, credentialRevision, tokenHash, parentDeviceId)`
// against `orca-devices.json` (checking external disk edits at most once per second) BEFORE dispatching any frame.
func (r *DeviceRegistry) RevalidatePrincipal(p Principal) bool {
	if r == nil || p.DeviceID == "" {
		return false
	}
	now := time.Now().UnixNano()
	r.mu.RLock()
	if !r.doubtful && now-r.lastStatUnixNano.Load() < int64(diskCheckInterval) {
		ok := r.revalidateLocked(p)
		r.mu.RUnlock()
		return ok
	}
	r.mu.RUnlock()

	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	return r.revalidateLocked(p)
}

func (r *DeviceRegistry) revalidateLocked(p Principal) bool {
	if r.doubtful {
		return false
	}
	for i := range r.devices {
		d := &r.devices[i]
		if d.DeviceID != p.DeviceID {
			continue
		}
		if d.CredentialKind != p.CredentialKind {
			return false
		}
		if max(d.CredentialRevision, 1) != p.CredentialRevision {
			return false
		}
		if p.CredentialKind == "" {
			candHash := p.TokenHash
			if candHash == "" && p.Token != "" {
				candHash = hashPairingToken(p.Token)
			}
			if len(candHash) != 64 {
				return false
			}
			devHash := deviceTokenHashOf(*d)
			exHash := exchangeTokenHashOf(*d)
			matchedDev := len(devHash) == 64 && subtle.ConstantTimeCompare([]byte(devHash), []byte(candHash)) == 1
			matchedEx := len(exHash) == 64 && subtle.ConstantTimeCompare([]byte(exHash), []byte(candHash)) == 1
			if !matchedDev && !matchedEx {
				return false
			}
		} else if d.DevicePublicKeyB64 == "" {
			return false
		}
		if !r.hasValidAncestorsLocked(*d) {
			return false
		}
		return true
	}
	return false
}

func sanitizeDeviceLabel(label string) string {
	label = strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(label, ""))
	label = strings.Join(strings.Fields(label), " ")
	units := 0
	for i, r := range label {
		units++
		if r > 0xffff {
			units++
		}
		if units > 64 {
			return label[:i]
		}
	}
	return label
}

// RegisterDeviceKey verifies `"orca-device-proof/v1\x00register\x00" || transcriptHash[32]` and creates a forked Ed25519 `device-key` row.
func (r *DeviceRegistry) RegisterDeviceKey(
	caller Principal,
	pubKeyB64 string,
	proofB64 string,
	label string,
	ephemeral bool,
) (string, int64, error) {
	pubBytes, err := decodeCanonicalBase64(pubKeyB64, ed25519.PublicKeySize)
	if err != nil {
		return "", 0, errors.New("invalid devicePublicKeyB64")
	}
	sigBytes, err := decodeCanonicalBase64(proofB64, ed25519.SignatureSize)
	if err != nil {
		return "", 0, errors.New("invalid deviceProofB64")
	}
	msg := make([]byte, 0, len("orca-device-proof/v1\x00register\x00")+32)
	msg = append(msg, "orca-device-proof/v1\x00register\x00"...)
	msg = append(msg, caller.TranscriptHash[:]...)
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), msg, sigBytes) {
		return "", 0, errors.New("invalid device key proof signature")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	parentIdx := -1
	for i := range r.devices {
		if r.devices[i].DeviceID == caller.DeviceID {
			parentIdx = i
			break
		}
	}
	if parentIdx < 0 {
		return "", 0, errors.New("caller device revoked")
	}
	parent := r.devices[parentIdx]
	if parent.CredentialKind != "" || parent.Ephemeral {
		return "", 0, errors.New("device_already_keyed: only bearer device credentials can register a device key")
	}
	if parent.ParentDeviceID != "" {
		return "", 0, errors.New("delegated devices cannot register device keys")
	}
	forkCount := 0
	for i := range r.devices {
		if r.devices[i].DevicePublicKeyB64 == pubKeyB64 {
			if r.devices[i].ForkedFrom == parent.DeviceID && r.devices[i].Ephemeral == ephemeral {
				return r.devices[i].DeviceID, max(r.devices[i].CredentialRevision, 1), nil
			}
			return "", 0, errors.New("devicePublicKeyB64 already registered to another device")
		}
		if r.devices[i].ForkedFrom == parent.DeviceID {
			forkCount++
		}
	}
	if forkCount >= 32 {
		return "", 0, errors.New("maximum forked device keys reached for this credential")
	}
	newID, err := orcad.NewUUIDv4()
	if err != nil {
		return "", 0, err
	}
	name := sanitizeDeviceLabel(label)
	if name == "" {
		name = parent.Name
	}
	callerFP := parent.CallerFingerprint
	if callerFP == "" {
		callerFP = deviceTokenHashOf(parent)
	}
	nowMS := time.Now().UnixMilli()
	newRow := DeviceEntry{
		DeviceID:           newID,
		Name:               name,
		Scope:              parent.Scope,
		PairedAt:           nowMS,
		LastSeenAt:         nowMS,
		LastSourceClass:    caller.SourceClass,
		PairingReach:       parent.PairingReach,
		RelayBinding:       parent.RelayBinding,
		EmbeddedTailnet:    parent.EmbeddedTailnet,
		Grants:             slices.Clone(parent.Grants),
		CredentialRevision: 1,
		CallerFingerprint:  callerFP,
		CredentialKind:     "device-key",
		DevicePublicKeyB64: pubKeyB64,
		ForkedFrom:         parent.DeviceID,
		ParentDeviceID:     parent.ParentDeviceID,
		CreatedByDeviceID:  parent.CreatedByDeviceID,
		Ephemeral:          ephemeral,
	}
	r.devices = append(r.devices, newRow)
	if err := r.saveLocked(); err != nil {
		return "", 0, err
	}
	if !ephemeral && r.onMutated != nil {
		obs := r.onMutated
		go obs("device_key_registered")
	}
	return newID, 1, nil
}

// ExchangeTicket sets `exchangeToken` on the caller's bearer pairing ticket row (`pairing.exchangeTicket`).
func (r *DeviceRegistry) ExchangeTicket(caller Principal, newToken string) (string, error) {
	if caller.CredentialKind != "" {
		return "", errors.New("exchangeTicket requires bearer token authentication")
	}
	if !hexTicketTokenRe.MatchString(newToken) {
		return "", errors.New("exchangeTicket requires a 48..128 lowercase hex token")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	for i := range r.devices {
		if matchesDeviceToken(r.devices[i], newToken) || matchesExchangeToken(r.devices[i], newToken) {
			return "", errors.New("exchangeTicket token collides with an existing credential")
		}
	}

	nowMS := time.Now().UnixMilli()
	for i := range r.devices {
		d := &r.devices[i]
		if d.DeviceID != caller.DeviceID {
			continue
		}
		if !d.Ticket || d.ParentDeviceID != "" {
			return "", errors.New("exchangeTicket is only permitted on direct pairing tickets")
		}
		if d.ExchangeToken != "" || d.ExchangeTokenHash != "" {
			return "", errors.New("exchangeTicket already pending on this ticket")
		}
		if d.TicketFirstSeenAt != nil && nowMS-*d.TicketFirstSeenAt > (10*time.Minute).Milliseconds() {
			return "", errors.New("pairing ticket exchange window expired")
		}
		d.ExchangeTokenHash = hashPairingToken(newToken)
		d.ExchangeToken = ""
		if err := r.saveLocked(); err != nil {
			return "", err
		}
		if r.onMutated != nil {
			obs := r.onMutated
			go obs("ticket_exchanged")
		}
		return caller.DeviceID, nil
	}
	return "", errors.New("caller device not found")
}

// DeclareOrcaAccount updates `orcaAccount` and `originClientInstanceId` on a `runtime`-scoped caller's device row.
func (r *DeviceRegistry) DeclareOrcaAccount(caller Principal, account json.RawMessage, clientInstanceID string) error {
	if caller.Scope != "runtime" {
		return errors.New("pairing.declareOrcaAccount is only available to runtime-scoped peers")
	}
	var validated json.RawMessage
	if len(account) > 0 && string(account) != "null" {
		var parsed struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Computer string `json:"computer,omitempty"`
		}
		if json.Unmarshal(account, &parsed) != nil || strings.TrimSpace(parsed.ID) == "" || strings.TrimSpace(parsed.Name) == "" {
			return errors.New("invalid orcaAccount payload")
		}
		validated = append(json.RawMessage(nil), account...)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	for i := range r.devices {
		if r.devices[i].DeviceID == caller.DeviceID {
			r.devices[i].OrcaAccount = validated
			if clientInstanceID != "" {
				r.devices[i].OriginClientInstanceID = clientInstanceID
			}
			if err := r.saveLocked(); err != nil {
				return err
			}
			if r.onMutated != nil {
				obs := r.onMutated
				go obs("account_declared")
			}
			return nil
		}
	}
	return nil
}

// CreateOffer mints or reuses an unscanned pairing offer and returns a sanitized `CreatePairingOfferResult` + QR URL.
func (r *DeviceRegistry) CreateOffer(
	req CreateOfferRequest,
	endpoint string,
	publicKeyB64 string,
	hostDesc *orcarpc.HostDescriptor,
) (orcarpc.CreatePairingOfferResult, error) {
	scope := req.Scope
	if scope != "mobile" && scope != "runtime" {
		return orcarpc.CreatePairingOfferResult{}, errors.New("scope must be 'mobile' or 'runtime'")
	}
	reach := req.Reach
	if reach == "" {
		reach = "network"
	}
	if reach != "this-computer" && reach != "network" && !(reach == "relay" && scope == "mobile") {
		return orcarpc.CreatePairingOfferResult{}, errors.New("reach must be 'this-computer' or 'network'")
	}
	var grants []string
	if scope == "runtime" && req.GrantDesktopControl {
		grants = []string{"desktop-control"}
	}
	if req.OwnerApp {
		grants = append(grants, "owner-app")
	}
	if req.TerminalOffer {
		grants = append(grants, GrantTerminalOffer)
	}
	ttlMS := cmp.Or(req.TTL, defaultOfferTTL).Milliseconds()

	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	nowMS := time.Now().UnixMilli()
	const offerReuseMarginMS = int64(time.Minute / time.Millisecond)

	// Sweep expired never-seen pairing offers so stale expired tickets never linger on disk.
	sweptExpired := false
	validDevices := r.devices[:0]
	for _, d := range r.devices {
		if d.LastSeenAt == 0 && d.OfferExpiresAt != nil && *d.OfferExpiresAt > 0 && *d.OfferExpiresAt <= nowMS {
			delete(r.sessionTokens, d.DeviceID)
			sweptExpired = true
			continue
		}
		validDevices = append(validDevices, d)
	}
	r.devices = validDevices

	var chosen *DeviceEntry
	var chosenPlainToken string
	if !req.Rotate {
		for i := range r.devices {
			d := &r.devices[i]
			plainTok := r.sessionTokens[d.DeviceID]
			if plainTok == "" {
				plainTok = d.Token
			}
			if d.CredentialKind == "" && plainTok != "" && d.LastSeenAt == 0 &&
				d.Scope == scope && d.PairingReach == reach && d.EmbeddedTailnet == req.EmbeddedTailnet &&
				slices.Equal(d.Grants, grants) &&
				d.OfferExpiresAt != nil && *d.OfferExpiresAt-nowMS > offerReuseMarginMS && *d.OfferExpiresAt-nowMS <= ttlMS {
				chosen = d
				chosenPlainToken = plainTok
				break
			}
		}
	} else {
		// When rotating unscanned offers of this scope/reach, drop previous unscanned offers.
		kept := r.devices[:0]
		for _, d := range r.devices {
			if d.LastSeenAt == 0 && d.Scope == scope && d.PairingReach == reach && d.EmbeddedTailnet == req.EmbeddedTailnet {
				delete(r.sessionTokens, d.DeviceID)
				continue
			}
			kept = append(kept, d)
		}
		r.devices = kept
	}
	if chosen != nil && sweptExpired {
		_ = r.saveLocked()
	}

	if chosen == nil {
		devID, err := orcad.NewUUIDv4()
		if err != nil {
			return orcarpc.CreatePairingOfferResult{}, err
		}
		var tokBytes [24]byte
		if _, err := rand.Read(tokBytes[:]); err != nil {
			return orcarpc.CreatePairingOfferResult{}, err
		}
		tokHex := hex.EncodeToString(tokBytes[:])
		exp := nowMS + ttlMS
		label := fmt.Sprintf("Mobile %s", time.Now().Format("1/2/2006"))
		if scope == "runtime" {
			if reach == "this-computer" {
				label = "Local Desktop Client"
			} else {
				label = fmt.Sprintf("Remote Desktop %s", time.Now().Format("1/2/2006"))
			}
		}
		entry := DeviceEntry{
			DeviceID:           devID,
			Name:               label,
			TokenHash:          hashPairingToken(tokHex),
			Scope:              scope,
			PairedAt:           nowMS,
			LastSeenAt:         0,
			PairingReach:       reach,
			EmbeddedTailnet:    req.EmbeddedTailnet,
			Grants:             grants,
			CredentialRevision: 1,
			CreatedByDeviceID:  req.CreatedByDeviceID,
			Ticket:             true,
			OfferExpiresAt:     &exp,
		}
		if r.sessionTokens == nil {
			r.sessionTokens = make(map[string]string)
		}
		r.sessionTokens[devID] = tokHex
		r.devices = append(r.devices, entry)
		chosen = &r.devices[len(r.devices)-1]
		chosenPlainToken = tokHex
		if err := r.saveLocked(); err != nil {
			return orcarpc.CreatePairingOfferResult{}, err
		}
		if r.onMutated != nil {
			obs := r.onMutated
			go obs("offer_mutated")
		}
	}

	offerMap := map[string]any{
		"v":              2,
		"endpoint":       endpoint,
		"deviceToken":    chosenPlainToken,
		"publicKeyB64":   publicKeyB64,
		"pairedDeviceId": chosen.DeviceID,
		"scope":          scope,
	}
	if scope == "runtime" && hostDesc != nil && hostDesc.InstallationID != "" {
		offerMap["hostDescriptor"] = hostDesc
	}
	offerJSON, err := json.Marshal(offerMap)
	if err != nil {
		return orcarpc.CreatePairingOfferResult{}, err
	}
	epCopy := endpoint
	return orcarpc.CreatePairingOfferResult{
		Available:  true,
		Scope:      scope,
		Endpoint:   &epCopy,
		DeviceID:   chosen.DeviceID,
		ExpiresAt:  *chosen.OfferExpiresAt,
		PairingURL: "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(offerJSON),
	}, nil
}

// ListSanitizedDevices returns token-stripped device summaries for `pairing.listDevices`.
func (r *DeviceRegistry) ListSanitizedDevices() []orcarpc.SanitizedPairedDevice {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	out := make([]orcarpc.SanitizedPairedDevice, 0, len(r.devices))
	for _, d := range r.devices {
		if d.Ephemeral {
			continue
		}
		var seenPtr *int64
		if d.LastSeenAt > 0 {
			seenVal := d.LastSeenAt
			seenPtr = &seenVal
		}
		out = append(out, orcarpc.SanitizedPairedDevice{
			DeviceID:   d.DeviceID,
			Name:       d.Name,
			Scope:      d.Scope,
			PairedAt:   d.PairedAt,
			LastSeenAt: seenPtr,
		})
	}
	return out
}

// ActiveDeviceIDs returns the set of currently registered (non-revoked) device IDs, including ephemeral peers.
func (r *DeviceRegistry) ActiveDeviceIDs() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	active := make(map[string]bool, len(r.devices))
	for _, d := range r.devices {
		if d.DeviceID != "" {
			active[d.DeviceID] = true
		}
	}
	return active
}

// RevokeDevice removes `deviceID` and all transitive child/forked devices, queues relay/push outboxes,
// persists `orca-devices.json`, and immediately terminates all active WebSocket connections & streams!
func (r *DeviceRegistry) RevokeDevice(deviceID string) ([]string, error) {
	target := strings.TrimSpace(deviceID)
	if target == "" {
		return nil, errors.New("deviceId is required")
	}

	r.mu.Lock()
	r.reloadIfChangedLocked()

	revokedSet := map[string]bool{target: true}
	changed := true
	for changed {
		changed = false
		for _, d := range r.devices {
			if revokedSet[d.DeviceID] {
				continue
			}
			if (d.ParentDeviceID != "" && revokedSet[d.ParentDeviceID]) ||
				(d.ForkedFrom != "" && revokedSet[d.ForkedFrom]) ||
				(d.CreatedByDeviceID != "" && revokedSet[d.CreatedByDeviceID]) {
				revokedSet[d.DeviceID] = true
				changed = true
			}
		}
	}

	var pushDeletes []PushUnregisterEntry
	for _, d := range r.devices {
		if revokedSet[d.DeviceID] {
			if id := pushRegistrationID(d.PushRegistration); id != "" {
				pushDeletes = append(pushDeletes, PushUnregisterEntry{DeviceID: d.DeviceID, RegistrationID: id})
			}
		}
	}
	if err := r.queuePushUnregistersLocked(pushDeletes...); err != nil {
		r.mu.Unlock()
		return nil, err
	}

	var (
		revokedIDs []string
		kept       = make([]DeviceEntry, 0, len(r.devices))
		toClose    []*Connection
	)
	for _, d := range r.devices {
		if revokedSet[d.DeviceID] {
			revokedIDs = append(revokedIDs, d.DeviceID)
			r.enqueueRelayRevokeLocked(d)
		} else {
			kept = append(kept, d)
		}
	}
	previous := r.devices
	r.devices = kept
	if err := r.saveLocked(); err != nil {
		r.devices = previous
		r.mu.Unlock()
		return nil, err
	}
	for _, id := range revokedIDs {
		delete(r.sessionTokens, id)
		for conn := range r.conns[id] {
			toClose = append(toClose, conn)
		}
		delete(r.conns, id)
	}
	obs := r.onMutated
	r.mu.Unlock()

	if len(revokedIDs) > 0 && obs != nil {
		obs("device_revoked")
		obs("relay_revoke_queued")
	}

	for _, conn := range toClose {
		conn.closeUnauthorized()
	}
	return revokedIDs, nil
}

func (r *DeviceRegistry) enqueueRelayRevokeLocked(d DeviceEntry) {
	if len(d.RelayBinding) > 0 && string(d.RelayBinding) != "null" {
		var rb map[string]any
		if json.Unmarshal(d.RelayBinding, &rb) == nil && len(rb) > 0 {
			reqID, _ := orcad.NewUUIDv4()
			rb["reqId"] = reqID
			rb["createdAt"] = time.Now().UnixMilli()
			appendJSONArrayFile(filepath.Join(r.root, RelayRevokeOutboxFileName), rb)
		}
	}
}

// Reload forces an immediate disk reload of `orca-devices.json` (e.g. after deferred cutover import).
func (r *DeviceRegistry) Reload() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastModUnix = 0
	r.lastSize = -1
	r.reloadIfChangedLocked()
}

func appendJSONArrayFile(path string, entry any) {
	var list []json.RawMessage
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	if b, err := json.Marshal(entry); err == nil {
		list = append(list, b)
		if encoded, mErr := json.MarshalIndent(list, "", "  "); mErr == nil {
			_ = orcad.WritePrivateFileAtomic(path, encoded)
		}
	}
}
