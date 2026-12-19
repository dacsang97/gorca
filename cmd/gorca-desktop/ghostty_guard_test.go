package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPackagedGhosttyGuardStripsEnvRefusesSymlinksAndChecksSHA256(t *testing.T) {
	t.Setenv("MYGO_GHOSTTY_VT", "/tmp/evil.dylib")
	t.Setenv("GORCA_ORCAD_BIN", "/tmp/hijack-orcad")
	t.Setenv("ORCA_INSTANCE_ID", "hijack-inst")
	dir := t.TempDir()
	fakeLib := filepath.Join(dir, "libghostty-vt.dylib")
	if err := os.WriteFile(fakeLib, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := verifyPackagedGhosttyInDirs("darwin-arm64", []string{dir})
	if err == nil {
		t.Fatalf("expected SHA-256 mismatch error for tampered library")
	}
	for _, envName := range []string{"MYGO_GHOSTTY_VT", "GORCA_ORCAD_BIN", "ORCA_INSTANCE_ID"} {
		if got := os.Getenv(envName); got != "" {
			t.Fatalf("expected %s to be unset, got %q", envName, got)
		}
	}

	if runtime.GOOS != "windows" {
		symDir := t.TempDir()
		if sErr := os.Symlink(fakeLib, filepath.Join(symDir, "libghostty-vt.dylib")); sErr == nil {
			if err := verifyPackagedGhosttyInDirs("darwin-arm64", []string{symDir}); err == nil {
				t.Fatal("expected symlinked libghostty-vt.dylib to be refused")
			}
		}
	}
}
