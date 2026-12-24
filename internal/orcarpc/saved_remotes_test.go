package orcarpc_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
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
	} else if !strings.Contains(err.Error(), "pinned host key") || !strings.Contains(err.Error(), "re-pair") {
		t.Fatalf("host key rejection should explain how to recover: %v", err)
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

func TestSavedRemoteAllowsDirectServerWithSidecarPairingRevisionFloor(t *testing.T) {
	root := t.TempDir()
	pub := base64.StdEncoding.EncodeToString(make([]byte, 32))
	registry := `{"version":1,"environments":[{"id":"tailnet-peer","name":"Studio Mac","createdAt":1000,"pairingRevision":1000,"preferredEndpointId":"ep-ts","pairedDeviceId":"dev-1","endpoints":[{"id":"ep-ts","kind":"websocket","endpoint":"ws://100.99.209.25:6768","deviceToken":"tok-123","publicKeyB64":"` + pub + `"}]}]}`
	sidecar := `{"version":1,"entries":{"tailnet-peer":{"binding":{"createdAt":1000,"pairingRevision":1000,"preferredEndpointId":"ep-ts"},"pairingRevisionFloor":2000,"runtimeId":"rt-prev"}}}`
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
	if len(rows) != 1 || rows[0].Unavailable != "" {
		t.Fatalf("expected direct Tailscale server with sidecar pairingRevisionFloor to remain available, got %+v", rows)
	}
	resolved, err := catalog.Resolve("tailnet-peer")
	if err != nil || resolved.URL != "ws://100.99.209.25:6768" {
		t.Fatalf("unexpected resolved server: %+v, err=%v", resolved, err)
	}
}

func TestDialTailnetWithHostFallbackReachesHostServer(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const token = "host-tailscale-token"
	server := httptest.NewServer(paired.New(key, func(value string) bool { return value == token }, func(_ context.Context, request []byte) ([]byte, error) {
		var req orcarpc.Request
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		res := orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"runtimeId":"host-ts-rt","pairedDeviceId":"dev-host-ts"}`)}
		return json.Marshal(res)
	}))
	defer server.Close()
	targetAddr := strings.TrimPrefix(server.URL, "http://")

	embeddedAttempts := 0
	httpClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return orcarpc.DialTailnetWithHostFallback(ctx, network, targetAddr, true, true, func(context.Context, string) (net.Conn, error) {
					embeddedAttempts++
					return nil, errors.New("embedded Tailscale is not connected")
				})
			},
		},
	}

	root := t.TempDir()
	pub := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	record := `{"version":1,"environments":[{"id":"host-ts","name":"Host Tailnet","createdAt":1,"pairingRevision":1,"preferredEndpointId":"main","pairedDeviceId":"dev-host-ts","endpoints":[{"id":"main","kind":"websocket","endpoint":"ws://100.99.209.25:6768","deviceToken":"` + token + `","publicKeyB64":"` + pub + `"}]}]}`
	if err := os.WriteFile(filepath.Join(root, "orca-environments.json"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cl, err := catalog.Connect(ctx, "host-ts", orcarpc.ConnectOptions{RemoteHTTPClient: httpClient})
	if err != nil {
		t.Fatalf("expected fallback to host network to succeed when embedded Tailscale is disconnected: %v", err)
	}
	defer cl.Close()
	if embeddedAttempts == 0 || cl.RuntimeID != "host-ts-rt" {
		t.Fatalf("unexpected fallback connection state: attempts=%d runtimeID=%q", embeddedAttempts, cl.RuntimeID)
	}
}

func TestForgetSavedRemoteRemovesAManagedLinkAndItsSidecarEntry(t *testing.T) {
	root := t.TempDir()
	registry := `{"version":1,"environments":[` +
		`{"id":"laptop","name":"Laptop","createdAt":1,"pairingRevision":1,"connectionDependency":"ssh-tunnel","preferredEndpointId":"ws","endpoints":[]},` +
		`{"id":"desk","name":"Desk","createdAt":1,"pairingRevision":1,"connectionDependency":"ssh-tunnel","preferredEndpointId":"ws","endpoints":[]}]}`
	sidecar := `{"version":1,"entries":{"laptop":{"binding":{"createdAt":1,"pairingRevision":1,"preferredEndpointId":"ws"},"orcadDeployment":{}},"desk":{"binding":{"createdAt":1,"pairingRevision":1,"preferredEndpointId":"ws"}}}}`
	for name, value := range map[string]string{"orca-environments.json": registry, "orca-environment-sidecar.json": sidecar} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := orcarpc.RemoveSavedRemote(root, "laptop"); err == nil {
		t.Fatal("a link Orca manages was removed from a catalog that may be shared with it")
	}
	if err := orcarpc.ForgetSavedRemote(root, "laptop"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"orca-environments.json", "orca-environment-sidecar.json"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || bytes.Contains(raw, []byte(`"laptop"`)) || !bytes.Contains(raw, []byte(`"desk"`)) {
			t.Fatalf("%s after forgetting laptop: %s (%v)", name, raw, err)
		}
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if rows := catalog.Summaries(); err != nil || len(rows) != 1 || rows[0].ID != "desk" {
		t.Fatalf("catalog after forgetting laptop: %+v (%v)", rows, err)
	}
	if err := orcarpc.ForgetSavedRemote(root, "laptop"); err == nil {
		t.Fatal("forgetting an unknown machine reported success")
	}
}
