package profile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	profileIndexName   = "orca-profile-index.json"
	profileDatabase    = "profile-state.db"
	profileSchema      = 3
	profileBusyTimeout = 5000
)

var profileIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// Workspace is an isolated in-memory projection of the installed Orca profile's
// authoritative SQLite snapshot. Payloads contain projected workspace fields only.
type Workspace struct {
	ProfileID                 string
	ProfileName               string
	ProfileKind               string
	Revision                  int64
	Repos                     []Repo
	Projects                  []Project
	ProjectHostSetups         []ProjectHostSetup
	ProjectGroups             []ProjectGroup
	FolderWorkspaces          []FolderWorkspace
	WorktreeMeta              map[string]WorktreeMeta
	WorktreeMetaByIdentity    map[string]WorktreeMeta
	WorktreeIdentityAliases   map[string][]string
	WorktreeLineageByID       map[string]WorktreeLineage
	WorkspaceSession          WorkspaceSession
	WorkspaceSessionsByHostID map[string]WorkspaceSession
	RemoteLayoutSnapshots     map[string]json.RawMessage
	PublicSettings            map[string]json.RawMessage
	Payloads                  map[string]json.RawMessage
}

type WorktreeLineage struct {
	ParentWorktreeID *string         `json:"parentWorktreeId,omitempty"`
	CrossStoreParent json.RawMessage `json:"crossStoreParent,omitempty"`
	RepoID           string          `json:"repoId,omitempty"`
}

type Repo struct {
	ID, Path, DisplayName, BadgeColor string
	AddedAt                           int64
	Kind                              string
	ConnectionID, ExecutionHostID     *string
	WorktreeBasePath, ProjectGroupID  *string
	ProjectGroupOrder, HiddenAt       *int64
	Payload                           json.RawMessage
}

type Project struct {
	ID, DisplayName, BadgeColor string
	Kind                        string
	SourceRepoIDs               []string
	CreatedAt, UpdatedAt        int64
	Payload                     json.RawMessage
}

type ProjectHostSetup struct {
	ID, ProjectID, HostID, RepoID, Path, DisplayName string
	Kind, SetupState, SetupMethod                    string
	ConnectionID, ExecutionHostID, WorktreeBasePath  *string
	CreatedAt, UpdatedAt                             int64
	Payload                                          json.RawMessage
}
type ProjectGroup struct {
	ID, Name, CreatedFrom, Color   string
	ParentPath, ConnectionID       *string
	ExecutionHostID, ParentGroupID *string
	TabOrder                       int64
	RootProjectOrder               *int64
	IsCollapsed                    bool
	CreatedAt, UpdatedAt           int64
	Payload                        json.RawMessage
}

type FolderWorkspace struct {
	WorkspaceStatus                      string
	ID, ProjectGroupID, Name, FolderPath string
	ConnectionID, ExecutionHostID        *string
	Comment                              string
	IsArchived, IsUnread, IsPinned       bool
	SortOrder                            int64
	ManualOrder                          *int64
	LastActivityAt, CreatedAt, UpdatedAt int64
	Payload                              json.RawMessage
}

type AutomationProvenance struct {
	Kind                       string `json:"kind"`
	AutomationID               string `json:"automationId"`
	AutomationNameSnapshot     string `json:"automationNameSnapshot,omitempty"`
	AutomationRunID            string `json:"automationRunId,omitempty"`
	AutomationRunTitleSnapshot string `json:"automationRunTitleSnapshot,omitempty"`
	CreatedAt                  int64  `json:"createdAt,omitempty"`
	CreatedBaseOID             string `json:"createdBaseOid,omitempty"`
	ExecutionTargetType        string `json:"executionTargetType,omitempty"`
	ExecutionTargetID          string `json:"executionTargetId,omitempty"`
	ProjectID                  string `json:"projectId,omitempty"`
	RepoID                     string `json:"repoId,omitempty"`
	HostID                     string `json:"hostId,omitempty"`
}

type WorktreeMeta struct {
	InstanceID, ProjectID, HostID, ProjectHostSetupID *string
	DisplayName                                       string
	DisplayNameIsPinned                               *bool
	Comment                                           string
	IsArchived, IsUnread, IsPinned                    bool
	SortOrder                                         int64
	ManualOrder, LastActivityAt, CreatedAt            *int64
	OrcaCreatedAt                                     *int64
	OrcaCreationSource, WorkspaceStatus               *string
	PriorWorktreeIDs                                  []string
	AutomationProvenance                              *AutomationProvenance
	Payload                                           json.RawMessage
}

type WorkspaceSession struct {
	ActiveRepoID, ActiveWorkspaceKey, ActiveWorkspaceExecutionHostID *string
	ActiveWorktreeID, ActiveTabID                                    *string
	ActiveGroupIDByWorktree, ActiveTabIDByWorktree                   map[string]json.RawMessage
	ActiveBrowserTabIDByWorktree, ActiveTabTypeByWorktree            map[string]json.RawMessage
	SavedTerminalTabs                                                map[string][]SessionTerminalTab
	SavedUnifiedTabs                                                 map[string][]SessionUnifiedTab
	SavedTabGroups                                                   map[string][]SessionTabGroup
	SavedTabGroupLayouts                                             map[string]SessionTabGroupLayout
	SavedTerminalLayouts                                             map[string]SessionTerminalLayout
	OpenFilesByWorktree                                              map[string][]SessionOpenFile
	BrowserTabsByWorktree                                            map[string][]SessionBrowserTab
	BrowserPagesByWorkspace                                          map[string][]SessionBrowserPage
	Payload                                                          json.RawMessage
}
type documentPart struct {
	path    []string
	payload []byte
}

