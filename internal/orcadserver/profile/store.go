package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// ProfileListItem is the public RPC summary of one profile stored in candidate root.
type ProfileListItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Active       bool   `json:"active"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
	LastOpenedAt int64  `json:"lastOpenedAt"`
}

// Store manages the candidate Gorca profile root (`orca-profile-index.json` + `profiles/<id>/profile-state.db`)
// without ever reading or writing source Orca after one-time migration commit.
type Store struct {
	root    string
	managed bool

	mu             sync.RWMutex
	index          profileIndex
	active         profileSummary
	ws             Workspace
	writerDB       *sql.DB
	readerDB       *sql.DB
	readDomainStmt *sql.Stmt
}

// OpenManagedStore opens a committed candidate profile root with persistent DSN-configured
// WAL SQLite writer/reader pools. Callers must call Close() on shutdown, profile import, or rollback.
func OpenManagedStore(ctx context.Context, candidateRoot string) (*Store, error) {
	s, err := OpenCandidateStore(ctx, candidateRoot)
	if err != nil {
		return nil, err
	}
	s.managed = true
	if err := s.openManagedHandlesLocked(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	s.mirrorPairedPortForwardsLocked(ctx)
	return s, nil
}

// Close deterministically closes persistent SQLite reader/writer handles and prepared statements.
func (s *Store) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeManagedHandlesLocked()
}

func (s *Store) closeManagedHandlesLocked() error {
	var errs []error
	if s.readDomainStmt != nil {
		if err := s.readDomainStmt.Close(); err != nil {
			errs = append(errs, err)
		}
		s.readDomainStmt = nil
	}
	if s.readerDB != nil {
		if err := s.readerDB.Close(); err != nil {
			errs = append(errs, err)
		}
		s.readerDB = nil
	}
	if s.writerDB != nil {
		if err := s.writerDB.Close(); err != nil {
			errs = append(errs, err)
		}
		s.writerDB = nil
	}
	return errors.Join(errs...)
}

func (s *Store) openManagedHandlesLocked(ctx context.Context) error {
	_ = s.closeManagedHandlesLocked()
	dbPath := filepath.Join(s.root, "profiles", s.active.ID, profileDatabase)
	wdb, err := sql.Open("sqlite", sqliteWriterURI(dbPath))
	if err != nil {
		return fmt.Errorf("profile: open persistent writer db: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)
	if err := wdb.PingContext(ctx); err != nil {
		_ = wdb.Close()
		return fmt.Errorf("profile: ping persistent writer db: %w", err)
	}
	rdb, err := sql.Open("sqlite", sqliteReaderPoolURI(dbPath))
	if err != nil {
		_ = wdb.Close()
		return fmt.Errorf("profile: open persistent reader db: %w", err)
	}
	rdb.SetMaxOpenConns(4)
	rdb.SetMaxIdleConns(4)
	stmt, err := rdb.PrepareContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = ?`)
	if err != nil {
		_ = rdb.Close()
		_ = wdb.Close()
		return fmt.Errorf("profile: prepare domain read stmt: %w", err)
	}
	s.writerDB = wdb
	s.readerDB = rdb
	s.readDomainStmt = stmt
	return nil
}

func (s *Store) mirrorPairedPortForwardsLocked(ctx context.Context) {
	if s.readDomainStmt == nil {
		return
	}
	var payload string
	if err := s.readDomainStmt.QueryRowContext(ctx, "pairedPortForwards").Scan(&payload); err == nil {
		_ = orcad.WriteMirroredPairedPortForwards(s.root, json.RawMessage(payload))
	} else if errors.Is(err, sql.ErrNoRows) {
		_ = orcad.WriteMirroredPairedPortForwards(s.root, nil)
	}
}

// OpenCandidateStore opens a previously committed candidate Gorca profile root and verifies
// SQLite schema & workspace integrity across every committed profile.
func OpenCandidateStore(ctx context.Context, candidateRoot string) (*Store, error) {
	absRoot, err := filepath.Abs(candidateRoot)
	if err != nil {
		return nil, err
	}
	if _, err := ReadMigrationCommit(absRoot); err != nil {
		return nil, err
	}
	idx, active, err := readActiveProfile(absRoot)
	if err != nil {
		return nil, err
	}
	var activeWS Workspace
	for _, p := range idx.Profiles {
		profDir := filepath.Join(absRoot, "profiles", p.ID)
		dbPath := filepath.Join(profDir, profileDatabase)
		ws, pErr := readSQLiteProfileWorkspace(ctx, dbPath, profDir, p)
		if pErr != nil {
			return nil, fmt.Errorf("profile: verify committed profile %s: %w", p.ID, pErr)
		}
		if p.ID == active.ID {
			activeWS = ws
		}
	}
	return &Store{
		root:   absRoot,
		index:  idx,
		active: active,
		ws:     activeWS,
	}, nil
}

func (s *Store) Root() string { return s.root }

func (s *Store) Workspace() Workspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ws
}

