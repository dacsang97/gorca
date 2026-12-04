//go:build ignore

// stage-native-orcad stages a 100% Node/Bun-free native Go + Rust `orcad/` resource bundle
// (`orcad`, `orca`, `orca-terminal-host`, `orca-sidecar`, optional `mobile-web/`,
// and SHA-256-sealed `gorca-native-manifest.json`) while purging any legacy Node/JS artifacts.
package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	var (
		target          = flag.String("target", runtime.GOOS+"-"+runtime.GOARCH, "Target platform (windows-amd64 or darwin-arm64)")
		rustBinDir      = flag.String("rust-bin-dir", "", "Directory containing prebuilt Rust orca-terminal-host & orca-sidecar")
		ptySHA          = flag.String("pty-sha256", "", "Optional expected SHA-256 of orca-terminal-host")
		watcherSHA      = flag.String("watcher-sha256", "", "Optional expected SHA-256 of orca-sidecar")
		conptyDLLSHA    = flag.String("conpty-dll-sha256", "", "Deprecated compatibility flag (Windows ConPTY now uses kernel32 directly)")
		openConsoleSHA  = flag.String("openconsole-sha256", "", "Deprecated compatibility flag (Windows ConPTY now uses kernel32 directly)")
		mobileWebSrcDir = flag.String("mobile-web-dir", "", "Optional mobile-web static bundle directory containing manifest.json")
		requireMobile   = flag.Bool("release-mobile-web", false, "Require the pinned Orca release mobile bundle")
		releaseNative   = flag.Bool("release-native", false, "Download the pinned Rust helpers and mobile bundle")
		outDir          = flag.String("out-dir", "", "Output platform resource dir (defaults to ./resources/<target>)")
	)
	flag.Parse()

	goos, goarch, ok := strings.Cut(*target, "-")
	if !ok || (goos != "windows" && goos != "darwin" && goos != "linux") {
		fatalf("unsupported -target %q", *target)
	}
	cwd, err := os.Getwd()
	if err != nil {
		fatalf("getwd: %v", err)
	}
	gorcaRoot := cwd
	if _, err := os.Stat(filepath.Join(gorcaRoot, "go.mod")); err != nil {
		fatalf("run stage-native-orcad.go from the gorca module root (%s)", gorcaRoot)
	}

	if *releaseNative {
		var archive string
		switch *target {
		case "darwin-arm64":
			archive = "orcad-rust-helpers-darwin-arm64.tar.gz"
		case "windows-amd64":
			archive = "orcad-rust-helpers-windows-amd64.zip"
		default:
			fatalf("no release helpers for %s", *target)
		}
		dir, err := downloadReleaseArchive(archive)
		if err != nil {
			fatalf("load release Rust helpers: %v", err)
		}
		defer os.RemoveAll(dir)
		*rustBinDir, *requireMobile = dir, true
	}

	rustDir := strings.TrimSpace(*rustBinDir)
	if rustDir == "" {
		rustDir = autoDiscoverRustBinDir(gorcaRoot, goos)
	}
	if rustDir == "" {
		fatalf("-rust-bin-dir is required (could not auto-discover built Rust helpers)")
	}

	destRoot := strings.TrimSpace(*outDir)
	if destRoot == "" {
		destRoot = filepath.Join(gorcaRoot, "resources", *target)
	}
	absDestRoot, err := filepath.Abs(destRoot)
	if err != nil {
		fatalf("resolve out-dir: %v", err)
	}

	// Preserve existing mobile-web static bundle in temp if present before purging legacy JS/Node dirs!
	var tempMobileWeb string
	if *requireMobile {
		dir, err := downloadReleaseArchive("orcad-mobile-web.tar.gz")
		if err != nil {
			fatalf("load release mobile-web: %v", err)
		}
		defer os.RemoveAll(dir)
		tempMobileWeb = filepath.Join(dir, "mobile-web")
		if st, err := os.Stat(filepath.Join(tempMobileWeb, "manifest.json")); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			fatalf("release mobile-web manifest is missing or empty")
		}
	} else if strings.TrimSpace(*mobileWebSrcDir) == "" {
		for _, cand := range []string{
			filepath.Join(absDestRoot, "orcad", "mobile-web"),
			filepath.Join(absDestRoot, "orcad", "out", "mobile-web"),
			filepath.Join(gorcaRoot, "..", "orca-dacsang97", "out", "mobile-web"),
		} {
			if st, sErr := os.Stat(filepath.Join(cand, "manifest.json")); sErr == nil && st.Mode().IsRegular() {
				tmpMW, tErr := os.MkdirTemp("", "gorca-mw-*")
				if tErr == nil && copyTree(cand, tmpMW) == nil {
					tempMobileWeb = tmpMW
					defer os.RemoveAll(tmpMW)
				}
				break
			}
		}
	} else {
		tempMobileWeb = *mobileWebSrcDir
	}

	// 1. Purge ALL legacy Node runtimes and JS server artifacts!
	for _, legacy := range []string{
		filepath.Join(absDestRoot, "runtimes"),
		filepath.Join(absDestRoot, "gorca-orcad-manifest.json"),
		filepath.Join(absDestRoot, "orcad"),
		filepath.Join(absDestRoot, "orcad-go"),
	} {
		if err := os.RemoveAll(legacy); err != nil {
			fatalf("purge %s: %v", legacy, err)
		}
	}

	destOrcad := filepath.Join(absDestRoot, "orcad")
	if err := os.MkdirAll(destOrcad, 0o755); err != nil {
		fatalf("mkdir %s: %v", destOrcad, err)
	}

	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}

	// 2. Verify and copy Rust helpers (`orca-terminal-host` + `orca-sidecar`).
	_ = *conptyDLLSHA
	_ = *openConsoleSHA
	ptySrc := resolveRustFile(rustDir, "orca-terminal-host"+ext)
	watcherSrc := resolveRustFile(rustDir, "orca-sidecar"+ext)
	mustVerifyArchAndSHA(ptySrc, goos, goarch, *ptySHA)
	mustVerifyArchAndSHA(watcherSrc, goos, goarch, *watcherSHA)

	manifestFiles := map[string]string{}
	mustStageHashedFile := func(src, dst string, mode os.FileMode) string {
		mustCopyFile(src, dst, mode)
		sigSHA, err := orcad.SignatureInvariantDigestHex(dst)
		if err != nil {
			fatalf("signature-invariant hash %s: %v", dst, err)
		}
		return sigSHA
	}
	manifestFiles["orca-terminal-host"+ext] = mustStageHashedFile(ptySrc, filepath.Join(destOrcad, "orca-terminal-host"+ext), 0o755)
	manifestFiles["orca-sidecar"+ext] = mustStageHashedFile(watcherSrc, filepath.Join(destOrcad, "orca-sidecar"+ext), 0o755)

	// 3. Build pure-Go (`CGO_ENABLED=0`) `orcad` and `orca` CLI for target OS/arch!
	orcadOut := filepath.Join(destOrcad, "orcad"+ext)
	orcadArgs := []string{"build", "-trimpath"}
	if goos == "windows" {
		// Detached background companion must never flash a console window on Windows!
		orcadArgs = append(orcadArgs, "-ldflags=-H=windowsgui")
	}
	orcadArgs = append(orcadArgs, "-o", orcadOut, "./cmd/orcad")
	mustRunGoBuild(gorcaRoot, goos, goarch, orcadArgs...)
	orcadSigSHA, err := orcad.SignatureInvariantDigestHex(orcadOut)
	if err != nil {
		fatalf("hash orcad: %v", err)
	}
	manifestFiles["orcad"+ext] = orcadSigSHA

	orcaOut := filepath.Join(destOrcad, "orca"+ext)
	mustRunGoBuild(gorcaRoot, goos, goarch, "build", "-trimpath", "-o", orcaOut, "./cmd/orca")
	orcaSigSHA, err := orcad.SignatureInvariantDigestHex(orcaOut)
	if err != nil {
		fatalf("hash orca: %v", err)
	}
	manifestFiles["orca"+ext] = orcaSigSHA

	// 4. Copy static mobile-web client assets if available AND seal every file in `gorca-native-manifest.json`!
	if tempMobileWeb != "" {
		if st, sErr := os.Stat(filepath.Join(tempMobileWeb, "manifest.json")); sErr == nil && st.Mode().IsRegular() {
			mwDest := filepath.Join(destOrcad, "mobile-web")
			if err := copyTree(tempMobileWeb, mwDest); err != nil {
				fatalf("copy mobile-web: %v", err)
			}
			if err := filepath.WalkDir(mwDest, func(p string, d fs.DirEntry, wErr error) error {
				if wErr != nil {
					return wErr
				}
				if d.IsDir() {
					return nil
				}
				rel, rErr := filepath.Rel(destOrcad, p)
				if rErr != nil {
					return rErr
				}
				h, hErr := orcad.SignatureInvariantDigestHex(p)
				if hErr != nil {
					return hErr
				}
				manifestFiles[filepath.ToSlash(rel)] = h
				return nil
			}); err != nil {
				fatalf("seal mobile-web manifest entries: %v", err)
			}
		}
	}

	// 5. Write `gorca-native-manifest.json` and self-verify when staging for the host OS/arch.
	man := orcad.NativeOrcadManifest{
		SchemaVersion: 1,
		Target:        *target,
		Version:       orcad.GoCandidateVersion,
		Files:         manifestFiles,
	}
	manRaw, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		fatalf("marshal manifest: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destOrcad, orcad.NativeManifestFileName), manRaw, 0o644); err != nil {
		fatalf("write manifest: %v", err)
	}

	if *target == runtime.GOOS+"-"+runtime.GOARCH {
		if _, err := orcad.VerifyNativeOrcadBundle(destOrcad, true); err != nil {
			fatalf("post-stage verification failed: %v", err)
		}
	}
	fmt.Printf("Staged verified Node-free Gorca bundle for %s at %s (%d hashed binaries)\n", *target, destOrcad, len(manifestFiles))
}