type profileIndex struct {
	SchemaVersion   int              `json:"schemaVersion"`
	ActiveProfileID string           `json:"activeProfileId"`
	Profiles        []profileSummary `json:"profiles"`
}

type profileSummary struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Kind         string        `json:"kind"`
	CreatedAt    int64         `json:"createdAt"`
	UpdatedAt    int64         `json:"updatedAt"`
	LastOpenedAt int64         `json:"lastOpenedAt"`
	Avatar       profileAvatar `json:"avatar"`
}

type profileAvatar struct {
	Kind     string `json:"kind"`
	Initials string `json:"initials"`
	Color    string `json:"color"`
}

type documentRow struct {
	domain      string
	payload     []byte
	version     int64
	revision    int64
	updatedAt   int64
	contentHash string
}
type columnSpec struct {
	kind       string
	notNull    bool
	primaryKey bool
}

var projectedDomains = []string{
	"repos", "projects", "projectHostSetups", "projectGroups", "folderWorkspaces",
	"worktreeMeta", "workspaceSession", "workspaceSessionsByHostId", "remoteLayoutSnapshots",
}

var optionalReadDomains = []string{
	"worktreeMetaByIdentity", "worktreeIdentityAliases", "worktreeLineageById", "settings",
}

var splitDomains = map[string]bool{
	"workspaceSession": true, "workspaceSessionsByHostId": true, "remoteLayoutSnapshots": true,
	"worktreeMeta": true, "worktreeMetaByIdentity": true, "worktreeIdentityAliases": true,
	"worktreeLineageById": true, "workspaceLineageByChildKey": true, "crossStoreLineageByChildKey": true,
}

// ReadWorkspace reads the active SQLite/WAL snapshot or an unambiguous
// legacy JSON profile without writing to the Orca source.
func ReadWorkspace(ctx context.Context, root string) (Workspace, error) {
	var out Workspace
	if err := ctx.Err(); err != nil {
		return out, err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return out, fmt.Errorf("profile: resolve root: %w", err)
	}
	_, active, err := readActiveProfile(root)
	if err != nil {
		ok, inspectErr := legacyOnly(root)
		if inspectErr != nil {
			return out, inspectErr
		}
		if ok {
			return readLegacyWorkspace(ctx, root, root, profileSummary{ID: defaultProfileID, Name: "Personal", Kind: "local"}, true)
		}
		return out, err
	}
	activeDir := filepath.Join(root, "profiles", active.ID)
	for _, dir := range []string{filepath.Dir(activeDir), activeDir} {
		info, err := os.Lstat(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		if err == nil && !info.IsDir() {
			return out, errors.New("profile: profile directory is not a regular directory")
		}
	}
	dbPath := filepath.Join(activeDir, profileDatabase)
	info, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return readLegacyWorkspace(ctx, root, activeDir, active, false)
	}
	if err != nil {
		return out, fmt.Errorf("profile: authoritative database unavailable: %w", err)
	}
	if !info.Mode().IsRegular() {
		return out, errors.New("profile: authoritative database is not a regular file")
	}

	ws, err := readSQLiteProfileWorkspace(ctx, dbPath, activeDir, active)
	if err != nil {
		return out, err
	}
	_, current, indexErr := readActiveProfile(root)
	if indexErr != nil || current.ID != active.ID {
		if indexErr != nil {
			return out, fmt.Errorf("profile: active profile changed during snapshot: %w", indexErr)
		}
		return out, errors.New("profile: active profile changed during snapshot")
	}
	return ws, nil
}

