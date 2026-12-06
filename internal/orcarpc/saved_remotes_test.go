package orcarpc_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSavedRemoteUsesOriginalCredentialAndPinnedHost(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const token = "outgoing-device-secret"
	server := httptest.NewServer(paired.New(key, func(value string) bool { return value == token }, func(_ context.Context, request []byte) ([]byte, error) {
		var req orcarpc.Request
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		res := orcarpc.Response{ID: req.ID, OK: true}
		switch req.Method {
		case "status.get":
			res.Result = json.RawMessage(`{"runtimeId":"test-remote","pairedDeviceId":"saved-device"}`)
		case "repo.list":
			res.Result = json.RawMessage(`[{"id":"remote-only","path":"D:\\work"}]`)
		default:
			t.Errorf("unexpected remote RPC %s", req.Method)
		}
		return json.Marshal(res)
	}))
	defer server.Close()
	root := t.TempDir()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "?private=value"
	record := `{"version":1,"environments":[{"id":"lab","name":"Windows lab","createdAt":1,"pairingRevision":2,"preferredEndpointId":"main","pairedDeviceId":"saved-device","endpoints":[{"id":"main","kind":"websocket","endpoint":"` + url + `","deviceToken":"` + token + `","publicKeyB64":"` + base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()) + `"}]}]}`
	path := filepath.Join(root, "orca-environments.json")
	if err := os.WriteFile(path, []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := json.Marshal(catalog.Summaries())
	if err != nil || bytes.Contains(summary, []byte(token)) || bytes.Contains(summary, []byte("private=value")) || !bytes.Contains(summary, []byte("Windows lab")) {
		t.Fatal("incorrect public saved server projection")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := catalog.Connect(ctx, "id:lab", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	rows, err := client.RepoList(ctx)
	if err != nil || len(rows) != 1 || rows[0].ID != "remote-only" || client.Local != nil || client.RuntimeID != "test-remote" {
		t.Fatalf("remote connection used an unexpected source: %+v, %v", rows, err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != record {
		t.Fatal("original Orca catalog changed")
	}

	other, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	changed := strings.Replace(record, base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), base64.StdEncoding.EncodeToString(other.PublicKey().Bytes()), 1)
	if err := os.WriteFile(path, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}
	wrongPin, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	if client, err := wrongPin.Connect(ctx, "lab", orcarpc.ConnectOptions{}); err == nil {
		client.Close()
		t.Fatal("accepted an incorrect remote public key")
	}
}

func TestSavedRemoteDoesNotOpenManagedPreferredEndpoint(t *testing.T) {
	root := t.TempDir()
	registry := `{"version":1,"environments":[{"id":"lab","name":"Lab","createdAt":1,"pairingRevision":3,"preferredEndpointId":"primary","endpoints":[{"id":"primary","kind":"websocket","endpoint":"ws://127.0.0.1:65534","deviceToken":"ignored","publicKeyB64":"ignored"}]}]}`
	sidecar := `{"version":1,"entries":{"lab":{"binding":{"createdAt":1,"pairingRevision":2,"preferredEndpointId":"old"},"pendingBinding":{"createdAt":1,"pairingRevision":3,"preferredEndpointId":"primary"},"sshAccess":{"endpointId":"primary"}}}}`
	for name, value := range map[string]string{"orca-environments.json": registry, "orca-environment-sidecar.json": sidecar} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	rows := catalog.Summaries()
	if len(rows) != 1 || !strings.Contains(rows[0].Unavailable, "Orca-managed") {
		t.Fatalf("pending overlay ignored: %+v", rows)
	}
	if _, err := catalog.Connect(t.Context(), "lab", orcarpc.ConnectOptions{}); err == nil || !strings.Contains(err.Error(), "Orca-managed") {
		t.Fatal("attempted a direct connection from a managed link")
	}
}

func TestRemoveSavedRemotePreservesOtherRecords(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "orca-environments.json")
	studio := `{"id":"studio","name":"Studio","createdAt":1,"preferredEndpointId":"main","endpoints":[{"id":"main","kind":"websocket","endpoint":"ws://studio.invalid","deviceToken":"test-fixture","publicKeyB64":"` + base64.StdEncoding.EncodeToString(make([]byte, 32)) + `"}]}`
	other := strings.Replace(studio, `"id":"studio"`, `"id":"other"`, 1)
	registry := `{"version":1,"futureField":42,"environments":[` + studio + `,` + other + `]}`
	if err := os.WriteFile(path, []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := orcarpc.RemoveSavedRemote(root, "studio"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte(other)) || !bytes.Contains(raw, []byte(`"futureField":42`)) || bytes.Contains(raw, []byte(`"id":"studio"`)) {
		t.Fatalf("removal modified the wrong entries: %v", err)
	}
	if err := orcarpc.RemoveSavedRemote(root, "studio"); err == nil {
		t.Fatal("removing an unknown ID reported success")
	}
}