func (s *Store) ActiveProfileID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.active.ID
}

func (s *Store) ListProfiles() []ProfileListItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ProfileListItem, 0, len(s.index.Profiles))
	for _, p := range s.index.Profiles {
		out = append(out, ProfileListItem{
			ID:           p.ID,
			Name:         p.Name,
			Kind:         p.Kind,
			Active:       p.ID == s.active.ID,
			CreatedAt:    p.CreatedAt,
			UpdatedAt:    p.UpdatedAt,
			LastOpenedAt: p.LastOpenedAt,
		})
	}
	return out
}

// SetActiveProfile switches the active profile in `orca-profile-index.json`, validates and loads
// the target profile's SQLite database, and updates `gorca-migration-commit.json` activeProfileId.
func (s *Store) SetActiveProfile(ctx context.Context, profileID string) (Workspace, error) {
	if !profileIDPattern.MatchString(profileID) {
		return Workspace{}, errors.New("profile: invalid profile ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var target *profileSummary
	nextIdx := s.index
	nextIdx.Profiles = append([]profileSummary(nil), s.index.Profiles...)
	nowMS := time.Now().UnixMilli()
	for i := range nextIdx.Profiles {
		if nextIdx.Profiles[i].ID == profileID {
			nextIdx.Profiles[i].LastOpenedAt = nowMS
			nextIdx.Profiles[i].UpdatedAt = nowMS
			cp := nextIdx.Profiles[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return Workspace{}, fmt.Errorf("profile: profile %q not found", profileID)
	}
	profDir := filepath.Join(s.root, "profiles", target.ID)
	dbPath := filepath.Join(profDir, profileDatabase)
	ws, err := readSQLiteProfileWorkspace(ctx, dbPath, profDir, *target)
	if err != nil {
		return Workspace{}, err
	}

	nextIdx.ActiveProfileID = target.ID
	idxBytes, err := json.MarshalIndent(nextIdx, "", "  ")
	if err != nil {
		return Workspace{}, err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(s.root, profileIndexName), idxBytes); err != nil {
		return Workspace{}, err
	}
	_ = orcad.WritePrivateFileAtomic(filepath.Join(s.root, profileIndexName+".bak"), idxBytes)

	if commit, cErr := ReadMigrationCommit(s.root); cErr == nil {
		commit.ActiveProfileID = target.ID
		if cBytes, mErr := json.MarshalIndent(commit, "", "  "); mErr == nil {
			_ = orcad.WritePrivateFileAtomic(filepath.Join(s.root, CommitMarkerFile), cBytes)
		}
	}

	s.index = nextIdx
	s.active = *target
	s.ws = ws
	if s.managed {
		if err := s.openManagedHandlesLocked(ctx); err != nil {
			return Workspace{}, err
		}
		s.mirrorPairedPortForwardsLocked(ctx)
	}
	RecordPostCutoverMutation(s.root, "workspace_mutated")
	return ws, nil
}

// ReadRawDomain reads the unprojected JSON document for `domain` from the active candidate SQLite DB.
func (s *Store) ReadRawDomain(ctx context.Context, domain string) (json.RawMessage, error) {
	s.mu.RLock()
	if s.managed && s.readDomainStmt != nil {
		var payload string
		err := s.readDomainStmt.QueryRowContext(ctx, domain).Scan(&payload)
		s.mu.RUnlock()
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil
			}
			return nil, err
		}
		return json.RawMessage(payload), nil
	}
	activeID := s.active.ID
	s.mu.RUnlock()

	dbPath := filepath.Join(s.root, "profiles", activeID, profileDatabase)
	db, err := sql.Open("sqlite", sqliteReaderPoolURI(dbPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var payload string
	if err := db.QueryRowContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = ?`, domain).Scan(&payload); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return json.RawMessage(payload), nil
}

// ErrProfileChanged indicates that the active profile switched before a profile-fenced mutation could run.
var ErrProfileChanged = errors.New("profile: active profile changed before mutation")

// MutateDomains executes an atomic read-modify-write SQLite transaction on `domains` inside the active
// candidate profile database, preserving 100% of untouched desktop-only domains and fields.
func (s *Store) MutateDomains(ctx context.Context, domains []string, fn func(current map[string]json.RawMessage) (map[string]json.RawMessage, error)) (Workspace, error) {
	return s.MutateDomainsForProfile(ctx, "", domains, fn)
}

// MutateDomainsForProfile executes an atomic read-modify-write SQLite transaction fenced to `expectedProfileID`
// (when non-empty), ensuring background workers from a previous profile never write into a newly activated profile.
func (s *Store) MutateDomainsForProfile(ctx context.Context, expectedProfileID string, domains []string, fn func(current map[string]json.RawMessage) (map[string]json.RawMessage, error)) (Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if expectedProfileID != "" && s.active.ID != expectedProfileID {
		return Workspace{}, ErrProfileChanged
	}

	var (
		db      *sql.DB
		closeDB bool
		err     error
	)
	if s.managed && s.writerDB != nil {
		db = s.writerDB
	} else {
		dbPath := filepath.Join(s.root, "profiles", s.active.ID, profileDatabase)
		db, err = sql.Open("sqlite", sqliteWriterURI(dbPath))
		if err != nil {
			return Workspace{}, err
		}
		db.SetMaxOpenConns(1)
		closeDB = true
	}
	if closeDB {
		defer db.Close()
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Workspace{}, err
	}
	defer tx.Rollback()

	var revStr string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&revStr); err != nil {
		return Workspace{}, err
	}
	curRev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || curRev < 0 {
		return Workspace{}, errors.New("profile: invalid stored revision")
	}

	current := make(map[string]json.RawMessage, len(domains))
	for _, d := range domains {
		var p string
		if qErr := tx.QueryRowContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = ?`, d).Scan(&p); qErr == nil {
			current[d] = json.RawMessage(p)
		}
	}

	updates, err := fn(current)
	if err != nil {
		return Workspace{}, err
	}
	if len(updates) == 0 {
		_ = tx.Rollback()
		return s.ws, nil
	}

	nextRev := curRev + 1
	nowMS := time.Now().UnixMilli()

	// Project mutated domains onto an updated Workspace BEFORE committing so malformed updates roll back cleanly
	// without re-reading untouched domains or running PRAGMA quick_check.
	nextDocs := make(map[string]documentRow, len(s.ws.Payloads)+len(optionalReadDomains)+len(updates))
	for d, raw := range s.ws.Payloads {
		nextDocs[d] = documentRow{domain: d, payload: raw}
	}
	if len(s.ws.WorktreeMetaByIdentity) > 0 {
		rows := make(map[string]json.RawMessage, len(s.ws.WorktreeMetaByIdentity))
		for id, meta := range s.ws.WorktreeMetaByIdentity {
			rows[id] = meta.Payload
		}
		if b, mErr := json.Marshal(rows); mErr == nil {
			nextDocs["worktreeMetaByIdentity"] = documentRow{domain: "worktreeMetaByIdentity", payload: b}
		}
	}
	if len(s.ws.WorktreeIdentityAliases) > 0 {
		if b, mErr := json.Marshal(s.ws.WorktreeIdentityAliases); mErr == nil {
			nextDocs["worktreeIdentityAliases"] = documentRow{domain: "worktreeIdentityAliases", payload: b}
		}
	}
	if len(s.ws.WorktreeLineageByID) > 0 {
		if b, mErr := json.Marshal(s.ws.WorktreeLineageByID); mErr == nil {
			nextDocs["worktreeLineageById"] = documentRow{domain: "worktreeLineageById", payload: b}
		}
	}
	if len(s.ws.PublicSettings) > 0 {
		if b, mErr := json.Marshal(s.ws.PublicSettings); mErr == nil {
			nextDocs["settings"] = documentRow{domain: "settings", payload: b}
		}
	}
	for d, payload := range updates {
		if !json.Valid(payload) {
			return Workspace{}, fmt.Errorf("profile: invalid JSON update for domain %s", d)
		}
		nextDocs[d] = documentRow{domain: d, payload: append([]byte(nil), payload...)}
	}
	nextWS, err := workspaceFromDocuments(s.active, nextRev, nextDocs)
	if err != nil {
		return Workspace{}, err
	}

	for d, payload := range updates {
		hash := digest(payload)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash)
VALUES(?,?,1,?,?,?)
ON CONFLICT(domain) DO UPDATE SET payload=excluded.payload,revision=excluded.revision,updated_at=excluded.updated_at,content_hash=excluded.content_hash`,
			d, string(payload), nextRev, nowMS, hash); err != nil {
			return Workspace{}, err
		}
		if err := clearSplitDomainPartsTx(ctx, tx, d); err != nil {
			return Workspace{}, err
		}
		if d == "automationRuns" {
			if _, err := tx.ExecContext(ctx, `
INSERT INTO profile_state_automation_runs_meta(domain,presence,domain_version,revision,updated_at,content_hash)
VALUES('automationRuns','document',1,?,?,?)
ON CONFLICT(domain) DO UPDATE SET presence='document',domain_version=excluded.domain_version,revision=excluded.revision,updated_at=excluded.updated_at,content_hash=excluded.content_hash`,
				nextRev, nowMS, hash); err != nil {
				return Workspace{}, err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile_state_meta SET value = ? WHERE key = 'revision'`, strconv.FormatInt(nextRev, 10)); err != nil {
		return Workspace{}, err
	}
	if err := tx.Commit(); err != nil {
		return Workspace{}, err
	}

	s.ws = nextWS
	if pfRaw, ok := updates["pairedPortForwards"]; ok {
		_ = orcad.WriteMirroredPairedPortForwards(s.root, pfRaw)
	}
	RecordPostCutoverMutation(s.root, "workspace_mutated")
	return nextWS, nil
}