func sqliteFileURI(dbPath, rawQuery string) string {
	slash := filepath.ToSlash(dbPath)
	if strings.HasPrefix(dbPath, `\\`) || (len(dbPath) >= 2 && dbPath[1] == ':') {
		slash = strings.ReplaceAll(dbPath, `\`, `/`)
	}
	if strings.HasPrefix(slash, "//") {
		rest := strings.TrimPrefix(slash, "//")
		host, pathPart, _ := strings.Cut(rest, "/")
		u := &url.URL{Scheme: "file", Host: host, Path: "/" + pathPart, RawQuery: rawQuery}
		return u.String()
	}
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := &url.URL{Scheme: "file", Path: slash, RawQuery: rawQuery}
	return u.String()
}

func sqliteReadOnlyURI(dbPath string) string {
	return sqliteFileURI(dbPath, "mode=ro")
}

func sqliteReaderPoolURI(dbPath string) string {
	return sqliteFileURI(dbPath, "mode=ro&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-4000)")
}

func sqliteWriterURI(dbPath string) string {
	return sqliteFileURI(dbPath, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-8000)")
}

func readSQLiteProfileWorkspace(ctx context.Context, dbPath, profDir string, summary profileSummary) (Workspace, error) {
	var out Workspace
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return out, fmt.Errorf("profile: open authoritative database: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err = db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return out, fmt.Errorf("profile: configure read timeout: %w", err)
	}

	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, fmt.Errorf("profile: begin snapshot: %w", err)
	}
	defer tx.Rollback()
	if err = validateDatabase(ctx, tx, summary.ID); err != nil {
		return out, err
	}
	revision, err := readRevision(ctx, tx)
	if err != nil {
		return out, err
	}
	if err = verifyCoexistingLegacyJSONAcceptance(ctx, tx, profDir, revision); err != nil {
		return out, err
	}
	documents, err := readDocuments(ctx, tx, revision)
	if err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, fmt.Errorf("profile: finish snapshot: %w", err)
	}
	return workspaceFromDocuments(summary, revision, documents)
}

func readActiveProfile(root string) (profileIndex, profileSummary, error) {
	var zero profileIndex
	path := filepath.Join(root, profileIndexName)
	index, mainErr := decodeProfileIndex(path)
	if mainErr != nil {
		index, mainErr = decodeProfileIndex(path + ".bak")
	}
	if mainErr != nil {
		return zero, profileSummary{}, fmt.Errorf("profile: active profile authority unresolved: %w", mainErr)
	}
	for _, p := range index.Profiles {
		if p.ID == index.ActiveProfileID {
			return index, p, nil
		}
	}
	return zero, profileSummary{}, errors.New("profile: active profile is absent from index")
}

func decodeProfileIndex(path string) (profileIndex, error) {
	var index profileIndex
	data, err := os.ReadFile(path)
	if err != nil {
		return index, err
	}
	if err = json.Unmarshal(data, &index); err != nil {
		return index, err
	}
	if index.SchemaVersion != 1 || !profileIDPattern.MatchString(index.ActiveProfileID) || len(index.Profiles) == 0 {
		return index, errors.New("invalid profile index")
	}
	seen := make(map[string]bool, len(index.Profiles))
	for _, p := range index.Profiles {
		if !profileIDPattern.MatchString(p.ID) || p.Name == "" ||
			(p.Kind != "local" && p.Kind != "cloud-linked") ||
			p.CreatedAt < 0 || p.UpdatedAt < 0 || p.LastOpenedAt < 0 ||
			p.Avatar.Kind != "initials" || p.Avatar.Initials == "" || p.Avatar.Color != "neutral" ||
			seen[p.ID] {
			return index, errors.New("invalid profile index entry")
		}
		seen[p.ID] = true
	}
	return index, nil
}

func validateDatabase(ctx context.Context, tx *sql.Tx, profileID string) error {
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("profile: read schema version: %w", err)
	}
	if version != profileSchema {
		return fmt.Errorf("profile: unsupported authoritative schema %d", version)
	}
	var quick string
	if err := tx.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&quick); err != nil || quick != "ok" {
		if err == nil {
			err = fmt.Errorf("result %q", quick)
		}
		return fmt.Errorf("profile: database integrity unresolved: %w", err)
	}
	needed := map[string]bool{"profile_state_meta": false, "profile_state_documents": false, "profile_state_automation_runs_meta": false, "profile_state_automation_runs": false}
	rows, err := tx.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
	if err != nil {
		return fmt.Errorf("profile: inspect schema: %w", err)
	}
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		if _, ok := needed[name]; ok {
			needed[name] = true
		}
	}
	if err = rows.Close(); err != nil {
		return err
	}
	for name, present := range needed {
		if !present {
			return fmt.Errorf("profile: incomplete schema: missing %s", name)
		}
	}
	schemas := map[string]map[string]columnSpec{
		"profile_state_meta": {
			"key":   {kind: "TEXT", notNull: true, primaryKey: true},
			"value": {kind: "TEXT", notNull: true},
		},
		"profile_state_documents": {
			"domain":         {kind: "TEXT", notNull: true, primaryKey: true},
			"payload":        {kind: "TEXT", notNull: true},
			"domain_version": {kind: "INTEGER", notNull: true},
			"revision":       {kind: "INTEGER", notNull: true},
			"updated_at":     {kind: "INTEGER", notNull: true},
			"content_hash":   {kind: "TEXT", notNull: true},
		},
		"profile_state_automation_runs_meta": {
			"domain":         {kind: "TEXT", notNull: true, primaryKey: true},
			"presence":       {kind: "TEXT", notNull: true},
			"domain_version": {kind: "INTEGER", notNull: true},
			"revision":       {kind: "INTEGER", notNull: true},
			"updated_at":     {kind: "INTEGER", notNull: true},
			"content_hash":   {kind: "TEXT", notNull: true},
		},
		"profile_state_automation_runs": {
			"run_id":       {kind: "TEXT", notNull: true, primaryKey: true},
			"ordinal":      {kind: "INTEGER", notNull: true},
			"payload":      {kind: "TEXT", notNull: true},
			"content_hash": {kind: "TEXT", notNull: true},
			"revision":     {kind: "INTEGER", notNull: true},
			"updated_at":   {kind: "INTEGER", notNull: true},
		},
	}
	for table, expected := range schemas {
		if err = validateColumns(ctx, tx, table, expected); err != nil {
			return err
		}
	}
	var stored string
	if err = tx.QueryRowContext(ctx, "SELECT value FROM profile_state_meta WHERE key = 'profile_id'").Scan(&stored); err != nil {
		return fmt.Errorf("profile: database profile identity unresolved: %w", err)
	}
	if stored != profileID {
		return errors.New("profile: database belongs to a different profile")
	}
	return nil
}

func validateColumns(ctx context.Context, tx *sql.Tx, table string, expected map[string]columnSpec) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+table+")")
	if err != nil {
		return fmt.Errorf("profile: inspect %s columns: %w", table, err)
	}
	defer rows.Close()
	actual := make(map[string]columnSpec)
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, kind string
		var defaultValue any
		if err = rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			return err
		}
		actual[name] = columnSpec{kind: strings.ToUpper(kind), notNull: notNull == 1, primaryKey: primaryKey == 1}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for name, want := range expected {
		if got, ok := actual[name]; !ok || got != want {
			return fmt.Errorf("profile: incompatible schema column %s.%s", table, name)
		}
	}
	return nil
}

func readRevision(ctx context.Context, tx *sql.Tx) (int64, error) {
	var value string
	if err := tx.QueryRowContext(ctx, "SELECT value FROM profile_state_meta WHERE key = 'revision'").Scan(&value); err != nil {
		return 0, fmt.Errorf("profile: revision unresolved: %w", err)
	}
	revision, err := strconv.ParseInt(value, 10, 64)
	if err != nil || revision < 0 {
		return 0, errors.New("profile: invalid revision")
	}
	var partsTableCount int
	if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('profile_state_document_parts','profile_state_document_parts_meta')`).Scan(&partsTableCount); err != nil {
		return 0, fmt.Errorf("profile: inspect document parts authority: %w", err)
	}
	if partsTableCount != 0 && partsTableCount != 2 {
		return 0, errors.New("profile: incomplete document parts authority")
	}
	var ahead int
	query := `SELECT EXISTS(SELECT 1 FROM (
SELECT revision FROM profile_state_documents
UNION ALL SELECT revision FROM profile_state_automation_runs
UNION ALL SELECT revision FROM profile_state_automation_runs_meta`
	if partsTableCount == 2 {
		query += ` UNION ALL SELECT revision FROM profile_state_document_parts_meta`
	}
	query += `) WHERE revision > ?)`
	if err = tx.QueryRowContext(ctx, query, revision).Scan(&ahead); err != nil {
		return 0, fmt.Errorf("profile: revision authority unresolved: %w", err)
	}
	if ahead != 0 {
		return 0, errors.New("profile: document revision exceeds profile revision")
	}
	return revision, nil
}

func readDocuments(ctx context.Context, tx *sql.Tx, profileRevision int64) (map[string]documentRow, error) {
	queryDomains := append(append([]string(nil), projectedDomains...), optionalReadDomains...)
	wanted := make(map[string]bool, len(projectedDomains))
	for _, domain := range projectedDomains {
		wanted[domain] = true
	}
	args := make([]any, len(queryDomains))
	marks := make([]string, len(queryDomains))
	for i, domain := range queryDomains {
		args[i] = domain
		marks[i] = "?"
	}
	rows, err := tx.QueryContext(ctx, `SELECT domain,payload,domain_version,revision,updated_at,content_hash FROM profile_state_documents WHERE domain IN (`+strings.Join(marks, ",")+`) ORDER BY rowid`, args...)
	if err != nil {
		return nil, fmt.Errorf("profile: read workspace documents: %w", err)
	}
	defer rows.Close()
	out := make(map[string]documentRow, len(projectedDomains))
	for rows.Next() {
		var row documentRow
		if err = rows.Scan(&row.domain, &row.payload, &row.version, &row.revision, &row.updatedAt, &row.contentHash); err != nil {
			return nil, err
		}
		if splitDomains[row.domain] {
			if split, ok, splitErr := readSplitDocument(ctx, tx, row); splitErr != nil {
				return nil, splitErr
			} else if ok {
				row = split
			}
		}
		if row.revision < 1 || row.revision > profileRevision || row.version < 1 || row.updatedAt < 0 {
			return nil, fmt.Errorf("profile: invalid metadata for %s", row.domain)
		}
		if err = validateDocument(row); err != nil {
			return nil, err
		}
		out[row.domain] = row
		delete(wanted, row.domain)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, required := range []string{"repos", "projects", "folderWorkspaces", "worktreeMeta", "workspaceSession"} {
		if wanted[required] {
			return nil, fmt.Errorf("profile: required workspace domain missing: %s", required)
		}
	}
	return out, nil
}

func readSplitDocument(ctx context.Context, tx *sql.Tx, legacy documentRow) (documentRow, bool, error) {
	var meta documentRow
	var legacyRevision sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT domain_version,revision,updated_at,content_hash,legacy_revision FROM profile_state_document_parts_meta WHERE domain=?`, legacy.domain).Scan(&meta.version, &meta.revision, &meta.updatedAt, &meta.contentHash, &legacyRevision)
	if errors.Is(err, sql.ErrNoRows) || strings.Contains(fmt.Sprint(err), "no such table") {
		return documentRow{}, false, nil
	}
	if err != nil {
		return documentRow{}, false, fmt.Errorf("profile: read split metadata for %s: %w", legacy.domain, err)
	}
	if !legacyRevision.Valid || legacyRevision.Int64 != legacy.revision {
		return documentRow{}, false, nil
	}
	meta.domain = legacy.domain
	rows, err := tx.QueryContext(ctx, `SELECT part_key,payload,content_hash FROM profile_state_document_parts WHERE domain=? ORDER BY ordinal`, legacy.domain)
	if err != nil {
		return documentRow{}, false, fmt.Errorf("profile: read split parts for %s: %w", legacy.domain, err)
	}
	defer rows.Close()
	var parts []documentPart
	for rows.Next() {
		var key, hash string
		var payload []byte
		if err = rows.Scan(&key, &payload, &hash); err != nil {
			return documentRow{}, false, err
		}
		if digest(payload) != hash {
			return documentRow{}, false, fmt.Errorf("profile: split part hash mismatch: %s", legacy.domain)
		}
		var path []string
		if err = json.Unmarshal([]byte(key), &path); err != nil || path == nil {
			return documentRow{}, false, fmt.Errorf("profile: invalid split part key: %s", legacy.domain)
		}
		parts = append(parts, documentPart{path: path, payload: payload})
	}
	if err = rows.Err(); err != nil {
		return documentRow{}, false, err
	}
	meta.payload, err = assembleParts(parts)
	if err != nil {
		return documentRow{}, false, fmt.Errorf("profile: assemble split domain %s: %w", legacy.domain, err)
	}
	return meta, true, nil
}

func assembleParts(parts []documentPart) ([]byte, error) {
	var out strings.Builder
	open, opened, count := []string(nil), 0, 0
	var pending []byte
	for _, p := range parts {
		common := 0
		for common < opened && common < len(p.path)-1 && open[common] == p.path[common] {
			common++
		}
		if count == 0 {
			if len(p.path) == 0 {
				pending = p.payload
				count++
				continue
			}
			out.WriteByte('{')
		} else {
			if pending != nil {
				out.WriteByte('{')
				out.Write(pending)
				pending = nil
			}
			out.WriteString(strings.Repeat("}", opened-common))
			out.WriteByte(',')
		}
		for i := common; i < len(p.path)-1; i++ {
			key, _ := json.Marshal(p.path[i])
			out.Write(key)
			out.WriteString(":{")
		}
		if len(p.path) > 0 {
			key, _ := json.Marshal(p.path[len(p.path)-1])
			out.Write(key)
			out.WriteByte(':')
		}
		out.Write(p.payload)
		open = p.path
		opened = max(len(p.path)-1, 0)
		count++
	}
	if count == 0 {
		out.WriteString("{}")
	} else if pending != nil {
		out.Write(pending)
	} else {
		out.WriteString(strings.Repeat("}", opened+1))
	}
	return []byte(out.String()), nil
}

func validateDocument(row documentRow) error {
	if len(row.contentHash) != 64 || digest(row.payload) != row.contentHash {
		return fmt.Errorf("profile: document hash mismatch: %s", row.domain)
	}
	if !json.Valid(row.payload) {
		return fmt.Errorf("profile: invalid document JSON: %s", row.domain)
	}
	return nil
}

func digest(payload []byte) string { sum := sha256.Sum256(payload); return hex.EncodeToString(sum[:]) }

func decodeWorkspace(out *Workspace, docs map[string]documentRow) error {
	decode := func(domain string, target any) error {
		row, ok := docs[domain]
		if !ok {
			return nil
		}
		if err := json.Unmarshal(row.payload, target); err != nil {
			return fmt.Errorf("profile: decode %s: %w", domain, err)
		}
		return nil
	}
	var repoRows []map[string]json.RawMessage
	if err := decode("repos", &repoRows); err != nil {
		return err
	}
	for _, raw := range repoRows {
		row, err := projectRepo(raw)
		if err != nil {
			return err
		}
		out.Repos = append(out.Repos, row)
	}
	var projectRows []map[string]json.RawMessage
	if err := decode("projects", &projectRows); err != nil {
		return err
	}
	for _, raw := range projectRows {
		row, err := projectProject(raw)
		if err != nil {
			return err
		}
		out.Projects = append(out.Projects, row)
	}
	var setupRows []map[string]json.RawMessage
	if err := decode("projectHostSetups", &setupRows); err != nil {
		return err
	}
	for _, raw := range setupRows {
		row, err := projectHostSetup(raw)
		if err != nil {
			return err
		}
		out.ProjectHostSetups = append(out.ProjectHostSetups, row)
	}
	var groupRows []map[string]json.RawMessage
	if err := decode("projectGroups", &groupRows); err != nil {
		return err
	}
	for _, raw := range groupRows {
		row, err := projectGroup(raw)
		if err != nil {
			return err
		}
		out.ProjectGroups = append(out.ProjectGroups, row)
	}
	var folderRows []map[string]json.RawMessage
	if err := decode("folderWorkspaces", &folderRows); err != nil {
		return err
	}
	for _, raw := range folderRows {
		row, err := projectFolder(raw)
		if err != nil {
			return err
		}
		out.FolderWorkspaces = append(out.FolderWorkspaces, row)
	}
	var metaRows map[string]map[string]json.RawMessage
	if err := decode("worktreeMeta", &metaRows); err != nil {
		return err
	}
	for id, raw := range metaRows {
		row, err := projectWorktreeMeta(raw)
		if err != nil {
			return err
		}
		out.WorktreeMeta[id] = row
	}
	var metaByIDRows map[string]map[string]json.RawMessage
	if err := decode("worktreeMetaByIdentity", &metaByIDRows); err != nil {
		return err
	}
	for id, raw := range metaByIDRows {
		row, err := projectWorktreeMeta(raw)
		if err != nil {
			return err
		}
		out.WorktreeMetaByIdentity[id] = row
	}
	_ = decode("worktreeIdentityAliases", &out.WorktreeIdentityAliases)
	_ = decode("worktreeLineageById", &out.WorktreeLineageByID)
	var rawSettings map[string]json.RawMessage
	if decode("settings", &rawSettings) == nil && len(rawSettings) > 0 {
		out.PublicSettings = projectSafeSettings(rawSettings)
	}
	if row, ok := docs["workspaceSession"]; ok {
		session, err := projectSession(row.payload)
		if err != nil {
			return err
		}
		out.WorkspaceSession = session
	}
	var hostRows map[string]json.RawMessage
	if err := decode("workspaceSessionsByHostId", &hostRows); err != nil {
		return err
	}
	for id, raw := range hostRows {
		session, err := projectSession(raw)
		if err != nil {
			return err
		}
		out.WorkspaceSessionsByHostID[id] = session
	}
	var remoteRows map[string]map[string]json.RawMessage
	if err := decode("remoteLayoutSnapshots", &remoteRows); err != nil {
		return err
	}
	for environmentID, raw := range remoteRows {
		out.RemoteLayoutSnapshots[environmentID] = projected(raw, "workspaces")
	}
	for _, domain := range projectedDomains {
		if row, ok := docs[domain]; ok {
			projected, err := projectedDomainPayload(domain, out)
			if err != nil {
				return err
			}
			out.Payloads[domain] = projected
			_ = row
		}
	}
	return nil
}

func requiredString(raw map[string]json.RawMessage, key, domain string) (string, error) {
	var value string
	b, ok := raw[key]
	if !ok || json.Unmarshal(b, &value) != nil || value == "" {
		return "", fmt.Errorf("profile: %s.%s is invalid", domain, key)
	}
	return value, nil
}

func stringValue(raw map[string]json.RawMessage, key string) string {
	var v string
	_ = json.Unmarshal(raw[key], &v)
	return v
}

func intValue(raw map[string]json.RawMessage, key string) int64 {
	var v int64
	_ = json.Unmarshal(raw[key], &v)
	return v
}

func boolValue(raw map[string]json.RawMessage, key string) bool {
	var v bool
	_ = json.Unmarshal(raw[key], &v)
	return v
}

func stringPtr(raw map[string]json.RawMessage, key string) *string {
	var v string
	if b, ok := raw[key]; ok && string(b) != "null" && json.Unmarshal(b, &v) == nil {
		return &v
	}
	return nil
}

func intPtr(raw map[string]json.RawMessage, key string) *int64 {
	var v int64
	if b, ok := raw[key]; ok && string(b) != "null" && json.Unmarshal(b, &v) == nil {
		return &v
	}
	return nil
}

func boolPtr(raw map[string]json.RawMessage, key string) *bool {
	var v bool
	if b, ok := raw[key]; ok && string(b) != "null" && json.Unmarshal(b, &v) == nil {
		return &v
	}
	return nil
}

func stringsValue(raw map[string]json.RawMessage, key string) []string {
	var v []string
	_ = json.Unmarshal(raw[key], &v)
	return v
}

func projected(raw map[string]json.RawMessage, keys ...string) json.RawMessage {
	m := make(map[string]json.RawMessage)
	for _, k := range keys {
		if v, ok := raw[k]; ok {
			m[k] = append(json.RawMessage(nil), v...)
		}
	}
	b, _ := json.Marshal(m)
	return b
}

func projectRepo(raw map[string]json.RawMessage) (Repo, error) {
	id, e := requiredString(raw, "id", "repos")
	if e != nil {
		return Repo{}, e
	}
	path, e := requiredString(raw, "path", "repos")
	if e != nil {
		return Repo{}, e
	}
	r := Repo{ID: id, Path: path, DisplayName: stringValue(raw, "displayName"), BadgeColor: stringValue(raw, "badgeColor"), AddedAt: intValue(raw, "addedAt"), Kind: stringValue(raw, "kind"), ConnectionID: stringPtr(raw, "connectionId"), ExecutionHostID: stringPtr(raw, "executionHostId"), WorktreeBasePath: stringPtr(raw, "worktreeBasePath"), ProjectGroupID: stringPtr(raw, "projectGroupId"), ProjectGroupOrder: intPtr(raw, "projectGroupOrder"), HiddenAt: intPtr(raw, "hiddenAt")}
	r.Payload = projected(raw, "id", "path", "displayName", "badgeColor", "addedAt", "kind", "connectionId", "executionHostId", "worktreeBasePath", "projectGroupId", "projectGroupOrder", "hiddenAt", "worktreeBaseRef", "externalWorktreeVisibility", "browserProfileId")
	return r, nil
}

func projectProject(raw map[string]json.RawMessage) (Project, error) {
	id, e := requiredString(raw, "id", "projects")
	if e != nil {
		return Project{}, e
	}
	r := Project{ID: id, DisplayName: stringValue(raw, "displayName"), BadgeColor: stringValue(raw, "badgeColor"), Kind: stringValue(raw, "kind"), SourceRepoIDs: stringsValue(raw, "sourceRepoIds"), CreatedAt: intValue(raw, "createdAt"), UpdatedAt: intValue(raw, "updatedAt")}
	r.Payload = projected(raw, "id", "displayName", "badgeColor", "kind", "sourceRepoIds", "createdAt", "updatedAt")
	return r, nil
}

func projectHostSetup(raw map[string]json.RawMessage) (ProjectHostSetup, error) {
	id, e := requiredString(raw, "id", "projectHostSetups")
	if e != nil {
		return ProjectHostSetup{}, e
	}
	r := ProjectHostSetup{ID: id, ProjectID: stringValue(raw, "projectId"), HostID: stringValue(raw, "hostId"), RepoID: stringValue(raw, "repoId"), Path: stringValue(raw, "path"), DisplayName: stringValue(raw, "displayName"), Kind: stringValue(raw, "kind"), SetupState: stringValue(raw, "setupState"), SetupMethod: stringValue(raw, "setupMethod"), ConnectionID: stringPtr(raw, "connectionId"), ExecutionHostID: stringPtr(raw, "executionHostId"), WorktreeBasePath: stringPtr(raw, "worktreeBasePath"), CreatedAt: intValue(raw, "createdAt"), UpdatedAt: intValue(raw, "updatedAt")}
	r.Payload = projected(raw, "id", "projectId", "hostId", "repoId", "path", "displayName", "kind", "connectionId", "executionHostId", "worktreeBasePath", "setupState", "setupMethod", "createdAt", "updatedAt")
	return r, nil
}

func projectGroup(raw map[string]json.RawMessage) (ProjectGroup, error) {
	id, e := requiredString(raw, "id", "projectGroups")
	if e != nil {
		return ProjectGroup{}, e
	}
	r := ProjectGroup{ID: id, Name: stringValue(raw, "name"), CreatedFrom: stringValue(raw, "createdFrom"), Color: stringValue(raw, "color"), ParentPath: stringPtr(raw, "parentPath"), ConnectionID: stringPtr(raw, "connectionId"), ExecutionHostID: stringPtr(raw, "executionHostId"), ParentGroupID: stringPtr(raw, "parentGroupId"), TabOrder: intValue(raw, "tabOrder"), RootProjectOrder: intPtr(raw, "rootProjectOrder"), IsCollapsed: boolValue(raw, "isCollapsed"), CreatedAt: intValue(raw, "createdAt"), UpdatedAt: intValue(raw, "updatedAt")}
	r.Payload = projected(raw, "id", "name", "parentPath", "connectionId", "executionHostId", "parentGroupId", "createdFrom", "tabOrder", "rootProjectOrder", "isCollapsed", "color", "createdAt", "updatedAt")
	return r, nil
}

func projectFolder(raw map[string]json.RawMessage) (FolderWorkspace, error) {
	id, e := requiredString(raw, "id", "folderWorkspaces")
	if e != nil {
		return FolderWorkspace{}, e
	}
	r := FolderWorkspace{WorkspaceStatus: stringValue(raw, "workspaceStatus"), ID: id, ProjectGroupID: stringValue(raw, "projectGroupId"), Name: stringValue(raw, "name"), FolderPath: stringValue(raw, "folderPath"), ConnectionID: stringPtr(raw, "connectionId"), ExecutionHostID: stringPtr(raw, "executionHostId"), Comment: stringValue(raw, "comment"), IsArchived: boolValue(raw, "isArchived"), IsUnread: boolValue(raw, "isUnread"), IsPinned: boolValue(raw, "isPinned"), SortOrder: intValue(raw, "sortOrder"), ManualOrder: intPtr(raw, "manualOrder"), LastActivityAt: intValue(raw, "lastActivityAt"), CreatedAt: intValue(raw, "createdAt"), UpdatedAt: intValue(raw, "updatedAt")}
	r.Payload = projected(raw, "id", "projectGroupId", "name", "folderPath", "workspaceStatus", "connectionId", "executionHostId", "comment", "isArchived", "isUnread", "isPinned", "sortOrder", "manualOrder", "lastActivityAt", "createdAt", "updatedAt", "linkedItems", "linkedTaskSourceContext", "linkedTask", "linkedWorkItem", "linkedIssue", "linkedPR", "linkedLinearIssue", "linkedLinearIssueWorkspaceId", "linkedLinearIssueOrganizationUrlKey", "linkedGitLabMR", "linkedGitLabIssue", "linkedBitbucketPR", "linkedAzureDevOpsPR", "linkedGiteaPR")
	return r, nil
}

func projectWorktreeMeta(raw map[string]json.RawMessage) (WorktreeMeta, error) {
	r := WorktreeMeta{InstanceID: stringPtr(raw, "instanceId"), ProjectID: stringPtr(raw, "projectId"), HostID: stringPtr(raw, "hostId"), ProjectHostSetupID: stringPtr(raw, "projectHostSetupId"), DisplayName: stringValue(raw, "displayName"), DisplayNameIsPinned: boolPtr(raw, "displayNameIsPinned"), Comment: stringValue(raw, "comment"), IsArchived: boolValue(raw, "isArchived"), IsUnread: boolValue(raw, "isUnread"), IsPinned: boolValue(raw, "isPinned"), SortOrder: intValue(raw, "sortOrder"), ManualOrder: intPtr(raw, "manualOrder"), LastActivityAt: intPtr(raw, "lastActivityAt"), CreatedAt: intPtr(raw, "createdAt"), OrcaCreatedAt: intPtr(raw, "orcaCreatedAt"), OrcaCreationSource: stringPtr(raw, "orcaCreationSource"), WorkspaceStatus: stringPtr(raw, "workspaceStatus"), PriorWorktreeIDs: stringsValue(raw, "priorWorktreeIds")}
	if provRaw, ok := raw["automationProvenance"]; ok && len(provRaw) > 0 && string(provRaw) != "null" {
		var prov AutomationProvenance
		if json.Unmarshal(provRaw, &prov) == nil && prov.Kind != "" {
			r.AutomationProvenance = &prov
		}
	}
	r.Payload = projected(raw, "instanceId", "projectId", "hostId", "projectHostSetupId", "displayName", "displayNameIsPinned", "comment", "isArchived", "isUnread", "isPinned", "sortOrder", "manualOrder", "lastActivityAt", "createdAt", "orcaCreatedAt", "orcaCreationSource", "workspaceStatus", "priorWorktreeIds", "automationProvenance", "cliProvenance", "creatorProvenance", "botOwner", "orchestrationProvenance", "linkedItems", "linkedTaskSourceContext", "linkedTask", "linkedWorkItem", "linkedIssue", "linkedPR", "linkedLinearIssue", "linkedLinearIssueWorkspaceId", "linkedLinearIssueOrganizationUrlKey", "linkedGitLabMR", "linkedGitLabIssue", "linkedBitbucketPR", "linkedAzureDevOpsPR", "linkedGiteaPR")
	return r, nil
}

func projectSession(payload []byte) (WorkspaceSession, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(payload, &raw); err != nil {
		return WorkspaceSession{}, fmt.Errorf("profile: invalid workspace session: %w", err)
	}
	s := WorkspaceSession{
		ActiveRepoID:                   stringPtr(raw, "activeRepoId"),
		ActiveWorkspaceKey:             stringPtr(raw, "activeWorkspaceKey"),
		ActiveWorkspaceExecutionHostID: stringPtr(raw, "activeWorkspaceExecutionHostId"),
		ActiveWorktreeID:               stringPtr(raw, "activeWorktreeId"),
		ActiveTabID:                    stringPtr(raw, "activeTabId"),
	}
	_ = json.Unmarshal(raw["activeGroupIdByWorktree"], &s.ActiveGroupIDByWorktree)
	_ = json.Unmarshal(raw["activeTabIdByWorktree"], &s.ActiveTabIDByWorktree)
	_ = json.Unmarshal(raw["activeTabTypeByWorktree"], &s.ActiveTabTypeByWorktree)
	decodeSessionTabs(raw, &s)

	projectedFields := map[string]any{
		"activeRepoId":                   s.ActiveRepoID,
		"activeWorkspaceKey":             s.ActiveWorkspaceKey,
		"activeWorkspaceExecutionHostId": s.ActiveWorkspaceExecutionHostID,
		"activeWorktreeId":               s.ActiveWorktreeID,
		"activeTabId":                    s.ActiveTabID,
		"tabsByWorktree":                 s.SavedTerminalTabs,
		"unifiedTabs":                    s.SavedUnifiedTabs,
		"tabGroups":                      s.SavedTabGroups,
		"tabGroupLayouts":                s.SavedTabGroupLayouts,
		"terminalLayoutsByTabId":         s.SavedTerminalLayouts,
		"activeGroupIdByWorktree":        s.ActiveGroupIDByWorktree,
		"activeTabIdByWorktree":          s.ActiveTabIDByWorktree,
		"activeTabTypeByWorktree":        s.ActiveTabTypeByWorktree,
		"activeBrowserTabIdByWorktree":   s.ActiveBrowserTabIDByWorktree,
		"openFilesByWorktree":            s.OpenFilesByWorktree,
		"browserTabsByWorktree":          s.BrowserTabsByWorktree,
		"browserPagesByWorkspace":        s.BrowserPagesByWorkspace,
	}
	s.Payload, _ = json.Marshal(projectedFields)
	return s, nil
}

func verifyCoexistingLegacyJSONAcceptance(ctx context.Context, tx *sql.Tx, activeDir string, revision int64) error {
	jsonPath := filepath.Join(activeDir, legacyStateFile)
	st, err := os.Lstat(jsonPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("profile: inspect coexisting legacy JSON: %w", err)
	}
	if !st.Mode().IsRegular() {
		return errors.New("profile: coexisting legacy JSON is not a regular file")
	}
	rawJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		return err
	}
	actualHash := digest(rawJSON)
	var acceptanceRaw string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'legacy_json_acceptance'`).Scan(&acceptanceRaw); err != nil {
		return errors.New("profile: diverged legacy JSON alongside authoritative SQLite (missing legacy_json_acceptance)")
	}
	var acc struct {
		JSONHash         string `json:"jsonHash"`
		AcceptedRevision int64  `json:"acceptedRevision"`
		Pending          *struct {
			JSONHash         string `json:"jsonHash"`
			AcceptedRevision int64  `json:"acceptedRevision"`
		} `json:"pending"`
	}
	if json.Unmarshal([]byte(acceptanceRaw), &acc) != nil {
		return errors.New("profile: malformed legacy_json_acceptance metadata")
	}
	matched := (acc.JSONHash != "" && acc.JSONHash == actualHash && revision >= acc.AcceptedRevision) ||
		(acc.Pending != nil && acc.Pending.JSONHash != "" && acc.Pending.JSONHash == actualHash && revision >= acc.Pending.AcceptedRevision)
	if !matched {
		return errors.New("profile: diverged legacy JSON alongside authoritative SQLite")
	}
	return nil
}

var approvedPublicSettingsKeys = []string{
	"theme", "themeMode", "fontSize", "fontFamily", "terminalFontSize", "terminalFontFamily",
	"editorFontSize", "editorTabSize", "wordWrap", "defaultShell", "defaultAgent",
	"confirmBeforeQuit", "autoFetchGit", "sidebarCollapsed", "rightPanelVisible", "language",
}

func projectSafeSettings(raw map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage)
	for _, k := range approvedPublicSettingsKeys {
		if v, ok := raw[k]; ok {
			out[k] = append(json.RawMessage(nil), v...)
		}
	}
	return out
}

