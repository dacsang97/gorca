// This test runs beside the pinned MyGo CLI in a disposable copy. The only
// injected behavior is trust for the fixture's loopback HTTPS server; the CLI
// builds and signs the archives and delta as it would for release.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestGOrcaBuildDeltaFixture(t *testing.T) {
	root := os.Getenv("GORCA_MYGO_FIXTURE_ROOT")
	pem, err := os.ReadFile(filepath.Join(root, "server.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		t.Fatal("invalid loopback server certificate")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	previous := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() { http.DefaultTransport = previous })

	payload := filepath.Join(root, "app", "resources", "windows-amd64", "gorcad-payload")
	if err := os.MkdirAll(payload, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, build := range []struct{ version, out string }{{"1.0.0", "old"}, {"1.0.1", "new"}} {
		if err := os.WriteFile(filepath.Join(payload, "version.txt"), []byte(build.version), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := runBuild([]string{"-platform", "windows/amd64", "-skip-installer", "-version", build.version,
			"-o", filepath.Join(root, build.out), filepath.Join(root, "app")}); err != nil {
			t.Fatalf("MyGo fixture build %s: %v", build.version, err)
		}
	}
}
