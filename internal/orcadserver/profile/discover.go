package profile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

// DiscoveredRoot describes a candidate source Orca userData directory found on the machine.
type DiscoveredRoot struct {
	Path      string `json:"path"`
	Source    string `json:"source"` // "explicit" | "env" | "desktop-default" | "standalone-orcad"
	HasIndex  bool   `json:"hasIndex"`
	HasLegacy bool   `json:"hasLegacy"`
}

// ProfilePreview summarizes one profile inside a source Orca root without exposing any secret values.
type ProfilePreview struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Active          bool   `json:"active"`
	AuthorityKind   string `json:"authorityKind"` // "sqlite-v3" | "legacy-json" | "invalid"
	Revision        int64  `json:"revision"`
	RepoCount       int    `json:"repoCount"`
	FolderCount     int    `json:"folderCount"`
	WorktreeCount   int    `json:"worktreeCount"`
	BrowserTabCount int    `json:"browserTabCount"`
	Error           string `json:"error,omitempty"`
}

// CredentialSummary reports non-sensitive counts of credential categories found in source Orca.
type CredentialSummary struct {
	HasOutgoingEnvironments bool `json:"hasOutgoingEnvironments"`
	HasHostIdentityKeypair  bool `json:"hasHostIdentityKeypair"`
	HasPairedDevices        bool `json:"hasPairedDevices"`
	HasAccountSession       bool `json:"hasAccountSession"`
}

// MigrationPreview summarizes an entire source Orca root prior to import.
type MigrationPreview struct {
	SourceRoot         string              `json:"sourceRoot"`
	AmbiguousRoots     []DiscoveredRoot    `json:"ambiguousRoots,omitempty"`
	ActiveProfileID    string              `json:"activeProfileId"`
	Profiles           []ProfilePreview    `json:"profiles"`
	PendingMoveIntents int                 `json:"pendingMoveIntents"`
	LiveBlockers       []orcad.LiveBlocker `json:"liveBlockers,omitempty"`
	Credentials        CredentialSummary   `json:"credentials"`
}

// ErrAmbiguousSourceRoot indicates multiple distinct Orca roots exist without an explicit selection.
var ErrAmbiguousSourceRoot = errors.New("profile: multiple Orca data directories detected; explicit root selection required")

// ErrSourceIsGorcaProfile rejects a cutover whose source is a Gorca orcad profile. Cutover fences the
// source and rotates its pairing identity, which would cut off every device paired with that Gorca.
var ErrSourceIsGorcaProfile = errors.New("profile: source is a Gorca orcad profile, not an Orca profile; refusing cutover")

// gorcaProfileMarker is written into every Gorca orcad profile and never exists in an Orca profile.
const gorcaProfileMarker = ".gorca-go-orcad"

// IsGorcaProfileRoot reports whether root is a Gorca orcad profile rather than an Orca one.
// Terminals opened from Gorca export ORCA_USER_DATA_PATH pointing at Gorca's own profile, so any
// discovery run from such a terminal would otherwise pick the running Gorca as its Orca source.
func IsGorcaProfileRoot(root string) bool {
	return fileExistsRegular(filepath.Join(root, gorcaProfileMarker))
}

