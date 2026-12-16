package orcadserver

// Bots that came over from Orca. Profile import copies Orca's `bots` domain as it is, so a record
// can name Orca's sessions and a home under ~/.orca/bots. Such a record is normalized to imported
// and paused, with every Orca id dropped; it gets a home only when the owner imports it, which
// copies a few of its files read-only. Nothing here ever writes under an Orca folder.

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

const (
	botImportMaxFileBytes  = 1 << 20
	botImportMaxTotalBytes = 20 << 20
	botImportMaxFiles      = 2000
)

// Orca session, dispatch and workspace ids a record may carry; none of them mean anything here.
var orcaBotSessionFields = []string{
	"chatSessionId", "chatStartedAt", "chatAgent", "handedPairedWorkspaces", "cancelledWaits",
	"acceptedOffers", "homePermissionFollowed", "offerAnswers", "remoteOfferKickoff",
	"itemActivityMarks", "itemsSeen", "itemsCleared", "folderWorkspaceId",
}

var (
	orcaRootsOnce sync.Once
	orcaRootsHome []string
)

// orcaOwnedRoots are folders Orca owns: ~/.orca and Orca's data folders. Tests set
// s.orcaHomeOverride to a temp folder.
func (s *runtimeServer) orcaOwnedRoots() []string {
	if s.orcaHomeOverride != "" {
		return []string{s.orcaHomeOverride}
	}
	orcaRootsOnce.Do(func() {
		if home, err := os.UserHomeDir(); err == nil {
			orcaRootsHome = append(orcaRootsHome, filepath.Join(home, ".orca"))
		}
		if roots, _, err := profile.DiscoverOrcaRoots(""); err == nil {
			for _, r := range roots {
				orcaRootsHome = append(orcaRootsHome, r.Path)
			}
		}
	})
	return orcaRootsHome
}

func (s *runtimeServer) orcaBotsRoot() string {
	if s.orcaHomeOverride != "" {
		return filepath.Join(s.orcaHomeOverride, "bots")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".orca", "bots")
	}
	return ""
}

// pathUnderOrca reports whether p is inside a folder Orca owns.
func (s *runtimeServer) pathUnderOrca(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	for _, root := range s.orcaOwnedRoots() {
		if samePath(root, p) || pathWithinRoot(root, p) {
			return true
		}
	}
	return false
}

// normalizeImportedBot drops what only meant something in Orca, marks the record imported and
// paused, and reports whether it changed. It runs for any bot whose home is not under botsRoot.
func normalizeImportedBot(b botRecord) bool {
	changed := false
	if botString(b, "status") != botStatusImported {
		b["status"] = botStatusImported
		changed = true
	}
	if p, _ := b["paused"].(bool); !p {
		b["paused"] = true
		changed = true
	}
	if _, ok := b["importedFolder"]; !ok {
		b["importedFolder"] = ""
		if f := botString(b, "folder"); f != "" {
			b["importedFolder"] = botFolderSlug(f)
		}
		changed = true
	}
	for _, k := range orcaBotSessionFields {
		if _, ok := b[k]; ok {
			delete(b, k)
			changed = true
		}
	}
	// A marker on a record that pointed elsewhere was not GOrca's; it goes with the rest.
	if _, ok := b[botHomeOriginKey]; ok {
		delete(b, botHomeOriginKey)
		changed = true
	}
	if pm, ok := b["permissionMode"]; ok {
		if s, _ := pm.(string); !validBotPermissionMode(s) {
			delete(b, "permissionMode")
			changed = true
		}
	}
	if f := botString(b, "folder"); f != "" && f != botFolderSlug(f) {
		b["folder"] = botFolderSlug(f)
		changed = true
	}
	return changed
}

