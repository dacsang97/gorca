package paired

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/dacsang97/gorca/internal/orcad"
)

type PushFilter struct {
	OnlyWhenDesktopAway     bool `json:"onlyWhenDesktopAway"`
	OnlyWhenAgentNeedsInput bool `json:"onlyWhenAgentNeedsInput"`
	Sound                   bool `json:"sound"`
	Badge                   bool `json:"badge"`
}

type PushRegistration struct {
	RegistrationID  string     `json:"registrationId"`
	Platform        string     `json:"platform,omitempty"`
	TokenDigest     string     `json:"tokenDigest,omitempty"`
	APNSEnvironment string     `json:"apnsEnvironment,omitempty"`
	RegisteredAt    int64      `json:"registeredAt,omitempty"`
	ExpiresAt       int64      `json:"expiresAt"`
	Filter          PushFilter `json:"filter"`
}

type PushTarget struct {
	DeviceID     string
	Registration PushRegistration
}

type PushUnregisterEntry struct {
	RequestID      string `json:"reqId"`
	RegistrationID string `json:"registrationId"`
	DeviceID       string `json:"deviceId"`
}

func pushRegistrationID(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var row struct {
		RegistrationID string `json:"registrationId"`
	}
	if json.Unmarshal(raw, &row) != nil {
		return ""
	}
	return row.RegistrationID
}

func parsePushRegistration(raw json.RawMessage, now int64) (PushRegistration, bool) {
	var registration PushRegistration
	var row struct {
		*PushRegistration
		Filter      map[string]json.RawMessage `json:"filter"`
		TokenDigest json.RawMessage            `json:"tokenDigest"`
	}
	row.PushRegistration = &registration
	if json.Unmarshal(raw, &row) != nil || strings.TrimSpace(registration.RegistrationID) == "" || registration.ExpiresAt <= now || row.Filter == nil {
		return PushRegistration{}, false
	}
	// Electron treats absent restrictions and badge opt-in as false, and absent sound as enabled.
	registration.Filter.Sound = true
	for _, field := range [...]struct {
		key  string
		dest *bool
	}{
		{"onlyWhenDesktopAway", &registration.Filter.OnlyWhenDesktopAway},
		{"onlyWhenAgentNeedsInput", &registration.Filter.OnlyWhenAgentNeedsInput},
		{"sound", &registration.Filter.Sound},
		{"badge", &registration.Filter.Badge},
	} {
		if value, ok := row.Filter[field.key]; ok && (bytes.Equal(value, []byte("null")) || json.Unmarshal(value, field.dest) != nil) {
			return PushRegistration{}, false
		}
	}
	var digest string
	if len(row.TokenDigest) != 0 && json.Unmarshal(row.TokenDigest, &digest) == nil && validPushTokenDigest(digest) {
		registration.TokenDigest = digest
	}
	return registration, true
}

// Electron measures token digests in UTF-16 code units.
func validPushTokenDigest(digest string) bool {
	n := 0
	for _, ch := range digest {
		n += utf16.RuneLen(ch)
		if n > 128 {
			return false
		}
	}
	return true
}

func (r *DeviceRegistry) isPushDeviceLocked(d DeviceEntry) bool {
	if d.Scope != "mobile" || d.Ephemeral || d.LastSeenAt <= 0 {
		return false
	}
	switch d.CredentialKind {
	case "":
		if d.TokenHash == "" && d.ExchangeTokenHash == "" {
			return false
		}
	case "device-key":
		if d.DevicePublicKeyB64 == "" {
			return false
		}
	default:
		return false
	}
	return r.hasValidAncestorsLocked(d)
}

// PushTargets snapshots live mobile registrations; it never returns raw phone tokens.
func (r *DeviceRegistry) PushTargets() []PushTarget {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	if r.doubtful {
		return nil
	}
	var targets []PushTarget
	now := time.Now().UnixMilli()
	for _, d := range r.devices {
		if len(d.PushRegistration) == 0 || !r.isPushDeviceLocked(d) {
			continue
		}
		if registration, ok := parsePushRegistration(d.PushRegistration, now); ok {
			targets = append(targets, PushTarget{DeviceID: d.DeviceID, Registration: registration})
		}
	}
	return targets
}

// SetPushRegistration stores a gateway registration only if the mobile pairing is still valid.
func (r *DeviceRegistry) SetPushRegistration(deviceID string, registration PushRegistration) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	if r.doubtful {
		return false, errors.New("paired: cannot update push registration in doubtful device registry")
	}
	for i := range r.devices {
		d := &r.devices[i]
		if d.DeviceID != deviceID || !r.isPushDeviceLocked(*d) {
			continue
		}
		if strings.TrimSpace(registration.RegistrationID) == "" || registration.ExpiresAt <= time.Now().UnixMilli() || !validPushTokenDigest(registration.TokenDigest) {
			return false, errors.New("paired: invalid push registration")
		}
		pending, err := r.readPushUnregistersLocked()
		if err != nil {
			return false, err
		}
		for _, row := range pending {
			if row.RegistrationID == registration.RegistrationID {
				return false, errors.New("paired: push registration is pending deletion")
			}
		}
		encoded, err := json.Marshal(registration)
		if err != nil {
			return false, err
		}
		return r.savePushRegistrationLocked(d, encoded)
	}
	return false, nil
}