// DiscoverOrcaRoots probes explicit/env overrides and standard Desktop + standalone Orca directories.
// On case-sensitive macOS/Linux volumes, both lowercase `orca` and capitalized `Orca` are probed;
// if two distinct roots resolve to different inodes/realpaths without an explicit override, ambiguous=true.
func DiscoverOrcaRoots(explicit string) (roots []DiscoveredRoot, ambiguous bool, err error) {
	var probeErr error
	addCandidate := func(rawPath, source string, seen map[string]bool) {
		if probeErr != nil {
			return
		}
		rawPath = strings.TrimSpace(rawPath)
		if rawPath == "" {
			return
		}
		abs, absErr := filepath.Abs(rawPath)
		if absErr != nil {
			return
		}
		st, statErr := os.Stat(abs)
		if statErr != nil {
			if !errors.Is(statErr, os.ErrNotExist) && os.IsPermission(statErr) {
				probeErr = fmt.Errorf("profile: permission denied inspecting Orca root %q: %w", abs, statErr)
			}
			return
		}
		if !st.IsDir() {
			return
		}
		realPath, realErr := filepath.EvalSymlinks(abs)
		if realErr != nil {
			realPath = abs
		}
		// Check whether two paths actually refer to the same directory on case-insensitive APFS/NTFS.
		for existing := range seen {
			if existing == realPath {
				return
			}
			if stExisting, e1 := os.Stat(existing); e1 == nil && os.SameFile(stExisting, st) {
				return
			}
		}
		if _, rdErr := os.ReadDir(realPath); rdErr != nil && os.IsPermission(rdErr) {
			probeErr = fmt.Errorf("profile: permission denied reading Orca root %q: %w", realPath, rdErr)
			return
		}
		hasIdx := fileExistsRegular(filepath.Join(realPath, profileIndexName)) || fileExistsRegular(filepath.Join(realPath, profileIndexName+".bak"))
		hasLeg := fileExistsRegular(filepath.Join(realPath, legacyStateFile))
		hasAuth, authErr := hasProfileAuthorityInRoot(realPath)
		if authErr != nil {
			probeErr = authErr
			return
		}
		if source != "explicit" && source != "env" && !hasIdx && !hasLeg && !hasAuth {
			return
		}
		if source != "explicit" && IsGorcaProfileRoot(realPath) {
			return
		}
		seen[realPath] = true
		roots = append(roots, DiscoveredRoot{
			Path:      realPath,
			Source:    source,
			HasIndex:  hasIdx,
			HasLegacy: hasLeg,
		})
	}

	seen := make(map[string]bool)
	if strings.TrimSpace(explicit) != "" {
		addCandidate(explicit, "explicit", seen)
		if len(roots) == 0 {
			return nil, false, fmt.Errorf("profile: explicit source root %q does not exist", explicit)
		}
		return roots, false, nil
	}
	if v := strings.TrimSpace(os.Getenv("ORCA_USER_DATA_PATH")); v != "" {
		addCandidate(v, "env", seen)
		if len(roots) > 0 {
			return roots, false, nil
		}
	}
	if v := strings.TrimSpace(os.Getenv("ORCA_USER_DATA")); v != "" {
		addCandidate(v, "env", seen)
		if len(roots) > 0 {
			return roots, false, nil
		}
	}

	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			addCandidate(filepath.Join(appData, "orca"), "desktop-default", seen)
			addCandidate(filepath.Join(appData, "Orca"), "desktop-default", seen)
		}
	case "darwin":
		if home != "" {
			base := filepath.Join(home, "Library", "Application Support")
			addCandidate(filepath.Join(base, "orca"), "desktop-default", seen)
			addCandidate(filepath.Join(base, "Orca"), "desktop-default", seen)
		}
	default:
		if cfg, cfgErr := os.UserConfigDir(); cfgErr == nil && cfg != "" {
			addCandidate(filepath.Join(cfg, "orca"), "desktop-default", seen)
			addCandidate(filepath.Join(cfg, "Orca"), "desktop-default", seen)
		}
	}
	if home != "" {
		addCandidate(filepath.Join(home, ".orca"), "standalone-orcad", seen)
	}

	if probeErr != nil {
		return nil, false, probeErr
	}
	if len(roots) > 1 {
		return roots, true, nil
	}
	return roots, false, nil
}

func hasProfileAuthorityInRoot(root string) (bool, error) {
	profRoot := filepath.Join(root, "profiles")
	entries, err := os.ReadDir(profRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if os.IsPermission(err) {
			return false, fmt.Errorf("profile: permission denied reading profiles in %q: %w", root, err)
		}
		return false, nil
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		pDir := filepath.Join(profRoot, e.Name())
		if fileExistsRegular(filepath.Join(pDir, profileDatabase)) ||
			fileExistsRegular(filepath.Join(pDir, profileDatabase+".authority")) ||
			fileExistsRegular(filepath.Join(pDir, legacyStateFile)) {
			return true, nil
		}
	}
	return false, nil
}

