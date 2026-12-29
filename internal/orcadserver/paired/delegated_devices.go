package paired

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	MaxDelegatedMobilePhones   = 32
	MaxDelegatedPhoneNameChars = 128
	MaxDelegatedPhoneKeyChars  = 128
	DelegatedServerOfferTTLMS  = 10 * 60 * 1000
	maxClientInstanceIDChars   = 128
)

// DelegatedPhoneSpec matches one entry in `pairing.delegatedMobileDevice.sync`'s `phones` array.
type DelegatedPhoneSpec struct {
	PhoneKey string `json:"phoneKey"`
	Name     string `json:"name"`
	Scope    string `json:"scope,omitempty"`
	Browser  bool   `json:"browser,omitempty"`
}

// DelegatedMobileDeviceGrant is returned in `pairing.delegatedMobileDevice.sync`'s `devices` array.
type DelegatedMobileDeviceGrant struct {
	PhoneKey string `json:"phoneKey"`
	DeviceID string `json:"deviceId"`
	Token    string `json:"token"`
}

func delegatedWantedKind(p DelegatedPhoneSpec) string {
	if p.Scope != "runtime" {
		return "mobile"
	}
	if p.Browser {
		return "runtime-browser"
	}
	return "runtime"
}

func delegatedEntryKind(d DeviceEntry) string {
	if d.Scope != "runtime" {
		return "mobile"
	}
	if d.DelegatedBrowser {
		return "runtime-browser"
	}
	return "runtime"
}

func mayMintDelegatedDevices(d DeviceEntry) bool {
	return d.Scope == "runtime" && d.ParentDeviceID == "" && !d.Ephemeral && !d.DelegatedBrowser
}

