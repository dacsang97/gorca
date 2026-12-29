//go:build ignore

// stage-native-orcad builds the bundled Go companion and seals it and NOTICE in
// gorca-native-manifest.json. Optional Orca helpers are installed at runtime.
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/sshhost"
)

const (
	conptyNuGetVersion = "1.25.261109001"
	conptyNuGetURL     = "https://api.nuget.org/v3-flatcontainer/microsoft.windows.console.conpty/" + conptyNuGetVersion + "/microsoft.windows.console.conpty." + conptyNuGetVersion + ".nupkg"
	conptyNuGetSHA256  = "3d77f535df848e44225c2a8912ac844fecb23f3057732b639f3034b587496f09"
)

var conptyArchAssets = map[string]struct {
	dllEntry      string
	dllSHA256     string
	consoleEntry  string
	consoleSHA256 string
}{
	"amd64": {
		dllEntry:      "runtimes/win-x64/native/conpty.dll",
		dllSHA256:     "e971856f89748dc3b458125e9afdd79b5e9574a7c937676116d3cbbd3b71f492",
		consoleEntry:  "build/native/runtimes/x64/OpenConsole.exe",
		consoleSHA256: "b17e48b07ef153b420f0a6e178bacd31fb4c3390e21ae746586213fc0719a775",
	},
	"arm64": {
		dllEntry:      "runtimes/win-arm64/native/conpty.dll",
		dllSHA256:     "3608cef830a1c4fbbf3981594ad3f64ebe2df6db98fe43a48a4ca7d2875d8959",
		consoleEntry:  "build/native/runtimes/arm64/OpenConsole.exe",
		consoleSHA256: "c04334f450b5731930b63a28ac4da8a058367242dbcf2fb9b323ea25e5a23252",
	},
}

func main() {
	hostTarget := runtime.GOOS + "-" + runtime.GOARCH
	target := flag.String("target", hostTarget, "Target platform as GOOS-GOARCH")
	outDir := flag.String("out-dir", "", "Output platform resource dir (defaults to ./resources/<target>)")
	desktopDigest := flag.String("desktop-digest", "", "Signature-invariant digest of the built GOrca desktop (scripts/desktop-digest.go); embedded in orcad, which then accepts only that desktop as the owner's app")
	sshServer := flag.String("ssh-server", "", "Only build gorcad, as the release file that SSH hosts of this platform get, into this folder")
	flag.Parse()

	goos, goarch, ok := strings.Cut(*target, "-")
	if !ok || goarch == "" || (goos != "windows" && goos != "darwin" && goos != "linux") {
		fatalf("unsupported -target %q", *target)
	}
	if *sshServer != "" {
		buildSSHServer(*sshServer, goos, goarch)
		return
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
	bundleDir := "gorcad"
	if goos == "windows" {
		bundleDir = "gorcad-payload"
	}
	for _, name := range []string{"runtimes", "gorca-orcad-manifest.json", "orcad", "orcad-go", "orcad-payload", "gorcad", "gorcad-payload"} {
		path := filepath.Join(absDestRoot, name)
		if err := os.RemoveAll(path); err != nil {
			fatalf("purge %s: %v", path, err)
		}
	}
	destOrcad := filepath.Join(absDestRoot, bundleDir)
	if err := os.MkdirAll(destOrcad, 0o755); err != nil {
		fatalf("mkdir %s: %v", destOrcad, err)
	}

	binary := "gorcad"
	cliBinary := "gorca"
	if goos == "windows" {
		binary += ".exe"
		cliBinary += ".exe"
	}
	binaryPath := filepath.Join(destOrcad, binary)
	cliBinaryPath := filepath.Join(destOrcad, cliBinary)
	// The Windows CLI needs the console subsystem. The supervisor detaches the daemon.
	ldflags := "-s -w -X github.com/dacsang97/gorca/internal/sshhost.ReleaseVersion=" + appVersion()
	if d := strings.ToLower(strings.TrimSpace(*desktopDigest)); d != "" {
		if raw, err := hex.DecodeString(d); err != nil || len(raw) != sha256.Size {
			fatalf("-desktop-digest %q is not a SHA-256 hex digest", d)
		}
		ldflags += " -X github.com/dacsang97/gorca/internal/orcadserver.expectedDesktopDigest=" + d
	}
	buildDaemon(binaryPath, goos, goarch, ldflags)
	cliCmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", cliBinaryPath, "./cmd/gorca")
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
	files := map[string]string{
		binary:    binaryDigest,
		cliBinary: cliDigest,
		"NOTICE":  fmt.Sprintf("%x", sha256.Sum256(notice)),
	}
	if goos == "windows" {
		if conptyFiles, err := stageWindowsConPTY(destOrcad, goarch); err != nil {
			fatalf("stage Windows ConPTY: %v", err)
		} else {
			for rel, digest := range conptyFiles {
				files[rel] = digest
			}
		}
	}
	manifest := orcad.NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        *target,
		Version:       orcad.GoCandidateVersion,
		Files:         files,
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
	fmt.Printf("Staged Go gorcad for %s at %s\n", *target, destOrcad)
}

func buildDaemon(path, goos, goarch, ldflags string) {
	const dietTags = "gorcarelease,ts_omit_aws,ts_omit_bird,ts_omit_capture,ts_omit_completion,ts_omit_dbus,ts_omit_drive,ts_omit_kube,ts_omit_ssh,ts_omit_synology,ts_omit_tap,ts_omit_wakeonlan,ts_omit_webclient"
	cmd := exec.Command("go", "build", "-trimpath", "-tags="+dietTags, "-ldflags="+ldflags, "-o", path, "./cmd/gorcad")
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch, "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		fatalf("build orcad: %v\n%s", err, out)
	}
}

