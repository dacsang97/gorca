package agenthooks

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveProviderBinaryAbsoluteOverride(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "claude")
	t.Setenv("GORCA_CLAUDE_BIN", shim)
	if got := ResolveProviderBinary(ProviderClaude, ""); got != "" {
		t.Fatalf("missing override resolved to %q", got)
	}
	if err := os.WriteFile(shim, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ResolveProviderBinary(ProviderClaude, ""); got != shim {
		t.Fatalf("literal override resolved to %q, want %q", got, shim)
	}
	if runtime.GOOS == "windows" {
		t.Setenv("PATHEXT", ".CMD;.EXE")
		for _, extension := range []string{".cmd", ".exe"} {
			if err := os.WriteFile(shim+extension, nil, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if got := ResolveProviderBinary(ProviderClaude, ""); got != shim+".cmd" {
			t.Fatalf("PATHEXT override resolved to %q, want %q", got, shim+".cmd")
		}
	}
}

func TestParseProviderVersionOutput(t *testing.T) {
	for _, tc := range []struct{ provider, output, want string }{
		{ProviderCodex, "codex 1.2.3-beta.1+build.2...", "1.2.3-beta.1+build.2"},
		{ProviderClaude, "1.2.3-beta. (Claude Code)", "1.2.3-beta"},
		{ProviderOmp, "runtime 0.0.1 omp/v1.2.3-beta.1+build.2", "1.2.3-beta.1+build.2"},
		{ProviderCodex, "codex 1.2.3-beta..1", ""},
		{ProviderClaude, "1.2.3+build..2 (Claude Code)", ""},
		{ProviderOmp, "omp/v1.2.3.4", ""},
		{ProviderCodex, "codex 1.2.3+.", ""},
	} {
		if got := ParseProviderVersionOutput(tc.provider, tc.output); got != tc.want {
			t.Errorf("ParseProviderVersionOutput(%q, %q) = %q, want %q", tc.provider, tc.output, got, tc.want)
		}
	}
}

func TestVersionAtLeastRejectsMalformedVersion(t *testing.T) {
	if VersionAtLeast("1.2.3-beta..1", "1.2.0") || VersionAtLeast("1.2.3+build.", "1.2.0") {
		t.Fatal("malformed version passed the minimum version check")
	}
	if !VersionAtLeast("1.2.3-beta.1+build.2", "1.2.0") {
		t.Fatal("valid prerelease with build metadata failed the minimum version check")
	}
}