// SyncDelegatedMobileDevices mints, updates, or revokes child mobile/runtime devices owned by a
// top-level paired runtime desktop, matching upstream `planDelegatedMobileDevices` + `droppedDelegatedPhones`.
func (r *DeviceRegistry) SyncDelegatedMobileDevices(
	caller Principal,
	phones []DelegatedPhoneSpec,
	clientInstanceID string,
) ([]DelegatedMobileDeviceGrant, error) {
	if r == nil {
		return nil, errors.New("device registry unavailable")
	}
	if caller.Scope != "runtime" || caller.Delegated || caller.DeviceID == "" {
		return nil, errors.New("forbidden: only a top-level paired runtime may sync delegated mobile devices")
	}
	if len(phones) > MaxDelegatedMobilePhones {
		return nil, errors.New("too many delegated phones")
	}
	clientInstanceID = strings.TrimSpace(clientInstanceID)
	if len(clientInstanceID) > maxClientInstanceIDChars {
		return nil, errors.New("invalid clientInstanceId")
	}
	seenKeys := make(map[string]string, len(phones))
	for i := range phones {
		pk := strings.TrimSpace(phones[i].PhoneKey)
		nm := strings.TrimSpace(phones[i].Name)
		if pk == "" || len(pk) > MaxDelegatedPhoneKeyChars {
			return nil, errors.New("invalid phoneKey")
		}
		if nm == "" || utf8.RuneCountInString(nm) > MaxDelegatedPhoneNameChars {
			return nil, errors.New("invalid phone name")
		}
		if phones[i].Scope != "" && phones[i].Scope != "runtime" {
			return nil, errors.New("invalid delegated phone scope")
		}
		if _, dup := seenKeys[pk]; dup {
			return nil, errors.New("duplicate phoneKey")
		}
		phones[i].PhoneKey = pk
		phones[i].Name = nm
		seenKeys[pk] = delegatedWantedKind(phones[i])
	}

	r.mu.Lock()
	r.reloadIfChangedLocked()

	parentIdx := -1
	for i := range r.devices {
		if r.devices[i].DeviceID == caller.DeviceID {
			parentIdx = i
			break
		}
	}
	if parentIdx < 0 || !mayMintDelegatedDevices(r.devices[parentIdx]) {
		r.mu.Unlock()
		return []DelegatedMobileDeviceGrant{}, nil
	}
	parent := r.devices[parentIdx]
	if r.sessionTokens == nil {
		r.sessionTokens = make(map[string]string)
	}

	// 1. Identify dropped children matching upstream `droppedDelegatedPhones`:
	// unwanted children of `clientInstanceID` across any parent row, or unclaimed children under `parent.DeviceID`.
	droppedSet := make(map[string]bool)
	for _, child := range r.devices {
		if child.ParentDeviceID == "" {
			continue
		}
		if child.PhoneKey != "" && seenKeys[child.PhoneKey] == delegatedEntryKind(child) {
			continue
		}
		if child.OriginClientInstanceID == "" {
			if child.ParentDeviceID == parent.DeviceID {
				droppedSet[child.DeviceID] = true
			}
		} else if child.OriginClientInstanceID == clientInstanceID {
			droppedSet[child.DeviceID] = true
		}
	}
	// Cascade to any direct offers/forks created by dropped delegated phones.
	changedCascade := len(droppedSet) > 0
	for changedCascade {
		changedCascade = false
		for _, d := range r.devices {
			if droppedSet[d.DeviceID] {
				continue
			}
			if (d.ParentDeviceID != "" && droppedSet[d.ParentDeviceID]) ||
				(d.ForkedFrom != "" && droppedSet[d.ForkedFrom]) ||
				(d.CreatedByDeviceID != "" && droppedSet[d.CreatedByDeviceID]) {
				droppedSet[d.DeviceID] = true
				changedCascade = true
			}
		}
	}

	var pushDeletes []PushUnregisterEntry
	if len(droppedSet) > 0 {
		for _, d := range r.devices {
			if droppedSet[d.DeviceID] {
				if regID := pushRegistrationID(d.PushRegistration); regID != "" {
					pushDeletes = append(pushDeletes, PushUnregisterEntry{DeviceID: d.DeviceID, RegistrationID: regID})
				}
			}
		}
		if err := r.queuePushUnregistersLocked(pushDeletes...); err != nil {
			r.mu.Unlock()
			return nil, err
		}
	}

	nextDevices := make([]DeviceEntry, 0, len(r.devices)+len(phones))
	var toClose []*Connection
	mutated := false
	for _, d := range r.devices {
		if droppedSet[d.DeviceID] {
			mutated = true
			r.enqueueRelayRevokeLocked(d)
			delete(r.sessionTokens, d.DeviceID)
			for conn := range r.conns[d.DeviceID] {
				toClose = append(toClose, conn)
			}
			delete(r.conns, d.DeviceID)
			continue
		}
		nextDevices = append(nextDevices, d)
	}

	nowMS := time.Now().UnixMilli()
	grants := make([]DelegatedMobileDeviceGrant, 0, len(phones))
	for _, spec := range phones {
		wantKind := delegatedWantedKind(spec)
		foundIdx := -1
		for i := range nextDevices {
			d := &nextDevices[i]
			if d.ParentDeviceID == parent.DeviceID && d.PhoneKey == spec.PhoneKey && delegatedEntryKind(*d) == wantKind {
				foundIdx = i
				break
			}
		}
		if foundIdx >= 0 {
			existing := &nextDevices[foundIdx]
			origin := clientInstanceID
			if origin == "" {
				origin = existing.OriginClientInstanceID
			}
			tok := r.sessionTokens[existing.DeviceID]
			if tok == "" {
				tok = existing.Token
			}
			if tok != "" && existing.Name == spec.Name && existing.OriginClientInstanceID == origin {
				grants = append(grants, DelegatedMobileDeviceGrant{
					PhoneKey: spec.PhoneKey,
					DeviceID: existing.DeviceID,
					Token:    tok,
				})
				continue
			}
			mintedNew := false
			if tok == "" {
				var tokBytes [24]byte
				if _, err := rand.Read(tokBytes[:]); err != nil {
					r.mu.Unlock()
					return nil, err
				}
				tok = hex.EncodeToString(tokBytes[:])
				mintedNew = true
			}
			existing.Name = spec.Name
			existing.OriginClientInstanceID = origin
			existing.Token = ""
			existing.TokenHash = hashPairingToken(tok)
			if mintedNew {
				existing.CredentialRevision = max(existing.CredentialRevision, 1) + 1
				if existing.CallerFingerprint == "" {
					existing.CallerFingerprint = existing.DeviceID
				}
			}
			r.sessionTokens[existing.DeviceID] = tok
			mutated = true
			grants = append(grants, DelegatedMobileDeviceGrant{
				PhoneKey: spec.PhoneKey,
				DeviceID: existing.DeviceID,
				Token:    tok,
			})
			continue
		}

		devID, err := orcad.NewUUIDv4()
		if err != nil {
			r.mu.Unlock()
			return nil, err
		}
		var tokBytes [24]byte
		if _, err := rand.Read(tokBytes[:]); err != nil {
			r.mu.Unlock()
			return nil, err
		}
		tok := hex.EncodeToString(tokBytes[:])
		reach := parent.PairingReach
		if reach == "" {
			reach = "network"
		}
		scope := "mobile"
		if wantKind != "mobile" {
			scope = "runtime"
		}
		entry := DeviceEntry{
			DeviceID:               devID,
			Name:                   spec.Name,
			TokenHash:              hashPairingToken(tok),
			Scope:                  scope,
			DelegatedBrowser:       wantKind == "runtime-browser",
			PairedAt:               nowMS,
			LastSeenAt:             nowMS,
			PairingReach:           reach,
			CredentialRevision:     1,
			ParentDeviceID:         parent.DeviceID,
			Grants:                 terminalOfferMark(parent.Grants),
			PhoneKey:               spec.PhoneKey,
			OriginClientInstanceID: clientInstanceID,
		}
		r.sessionTokens[devID] = tok
		nextDevices = append(nextDevices, entry)
		mutated = true
		grants = append(grants, DelegatedMobileDeviceGrant{
			PhoneKey: spec.PhoneKey,
			DeviceID: devID,
			Token:    tok,
		})
	}

	if mutated {
		prev := r.devices
		r.devices = nextDevices
		if err := r.saveLocked(); err != nil {
			r.devices = prev
			r.mu.Unlock()
			return nil, err
		}
	}
	obs := r.onMutated
	hasDropped := len(droppedSet) > 0
	r.mu.Unlock()

	if mutated && obs != nil {
		if hasDropped {
			obs("device_revoked")
		} else {
			obs("delegated_devices_synced")
		}
	}
	for _, conn := range toClose {
		conn.closeUnauthorized()
	}
	return grants, nil
}

