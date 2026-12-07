package orcad

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeImageSurvivesBundleReplacement(t *testing.T) {
	profile := t.TempDir()
	source := filepath.Join(t.TempDir(), "orcad.exe")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	stage := func(digest string) string {
		t.Helper()
		path, err := stageRuntimeImage(profile, source, digest)
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	write(source, "old release")
	oldDigest, err := fileSHA256Hex(source)
	if err != nil {
		t.Fatal(err)
	}
	old := stage(oldDigest)
	write(source, "new release")
	if _, err := stageRuntimeImage(t.TempDir(), source, oldDigest); err == nil {
		t.Fatal("staging accepted an executable replaced after bundle verification")
	}
	newDigest, err := fileSHA256Hex(source)
	if err != nil {
		t.Fatal(err)
	}
	newImage := stage(newDigest)
	if newImage == old {
		t.Fatal("update reused the live runtime's executable path")
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "old release" {
		t.Fatalf("update changed the previous runtime image: %q (%v)", data, err)
	}
	if reused := stage(newDigest); reused != newImage {
		t.Fatalf("same release staged to a different path: %s", reused)
	}
	write(newImage, "corrupted cached release")
	if _, err := stageRuntimeImage(profile, source, newDigest); err == nil {
		t.Fatal("staging reused a corrupted executable")
	}
}

func TestActivateRuntimeImageKeepsStablePathAcrossUpdates(t *testing.T) {
	profile := t.TempDir()
	source := filepath.Join(t.TempDir(), "orcad")
	write := func(contents string) string {
		t.Helper()
		if err := os.WriteFile(source, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
		d, err := fileSHA256Hex(source)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	d1 := write("release-1")
	staged1, err := stageRuntimeImage(profile, source, d1)
	if err != nil {
		t.Fatal(err)
	}
	active1, err := activateRuntimeImage(profile, staged1, d1)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(profile, runtimeImageDir, runtimeImageCurrentDir, "orcad")
	if active1 != wantPath {
		t.Fatalf("active path = %q, want %q", active1, wantPath)
	}
	if got := RuntimeImageDigest(profile, active1); got != d1 {
		t.Fatalf("RuntimeImageDigest(release-1) = %q, want %q", got, d1)
	}

	// Stage release-2 while release-1 is active; current/orcad must not change until activated.
	d2 := write("release-2")
	staged2, err := stageRuntimeImage(profile, source, d2)
	if err != nil {
		t.Fatal(err)
	}
	if got := RuntimeImageDigest(profile, active1); got != d1 {
		t.Fatalf("staging release-2 modified active image: got %q, want %q", got, d1)
	}

	// Activate release-2: path stays identical, digest updates to d2, and staged1 remains intact for rollback.
	active2, err := activateRuntimeImage(profile, staged2, d2)
	if err != nil {
		t.Fatal(err)
	}
	if active2 != active1 {
		t.Fatalf("active path changed across update: %q -> %q", active1, active2)
	}
	if got := RuntimeImageDigest(profile, active2); got != d2 {
		t.Fatalf("RuntimeImageDigest(release-2) = %q, want %q", got, d2)
	}
	if _, err := verifiedRuntimeImage(profile, d1, "orcad"); err != nil {
		t.Fatalf("previous staged image lost after activation: %v", err)
	}

	// Rollback to d1 keeps the same stable path and restores digest d1.
	rolled, err := activateRuntimeImage(profile, staged1, d1)
	if err != nil {
		t.Fatal(err)
	}
	if rolled != wantPath || RuntimeImageDigest(profile, rolled) != d1 {
		t.Fatalf("rollback failed: path=%q digest=%q", rolled, RuntimeImageDigest(profile, rolled))
	}
}
