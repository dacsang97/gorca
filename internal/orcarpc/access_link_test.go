package orcarpc_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func accessLink(t *testing.T, endpoint, token, key, scope string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"v": 2, "endpoint": endpoint, "deviceToken": token, "publicKeyB64": key, "pairedDeviceId": "device", "scope": scope})
	if err != nil {
		t.Fatal(err)
	}
	return "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(raw)
}

func TestAddRemoteAccessLinkExchangesAndPreservesCatalog(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	var mu sync.Mutex
	credential := "ticket-secret"
	server := httptest.NewServer(paired.New(key, func(value string) bool {
		mu.Lock()
		defer mu.Unlock()
		return value == "ticket-secret" || value == credential
	}, func(_ context.Context, request []byte) ([]byte, error) {
		var req orcarpc.Request
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		res := orcarpc.Response{ID: req.ID, OK: true}
		switch req.Method {
		case "status.get":
			res.Result = json.RawMessage(`{"runtimeId":"remote","pairedDeviceId":"device","deviceScope":"runtime","machineName":"Lab","hostPlatform":"win32","capabilities":["pairing.ticket-exchange.v1"]}`)
		case "pairing.exchangeTicket":
			catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
			if err != nil {
				t.Errorf("catalog before exchange: %v", err)
			} else if summaries := catalog.Summaries(); len(summaries) != 1 || summaries[0].Name != "Lab" {
				t.Error("paired host must appear in the catalog before exchange")
			} else if saved, err := catalog.Resolve(summaries[0].ID); err != nil || saved.DeviceToken != "ticket-secret" {
				t.Error("original ticket must be saved before exchange")
			}
			params, ok := req.Params.(map[string]any)
			if !ok {
				t.Error("invalid exchange parameters")
				return nil, nil
			}
			token, ok := params["deviceToken"].(string)
			if !ok {
				t.Error("missing exchange token")
				return nil, nil
			}
			mu.Lock()
			credential = token
			mu.Unlock()
			res.Result = json.RawMessage(`{"deviceId":"device"}`)
		default:
			t.Errorf("unexpected method %s", req.Method)
		}
		return json.Marshal(res)
	}))
	defer server.Close()
	path := filepath.Join(root, "orca-environments.json")
	original := `{"version":1,"futureTop":{"keep":true},"environments":[{"kind":"future","id":"future-id","data":{"preserve":"yes"}}]}`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	side := `{"version":1,"entries":{"future-id":{"kind":"unknown","keep":true}}}`
	if err := os.WriteFile(filepath.Join(root, "orca-environment-sidecar.json"), []byte(side), 0o600); err != nil {
		t.Fatal(err)
	}
	link := accessLink(t, "ws"+strings.TrimPrefix(server.URL, "http"), "ticket-secret", base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "runtime")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	summary, err := orcarpc.AddRemoteAccessLink(ctx, root, link, orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Name != "Lab" || summary.ID == "" || summary.HostPlatform != "win32" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	if summaries := catalog.Summaries(); len(summaries) != 1 || summaries[0].HostPlatform != "win32" {
		t.Fatalf("saved platform missing: %+v", summaries)
	}
	resolved, err := catalog.Resolve(summary.ID)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	expected := credential
	mu.Unlock()
	if resolved.DeviceToken != expected || expected == "ticket-secret" || len(expected) != 48 {
		t.Fatal("ticket was not replaced by a durable credential")
	}
	client, err := catalog.Connect(ctx, summary.ID, orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "ticket-secret") || !strings.Contains(string(data), `"futureTop":{"keep":true}`) || !strings.Contains(string(data), `"preserve":"yes"`) {
		t.Fatal("catalog lost future data or retained the shared ticket")
	}
	sideAfter, err := os.ReadFile(filepath.Join(root, "orca-environment-sidecar.json"))
	if err != nil || string(sideAfter) != side {
		t.Fatal("sidecar changed")
	}
	if _, err := orcarpc.AddRemoteAccessLink(ctx, root, link, orcarpc.ConnectOptions{}); err == nil {
		t.Fatal("duplicate host accepted")
	}
}

func TestRemoteAccessLinkRejectsBadInputAndWrongPin(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(paired.New(key, func(string) bool { return true }, func(_ context.Context, _ []byte) ([]byte, error) {
		t.Error("untrusted server reached RPC handler")
		return nil, nil
	}))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
	wrong := accessLink(t, endpoint, "private-token", base64.StdEncoding.EncodeToString(other.PublicKey().Bytes()), "runtime")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	root := t.TempDir()
	if _, err := orcarpc.AddRemoteAccessLink(ctx, root, wrong, orcarpc.ConnectOptions{}); err == nil || strings.Contains(err.Error(), "private-token") {
		t.Fatal("wrong key accepted or token leaked")
	}
	if _, err := os.Stat(filepath.Join(root, "orca-environments.json")); !os.IsNotExist(err) {
		t.Fatal("failed pairing wrote catalog")
	}
	mobile := accessLink(t, endpoint, "private-token", base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "mobile")
	if _, err := orcarpc.RemoteAccessLinkEndpoint(mobile); err == nil {
		t.Fatal("mobile offer accepted")
	}
	if _, err := orcarpc.RemoteAccessLinkEndpoint("orca://pairing?code=anything"); err == nil {
		t.Fatal("invalid URL accepted")
	}
}

func TestAddRemoteAccessLinkUsesExplicitName(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	server := httptest.NewServer(paired.New(key, func(value string) bool { return value == "ticket" }, func(_ context.Context, request []byte) ([]byte, error) {
		var req orcarpc.Request
		if err := json.Unmarshal(request, &req); err != nil {
			return nil, err
		}
		if req.Method != "status.get" {
			t.Errorf("unexpected RPC %q", req.Method)
		}
		return json.Marshal(orcarpc.Response{
			ID:     req.ID,
			OK:     true,
			Result: json.RawMessage(`{"runtimeId":"remote","machineName":"Lab","deviceScope":"runtime"}`),
		})
	}))
	defer server.Close()
	link := accessLink(t, "ws"+strings.TrimPrefix(server.URL, "http"), "ticket", base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()), "runtime")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	summary, err := orcarpc.AddRemoteAccessLinkWithName(ctx, root, link, "Build Box", orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if summary.Name != "Build Box" {
		t.Fatalf("summary name = %q, want explicit name", summary.Name)
	}
	catalog, err := orcarpc.ReadSavedRemoteCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	if summaries := catalog.Summaries(); len(summaries) != 1 || summaries[0].Name != "Build Box" {
		t.Fatalf("saved summaries = %+v, want custom name", summaries)
	}
}

func TestRemoteAccessLinkExplainsInvalidInputWithoutEchoingIt(t *testing.T) {
	const marker = "private-example"
	code := base64.RawURLEncoding.EncodeToString([]byte(`{"v":99,"deviceToken":"private-example"}`))
	for _, tc := range []struct{ input, hint string }{
		{" \t ", "Enter an Orca access link"},
		{`"orca://pair?code=` + marker + `"`, "Remove surrounding quotes or extra text"},
		{"Copied: orca://pair?code=" + marker, "Remove surrounding quotes or extra text"},
		{"orca://pair", "missing its pairing code"},
		{"orca://pair?code=" + marker + "%0A" + marker, "single unbroken line"},
		{marker + "!", "Copy the full link"},
		{accessLink(t, "ws://localhost", marker, "key", "mobile"), "mobile-only access"},
		{"orca://pair?code=" + code, "unsupported version"},
		{accessLink(t, "ws://localhost", marker, "invalid-key", "runtime"), "Generate a new link"},
	} {
		_, err := orcarpc.RemoteAccessLinkEndpoint(tc.input)
		if err == nil || !strings.Contains(err.Error(), tc.hint) || strings.Contains(err.Error(), marker) {
			t.Errorf("expected a redacted diagnostic containing %q, got %v", tc.hint, err)
		}
	}
}
