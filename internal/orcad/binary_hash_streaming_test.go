package orcad

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSignatureInvariantDigestStreamingMatchesBytesAndRejectsSymlink(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	want, err := SignatureInvariantBytesDigestHex(raw)
	if err != nil {
		t.Fatalf("SignatureInvariantBytesDigestHex: %v", err)
	}
	got, err := SignatureInvariantDigestHex(exe)
	if err != nil {
		t.Fatalf("SignatureInvariantDigestHex: %v", err)
	}
	if got != want {
		t.Fatalf("streaming digest mismatch: got %s want %s", got, want)
	}

	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "sym-bin")
		if err := os.Symlink(exe, link); err != nil {
			t.Fatal(err)
		}
		if _, err := SignatureInvariantDigestHex(link); err == nil {
			t.Fatal("expected symlink to be rejected by O_NOFOLLOW")
		}
	}
}