// buildSSHServer writes the file a GOrca of this version downloads for a host it reaches over SSH.
func buildSSHServer(dir, goos, goarch string) {
	version := appVersion()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fatalf("mkdir %s: %v", dir, err)
	}
	path := filepath.Join(dir, sshhost.AssetName(version, goos+"-"+goarch))
	program := strings.TrimSuffix(path, ".gz")
	defer os.Remove(program)
	buildDaemon(program, goos, goarch, "-s -w -X github.com/dacsang97/gorca/internal/sshhost.ReleaseVersion="+version)
	raw, err := os.ReadFile(program)
	if err != nil {
		fatalf("read %s: %v", program, err)
	}
	var packed bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	_, err = zw.Write(raw)
	if cErr := zw.Close(); err == nil {
		err = cErr
	}
	if err == nil {
		err = os.WriteFile(path, packed.Bytes(), 0o644)
	}
	if err != nil {
		fatalf("write %s: %v", path, err)
	}
	fmt.Printf("Built %s\n", path)
}

// appVersion is the version of the release this tree makes.
func appVersion() string {
	raw, err := os.ReadFile("mygo.json")
	if err != nil {
		fatalf("read mygo.json: %v", err)
	}
	var app struct{ Version string }
	if err := json.Unmarshal(raw, &app); err != nil || app.Version == "" {
		fatalf("mygo.json has no version: %v", err)
	}
	return app.Version
}

func stageWindowsConPTY(destOrcad, goarch string) (map[string]string, error) {
	spec, ok := conptyArchAssets[goarch]
	if !ok {
		return nil, fmt.Errorf("unsupported Windows arch %q for ConPTY", goarch)
	}
	raw, err := loadConPTYNupkg()
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("open ConPTY nupkg: %w", err)
	}
	conptyDir := filepath.Join(destOrcad, "conpty")
	if err := os.MkdirAll(conptyDir, 0o755); err != nil {
		return nil, err
	}
	extract := func(zipName, dstName, wantSHA string) (string, error) {
		for _, f := range zr.File {
			if !strings.EqualFold(f.Name, zipName) {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return "", err
			}
			data, readErr := io.ReadAll(rc)
			_ = rc.Close()
			if readErr != nil {
				return "", readErr
			}
			got := sha256.Sum256(data)
			gotHex := hex.EncodeToString(got[:])
			if !strings.EqualFold(gotHex, wantSHA) {
				return "", fmt.Errorf("%s SHA-256 mismatch: got %s, want %s", zipName, gotHex, wantSHA)
			}
			dst := filepath.Join(conptyDir, dstName)
			if err := os.WriteFile(dst, data, 0o755); err != nil {
				return "", err
			}
			sigHex, err := orcad.SignatureInvariantDigestHex(dst)
			if err != nil {
				return "", err
			}
			return sigHex, nil
		}
		return "", fmt.Errorf("%s not found in ConPTY nupkg", zipName)
	}
	dllDigest, err := extract(spec.dllEntry, "conpty.dll", spec.dllSHA256)
	if err != nil {
		return nil, err
	}
	consoleDigest, err := extract(spec.consoleEntry, "OpenConsole.exe", spec.consoleSHA256)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"conpty/conpty.dll":      dllDigest,
		"conpty/OpenConsole.exe": consoleDigest,
	}, nil
}

func loadConPTYNupkg() ([]byte, error) {
	if explicit := strings.TrimSpace(os.Getenv("GORCA_CONPTY_NUPKG")); explicit != "" {
		raw, err := os.ReadFile(explicit)
		if err != nil {
			return nil, err
		}
		if got := sha256.Sum256(raw); !strings.EqualFold(hex.EncodeToString(got[:]), conptyNuGetSHA256) {
			return nil, fmt.Errorf("GORCA_CONPTY_NUPKG SHA-256 mismatch: got %x, want %s", got, conptyNuGetSHA256)
		}
		return raw, nil
	}
	var cachePath string
	if cacheBase, err := os.UserCacheDir(); err == nil && cacheBase != "" {
		cachePath = filepath.Join(cacheBase, "gorca-build", "microsoft.windows.console.conpty."+conptyNuGetVersion+".nupkg")
		if raw, err := os.ReadFile(cachePath); err == nil {
			if got := sha256.Sum256(raw); strings.EqualFold(hex.EncodeToString(got[:]), conptyNuGetSHA256) {
				return raw, nil
			}
		}
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(conptyNuGetURL)
	if err != nil {
		return nil, fmt.Errorf("download ConPTY nupkg: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download ConPTY nupkg: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, fmt.Errorf("read ConPTY nupkg: %w", err)
	}
	if got := sha256.Sum256(raw); !strings.EqualFold(hex.EncodeToString(got[:]), conptyNuGetSHA256) {
		return nil, fmt.Errorf("downloaded ConPTY nupkg SHA-256 mismatch: got %x, want %s", got, conptyNuGetSHA256)
	}
	if cachePath != "" {
		_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
		_ = os.WriteFile(cachePath, raw, 0o644)
	}
	return raw, nil
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "stage-native-orcad: "+format+"\n", args...)
	os.Exit(1)
}
