package profile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// seedGorcaProfile makes a directory that looks like a live Gorca orcad profile: it has Orca-shaped
// profile files (Gorca keeps Orca's layout) plus the Gorca marker and a pairing identity.
func seedGorcaProfile(t *testing.T) (root string, keypair []byte) {
	t.Helper()
	root = t.TempDir()
	keypair = []byte(`{"publicKey":"gorca-live","secretKey":"gorca-live"}`)
	files := map[string][]byte{
		gorcaProfileMarker:       []byte("gorca-go-orcad\n"),
		profileIndexName:         []byte(`{"schemaVersion":1,"profiles":[]}`),
		"orca-e2ee-keypair.json": keypair,
		"orca-devices.json":      []byte(`{"devices":[{"deviceId":"paired-phone"}]}`),
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(root, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, keypair
}

func TestDiscoveryIgnoresGorcaProfileFromInheritedEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	gorcaRoot, _ := seedGorcaProfile(t)
	t.Setenv("ORCA_USER_DATA_PATH", gorcaRoot)
	t.Setenv("ORCA_USER_DATA", gorcaRoot)

	roots, _, err := DiscoverOrcaRoots("")
	if err != nil {
		t.Fatalf("DiscoverOrcaRoots: %v", err)
	}
	gorcaReal, _ := filepath.EvalSymlinks(gorcaRoot)
	for _, r := range roots {
		if r.Path == gorcaRoot || r.Path == gorcaReal {
			t.Fatalf("discovery returned the Gorca profile %q as an Orca source", r.Path)
		}
	}
}

func TestCutoverRefusesGorcaProfileSourceWithoutTouchingIt(t *testing.T) {
	gorcaRoot, keypair := seedGorcaProfile(t)
	candidate := filepath.Join(t.TempDir(), "candidate")

	_, err := ImportFromOrcaSource(context.Background(), ImportOptions{
		SourceRoot:            gorcaRoot,
		CandidateRoot:         candidate,
		RequireExclusiveFence: true,
		ConfirmCutover:        true,
	})
	if !errors.Is(err, ErrSourceIsGorcaProfile) {
		t.Fatalf("expected ErrSourceIsGorcaProfile, got %v", err)
	}
	got, readErr := os.ReadFile(filepath.Join(gorcaRoot, "orca-e2ee-keypair.json"))
	if readErr != nil || !bytes.Equal(got, keypair) {
		t.Fatalf("Gorca pairing identity changed: %q, %v", got, readErr)
	}
	if _, statErr := os.Stat(filepath.Join(gorcaRoot, "orca-identity-backups")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("refused cutover still rotated the Gorca identity: %v", statErr)
	}
}