func autoDiscoverRustBinDir(gorcaRoot, goos string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	for _, cand := range []string{
		filepath.Join(gorcaRoot, "..", "orca-dacsang97", "native"),
		filepath.Join(gorcaRoot, "..", "orca-dacsang97", "resources", "bin"),
	} {
		if p := resolveRustFileOptional(cand, "orca-terminal-host"+ext); p != "" {
			return cand
		}
	}
	return ""
}

func resolveRustFileOptional(base, name string) string {
	stem := strings.TrimSuffix(name, ".exe")
	for _, cand := range []string{
		filepath.Join(base, name),
		filepath.Join(base, stem, ".build", "darwin-arm64", name),
		filepath.Join(base, stem, ".build", "win32-x64", name),
		filepath.Join(base, "native", stem, ".build", "darwin-arm64", name),
		filepath.Join(base, "native", stem, ".build", "win32-x64", name),
		filepath.Join(base, stem, "target", "release", name),
	} {
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func resolveRustFile(base, name string) string {
	if p := resolveRustFileOptional(base, name); p != "" {
		return p
	}
	fatalf("missing required Rust binary %s under %s", name, base)
	return ""
}

func mustRunGoBuild(dir, goos, goarch string, args ...string) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GOOS=") || strings.HasPrefix(kv, "GOARCH=") || strings.HasPrefix(kv, "CGO_ENABLED=") || strings.HasPrefix(kv, "GOFLAGS=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		fatalf("go %v failed (%v):\n%s", args, err, string(out))
	}
}

