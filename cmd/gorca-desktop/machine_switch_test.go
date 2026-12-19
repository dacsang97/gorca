package main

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
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestMachineSwitchReusesOnlyUnchangedPairing(t *testing.T) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(paired.New(key, func(value string) bool { return value == "fixture" }, func(_ context.Context, raw []byte) ([]byte, error) {
		var req orcarpc.Request
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		return json.Marshal(orcarpc.Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"runtimeId":"studio","pairedDeviceId":"desktop"}`)})
	}))
	defer server.Close()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, orcad.CommitMarkerFile), []byte(`{"schemaVersion":1,"activeProfileId":"test"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	pin := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	record := `{"version":1,"environments":[{"id":"studio","name":"Studio","createdAt":1,"pairingRevision":1,"preferredEndpointId":"main","pairedDeviceId":"desktop","endpoints":[{"id":"main","kind":"websocket","endpoint":"` + url + `","deviceToken":"fixture","publicKeyB64":"` + pin + `"}]}]}`
	writeCatalog := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "orca-environments.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCatalog(record)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r := &desktopRuntime{machineID: "studio"}
	r.client, r.status, err = connectRuntime(ctx, nil, root, r.machineID, orcarpc.ConnectOptions{}, &r.binding)
	if err != nil {
		t.Fatal(err)
	}
	forgotten := make(chan *orcarpc.Client, 1)
	cache := runtimeCache{forget: func(c *orcarpc.Client) { forgotten <- c }}
	defer cache.clear()
	first := r.activate()
	r.owner.Store(nil)
	cache.park(r)
	stale := cache.parked[0]
	warm := cache.take("studio")
	if warm == nil || !warm.canResume(ctx, nil, root) {
		t.Fatal("quick return lost the live connection")
	}
	second := warm.activate()
	if first == second || first.Mux != second.Mux || first.WS != second.WS {
		t.Fatal("return must preserve terminal streams but reject results from the previous visit")
	}
	warm.owner.Store(nil)
	cache.park(warm)
	cache.drop("studio", stale) // expiry from the first visit raced with the second
	if cache.take("studio") != r {
		t.Fatal("old expiry evicted a newer visit")
	}
	writeCatalog(strings.Replace(record, "fixture", "replacement", 1))
	if r.canResume(ctx, nil, root) {
		t.Fatal("re-paired server kept the prior connection")
	}
	writeCatalog(record)
	if err := orcad.WriteMirroredPairedPortForwards(root, json.RawMessage(`{"studio":{}}`)); err != nil {
		t.Fatal(err)
	}
	if r.canResume(ctx, nil, root) {
		t.Fatal("new forward settings were bypassed by reuse")
	}
	cache.park(r)
	cache.disconnected(r)
	if cache.take("studio") != nil {
		t.Fatal("disconnected runtime remained available")
	}
	select {
	case got := <-forgotten:
		if got != r.client {
			t.Fatal("wrong terminal sessions retired")
		}
	case <-ctx.Done():
		t.Fatal("parked terminal sessions were not released")
	}
}