// botImportSkip is the shared secret and generated-file matcher (P14's import reader uses it too).
func botImportSkip(rel string, isDir bool) bool {
	rel = filepath.ToSlash(rel)
	base := strings.ToLower(path.Base(rel))
	if isDir {
		switch base {
		case "credentials", "devices", "identity", "sessions", "vault", "mcp-tokens", "logs", "sandboxes",
			".git", "node_modules", ".ssh", ".aws", ".kube", ".gnupg", ".docker":
			return true
		}
		return false
	}
	switch rel {
	case "bot.json", "AGENTS.md", "CLAUDE.md", "tools.json":
		return true
	}
	switch base {
	case "auth.json", ".npmrc", ".netrc", ".pypirc", ".pgpass", "kubeconfig", "known_hosts", "authorized_keys":
		return true
	}
	for _, suffix := range []string{".pem", ".key", ".enc", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".ppk"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	for _, prefix := range []string{".env", "auth-profiles", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	for _, word := range []string{"secret", "token", "credential", "keychain", "vault", "password", "kubeconfig"} {
		if strings.Contains(base, word) {
			return true
		}
	}
	return false
}

// botImportSecretText matches key material and well-known token shapes inside a file. Each
// shape needs a non-word character (or the start) before it, so kebab-case words that happen to
// contain "sk-" or "xox" ("task-management-skill") are not secrets.
var botImportSecretText = regexp.MustCompile(strings.Join([]string{
	`(?:^|[^A-Za-z0-9_-])sk-(?:ant-|proj-)?[A-Za-z0-9_\-]{20,}`,
	`(?:^|[^A-Za-z0-9_])(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`,
	`(?:^|[^A-Za-z0-9_])gh[pousr]_[A-Za-z0-9]{30,}`,
	`(?:^|[^A-Za-z0-9_])github_pat_[A-Za-z0-9_]{30,}`,
	`(?:^|[^A-Za-z0-9_-])xox[abprs]-[A-Za-z0-9-]{10,}`,
	`(?:^|[^A-Za-z0-9_-])xapp-[0-9]-[A-Za-z0-9-]{10,}`,
	`(?:^|[^A-Za-z0-9])(?:AKIA|ASIA)[0-9A-Z]{16}(?:[^A-Za-z0-9]|$)`,
	`(?:^|[^A-Za-z0-9_])AIza[0-9A-Za-z_\-]{35}`,
	`(?:^|[^A-Za-z0-9_-])eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`,
	`(?im)(?:^|[^A-Za-z0-9_])(?:password|passwd|api[_-]?key|secret[_-]?key)\s*[:=]\s*\S{6,}`,
	`-----BEGIN [A-Z ]*PRIVATE KEY`,
}, "|"))

// botImportHasSecret reports whether a file's content looks like it holds a secret.
func botImportHasSecret(data []byte) bool {
	return botImportSecretText.Match(data)
}

// botImportAllowed lists what an import copies: the soul, memory notes and skills.
func botImportAllowed(rel string) bool {
	rel = filepath.ToSlash(rel)
	switch {
	case rel == "SOUL.md", rel == "MEMORY.md":
		return true
	case strings.HasPrefix(rel, "memory/") && strings.HasSuffix(strings.ToLower(rel), ".md"):
		return true
	case strings.HasPrefix(rel, "skills/"):
		return true
	}
	return false
}

type botImportResult struct {
	Files   map[string][]byte
	Skipped []string
}

// readOrcaBotHome reads an Orca bot home read-only, through an os.Root so nothing it opens can
// leave the home even if a folder is swapped for a link while it walks. A linked home is refused,
// linked entries are skipped and reported, and only allowed files without secrets are kept.
func readOrcaBotHome(src string) (botImportResult, error) {
	res := botImportResult{Files: map[string][]byte{}}
	st, err := os.Lstat(src)
	if err != nil {
		return res, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return res, errBotHomeSymlink
	}
	r, err := os.OpenRoot(src)
	if err != nil {
		return res, err
	}
	defer r.Close()
	var total int64
	err = fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || p == "." {
			return nil
		}
		rel := filepath.FromSlash(p)
		if d.Type()&fs.ModeSymlink != 0 {
			res.Skipped = append(res.Skipped, p+" (link)")
			return nil
		}
		if d.IsDir() {
			// Enter only a real folder, the same one listed (not one swapped for a link since).
			if botImportSkip(rel, true) {
				return fs.SkipDir
			}
			if lst, lErr := r.Lstat(rel); lErr != nil || lst.Mode()&os.ModeSymlink != 0 || !lst.IsDir() {
				res.Skipped = append(res.Skipped, p+" (link)")
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || botImportSkip(rel, false) || !botImportAllowed(rel) {
			res.Skipped = append(res.Skipped, p)
			return nil
		}
		if len(res.Files) >= botImportMaxFiles {
			res.Skipped = append(res.Skipped, p+" (too many files)")
			return nil
		}
		data, readErr := readRootFile(r, rel, botImportMaxFileBytes)
		switch {
		case errors.Is(readErr, errBotHomeSymlink):
			res.Skipped = append(res.Skipped, p+" (link)")
			return nil
		case readErr != nil || total+int64(len(data)) > botImportMaxTotalBytes:
			res.Skipped = append(res.Skipped, p+" (unreadable or too large)")
			return nil
		case botImportHasSecret(data):
			res.Skipped = append(res.Skipped, p+" (looks like it holds a secret)")
			return nil
		}
		total += int64(len(data))
		res.Files[p] = data
		return nil
	})
	return res, err
}

// sessionFolderIsOrcas reports whether a session runs in a folder Orca owns: its own path, any
// extra folder it may read or write (addDirs), or the folder workspace its worktree id names
// (Orca's bot homes come over as folder workspaces).
func (s *runtimeServer) sessionFolderIsOrcas(worktreePath, worktreeID string, addDirs []string) bool {
	if s.pathUnderOrca(worktreePath) {
		return true
	}
	for _, d := range addDirs {
		if s.pathUnderOrca(d) {
			return true
		}
	}
	id := strings.TrimPrefix(strings.TrimSpace(worktreeID), "folder:")
	if id == "" {
		return false
	}
	store := s.catalog.currentStore()
	if store == nil {
		return false
	}
	for _, fw := range store.Workspace().FolderWorkspaces {
		if fw.ID == id {
			return s.pathUnderOrca(fw.FolderPath)
		}
	}
	return false
}

// pathUnderOrcaBots reports whether p is inside Orca's bots folder (~/.orca/bots).
func (s *runtimeServer) pathUnderOrcaBots(p string) bool {
	root := s.orcaBotsRoot()
	return root != "" && strings.TrimSpace(p) != "" && (samePath(root, p) || pathWithinRoot(root, p))
}