func mustVerifyArchAndSHA(path, goos, goarch, wantSHA string) {
	gotSHA := mustSHA256(path)
	if strings.TrimSpace(wantSHA) != "" && !strings.EqualFold(gotSHA, strings.TrimSpace(wantSHA)) {
		fatalf("SHA-256 mismatch for %s: got %s, expected %s", path, gotSHA, wantSHA)
	}
	f, err := os.Open(path)
	if err != nil {
		fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	var hdr [512]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		fatalf("read header %s: %v", path, err)
	}
	switch goos {
	case "windows":
		if n < 64 || hdr[0] != 'M' || hdr[1] != 'Z' {
			fatalf("%s is not a valid Windows PE binary", path)
		}
		peOff := int(binary.LittleEndian.Uint32(hdr[0x3C:0x40]))
		var peHdr [6]byte
		if _, err := f.ReadAt(peHdr[:], int64(peOff)); err != nil || peHdr[0] != 'P' || peHdr[1] != 'E' {
			fatalf("%s missing PE signature", path)
		}
		if goarch == "amd64" && binary.LittleEndian.Uint16(peHdr[4:6]) != 0x8664 {
			fatalf("%s is not x64 (0x8664)", path)
		}
	case "darwin":
		if n < 8 || binary.LittleEndian.Uint32(hdr[0:4]) != 0xfeedfacf {
			fatalf("%s is not a 64-bit Mach-O binary", path)
		}
		if goarch == "arm64" && binary.LittleEndian.Uint32(hdr[4:8]) != 0x0100000c {
			fatalf("%s is not arm64 Mach-O", path)
		}
	}
}

