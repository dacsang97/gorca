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
