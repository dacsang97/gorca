package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/egoist/mygo"
)

type ghosttySpec struct {
	fileName           string
	sha256             string
	sigInvariantSHA256 string
}

// Pinned against github.com/egoist/mygo plugins/terminal/mygo-plugin.json.
var pinnedGhosttyLibraries = map[string]ghosttySpec{
	"darwin-arm64": {
		fileName:           "libghostty-vt.dylib",
		sha256:             "6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41",
		sigInvariantSHA256: "1eab17de03815780fafa015e9b3c5ccdd316e1a60e591be0fec82c5aa3195fdf",
	},
	"darwin-amd64":  {fileName: "libghostty-vt.dylib", sha256: "421e98d2683b39555209c59395655b4a217da0382e7669c92f6dff3949832664"},
	"windows-amd64": {fileName: "ghostty-vt.dll", sha256: "53e8e2dd979702e8f2c48107af19be5a76efc2e88eb7cf1097218e899665da41"},
	"windows-arm64": {fileName: "ghostty-vt.dll", sha256: "de56a362f12cce8be38e883ffc8aec90a890e0574eb73aac6e833a60fda26064"},
	"linux-amd64":   {fileName: "libghostty-vt.so", sha256: "9dcd8af0de67778a561f436cb673a9fb1738be8fa00849dad49606baed1e57d7"},
	"linux-arm64":   {fileName: "libghostty-vt.so", sha256: "fb163f8f123206956751f1c4f0303b40899513b7dc171a8ab8d85ba7cd541bc0"},
}

var packagedUntrustedEnvVars = []string{
	"MYGO_GHOSTTY_VT",
	"GORCA_ORCAD_BIN", "GORCA_DAEMON_BIN", "GORCA_CLI_BIN",
	"GORCA_RUST_PTY_BIN",
	"GORCA_RUST_WATCHER_BIN",
	"GORCA_ORCA_CLI_BIN",
	"ORCA_USER_DATA",
	"ORCA_USER_DATA_PATH",
	"ORCA_INSTANCE_ID",
	"GORCA_PARALLEL_DEV_SNAPSHOT",
	"GORCA_TEST_ORCA_SOURCE",
	"ORCA_MOBILE_WEB_BUNDLE_DIR",
}

// enforcePackagedGhosttyGuard hardens packaged Gorca builds without patching upstream mygo:
//   - strips untrusted binary/profile override env vars so external env cannot redirect packaged binaries
//   - verifies the bundled libghostty-vt binary in resources or executable dir (refusing symlinks)
//     against its pinned SHA-256 or signature-invariant Mach-O/PE digest + OS signature
func enforcePackagedGhosttyGuard() error {
	if !mygo.App.IsPackaged() {
		return nil
	}
	for _, k := range packagedUntrustedEnvVars {
		_ = os.Unsetenv(k)
	}
	var dirs []string
	if dir, err := mygo.App.Path(mygo.PathResources); err == nil && dir != "" {
		dirs = append(dirs, dir)
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	return verifyPackagedGhosttyInDirs(runtime.GOOS+"-"+runtime.GOARCH, dirs)
}

func verifyPackagedGhosttyInDirs(target string, dirs []string) error {
	for _, k := range packagedUntrustedEnvVars {
		_ = os.Unsetenv(k)
	}
	spec, ok := pinnedGhosttyLibraries[target]
	if !ok {
		return fmt.Errorf("gorca: unsupported libghostty-vt target %s", target)
	}
	for _, dir := range dirs {
		dirInfo, dErr := os.Lstat(dir)
		if dErr != nil || dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			continue
		}
		p, _, lErr := orcad.LstatRegularNoSymlink(dir, spec.fileName)
		if lErr == nil {
			return verifyGhosttyFile(p, spec)
		}
		if !os.IsNotExist(lErr) {
			return fmt.Errorf("gorca: invalid %s: %w", spec.fileName, lErr)
		}
	}
	return fmt.Errorf("gorca: packaged %s missing from bundle resources", spec.fileName)
}

func verifyGhosttyFile(path string, spec ghosttySpec) error {
	if err := verifyFileSHA256(path, spec.sha256); err == nil {
		return nil
	} else if spec.sigInvariantSHA256 == "" {
		return err
	}
	sigHex, sErr := orcad.SignatureInvariantDigestHex(path)
	if sErr != nil {
		return fmt.Errorf("gorca: %s signature-invariant hash failed: %w", spec.fileName, sErr)
	}
	if !strings.EqualFold(sigHex, spec.sigInvariantSHA256) {
		return fmt.Errorf("gorca: %s SHA-256 mismatch (sig-invariant got %s, want %s)", spec.fileName, sigHex, spec.sigInvariantSHA256)
	}
	return orcad.VerifyDarwinCodesign(path)
}

func verifyFileSHA256(path, wantHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("gorca: open %s: %w", path, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("gorca: hash %s: %w", path, err)
	}
	gotHex := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotHex, wantHex) {
		return fmt.Errorf("gorca: %s SHA-256 mismatch (got %s, want %s)", filepath.Base(path), gotHex, wantHex)
	}
	return nil
}
