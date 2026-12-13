// Package linkguard decides what a link in agent output may open.
package linkguard

import (
	"net/url"
	"os"
	"strings"
)

type Callbacks struct {
	OpenSafeURL    func(safeURL string)
	OpenFilePath   func(rawPath string)
	OnRejectedLink func(link, reason string)
}

// Open implements fail-closed OSC 8 / terminal and chat link handling.
//
// Security requirement (Red Team Finding 10):
// MyGo's plugins/terminal/view.go:642-647 falls through to v.services.OpenURL(link)
// whenever Options.OpenLink returns false. Therefore Open MUST ALWAYS
// return true (consuming every link), opening ONLY validated http/https URLs
// (with no userinfo credentials or control characters) or workspace file paths,
// and rejecting remote file://, smb://, ms-msdt:, ssh://, javascript:, etc.
// A file:// URL naming this machine (no host, localhost, or this hostname) is
// reduced to its absolute path and routed through the same file-path opener,
// as Orca does for agent output such as screenshot paths.
func Open(rawLink string, cb Callbacks) bool {
	link := strings.TrimSpace(rawLink)
	if link == "" {
		return true
	}
	for _, r := range link {
		if r < 0x20 || r == 0x7f {
			if cb.OnRejectedLink != nil {
				cb.OnRejectedLink(link, "control characters not allowed in terminal links")
			}
			return true
		}
	}

	if looksLikeURI(link) {
		u, err := url.Parse(link)
		if err != nil {
			if cb.OnRejectedLink != nil {
				cb.OnRejectedLink(link, "malformed URL")
			}
			return true
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme == "file" {
			p, ok := localFileURLPath(u)
			if !ok {
				if cb.OnRejectedLink != nil {
					cb.OnRejectedLink(link, "blocked file URL on another host")
				}
				return true
			}
			if cb.OpenFilePath != nil {
				cb.OpenFilePath(p)
			}
			return true
		}
		if scheme != "http" && scheme != "https" {
			if cb.OnRejectedLink != nil {
				cb.OnRejectedLink(link, "blocked untrusted URI scheme: "+scheme)
			}
			return true
		}
		if u.User != nil {
			if cb.OnRejectedLink != nil {
				cb.OnRejectedLink(link, "blocked URL containing embedded credentials")
			}
			return true
		}
		if u.Host == "" {
			if cb.OnRejectedLink != nil {
				cb.OnRejectedLink(link, "blocked URL without host")
			}
			return true
		}
		if cb.OpenSafeURL != nil {
			cb.OpenSafeURL(u.String())
		}
		return true
	}

	// Non-URI link -> treat as candidate workspace file path (resolved via orcad files.resolveTerminalPath).
	if cb.OpenFilePath != nil {
		cb.OpenFilePath(link)
	}
	return true
}

// localFileURLPath returns the filesystem path of a file:// URL that names this
// machine. Other hosts would read as UNC/SMB shares and stay blocked.
func localFileURLPath(u *url.URL) (string, bool) {
	host := strings.ToLower(u.Hostname())
	if host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		self, err := os.Hostname()
		if err != nil || !strings.EqualFold(strings.TrimSuffix(host, ".local"), strings.TrimSuffix(strings.ToLower(self), ".local")) {
			return "", false
		}
	}
	p := u.Path // already percent-decoded by url.Parse
	// URL-style /C:/… names a Windows drive.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' && ((p[1] >= 'A' && p[1] <= 'Z') || (p[1] >= 'a' && p[1] <= 'z')) {
		p = p[1:]
	}
	if p == "" || p == "/" {
		return "", false
	}
	return p, true
}

// looksLikeURI distinguishes URI schemes (file://, smb://, ms-msdt:foo, https://)
// from Windows drive paths (C:\foo\bar.go) and file:line:col paths (main.go:42:10).
func looksLikeURI(s string) bool {
	colon := strings.IndexByte(s, ':')
	if colon <= 1 {
		// Single-letter prefix like C:\foo is a Windows drive path, not a URI scheme.
		return false
	}
	scheme := s[:colon]
	for i, r := range scheme {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		isExtra := r == '+' || r == '-' || r == '.'
		if i == 0 && !isAlpha {
			return false
		}
		if !isAlpha && !isDigit && !isExtra {
			return false
		}
	}
	// Reject file.go:42 (has dot in prefix + digits after colon).
	if strings.ContainsRune(scheme, '.') {
		rest := s[colon+1:]
		if len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
			return false
		}
	}
	return true
}