// PreviewSourceRoot inspects sourceRoot read-only and builds a complete MigrationPreview without secret values.
func PreviewSourceRoot(ctx context.Context, sourceRoot string) (*MigrationPreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(sourceRoot)
	if err != nil {
		return nil, err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return nil, err
	}

	preview := &MigrationPreview{
		SourceRoot:   realRoot,
		LiveBlockers: orcad.InspectLiveProfileBlockers(realRoot),
		Credentials: CredentialSummary{
			HasOutgoingEnvironments: fileExistsRegular(filepath.Join(realRoot, "orca-environments.json")),
			HasHostIdentityKeypair:  fileExistsRegular(filepath.Join(realRoot, "orca-e2ee-keypair.json")),
			HasPairedDevices:        fileExistsRegular(filepath.Join(realRoot, "orca-devices.json")),
			HasAccountSession:       hasAnyAccountSessionFile(realRoot),
		},
	}

	if moveEntries, mErr := os.ReadDir(filepath.Join(realRoot, "profile-move-intents")); mErr == nil {
		for _, e := range moveEntries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				preview.PendingMoveIntents++
			}
		}
	}

	idx, active, idxErr := readActiveProfile(realRoot)
	if idxErr != nil {
		isLegacy, legErr := legacyOnly(realRoot)
		if legErr != nil {
			return nil, legErr
		}
		if !isLegacy {
			return nil, idxErr
		}
		preview.ActiveProfileID = defaultProfileID
		ws, wsErr := readLegacyWorkspace(ctx, realRoot, realRoot, profileSummary{
			ID: defaultProfileID, Name: "Personal", Kind: "local",
		}, true)
		pp := ProfilePreview{
			ID:            defaultProfileID,
			Name:          "Personal",
			Kind:          "local",
			Active:        true,
			AuthorityKind: "legacy-json",
		}
		if wsErr != nil {
			pp.AuthorityKind = "invalid"
			pp.Error = wsErr.Error()
		} else {
			populatePreviewCounts(&pp, ws)
		}
		preview.Profiles = []ProfilePreview{pp}
		return preview, nil
	}

	preview.ActiveProfileID = active.ID
	preview.Profiles = make([]ProfilePreview, 0, len(idx.Profiles))
	for _, summary := range idx.Profiles {
		pp := ProfilePreview{
			ID:     summary.ID,
			Name:   summary.Name,
			Kind:   summary.Kind,
			Active: summary.ID == active.ID,
		}
		ws, authKind, readErr := readSingleIndexedProfile(ctx, realRoot, summary)
		pp.AuthorityKind = authKind
		if readErr != nil {
			pp.AuthorityKind = "invalid"
			pp.Error = readErr.Error()
		} else {
			populatePreviewCounts(&pp, ws)
		}
		preview.Profiles = append(preview.Profiles, pp)
	}
	return preview, nil
}

func readSingleIndexedProfile(ctx context.Context, root string, summary profileSummary) (Workspace, string, error) {
	profDir := filepath.Join(root, "profiles", summary.ID)
	dbPath := filepath.Join(profDir, profileDatabase)
	info, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		if authErr := legacyAuthorityClear(profDir); authErr != nil {
			return Workspace{}, "invalid", authErr
		}
		hasProfLegacy := fileExistsRegular(filepath.Join(profDir, legacyStateFile))
		hasRootLegacy := summary.ID == defaultProfileID && fileExistsRegular(filepath.Join(root, legacyStateFile))
		if !hasProfLegacy && !hasRootLegacy {
			return Workspace{
				ProfileID:   summary.ID,
				ProfileName: summary.Name,
				ProfileKind: summary.Kind,
			}, "empty-unopened", nil
		}
		ws, legErr := readLegacyWorkspace(ctx, root, profDir, summary, false)
		return ws, "legacy-json", legErr
	}
	if err != nil {
		return Workspace{}, "invalid", fmt.Errorf("profile: authoritative database unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Workspace{}, "invalid", errors.New("profile: authoritative database is not a regular file")
	}
	ws, dbErr := readSQLiteProfileWorkspace(ctx, dbPath, profDir, summary)
	return ws, "sqlite-v3", dbErr
}

func hasAnyAccountSessionFile(root string) bool {
	if fileExistsRegular(filepath.Join(root, "account-session.json.enc")) {
		return true
	}
	entries, err := os.ReadDir(filepath.Join(root, "profiles"))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && fileExistsRegular(filepath.Join(root, "profiles", e.Name(), "account-session.json.enc")) {
			return true
		}
	}
	return false
}

func populatePreviewCounts(pp *ProfilePreview, ws Workspace) {
	pp.Revision = ws.Revision
	pp.RepoCount = len(ws.Repos)
	pp.FolderCount = len(ws.FolderWorkspaces)
	pp.WorktreeCount = len(ws.WorktreeMeta)
	if pp.WorktreeCount < len(ws.Repos) {
		pp.WorktreeCount = len(ws.Repos)
	}
	for _, tabs := range ws.WorkspaceSession.BrowserTabsByWorktree {
		pp.BrowserTabCount += len(tabs)
	}
}

func fileExistsRegular(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}
