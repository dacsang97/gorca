package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackagedGhosttyGuardStripsEnvAndChecksSHA256(t *testing.T) {
	t.Setenv("MYGO_GHOSTTY_VT", "/tmp/evil.dylib")
	dir := t.TempDir()
	fakeLib := filepath.Join(dir, "libghostty-vt.dylib")
	if err := os.WriteFile(fakeLib, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}

	err := verifyPackagedGhosttyInDirs("darwin-arm64", []string{dir})
	if err == nil {
		t.Fatalf("expected SHA-256 mismatch error for tampered library")
	}
	if got := os.Getenv("MYGO_GHOSTTY_VT"); got != "" {
		t.Fatalf("expected MYGO_GHOSTTY_VT to be unset, got %q", got)
	}
}