// ClearPushRegistration durably queues cleanup before forgetting a matching registration.
// An empty expectedRegistrationID clears any registration; a nonmatching ID is stale.
func (r *DeviceRegistry) ClearPushRegistration(deviceID, expectedRegistrationID string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	if r.doubtful {
		return false, errors.New("paired: cannot update push registration in doubtful device registry")
	}
	for i := range r.devices {
		d := &r.devices[i]
		if d.DeviceID != deviceID {
			continue
		}
		id := pushRegistrationID(d.PushRegistration)
		if id == "" || (expectedRegistrationID != "" && id != expectedRegistrationID) {
			return false, nil
		}
		if err := r.queuePushUnregistersLocked(PushUnregisterEntry{DeviceID: deviceID, RegistrationID: id}); err != nil {
			return false, err
		}
		return r.savePushRegistrationLocked(d, nil)
	}
	return false, nil
}

func (r *DeviceRegistry) savePushRegistrationLocked(d *DeviceEntry, registration json.RawMessage) (bool, error) {
	previous := d.PushRegistration
	d.PushRegistration = registration
	if err := r.saveLocked(); err != nil {
		d.PushRegistration = previous
		return false, err
	}
	return true, nil
}

// PendingPushUnregisters returns actionable deletes. An attached registration may
// have been queued just before a failed registry write, and must not be deleted yet.
func (r *DeviceRegistry) PendingPushUnregisters() ([]PushUnregisterEntry, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reloadIfChangedLocked()
	if r.doubtful {
		return nil, errors.New("paired: cannot check attached push registrations in doubtful device registry")
	}
	rows, err := r.readPushUnregistersLocked()
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	attached := make(map[string]struct{})
	for _, d := range r.devices {
		if id := pushRegistrationID(d.PushRegistration); id != "" {
			attached[id] = struct{}{}
		}
	}
	var entries []PushUnregisterEntry
	for _, row := range rows {
		if _, ok := attached[row.RegistrationID]; !ok {
			entries = append(entries, row.PushUnregisterEntry)
		}
	}
	return entries, nil
}

// QueuePushUnregister records a gateway registration that must be deleted.
func (r *DeviceRegistry) QueuePushUnregister(deviceID, registrationID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.queuePushUnregistersLocked(PushUnregisterEntry{DeviceID: deviceID, RegistrationID: registrationID})
}

// CompletePushUnregister removes the completed request without disturbing other rows.
func (r *DeviceRegistry) CompletePushUnregister(requestID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rows, err := r.readPushUnregistersLocked()
	if err != nil {
		return err
	}
	for i, row := range rows {
		if row.RequestID == requestID {
			return r.writePushUnregistersLocked(append(rows[:i], rows[i+1:]...))
		}
	}
	return nil
}

type pushUnregisterRow struct {
	PushUnregisterEntry
	raw json.RawMessage
}

func (r *DeviceRegistry) queuePushUnregistersLocked(entries ...PushUnregisterEntry) error {
	if len(entries) == 0 {
		return nil
	}
	rows, err := r.readPushUnregistersLocked()
	if err != nil {
		return err
	}
	originalLen := len(rows)
	for _, entry := range entries {
		if strings.TrimSpace(entry.DeviceID) == "" || strings.TrimSpace(entry.RegistrationID) == "" {
			return errors.New("paired: push unregister requires device and registration IDs")
		}
		queued := false
		for _, row := range rows {
			if row.RegistrationID == entry.RegistrationID {
				queued = true
				break
			}
		}
		if queued {
			continue
		}
		entry.RequestID, err = orcad.NewUUIDv4()
		if err != nil {
			return err
		}
		raw, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		rows = append(rows, pushUnregisterRow{PushUnregisterEntry: entry, raw: raw})
	}
	if len(rows) == originalLen {
		return nil
	}
	return r.writePushUnregistersLocked(rows)
}

func (r *DeviceRegistry) readPushUnregistersLocked() ([]pushUnregisterRow, error) {
	raw, err := os.ReadFile(filepath.Join(r.root, PushUnregisterOutboxFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("paired: corrupt %s: %w", PushUnregisterOutboxFileName, err)
	}
	if list == nil {
		return nil, fmt.Errorf("paired: corrupt %s: expected an array", PushUnregisterOutboxFileName)
	}
	rows := make([]pushUnregisterRow, 0, len(list))
	requests := make(map[string]struct{}, len(list))
	for i, item := range list {
		var entry PushUnregisterEntry
		if err := json.Unmarshal(item, &entry); err != nil || strings.TrimSpace(entry.RequestID) == "" || strings.TrimSpace(entry.RegistrationID) == "" || strings.TrimSpace(entry.DeviceID) == "" {
			return nil, fmt.Errorf("paired: corrupt %s: invalid row %d", PushUnregisterOutboxFileName, i+1)
		}
		if _, ok := requests[entry.RequestID]; ok {
			return nil, fmt.Errorf("paired: corrupt %s: duplicate request ID in row %d", PushUnregisterOutboxFileName, i+1)
		}
		requests[entry.RequestID] = struct{}{}
		rows = append(rows, pushUnregisterRow{PushUnregisterEntry: entry, raw: item})
	}
	return rows, nil
}

func (r *DeviceRegistry) writePushUnregistersLocked(rows []pushUnregisterRow) error {
	list := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		list[i] = row.raw
	}
	encoded, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(filepath.Join(r.root, PushUnregisterOutboxFileName), encoded)
}
