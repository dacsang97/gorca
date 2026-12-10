package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// ErrNoOrcaAutomationSource reports that no readable Orca profile exists on this machine.
var ErrNoOrcaAutomationSource = errors.New("profile: no Orca data found on this computer")

// OrcaAutomationSource is a read-only snapshot of the active Orca profile's automations plus the
// local projects they reference, so callers can remap Orca project IDs onto this profile by path.
type OrcaAutomationSource struct {
	SourceRoot       string
	ProfileID        string
	Repos            []Repo
	FolderWorkspaces []FolderWorkspace
	Automations      json.RawMessage
}

// ReadOrcaAutomationSource reads the active profile of the first discoverable Orca root without
// writing to it. excludeRoot (this GOrca profile root) is never used as a source.
func ReadOrcaAutomationSource(ctx context.Context, excludeRoot string) (*OrcaAutomationSource, error) {
	roots, _, err := DiscoverOrcaRoots("")
	if err != nil {
		return nil, err
	}
	excluded := cleanRealPath(excludeRoot)
	var lastErr error
	for _, r := range roots {
		if excluded != "" && cleanRealPath(r.Path) == excluded {
			continue
		}
		src, readErr := readOrcaAutomationSourceAt(ctx, r.Path)
		if readErr == nil {
			return src, nil
		}
		lastErr = readErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrNoOrcaAutomationSource
}

func readOrcaAutomationSourceAt(ctx context.Context, root string) (*OrcaAutomationSource, error) {
	_, active, err := readActiveProfile(root)
	if err != nil {
		return nil, err
	}
	profDir := filepath.Join(root, "profiles", active.ID)
	dbPath := filepath.Join(profDir, profileDatabase)
	info, err := os.Lstat(dbPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("profile: Orca profile %q has no SQLite state; open it in Orca once and retry", active.Name)
		}
		return nil, fmt.Errorf("profile: Orca profile database unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("profile: Orca profile database is not a regular file")
	}
	ws, err := readSQLiteProfileWorkspace(ctx, dbPath, profDir, active)
	if err != nil {
		return nil, err
	}
	raw, err := readRawDocumentReadOnly(ctx, dbPath, "automations")
	if err != nil {
		return nil, err
	}
	return &OrcaAutomationSource{
		SourceRoot:       root,
		ProfileID:        active.ID,
		Repos:            ws.Repos,
		FolderWorkspaces: ws.FolderWorkspaces,
		Automations:      raw,
	}, nil
}

func readRawDocumentReadOnly(ctx context.Context, dbPath, domain string) (json.RawMessage, error) {
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return nil, fmt.Errorf("profile: open Orca database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return nil, fmt.Errorf("profile: configure read timeout: %w", err)
	}
	var payload string
	err = db.QueryRowContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = ?`, domain).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("profile: read Orca %s: %w", domain, err)
	}
	return json.RawMessage(payload), nil
}

func cleanRealPath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	if real, rErr := filepath.EvalSymlinks(abs); rErr == nil {
		return real
	}
	return abs
}
