package terminalpane

import (
	"net/url"
	"strings"
)

type LinkCallbacks struct {
	OpenSafeURL    func(safeURL string)
	OpenFilePath   func(rawPath string)
	OnRejectedLink func(link, reason string)
}

// HandleOpenLink implements fail-closed OSC 8 / terminal link handling.
//
// Security requirement (Red Team Finding 10):
// MyGo's plugins/terminal/view.go:642-647 falls through to v.services.OpenURL(link)
// whenever Options.OpenLink returns false. Therefore HandleOpenLink MUST ALWAYS
// return true (consuming every link), opening ONLY validated http/https URLs
// (with no userinfo credentials or control characters) or workspace file paths,
// and rejecting file://, smb://, ms-msdt:, ssh://, javascript:, etc.
func HandleOpenLink(rawLink string, cb LinkCallbacks) bool {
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
