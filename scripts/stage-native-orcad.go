//go:build ignore

// stage-native-orcad builds the bundled Go companion and seals it and NOTICE in
// gorca-native-manifest.json. Optional Orca helpers are installed at runtime.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	hostTarget := runtime.GOOS + "-" + runtime.GOARCH
	target := flag.String("target", hostTarget, "Target platform as GOOS-GOARCH")
	outDir := flag.String("out-dir", "", "Output platform resource dir (defaults to ./resources/<target>)")
	flag.Parse()

	goos, goarch, ok := strings.Cut(*target, "-")
	if !ok || goarch == "" || (goos != "windows" && goos != "darwin" && goos != "linux") {
		fatalf("unsupported -target %q", *target)
	}
	destRoot := strings.TrimSpace(*outDir)
	if destRoot == "" {
		destRoot = filepath.Join("resources", *target)
	}
	absDestRoot, err := filepath.Abs(destRoot)
	if err != nil {
		fatalf("resolve out-dir: %v", err)
	}
	if _, err := os.Stat("go.mod"); err != nil {
		fatalf("run from the gorca module root: %v", err)
	}

	// Do not install over the old Windows executable: existing sessions may still be using it.
	bundleDir := "orcad"
	if goos == "windows" {
		bundleDir = "orcad-payload"
	}
	for _, name := range []string{"runtimes", "gorca-orcad-manifest.json", "orcad", "orcad-go", "orcad-payload"} {
		path := filepath.Join(absDestRoot, name)
		if err := os.RemoveAll(path); err != nil {
			fatalf("purge %s: %v", path, err)
		}
	}
	destOrcad := filepath.Join(absDestRoot, bundleDir)
	if err := os.MkdirAll(destOrcad, 0o755); err != nil {
		fatalf("mkdir %s: %v", destOrcad, err)
	}

	binary := "orcad"
	cliBinary := "orca"
	if goos == "windows" {
		binary += ".exe"
		cliBinary += ".exe"
	}
	binaryPath := filepath.Join(destOrcad, binary)
	cliBinaryPath := filepath.Join(destOrcad, cliBinary)
	const dietTags = "ts_omit_aws,ts_omit_bird,ts_omit_capture,ts_omit_completion,ts_omit_dbus,ts_omit_drive,ts_omit_kube,ts_omit_ssh,ts_omit_synology,ts_omit_tap,ts_omit_wakeonlan,ts_omit_webclient"
	// The Windows CLI needs the console subsystem. The supervisor detaches the daemon.
	cmd := exec.Command("go", "build", "-trimpath", "-tags="+dietTags, "-ldflags=-s -w", "-o", binaryPath, "./cmd/orcad")
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("build orcad: %v\n%s", err, out)
	}
	cliCmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", cliBinaryPath, "./cmd/orca")
	cliCmd.Env = append(cliCmd.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOFLAGS=")
	if out, err := cliCmd.CombinedOutput(); err != nil {
		fatalf("build orca cli: %v\n%s", err, out)
	}

	notice, err := os.ReadFile("NOTICE")
	if err != nil {
		fatalf("read NOTICE: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destOrcad, "NOTICE"), notice, 0o644); err != nil {
		fatalf("copy NOTICE: %v", err)
	}

	binaryDigest, err := orcad.SignatureInvariantDigestHex(binaryPath)
	if err != nil {
		fatalf("hash %s: %v", binary, err)
	}
	cliDigest, err := orcad.SignatureInvariantDigestHex(cliBinaryPath)
	if err != nil {
		fatalf("hash %s: %v", cliBinary, err)
	}
	manifest := orcad.NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        *target,
		Version:       orcad.GoCandidateVersion,
		Files: map[string]string{
			binary:    binaryDigest,
			cliBinary: cliDigest,
			"NOTICE":  fmt.Sprintf("%x", sha256.Sum256(notice)),
		},
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destOrcad, orcad.NativeManifestFileName), data, 0o644); err != nil {
		fatalf("write manifest: %v", err)
	}
	if *target == hostTarget {
		if _, err := orcad.VerifyPackagedOrcad(destOrcad); err != nil {
			fatalf("verify staged bundle: %v", err)
		}
	}
	fmt.Printf("Staged Go orcad for %s at %s\n", *target, destOrcad)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "stage-native-orcad: "+format+"\n", args...)
	os.Exit(1)
}