func projectedDomainPayload(domain string, out *Workspace) (json.RawMessage, error) {
	var value any
	switch domain {
	case "repos":
		value = payloadSlice(out.Repos, func(v Repo) json.RawMessage { return v.Payload })
	case "projects":
		value = payloadSlice(out.Projects, func(v Project) json.RawMessage { return v.Payload })
	case "projectHostSetups":
		value = payloadSlice(out.ProjectHostSetups, func(v ProjectHostSetup) json.RawMessage { return v.Payload })
	case "projectGroups":
		value = payloadSlice(out.ProjectGroups, func(v ProjectGroup) json.RawMessage { return v.Payload })
	case "folderWorkspaces":
		value = payloadSlice(out.FolderWorkspaces, func(v FolderWorkspace) json.RawMessage { return v.Payload })
	case "worktreeMeta":
		rows := make(map[string]json.RawMessage, len(out.WorktreeMeta))
		for id, meta := range out.WorktreeMeta {
			rows[id] = meta.Payload
		}
		value = rows
	case "workspaceSession":
		return append(json.RawMessage(nil), out.WorkspaceSession.Payload...), nil
	case "workspaceSessionsByHostId":
		rows := make(map[string]json.RawMessage, len(out.WorkspaceSessionsByHostID))
		for id, session := range out.WorkspaceSessionsByHostID {
			rows[id] = session.Payload
		}
		value = rows
	case "remoteLayoutSnapshots":
		value = out.RemoteLayoutSnapshots
	default:
		return nil, nil
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("profile: project %s payload: %w", domain, err)
	}
	return payload, nil
}

func payloadSlice[T any](rows []T, payload func(T) json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(rows))
	for i, row := range rows {
		out[i] = payload(row)
	}
	return out
}

// SQLiteWriterURI is the writer connection URI the profile store uses (WAL, busy timeout), for
// other GOrca databases kept beside a profile (bots.db).
func SQLiteWriterURI(dbPath string) string { return sqliteWriterURI(dbPath) }
