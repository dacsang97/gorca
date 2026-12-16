package orcadserver

// The desktop's app bundle as a whole: its main executable being the right file is not enough
// when the app may load other code from the bundle (an ad-hoc build allows its own unsigned
// libghostty), so on macOS the whole bundle's signature must hold, nested code and resources too.
// Checked with /usr/bin/codesign (absolute path, a bare environment), again whenever what the
// bundle holds changes; a bundle that fails is no desktop.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// appBundleOf is the .app folder an executable sits in (…/X.app/Contents/MacOS/x), or "".
func appBundleOf(exe string) string {
	dir := filepath.Dir(exe)
	if filepath.Base(dir) != "MacOS" || filepath.Base(filepath.Dir(dir)) != "Contents" {
		return ""
	}
	bundle := filepath.Dir(filepath.Dir(dir))
	if !strings.HasSuffix(bundle, ".app") {
		return ""
	}
	return bundle
}

// bundleStamp changes whenever a file in the bundle's code folders is replaced, added or removed.
func bundleStamp(bundle string) string {
	var b strings.Builder
	for _, rel := range []string{"Contents", "Contents/MacOS", "Contents/Resources", "Contents/Frameworks", "Contents/_CodeSignature"} {
		if fi, err := os.Stat(filepath.Join(bundle, rel)); err == nil {
			b.WriteString(rel + ":" + fi.ModTime().String() + ";")
		}
	}
	_ = filepath.WalkDir(filepath.Join(bundle, "Contents"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			b.WriteString(p + ":" + fi.ModTime().String() + ":" + strconv.FormatInt(fi.Size(), 10))
		}
		return nil
	})
	return b.String()
}

// verifyBundle runs codesign on the bundle. Tests replace it.
var verifyBundle = realVerifyBundle

func realVerifyBundle(bundle string) bool {
	if runtime.GOOS != "darwin" {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", bundle)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	return cmd.Run() == nil
}

type bundleCheck struct {
	stamp string
	ok    bool
}

var (
	bundleChecksMu sync.Mutex
	bundleChecks   = map[string]bundleCheck{}
)

// bundleIntact: the bundle the desktop at exe sits in passes codesign (cached until it changes).
// A desktop outside any bundle (a development build beside orcad) has none to check.
func bundleIntact(exe string) bool {
	bundle := appBundleOf(exe)
	if bundle == "" {
		return true
	}
	stamp := bundleStamp(bundle)
	bundleChecksMu.Lock()
	c, ok := bundleChecks[bundle]
	bundleChecksMu.Unlock()
	if ok && c.stamp == stamp {
		return c.ok
	}
	good := verifyBundle(bundle)
	bundleChecksMu.Lock()
	bundleChecks[bundle] = bundleCheck{stamp: stamp, ok: good}
	bundleChecksMu.Unlock()
	return good
}
