// Package workspace provides cross-platform worktree ID, path normalization, and alias matching
// compatible with upstream Orca's `src/shared/worktree/id.ts` and `cross-platform-path.ts`.
package workspace

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// IsWindowsPathLike reports whether p looks like a Windows drive path (`C:/...`, `C:\...`) or UNC path (`\\server\share`, `//server/share`).
func IsWindowsPathLike(p string) bool {
	if len(p) >= 2 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' {
		return len(p) == 2 || p[2] == '/' || p[2] == '\\'
	}
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`)
}

// NormalizePathForComparison normalizes Unicode NFC, slashes, drive-letter casing, WSL UNC prefixes,
// and macOS `/private/{tmp,var}` aliases for semantic equality checks without altering persisted IDs.
func NormalizePathForComparison(raw string) string {
	p := norm.NFC.String(strings.TrimSpace(raw))
	if p == "" {
		return ""
	}
	slashed := p
	if IsWindowsPathLike(p) || runtime.GOOS == "windows" {
		slashed = strings.ReplaceAll(p, `\`, `/`)
	}

	// Handle WSL UNC paths: //wsl.localhost/<Distro>/tail or //wsl$/<Distro>/tail
	// Preserve Linux case in tail while lowercasing host + distro!
	lowerSlashed := strings.ToLower(slashed)
	for _, prefix := range []string{"//wsl.localhost/", "//wsl$/"} {
		if strings.HasPrefix(lowerSlashed, prefix) {
			rest := slashed[len(prefix):]
			distro, tail, hasTail := strings.Cut(rest, "/")
			if distro != "" {
				cleanTail := collapseSlashes(tail)
				cleanTail = strings.TrimSuffix(cleanTail, "/")
				if !hasTail || cleanTail == "" {
					return "//wsl/" + strings.ToLower(distro)
				}
				return "//wsl/" + strings.ToLower(distro) + "/" + cleanTail
			}
		}
	}

	isUNC := strings.HasPrefix(slashed, "//")
	collapsed := collapseSlashes(slashed)
	if isUNC && !strings.HasPrefix(collapsed, "//") {
		collapsed = "/" + collapsed
	}

	// Trim trailing slash except root "/" or Windows drive root "C:/".
	if len(collapsed) > 1 && strings.HasSuffix(collapsed, "/") {
		if !(len(collapsed) == 3 && collapsed[1] == ':') {
			collapsed = strings.TrimSuffix(collapsed, "/")
		}
	}

	if IsWindowsPathLike(collapsed) || runtime.GOOS == "windows" {
		return strings.ToLower(collapsed)
	}
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/private/tmp", "/private/var"} {
			if collapsed == alias || strings.HasPrefix(collapsed, alias+"/") {
				collapsed = strings.TrimPrefix(collapsed, "/private")
				break
			}
		}
	}
	return collapsed
}

// PathsEqual compares two local or Windows paths using Orca's cross-platform path equivalence rules.
func PathsEqual(a, b string) bool {
	if a == b {
		return true
	}
	na := NormalizePathForComparison(a)
	nb := NormalizePathForComparison(b)
	if na != "" && na == nb {
		return true
	}
	if filepath.IsAbs(a) && filepath.IsAbs(b) {
		if ra, err1 := filepath.EvalSymlinks(a); err1 == nil {
			if rb, err2 := filepath.EvalSymlinks(b); err2 == nil {
				return NormalizePathForComparison(ra) == NormalizePathForComparison(rb)
			}
		}
	}
	return false
}

// SplitWorktreeID splits `<repoId>::<worktreePath>[::workspace:<instanceId>]` into repoId, path, and optional workspace suffix.
func SplitWorktreeID(id string) (repoID, wtPath, workspaceSuffix string, ok bool) {
	repoID, rest, found := strings.Cut(id, "::")
	if !found || repoID == "" || rest == "" {
		return "", "", "", false
	}
	if idx := strings.Index(rest, "::workspace:"); idx >= 0 {
		return repoID, rest[:idx], rest[idx:], true
	}
	return repoID, rest, "", true
}

// WorktreeIDsEqual reports whether two persisted worktree IDs refer to the same repo, worktree path, and workspace suffix,
// handling Windows git `/` vs folder `\` and drive-case differences while keeping persisted IDs verbatim.
func WorktreeIDsEqual(a, b string) bool {
	if a == b {
		return true
	}
	if strings.HasPrefix(a, "folder:") || strings.HasPrefix(b, "folder:") {
		return a == b
	}
	ra, pa, sa, oka := SplitWorktreeID(a)
	rb, pb, sb, okb := SplitWorktreeID(b)
	if !oka || !okb || ra != rb || sa != sb {
		return false
	}
	return NormalizePathForComparison(pa) == NormalizePathForComparison(pb)
}

// WorktreeIdentityKey formats `wt2:<urlenc(hostId)>:<urlenc(instanceId)>` matching upstream Orca's encodeURIComponent delimiter safety.
func WorktreeIdentityKey(hostID, instanceID string) string {
	if hostID == "" {
		hostID = "local"
	}
	esc := func(s string) string {
		return strings.ReplaceAll(url.PathEscape(s), ":", "%3A")
	}
	return "wt2:" + esc(hostID) + ":" + esc(instanceID)
}

func collapseSlashes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSlash := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		b.WriteByte(ch)
	}
	return b.String()
}
