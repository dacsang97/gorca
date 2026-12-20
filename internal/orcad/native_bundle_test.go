package orcad

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func copySelfBinaryForBundleTest(t *testing.T, dst string) string {
	t.Helper()
	selfExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	raw, err := os.ReadFile(selfExe)
	if err != nil {
		t.Fatalf("read self binary: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(dst, 0o755)
	sigSHA, err := SignatureInvariantDigestHex(dst)
	if err != nil {
		t.Fatalf("SignatureInvariantDigestHex(%s): %v", dst, err)
	}
	return sigSHA
}

func TestVerifyNativeOrcadBundleManifestDigestsCodesignInvarianceAndAntiNodeGuard(t *testing.T) {
	resRoot := t.TempDir()
	orcadDir := filepath.Join(resRoot, "gorcad")
	if err := os.MkdirAll(orcadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	files := map[string]string{}
	for _, name := range []string{"gorcad" + ext, "gorca" + ext, "orca-terminal-host" + ext, "orca-sidecar" + ext} {
		p := filepath.Join(orcadDir, name)
		files[name] = copySelfBinaryForBundleTest(t, p)
	}
	// Stage sealed mobile-web bundle
	mwDir := filepath.Join(orcadDir, "mobile-web")
	if err := os.MkdirAll(mwDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mwManifestPath := filepath.Join(mwDir, "manifest.json")
	if err := os.WriteFile(mwManifestPath, []byte(`{"schemaVersion":1,"buildId":"p6","assets":[],"catalogs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mwSHA, err := SignatureInvariantDigestHex(mwManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	files["mobile-web/manifest.json"] = mwSHA

	man := NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        runtime.GOOS + "-" + runtime.GOARCH,
		Version:       GoCandidateVersion,
		Files:         files,
	}
	manRaw, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(orcadDir, NativeManifestFileName), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Ensure GORCA_ORCAD_BIN cannot hijack packaged (`requireManifest=true`) resolution!
	t.Setenv("GORCA_ORCAD_BIN", filepath.Join(t.TempDir(), "hijack", "gorcad"+ext))
	got, err := ResolveBundledNativeOrcad(true, resRoot)
	if err != nil {
		t.Fatalf("ResolveBundledNativeOrcad valid bundle failed: %v", err)
	}
	if !got.Bundled || !strings.HasSuffix(got.OrcaCLIBinary, "gorca"+ext) || got.WebClientRoot == "" {
		t.Fatalf("unexpected bundle: %+v", got)
	}

	// On macOS, re-sign helpers with `codesign --force -s - --entitlements` AFTER manifest creation
	// (simulating `mygo build` helper signing) and prove `VerifyNativeOrcadBundle` STILL passes!
	if runtime.GOOS == "darwin" {
		entPath := filepath.Clean(filepath.Join("..", "..", "entitlements", "helper.plist"))
		for _, name := range []string{"gorcad", "orca-terminal-host"} {
			binPath := filepath.Join(orcadDir, name)
			cmd := exec.Command("/usr/bin/codesign", "--force", "-s", "-", "--entitlements", entPath, binPath)
			if out, cErr := cmd.CombinedOutput(); cErr != nil {
				t.Fatalf("codesign %s failed (%v): %s", name, cErr, string(out))
			}
		}
		if _, err := VerifyNativeOrcadBundle(orcadDir, true); err != nil {
			t.Fatalf("VerifyNativeOrcadBundle failed after post-manifest codesign: %v", err)
		}
	}

	// 1. Sibling `runtimes/node-abc` must fail closed!
	nodeDir := filepath.Join(resRoot, "runtimes", "node-abc")
	_ = os.MkdirAll(nodeDir, 0o755)
	if _, err := VerifyNativeOrcadBundle(orcadDir, true); err == nil || !strings.Contains(err.Error(), "refused legacy JS runtime") {
		t.Fatalf("expected legacy JS runtime refusal, got %v", err)
	}
	_ = os.RemoveAll(filepath.Join(resRoot, "runtimes"))

	// 2. Leftover `orcad.js` or `helper.cjs` must fail closed!
	_ = os.WriteFile(filepath.Join(orcadDir, "orcad.js"), []byte("// legacy"), 0o644)
	if _, err := VerifyNativeOrcadBundle(orcadDir, true); err == nil || !strings.Contains(err.Error(), "refused legacy JS bundle") {
		t.Fatalf("expected legacy orcad.js refusal, got %v", err)
	}
	_ = os.Remove(filepath.Join(orcadDir, "orcad.js"))

	// 3. Unsealed file injected into `mobile-web/` must fail closed!
	unsealedPath := filepath.Join(mwDir, "injected.js")
	_ = os.WriteFile(unsealedPath, []byte("alert(1)"), 0o644)
	if _, err := VerifyNativeOrcadBundle(orcadDir, true); err == nil || !strings.Contains(err.Error(), "unsealed file") {
		t.Fatalf("expected unsealed mobile-web file refusal, got %v", err)
	}
	_ = os.Remove(unsealedPath)

	// 4. Tampered helper code section must fail closed!
	sidecarPath := filepath.Join(orcadDir, "orca-sidecar"+ext)
	origBytes, err := os.ReadFile(sidecarPath)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), origBytes...)
	mid := len(tampered) / 2
	tampered[mid] ^= 0xff
	_ = os.WriteFile(sidecarPath, tampered, 0o755)
	if _, err := VerifyNativeOrcadBundle(orcadDir, true); err == nil {
		t.Fatalf("expected tampered helper refusal, got nil")
	}
}

func TestBuildWindowsPrivateFirewallRuleSpecRequiresGoOrcadExeAndPrivateDomain(t *testing.T) {
	exePath := filepath.Join(t.TempDir(), "resources", "gorcad", "gorcad.exe")
	spec, err := BuildWindowsPrivateFirewallRuleSpec(exePath, 6768)
	if err != nil {
		t.Fatalf("BuildWindowsPrivateFirewallRuleSpec: %v", err)
	}
	argList := NetshAddFirewallRuleArgs(spec)
	foundProfile := ""
	for _, a := range argList {
		if strings.HasPrefix(a, "profile=") {
			foundProfile = a
		}
	}
	if foundProfile != "profile=private,domain" {
		t.Fatalf("firewall rule must strictly scope to profile=private,domain, got %q", foundProfile)
	}
	for _, badExe := range []string{
		`C:\Users\demo\AppData\Local\Programs\orca\Orca.exe`,
		`C:\Program Files\Gorca\Gorca.exe`,
		`C:\Program Files\Gorca\resources\orcad\orca.exe`,
		`C:\Program Files\nodejs\node.exe`,
	} {
		if _, err := BuildWindowsPrivateFirewallRuleSpec(badExe, 6768); err == nil {
			t.Fatalf("expected non-orcad.exe path %q to be rejected for Go firewall rule", badExe)
		}
	}
}

func TestVerifyPackagedOrcadForTargetWindowsAmd64(t *testing.T) {
	bundleDir := filepath.Join(t.TempDir(), "orcad-payload")
	if err := os.MkdirAll(bundleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Minimal valid x64 executable PE32+ header (MZ + e_lfanew=0x40 + PE\0\0 + COFF + OptionalHeader PE32+).
	pe := make([]byte, 512)
	pe[0], pe[1] = 'M', 'Z'
	pe[0x3C] = 0x40
	pe[0x40], pe[0x41], pe[0x42], pe[0x43] = 'P', 'E', 0, 0
	pe[0x44], pe[0x45] = 0x64, 0x86 // AMD64 (0x8664 little-endian)
	pe[0x54], pe[0x55] = 0xF0, 0x00 // SizeOfOptionalHeader = 240
	pe[0x56], pe[0x57] = 0x02, 0x00 // IMAGE_FILE_EXECUTABLE_IMAGE
	pe[0x58], pe[0x59] = 0x0B, 0x02 // PE32+ magic (0x020B)

	files := map[string]string{}
	for _, name := range []string{"gorcad.exe", "gorca.exe"} {
		p := filepath.Join(bundleDir, name)
		if err := os.WriteFile(p, pe, 0o644); err != nil {
			t.Fatal(err)
		}
		sha, err := SignatureInvariantDigestHex(p)
		if err != nil {
			t.Fatalf("SignatureInvariantDigestHex(%s): %v", name, err)
		}
		files[name] = sha
	}
	man := NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        "windows-amd64",
		Version:       GoCandidateVersion,
		Files:         files,
	}
	manRaw, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, NativeManifestFileName), manRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := VerifyPackagedOrcadForTarget(bundleDir, "windows", "amd64")
	if err != nil {
		t.Fatalf("VerifyPackagedOrcadForTarget(windows, amd64) failed: %v", err)
	}
	if !strings.HasSuffix(got.OrcadBinary, "gorcad.exe") || !strings.HasSuffix(got.OrcaCLIBinary, "gorca.exe") {
		t.Fatalf("unexpected bundle paths: %+v", got)
	}
	if _, err := VerifyPackagedOrcadForTarget(bundleDir, "linux", "amd64"); err == nil {
		t.Fatalf("expected target mismatch error when verifying windows bundle as linux-amd64")
	}
}
