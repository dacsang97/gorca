package orcadserver

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Test seams: the account login shell source and the system shell allow-list.
var (
	loginShellLookup = cachedLoginShellLookup
	etcShellsPath    = "/etc/shells"
)

// Directory Services answers are cached briefly: terminal create holds the
// terminal mutex, and a degraded directory (AD binds) would otherwise stall
// every terminal RPC behind the lookup timeouts. Hits refresh fast enough
// that `chsh` still feels immediate; misses (where the timeouts hurt) stick longer.
const (
	loginShellCacheHitTTL  = 5 * time.Second
	loginShellCacheMissTTL = time.Minute
)

var loginShellCache struct {
	mu     sync.Mutex
	shell  string
	err    error
	expiry time.Time
}

func cachedLoginShellLookup() (string, error) {
	loginShellCache.mu.Lock()
	defer loginShellCache.mu.Unlock()
	if now := time.Now(); now.Before(loginShellCache.expiry) {
		return loginShellCache.shell, loginShellCache.err
	}
	shell, err := defaultLoginShellLookup()
	ttl := loginShellCacheHitTTL
	if err != nil {
		ttl = loginShellCacheMissTTL
	}
	loginShellCache.shell = shell
	loginShellCache.err = err
	loginShellCache.expiry = time.Now().Add(ttl)
	return shell, err
}

// resolveTerminalShell returns the shell a new PTY should run. Like macOS
// Terminal.app it prefers the account's login shell (changed with `chsh`) over
// the `$SHELL` orcad happened to inherit, which can be stale or wrong because
// orcad and its PTY host outlive the process that launched them. Windows returns
// "" so ptyhost keeps its PowerShell/cmd selection.
func resolveTerminalShell(override string) string {
	if s := strings.TrimSpace(override); s != "" {
		return s
	}
	if runtime.GOOS == "windows" {
		return ""
	}
	if login, err := loginShellLookup(); err == nil && isAllowedLoginShell(login) {
		return login
	}
	if s := strings.TrimSpace(os.Getenv("SHELL")); s != "" {
		return s
	}
	for _, cand := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if st, err := os.Stat(cand); err == nil && st.Mode().IsRegular() {
			return cand
		}
	}
	return "/bin/sh"
}

// isAllowedLoginShell accepts an absolute, executable regular file listed in /etc/shells.
func isAllowedLoginShell(p string) bool {
	if !filepath.IsAbs(p) {
		return false
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return false
	}
	f, err := os.Open(etcShellsPath)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line == p {
			return true
		}
	}
	return false
}
