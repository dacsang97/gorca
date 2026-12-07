package paired

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

func loadPushTestRegistry(t *testing.T, rows ...DeviceEntry) (*DeviceRegistry, string) {
	t.Helper()
	root := t.TempDir()
	for i := range rows {
		token, err := orcad.NewUUIDv4()
		if err != nil {
			t.Fatal(err)
		}
		rows[i].TokenHash = hashPairingToken(token)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, DevicesFileName), data, 0o600); err != nil {
		t.Fatal(err)
	}
	registry, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	return registry, root
}

func TestPushTargetsImportAndPersistConcreteFilter(t *testing.T) {
	now := time.Now()
	expiry := now.Add(time.Hour).UnixMilli()
	imported, err := json.Marshal(map[string]any{
		"registrationId": "imported", "expiresAt": expiry, "filter": map[string]bool{},
	})
	if err != nil {
		t.Fatal(err)
	}
	seen := now.UnixMilli()
	registry, root := loadPushTestRegistry(t,
		DeviceEntry{DeviceID: "phone", Scope: "mobile", LastSeenAt: seen, PushRegistration: imported},
		DeviceEntry{DeviceID: "orphan", Scope: "mobile", LastSeenAt: seen, ParentDeviceID: "missing", PushRegistration: imported},
		DeviceEntry{DeviceID: "desktop", Scope: "runtime", LastSeenAt: seen, PushRegistration: imported},
		DeviceEntry{DeviceID: "offer", Scope: "mobile", PushRegistration: imported},
		DeviceEntry{DeviceID: "expired", Scope: "mobile", LastSeenAt: seen, PushRegistration: json.RawMessage(`{"registrationId":"expired","expiresAt":1,"filter":{}}`)},
	)
	want := []PushTarget{{DeviceID: "phone", Registration: PushRegistration{
		RegistrationID: "imported", ExpiresAt: expiry, Filter: PushFilter{Sound: true},
	}}}
	if got := registry.PushTargets(); !slices.Equal(got, want) {
		t.Fatalf("imported targets = %+v, want %+v", got, want)
	}

	next := PushRegistration{RegistrationID: "new", Platform: "ios", APNSEnvironment: "sandbox", TokenDigest: "digest", RegisteredAt: seen, ExpiresAt: expiry}
	for _, id := range []string{"orphan", "desktop", "offer", "revoked"} {
		if stored, err := registry.SetPushRegistration(id, next); stored || err != nil {
			t.Fatalf("set for ineligible %s = %v, %v", id, stored, err)
		}
	}
	if stored, err := registry.SetPushRegistration("phone", next); !stored || err != nil {
		t.Fatalf("set for phone = %v, %v", stored, err)
	}
	reloaded, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	want[0].Registration = next
	if got := reloaded.PushTargets(); !slices.Equal(got, want) {
		t.Fatalf("stored targets = %+v, want %+v", got, want)
	}
}

func TestPushUnregisterOutboxStaleAndMatchingCleanup(t *testing.T) {
	registry, root := loadPushTestRegistry(t, DeviceEntry{DeviceID: "phone", Scope: "mobile", LastSeenAt: time.Now().UnixMilli()})
	outbox := filepath.Join(root, PushUnregisterOutboxFileName)
	const unrelated = `[{"reqId":"other-req","deviceId":"other-phone","registrationId":"other-reg","future":{"value":3}}]`
	if err := os.WriteFile(outbox, []byte(unrelated), 0o600); err != nil {
		t.Fatal(err)
	}
	next := PushRegistration{RegistrationID: "current", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	if stored, err := registry.SetPushRegistration("phone", next); !stored || err != nil {
		t.Fatalf("set for phone = %v, %v", stored, err)
	}
	if cleared, err := registry.ClearPushRegistration("phone", "stale"); cleared || err != nil {
		t.Fatalf("stale clear = %v, %v", cleared, err)
	}
	// This is the state left if the durable outbox write succeeds but the local clear fails.
	if err := registry.QueuePushUnregister("phone", "current"); err != nil {
		t.Fatal(err)
	}
	if got, err := registry.PendingPushUnregisters(); err != nil || len(got) != 1 || got[0].RequestID != "other-req" {
		t.Fatalf("pending with attached delete = %+v, %v", got, err)
	}
	if stored, err := registry.SetPushRegistration("phone", next); stored || err == nil {
		t.Fatalf("set with stale delete queued = %v, %v", stored, err)
	}
	if cleared, err := registry.ClearPushRegistration("phone", "current"); !cleared || err != nil {
		t.Fatalf("matching clear = %v, %v", cleared, err)
	}
	if err := registry.QueuePushUnregister("phone", "current"); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadDeviceRegistry(root)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.PushTargets(); len(got) != 0 {
		t.Fatalf("cleared registration returned after reload: %+v", got)
	}
	pending, err := reloaded.PendingPushUnregisters()
	if err != nil || len(pending) != 2 || pending[1].DeviceID != "phone" || pending[1].RegistrationID != "current" || pending[1].RequestID == "" {
		t.Fatalf("pending after clear = %+v, %v", pending, err)
	}
	if err := reloaded.CompletePushUnregister(pending[1].RequestID); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(outbox)
	if err != nil {
		t.Fatal(err)
	}
	var compact json.RawMessage
	compact, err = json.Marshal(json.RawMessage(data))
	if err != nil || string(compact) != unrelated {
		t.Fatalf("outbox after completion = %s, %v", compact, err)
	}
}

func TestPushUnregisterOutboxCorruptionPreventsForgettingRegistration(t *testing.T) {
	registry, root := loadPushTestRegistry(t, DeviceEntry{DeviceID: "phone", Scope: "mobile", LastSeenAt: time.Now().UnixMilli()})
	registration := PushRegistration{RegistrationID: "current", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()}
	if stored, err := registry.SetPushRegistration("phone", registration); !stored || err != nil {
		t.Fatalf("set for phone = %v, %v", stored, err)
	}
	outbox := filepath.Join(root, PushUnregisterOutboxFileName)
	const corrupt = `[{"reqId":"existing-row","deviceId":"other-phone","registrationId":"other-reg"},null]`
	if err := os.WriteFile(outbox, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if cleared, err := registry.ClearPushRegistration("phone", ""); cleared || err == nil {
		t.Fatalf("clear with corrupt outbox = %v, %v", cleared, err)
	}
	if revoked, err := registry.RevokeDevice("phone"); len(revoked) != 0 || err == nil {
		t.Fatalf("revoke with corrupt outbox = %v, %v", revoked, err)
	}
	if err := registry.CompletePushUnregister("existing-row"); err == nil {
		t.Fatal("completed a request in a corrupt outbox")
	}
	if got := registry.PushTargets(); len(got) != 1 || got[0].Registration != registration {
		t.Fatalf("failed cleanup forgot the registration: %+v", got)
	}
	if data, err := os.ReadFile(outbox); err != nil || string(data) != corrupt {
		t.Fatalf("corrupt outbox was changed: %s, %v", data, err)
	}
}