func mustCopyFile(src, dst string, mode os.FileMode) string {
	in, err := os.Open(src)
	if err != nil {
		fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		fatalf("create %s: %v", dst, err)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(out, h), in); err != nil {
		_ = out.Close()
		fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		fatalf("close %s: %v", dst, err)
	}
	_ = os.Chmod(dst, mode)
	return hex.EncodeToString(h.Sum(nil))
}

func downloadReleaseArchive(archive string) (dir string, err error) {
	const tag = "orcad-v1.4.214-gorca.4"
	tmp, err := os.MkdirTemp("", "gorca-mobile-release-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	download := exec.Command("gh", "release", "download", tag, "--repo", "dacsang97/orca",
		"--dir", tmp, "--pattern", archive, "--pattern", "SHA256SUMS.txt")
	if out, err := download.CombinedOutput(); err != nil {
		return "", fmt.Errorf("download %s: %w: %s", tag, err, out)
	}
	sums, err := os.ReadFile(filepath.Join(tmp, "SHA256SUMS.txt"))
	if err != nil {
		return "", err
	}
	var want string
	for _, line := range strings.Split(string(sums), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == archive {
			if want != "" {
				return "", fmt.Errorf("duplicate checksum for %s", archive)
			}
			want = fields[0]
		}
	}
	if len(want) != sha256.Size*2 || !strings.EqualFold(want, mustSHA256(filepath.Join(tmp, archive))) {
		return "", fmt.Errorf("missing or mismatched SHA-256 for %s", archive)
	}
	if out, err := exec.Command("tar", "-xf", filepath.Join(tmp, archive), "-C", tmp).CombinedOutput(); err != nil {
		return "", fmt.Errorf("extract %s: %w: %s", archive, err, out)
	}
	return tmp, nil
}

func mustSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		fatalf("open %s: %v", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		fatalf("hash %s: %v", path, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func copyTree(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rErr := filepath.Rel(srcRoot, path)
		if rErr != nil {
			return rErr
		}
		if strings.HasPrefix(filepath.Base(rel), "._") {
			return nil
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		mustCopyFile(path, dst, 0o644)
		return nil
	})
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "stage-native-orcad: "+format+"\n", args...)
	os.Exit(1)
}
