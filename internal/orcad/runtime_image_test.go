package orcad

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimeImageSurvivesBundleReplacement(t *testing.T) {
	profile := t.TempDir()
	source := filepath.Join(t.TempDir(), "gorcad.exe")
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
	legacy := filepath.Join(filepath.Dir(old), "orcad.exe")
	if err := os.Rename(old, legacy); err != nil {
		t.Fatal(err)
	}
	if got, err := verifiedRuntimeImage(profile, oldDigest, "gorcad.exe"); err != nil || got != legacy {
		t.Fatalf("resolve pre-rename runtime: %s, %v", got, err)
	}
	write(legacy, "corrupted legacy release")
	if _, err := verifiedRuntimeImage(profile, oldDigest, "gorcad.exe"); err == nil {
		t.Fatal("rollback accepted a corrupted legacy runtime")
	}
	write(newImage, "corrupted cached release")
	if _, err := stageRuntimeImage(profile, source, newDigest); err == nil {
		t.Fatal("staging reused a corrupted executable")
	}
}

func TestStagedRuntimeRestartActivatesConPTYAssets(t *testing.T) {
	profile := t.TempDir()
	src := t.TempDir()
	write := func(path, contents string) string {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
		d, err := fileSHA256Hex(path)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	runtimeDigest := write(filepath.Join(src, "gorcad.exe"), "runtime")
	dllDigest := write(filepath.Join(src, "conpty.dll"), "dll")
	ocDigest := write(filepath.Join(src, "OpenConsole.exe"), "openconsole")
	staged, err := stageRuntimeImage(profile, filepath.Join(src, "gorcad.exe"), runtimeDigest)
	if err != nil {
		t.Fatal(err)
	}
	if err := stageConPTYAssets(profile, src, runtimeDigest, dllDigest, ocDigest); err != nil {
		t.Fatal(err)
	}
	if _, err := activateRuntimeImage(profile, staged, runtimeDigest); err != nil {
		t.Fatal(err)
	}
	current := filepath.Join(profile, runtimeImageDir, runtimeImageCurrentDir, "conpty")
	if _, err := os.Stat(current); !os.IsNotExist(err) {
		t.Fatalf("ConPTY assets present before activation: %v", err)
	}

	// A restart from the staged digest must publish the assets beside current/orcad.
	if err := activateStagedConPTYAssets(profile, runtimeDigest); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"conpty.dll": dllDigest, "OpenConsole.exe": ocDigest} {
		if got, err := fileSHA256Hex(filepath.Join(current, name)); err != nil || got != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}

	// A generation staged before the digest file existed still activates.
	if err := os.Remove(filepath.Join(profile, runtimeImageDir, runtimeDigest, conptyDigestFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(current); err != nil {
		t.Fatal(err)
	}
	if err := activateStagedConPTYAssets(profile, runtimeDigest); err != nil {
		t.Fatal(err)
	}
	if got, err := fileSHA256Hex(filepath.Join(current, "conpty.dll")); err != nil || got != dllDigest {
		t.Fatalf("legacy generation conpty.dll = %q (%v)", got, err)
	}
}

func TestActivateRuntimeImageKeepsStablePathAcrossUpdates(t *testing.T) {
	profile := t.TempDir()
	source := filepath.Join(t.TempDir(), "gorcad")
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
	wantPath := filepath.Join(profile, runtimeImageDir, runtimeImageCurrentDir, "gorcad")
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
	if _, err := verifiedRuntimeImage(profile, d1, "gorcad"); err != nil {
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

func TestPruneRuntimeImagesKeepsWhatARollbackNeeds(t *testing.T) {
	profile := t.TempDir()
	cache := filepath.Join(profile, runtimeImageDir)
	digest := func(c string) string { return strings.Repeat(c, 64) }
	// Oldest first: the running and replaced builds are kept whatever their age.
	names := []string{digest("a"), digest("b"), digest("c"), digest("d"), digest("e"), runtimeImageCurrentDir, ".stage-1", "notes"}
	for i, name := range names {
		dir := filepath.Join(cache, name)
		if err := os.MkdirAll(filepath.Join(dir, "conpty"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "gorcad"), []byte(name), 0o700); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-len(names)) * time.Hour)
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
	}
	remaining := func() map[string]bool {
		entries, err := os.ReadDir(cache)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, entry := range entries {
			got[entry.Name()] = true
		}
		return got
	}
	pruneRuntimeImages(profile, digest("a"), digest("b"))
	want := map[string]bool{
		digest("a"): true, digest("b"): true, digest("e"): true,
		runtimeImageCurrentDir: true, ".stage-1": true, "notes": true,
	}
	if got := remaining(); !maps.Equal(got, want) {
		t.Fatalf("after pruning: %v, want %v", got, want)
	}
	// A plain restart replaces nothing and still keeps one build to go back to.
	pruneRuntimeImages(profile, digest("a"), digest("a"))
	delete(want, digest("b"))
	if got := remaining(); !maps.Equal(got, want) {
		t.Fatalf("after a restart: %v, want %v", got, want)
	}
}

func TestUpdateRestartRecordsTheReplacedDesktop(t *testing.T) {
	profile := t.TempDir()
	source := filepath.Join(t.TempDir(), "gorcad")
	if err := os.WriteFile(source, []byte("updated release"), 0o700); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSHA256Hex(source)
	if err != nil {
		t.Fatal(err)
	}
	image, err := stageRuntimeImage(profile, source, digest)
	if err != nil {
		t.Fatal(err)
	}
	current, err := activateRuntimeImage(profile, image, digest)
	if err != nil {
		t.Fatal(err)
	}
	// The app that made the previous image has since been replaced by an update.
	stale := []byte(`{"path":"/old/GOrca","dev":1,"ino":1}`)
	if err := WritePrivateFileAtomic(filepath.Join(filepath.Dir(current), DesktopSourceFile), stale); err != nil {
		t.Fatal(err)
	}

	stop := errors.New("stop before launch")
	s := NewSupervisor(SupervisorOptions{
		UserDataDir:           profile,
		GoCompanion:           source,
		RequireSignedManifest: true,
		Probe:                 func(context.Context, *RuntimeMetadata) error { return errors.New("not running") },
		ResolveHelpers:        func(context.Context) (NativeOrcadBundle, error) { return NativeOrcadBundle{}, stop },
	})
	if _, err := s.StartRuntimeImage(context.Background(), digest); !errors.Is(err, stop) {
		t.Fatalf("restart from the staged image: %v", err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := FileIDOf(self)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := ReadDesktopSource(current); !ok || got != want {
		t.Fatalf("recorded desktop = %v (%v), want the running one %v", got, ok, want)
	}
}