// AuthenticateBearerPreservingSessionToken Notice: AuthenticateBearer in registry.go deletes
// `r.sessionTokens[d.DeviceID]` for one-time QR offers (`d.Ticket`), whereas delegated mobile
// devices (`d.ParentDeviceID != ""`) keep their session token in memory so repeated desktop syncs
// return the same token without severing live relayed phone sockets!

// ListRelayableMobilePhones returns all active top-level paired mobile phones on this host
// so `MobileDesktopRelay` can sync them to saved remote `orcad` servers.
func (r *DeviceRegistry) ListRelayableMobilePhones() []DelegatedPhoneSpec {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	out := make([]DelegatedPhoneSpec, 0, len(r.devices))
	seen := make(map[string]bool, len(r.devices))
	for _, d := range r.devices {
		if d.Scope != "mobile" || d.ParentDeviceID != "" || d.Ephemeral || d.LastSeenAt <= 0 {
			continue
		}
		if seen[d.DeviceID] {
			continue
		}
		seen[d.DeviceID] = true
		name := strings.TrimSpace(d.Name)
		if name == "" {
			name = "Mobile"
		}
		if utf8.RuneCountInString(name) > MaxDelegatedPhoneNameChars {
			runes := []rune(name)
			name = string(runes[:MaxDelegatedPhoneNameChars])
		}
		out = append(out, DelegatedPhoneSpec{
			PhoneKey: d.DeviceID,
			Name:     name,
		})
		if len(out) >= MaxDelegatedMobilePhones {
			break
		}
	}
	return out
}

// terminalOfferMark is what a device made by another takes of its grants: that a terminal paired it.
func terminalOfferMark(grants []string) []string {
	if slices.Contains(grants, GrantTerminalOffer) {
		return []string{GrantTerminalOffer}
	}
	return nil
}

// CreateDelegatedMobileOffer mints a short-lived (10m) direct mobile pairing offer chained to
// a delegated phone (`caller.DeviceID`) so revoking the phone or its parent desktop revokes this offer too.
func (r *DeviceRegistry) CreateDelegatedMobileOffer(
	caller Principal,
	endpoint string,
	publicKeyB64 string,
	embeddedTailnet bool,
) (pairingURL, deviceID string, err error) {
	if r == nil {
		return "", "", errors.New("device registry unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()

	var callerEntry *DeviceEntry
	for i := range r.devices {
		if r.devices[i].DeviceID == caller.DeviceID {
			callerEntry = &r.devices[i]
			break
		}
	}
	if callerEntry == nil || callerEntry.Scope != "mobile" || callerEntry.ParentDeviceID == "" || !r.hasValidAncestorsLocked(*callerEntry) {
		return "", "", errors.New("caller device revoked")
	}

	devID, err := orcad.NewUUIDv4()
	if err != nil {
		return "", "", err
	}
	var tokBytes [24]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return "", "", err
	}
	tokHex := hex.EncodeToString(tokBytes[:])
	nowMS := time.Now().UnixMilli()
	exp := nowMS + DelegatedServerOfferTTLMS
	reach := callerEntry.PairingReach
	if reach == "" {
		reach = "network"
	}
	label := strings.TrimSpace(callerEntry.Name)
	if label == "" {
		label = "Mobile"
	}
	entry := DeviceEntry{
		DeviceID:           devID,
		Name:               label,
		TokenHash:          hashPairingToken(tokHex),
		Scope:              "mobile",
		PairedAt:           nowMS,
		LastSeenAt:         0,
		PairingReach:       reach,
		EmbeddedTailnet:    embeddedTailnet,
		CredentialRevision: 1,
		CreatedByDeviceID:  callerEntry.DeviceID,
		Grants:             terminalOfferMark(callerEntry.Grants),
		Ticket:             true,
		OfferExpiresAt:     &exp,
	}
	if r.sessionTokens == nil {
		r.sessionTokens = make(map[string]string)
	}
	r.sessionTokens[devID] = tokHex
	prev := r.devices
	r.devices = append(r.devices, entry)
	if err := r.saveLocked(); err != nil {
		r.devices = prev
		delete(r.sessionTokens, devID)
		return "", "", err
	}
	offerMap := map[string]any{
		"v":              2,
		"endpoint":       endpoint,
		"deviceToken":    tokHex,
		"publicKeyB64":   publicKeyB64,
		"pairedDeviceId": devID,
		"scope":          "mobile",
	}
	offerJSON, err := json.Marshal(offerMap)
	if err != nil {
		return "", "", err
	}
	return "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(offerJSON), devID, nil
}
