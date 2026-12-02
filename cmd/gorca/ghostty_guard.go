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

	"github.com/egoist/mygo"
)

type ghosttySpec struct {
	fileName string
	sha256   string
}

// Pinned against github.com/egoist/mygo plugins/terminal/mygo-plugin.json.
var pinnedGhosttyLibraries = map[string]ghosttySpec{
	"darwin-arm64":  {fileName: "libghostty-vt.dylib", sha256: "6f385d3221f8c776ba40530db9baf8c71478907897959849896eeb0ddbf16b41"},
	"darwin-amd64":  {fileName: "libghostty-vt.dylib", sha256: "421e98d2683b39555209c59395655b4a217da0382e7669c92f6dff3949832664"},
	"windows-amd64": {fileName: "ghostty-vt.dll", sha256: "53e8e2dd979702e8f2c48107af19be5a76efc2e88eb7cf1097218e899665da41"},
	"windows-arm64": {fileName: "ghostty-vt.dll", sha256: "de56a362f12cce8be38e883ffc8aec90a890e0574eb73aac6e833a60fda26064"},
	"linux-amd64":   {fileName: "libghostty-vt.so", sha256: "9dcd8af0de67778a561f436cb673a9fb1738be8fa00849dad49606baed1e57d7"},
	"linux-arm64":   {fileName: "libghostty-vt.so", sha256: "fb163f8f123206956751f1c4f0303b40899513b7dc171a8ab8d85ba7cd541bc0"},
}

// enforcePackagedGhosttyGuard hardens packaged Gorca builds without patching upstream mygo:
//   - strips MYGO_GHOSTTY_VT so external env vars cannot redirect dlopen/LoadLibrary
//   - verifies the bundled libghostty-vt binary in resources or executable dir matches its pinned SHA-256
func enforcePackagedGhosttyGuard() error {
	if !mygo.App.IsPackaged() {
		return nil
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
	_ = os.Unsetenv("MYGO_GHOSTTY_VT")
	spec, ok := pinnedGhosttyLibraries[target]
	if !ok {
		return fmt.Errorf("gorca: unsupported libghostty-vt target %s", target)
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, spec.fileName)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return verifyFileSHA256(p, spec.sha256)
		}
	}
	return fmt.Errorf("gorca: packaged %s missing from bundle resources", spec.fileName)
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
