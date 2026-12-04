package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	legacyStateFile       = "orca-data.json"
	maxLegacyProfileBytes = 64 << 20
	defaultProfileID      = "local-default"
)

func legacyOnly(root string) (bool, error) {
	for _, name := range []string{profileIndexName, profileIndexName + ".bak", "profiles", "profile-move-intents"} {
		if _, err := os.Lstat(filepath.Join(root, name)); err == nil {
			return false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return true, nil
}

// Any surviving SQLite family file, marker, backup or named export retains
// authority. Permission errors are not the same thing as an absent database.
func legacyAuthorityClear(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("profile: database authority unresolved: %w", err)
	}
	for _, e := range entries {
		n := e.Name()
		if n == profileDatabase || strings.HasPrefix(n, profileDatabase+"-") || strings.HasPrefix(n, profileDatabase+".") ||
			(strings.HasPrefix(n, "profile-state-backup-") && strings.HasSuffix(n, ".db")) ||
			strings.HasPrefix(n, legacyStateFile+".sqlite-export.") {
			return errors.New("profile: SQLite authority remains; refusing to import legacy JSON")
		}
	}
	// If orca-data.json is missing while rolling .bak.0..4 backups exist, fail closed rather than treating as absent.
	if _, statErr := os.Lstat(filepath.Join(dir, legacyStateFile)); errors.Is(statErr, os.ErrNotExist) {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), legacyStateFile+".bak.") {
				return errors.New("profile: legacy state missing while state backup exists")
			}
		}
	}
	return nil
}

func readLegacyWorkspace(ctx context.Context, root, activeDir string, active profileSummary, withoutIndex bool) (Workspace, error) {
	if err := legacyAuthorityClear(activeDir); err != nil {
		return Workspace{}, err
	}
	source := filepath.Join(activeDir, legacyStateFile)
	if active.ID == defaultProfileID && activeDir != root {
		if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
			if err := legacyAuthorityClear(root); err != nil {
				return Workspace{}, err
			}
			source = filepath.Join(root, legacyStateFile)
		}
	}
	before, err := os.Lstat(source)
	if err != nil {
		return Workspace{}, fmt.Errorf("profile: legacy state unavailable: %w", err)
	}
	if !before.Mode().IsRegular() || before.Size() > maxLegacyProfileBytes {
		return Workspace{}, errors.New("profile: invalid or oversized legacy state")
	}
	f, err := os.Open(source)
	if err != nil {
		return Workspace{}, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return Workspace{}, errors.New("profile: legacy state changed while opening")
	}
	blob, err := io.ReadAll(io.LimitReader(f, maxLegacyProfileBytes+1))
	if err != nil {
		return Workspace{}, err
	}
	if err := ctx.Err(); err != nil {
		return Workspace{}, err
	}
	after, err := os.Lstat(source)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || int64(len(blob)) != before.Size() {
		return Workspace{}, errors.New("profile: legacy state changed while reading")
	}
	if err := legacyAuthorityClear(activeDir); err != nil {
		return Workspace{}, err
	}
	if activeDir != root && filepath.Dir(source) == root {
		if err := legacyAuthorityClear(root); err != nil {
			return Workspace{}, err
		}
		if _, err := os.Lstat(filepath.Join(activeDir, legacyStateFile)); !errors.Is(err, os.ErrNotExist) {
			return Workspace{}, errors.New("profile: indexed state changed during legacy import")
		}
	}
	if withoutIndex {
		stillLegacy, err := legacyOnly(root)
		if err != nil || !stillLegacy {
			return Workspace{}, errors.New("profile: profile index appeared during legacy import")
		}
	} else if _, latest, err := readActiveProfile(root); err != nil || latest.ID != active.ID {
		return Workspace{}, errors.New("profile: active profile changed during legacy import")
	}
	var legacy struct {
		Version         int             `json:"schemaVersion"`
		Repos           json.RawMessage `json:"repos"`
		Projects        json.RawMessage `json:"projects"`
		Setups          json.RawMessage `json:"projectHostSetups"`
		Groups          json.RawMessage `json:"projectGroups"`
		Folders         json.RawMessage `json:"folderWorkspaces"`
		Meta            json.RawMessage `json:"worktreeMeta"`
		MetaByIdentity  json.RawMessage `json:"worktreeMetaByIdentity"`
		IdentityAliases json.RawMessage `json:"worktreeIdentityAliases"`
		LineageByID     json.RawMessage `json:"worktreeLineageById"`
		Session         json.RawMessage `json:"workspaceSession"`
		HostSessions    json.RawMessage `json:"workspaceSessionsByHostId"`
		RemoteLayouts   json.RawMessage `json:"remoteLayoutSnapshots"`
		Settings        json.RawMessage `json:"settings"`
	}
	if json.Unmarshal(blob, &legacy) != nil || legacy.Version != 1 || legacy.Repos == nil {
		return Workspace{}, errors.New("profile: unsupported or invalid legacy state")
	}
	fields := map[string]json.RawMessage{
		"repos": legacy.Repos, "projects": legacy.Projects, "projectHostSetups": legacy.Setups,
		"projectGroups": legacy.Groups, "folderWorkspaces": legacy.Folders, "worktreeMeta": legacy.Meta,
		"worktreeMetaByIdentity": legacy.MetaByIdentity, "worktreeIdentityAliases": legacy.IdentityAliases,
		"worktreeLineageById": legacy.LineageByID,
		"workspaceSession":    legacy.Session, "workspaceSessionsByHostId": legacy.HostSessions,
		"remoteLayoutSnapshots": legacy.RemoteLayouts, "settings": legacy.Settings,
	}
	docs := make(map[string]documentRow, len(fields))
	for domain, payload := range fields {
		if len(payload) > 0 {
			docs[domain] = documentRow{payload: payload}
		}
	}
	return workspaceFromDocuments(active, 0, docs)
}

func workspaceFromDocuments(active profileSummary, revision int64, documents map[string]documentRow) (Workspace, error) {
	out := Workspace{
		ProfileID: active.ID, ProfileName: active.Name, ProfileKind: active.Kind, Revision: revision,
		WorktreeMeta:              make(map[string]WorktreeMeta),
		WorktreeMetaByIdentity:    make(map[string]WorktreeMeta),
		WorktreeIdentityAliases:   make(map[string][]string),
		WorktreeLineageByID:       make(map[string]WorktreeLineage),
		WorkspaceSessionsByHostID: make(map[string]WorkspaceSession),
		RemoteLayoutSnapshots:     make(map[string]json.RawMessage),
		Payloads:                  make(map[string]json.RawMessage),
	}
	if err := decodeWorkspace(&out, documents); err != nil {
		return Workspace{}, err
	}
	return out, nil
}
