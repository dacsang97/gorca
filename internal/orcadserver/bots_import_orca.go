package orcadserver

// Bots that came over from Orca. Profile import copies Orca's `bots` domain as it is, so a record
// can name Orca's sessions and a home under ~/.orca/bots. Such a record is normalized to imported
// and paused, with every Orca id dropped; it gets a home only when the owner imports it, which
// copies a few of its files read-only. Nothing here ever writes under an Orca folder.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/botsecret"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
)

const (
	botImportMaxFileBytes  = botbundle.MaxFileBytes
	botImportMaxTotalBytes = botbundle.MaxTotalBytes
	botImportMaxFiles      = botbundle.MaxFiles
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
	// Orca has Look around on for a bot unless told otherwise; here it is off until its owner
	// turns it on, so what Orca saved is not carried.
	if _, ok := b["lookAround"]; ok {
		delete(b, "lookAround")
		changed = true
	}
	// A marker on a record that pointed elsewhere was not GOrca's; it goes with the rest.
	if _, ok := b[botHomeOriginKey]; ok {
		delete(b, botHomeOriginKey)
		changed = true
	}
	if pm, ok := b["permissionMode"]; ok {
		if s, _ := pm.(string); !validStoredBotPermissionMode(s) {
			delete(b, "permissionMode")
			changed = true
		}
	}
	if _, ok := b["launch"]; ok {
		if l := readBotLaunch(b); l == nil {
			delete(b, "launch")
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
	return botbundle.PrivateName(filepath.ToSlash(rel), isDir)
}

// botImportSecretText matches key material and well-known token shapes (the shared patterns).
var botImportSecretText = botsecret.Shape

// botImportSecretLine is the line (from 1) of the first thing in a file that looks like a secret,
// or 0. A made-up key (ghp_xxxxxxxx, "your_token_here", ${TOKEN}) is not one; a real-looking one
// still is, and the whole file is then left out.
func botImportSecretLine(data []byte) int {
	return botsecret.FindSecret(data)
}

// botImportHasSecret reports whether a file's content looks like it holds a secret.
func botImportHasSecret(data []byte) bool {
	return botImportSecretLine(data) != 0
}

type botImportResult struct {
	Files   map[string][]byte
	Skipped []string
}

// skippedHomeFile is a file readBotHomeParts left, and why: the line of its first secret, or Why, which
// is empty for a file bots do not carry.
type skippedHomeFile struct {
	Path, Why  string
	SecretLine int
}

// readOrcaBotHome is what an import takes from an Orca bot's home.
func readOrcaBotHome(src string) (botImportResult, error) {
	var skipped []string
	files, err := readBotHomeParts(src, nil, func(f skippedHomeFile) {
		switch {
		case f.SecretLine != 0:
			skipped = append(skipped, fmt.Sprintf("%s: line %d looks like a secret", f.Path, f.SecretLine))
		case f.Why != "":
			skipped = append(skipped, f.Path+" ("+f.Why+")")
		default:
			skipped = append(skipped, f.Path)
		}
	})
	return botImportResult{Files: files, Skipped: skipped}, err
}

// readBotHomeParts reads the files a bot carries from a home, read-only and through an os.Root so
// nothing it opens can leave the home even if a folder is swapped for a link while it walks. A linked
// home is refused, linked entries are skipped and told to skip, and only carried files without
// secrets are kept. enter says which folders to look in, nil for all.
func readBotHomeParts(src string, enter func(dir string) bool, skip func(skippedHomeFile)) (map[string][]byte, error) {
	res := map[string][]byte{}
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
			skip(skippedHomeFile{Path: p, Why: "link"})
			return nil
		}
		if d.IsDir() {
			// Enter only a real folder, the same one listed (not one swapped for a link since).
			if botImportSkip(rel, true) {
				return fs.SkipDir
			}
			if lst, lErr := r.Lstat(rel); lErr != nil || lst.Mode()&os.ModeSymlink != 0 || !lst.IsDir() {
				skip(skippedHomeFile{Path: p, Why: "link"})
				return fs.SkipDir
			}
			if enter != nil && !enter(p) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || botImportSkip(rel, false) || !botbundle.CarriedFile(filepath.ToSlash(rel)) {
			skip(skippedHomeFile{Path: p})
			return nil
		}
		if len(res) >= botImportMaxFiles {
			skip(skippedHomeFile{Path: p, Why: "too many files"})
			return nil
		}
		data, readErr := readRootFile(r, rel, botImportMaxFileBytes)
		switch {
		case errors.Is(readErr, errBotHomeSymlink):
			skip(skippedHomeFile{Path: p, Why: "link"})
			return nil
		case readErr != nil || total+int64(len(data)) > botImportMaxTotalBytes:
			skip(skippedHomeFile{Path: p, Why: "unreadable or too large"})
			return nil
		}
		if line := botImportSecretLine(data); line != 0 {
			skip(skippedHomeFile{Path: p, SecretLine: line})
			return nil
		}
		total += int64(len(data))
		res[p] = data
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
