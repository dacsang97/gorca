package orcadserver

// Bots that came over from Orca. Profile import copies Orca's `bots` domain as it is, so a record
// can name Orca's sessions and a home under ~/.orca/bots. Such a record is normalized to imported
// and paused, with every Orca id dropped; it gets a home only when the owner imports it, which
// copies a few of its files read-only. Nothing here ever writes under an Orca folder.

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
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
		case "credentials", "devices", "identity", "sessions", "vault", "mcp-tokens", "logs", "sandboxes", ".git", "node_modules":
			return true
		}
		return false
	}
	switch rel {
	case "bot.json", "AGENTS.md", "CLAUDE.md", "tools.json":
		return true
	}
	if strings.HasPrefix(base, ".env") || base == "auth.json" || strings.HasPrefix(base, "auth-profiles") ||
		strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") || strings.HasSuffix(base, ".enc") ||
		strings.Contains(base, "secret") || strings.Contains(base, "token") || strings.Contains(base, "credential") ||
		strings.Contains(base, "keychain") || strings.Contains(base, "vault") {
		return true
	}
	return false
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

// readOrcaBotHome reads an Orca bot home read-only. It never follows a symlink (a linked home is
// refused, linked entries are skipped and reported) and keeps only allowed, non-secret files.
func readOrcaBotHome(src string) (botImportResult, error) {
	res := botImportResult{Files: map[string][]byte{}}
	st, err := os.Lstat(src)
	if err != nil {
		return res, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return res, errBotHomeSymlink
	}
	var total int64
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, rErr := filepath.Rel(src, p)
		if rErr != nil || rel == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			res.Skipped = append(res.Skipped, filepath.ToSlash(rel)+" (link)")
			return nil
		}
		if d.IsDir() {
			if botImportSkip(rel, true) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || botImportSkip(rel, false) || !botImportAllowed(rel) {
			res.Skipped = append(res.Skipped, filepath.ToSlash(rel))
			return nil
		}
		if len(res.Files) >= botImportMaxFiles {
			res.Skipped = append(res.Skipped, filepath.ToSlash(rel)+" (too many files)")
			return nil
		}
		data, readErr := readFileNoFollow(p, botImportMaxFileBytes)
		if readErr != nil || total+int64(len(data)) > botImportMaxTotalBytes {
			res.Skipped = append(res.Skipped, filepath.ToSlash(rel)+" (unreadable or too large)")
			return nil
		}
		total += int64(len(data))
		res.Files[filepath.ToSlash(rel)] = data
		return nil
	})
	return res, err
}

// sessionFolderIsOrcas reports whether a session runs in a folder Orca owns: its own path, or the
// folder workspace its worktree id names (Orca's bot homes come over as folder workspaces).
func (s *runtimeServer) sessionFolderIsOrcas(worktreePath, worktreeID string) bool {
	if s.pathUnderOrca(worktreePath) {
		return true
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
