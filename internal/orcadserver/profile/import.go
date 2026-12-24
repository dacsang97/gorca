package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const CommitMarkerFile = "gorca-migration-commit.json"

// CandidateMigrationState distinguishes an unmigrated candidate root from a committed one
// vs. one with retained authority artifacts whose commit/SQLite state is broken or unreadable.
type CandidateMigrationState int

const (
	CandidateStateUnmigrated CandidateMigrationState = iota
	CandidateStateCommitted
	CandidateStateAuthorityPresentBroken
)

// CommittedProfile records one verified profile inside `gorca-migration-commit.json`.
type CommittedProfile struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Revision      int64  `json:"revision"`
	DatabaseSHA   string `json:"databaseSha256"`
	SourceStorage string `json:"sourceStorage"`
}

// MigrationCommit is written atomically only AFTER all staged profiles, sidecars, and move intents validate.
type MigrationCommit struct {
	SchemaVersion    int                `json:"schemaVersion"`
	GenerationID     string             `json:"generationId"`
	SourceRootHash   string             `json:"sourceRootHash"`
	ActiveProfileID  string             `json:"activeProfileId"`
	CutoverHandedOff bool               `json:"cutoverHandedOff,omitempty"`
	Profiles         []CommittedProfile `json:"profiles"`
	CommittedAt      string             `json:"committedAt"`
}

// BlockerError indicates source Orca Desktop or orcad is currently running and must quit before exclusive migration.
type BlockerError struct {
	Blockers []orcad.LiveBlocker
}

// tryAutoRetireDetachedSourceOrcad retires a leftover detached background `orcad` daemon on sourceReal
// when no separate Orca Desktop participant holds sourceReal (i.e. every live blocker belongs to the
// same detached `orcad` PID left running after the user already closed Orca Desktop).
func tryAutoRetireDetachedSourceOrcad(ctx context.Context, sourceReal string) {
	blockers := orcad.InspectLiveProfileBlockers(sourceReal)
	if len(blockers) == 0 {
		return
	}
	orcadPID := 0
	for _, b := range blockers {
		if b.Role == "orcad" && b.PID > 0 {
			orcadPID = b.PID
			break
		}
	}
	if orcadPID <= 0 {
		return
	}
	for _, b := range blockers {
		if b.PID != orcadPID {
			// Another distinct process (e.g. Electron main window) is also active; wait for user confirmation.
			return
		}
	}
	_, _ = orcad.RetireDetachedOrcadIfPresent(ctx, sourceReal)
}

func (e *BlockerError) Error() string {
	pids := make([]string, 0, len(e.Blockers))
	for _, b := range e.Blockers {
		pids = append(pids, fmt.Sprintf("%s(pid=%d)", b.Role, b.PID))
	}
	return "profile: source Orca is currently active (" + strings.Join(pids, ", ") + "); quit Orca and retry"
}

// ImportOptions configures transactional one-way migration from an installed Orca userData directory.
type ImportOptions struct {
	SourceRoot                        string
	CandidateRoot                     string
	RequireExclusiveFence             bool         // Acquire `.profile-state-access/maintenance` on SourceRoot
	ConfirmCutover                    bool         // Stage incoming identity, seal rollback bundle, retire idle PTY, journal, and rotate/detach source Orca identity
	FaultBeforePublish                func() error // Deterministic crash/power-loss injection hook before commit
	FaultAfterCommitBeforeSourceFence func() error // Deterministic crash/power-loss injection hook between candidate commit and source identity rotation
}

// InspectCandidateMigrationState inspects candidateRoot fail-closed:
//   - If candidateRoot does not exist or contains zero authority artifacts, returns CandidateStateUnmigrated.
//   - If candidateRoot is unreadable (e.g. EACCES) or contains any authority artifact (`gorca-migration-commit.json`,
//     `orca-profile-index.json`, `profiles/*`, `orca-data.json`) whose commit or SQLite DBs fail verification,
//     returns CandidateStateAuthorityPresentBroken so callers NEVER overwrite or re-import over post-cutover state.
func InspectCandidateMigrationState(candidateRoot string) (CandidateMigrationState, error) {
	absRoot, err := filepath.Abs(candidateRoot)
	if err != nil {
		return CandidateStateAuthorityPresentBroken, err
	}
	st, err := os.Stat(absRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CandidateStateUnmigrated, nil
		}
		return CandidateStateAuthorityPresentBroken, fmt.Errorf("profile: candidate root unavailable: %w", err)
	}
	if !st.IsDir() {
		return CandidateStateAuthorityPresentBroken, fmt.Errorf("profile: candidate root is not a directory: %s", absRoot)
	}
	entries, err := os.ReadDir(absRoot)
	if err != nil {
		return CandidateStateAuthorityPresentBroken, fmt.Errorf("profile: candidate root unreadable: %w", err)
	}
	hasAuthority := false
	for _, e := range entries {
		name := e.Name()
		switch name {
		case CommitMarkerFile, CommitMarkerFile + ".bak", profileIndexName, profileIndexName + ".bak", legacyStateFile:
			hasAuthority = true
		case "profiles":
			pEntries, pErr := os.ReadDir(filepath.Join(absRoot, "profiles"))
			if pErr != nil || len(pEntries) > 0 {
				hasAuthority = true
			}
		}
	}
	if !hasAuthority {
		return CandidateStateUnmigrated, nil
	}
	if _, err := ReadMigrationCommit(absRoot); err != nil {
		return CandidateStateAuthorityPresentBroken, err
	}
	return CandidateStateCommitted, nil
}

// HasCommittedMigration reports whether candidateRoot already contains a valid `gorca-migration-commit.json`
// and all committed SQLite profile files.
func HasCommittedMigration(candidateRoot string) bool {
	state, err := InspectCandidateMigrationState(candidateRoot)
	return err == nil && state == CandidateStateCommitted
}

// ReadMigrationCommit reads and verifies `gorca-migration-commit.json` and the presence of its profile DBs.
func ReadMigrationCommit(candidateRoot string) (*MigrationCommit, error) {
	raw, err := os.ReadFile(filepath.Join(candidateRoot, CommitMarkerFile))
	if err != nil {
		return nil, err
	}
	var commit MigrationCommit
	if err := json.Unmarshal(raw, &commit); err != nil {
		return nil, fmt.Errorf("profile: parse %s: %w", CommitMarkerFile, err)
	}
	if commit.SchemaVersion != 1 || commit.GenerationID == "" || !profileIDPattern.MatchString(commit.ActiveProfileID) || len(commit.Profiles) == 0 {
		return nil, fmt.Errorf("profile: invalid %s", CommitMarkerFile)
	}
	if !fileExistsRegular(filepath.Join(candidateRoot, profileIndexName)) {
		return nil, fmt.Errorf("profile: missing %s in committed candidate root", profileIndexName)
	}
	for _, cp := range commit.Profiles {
		dbPath := filepath.Join(candidateRoot, "profiles", cp.ID, profileDatabase)
		if !fileExistsRegular(dbPath) {
			return nil, fmt.Errorf("profile: missing committed database for profile %s", cp.ID)
		}
	}
	return &commit, nil
}

// ImportFromOrcaSource stages all profiles from SourceRoot into CandidateRoot using SQLite online backup
// (`VACUUM INTO`), reassembles split/automation domains, replays pending `profile-move-intents`, scrubs
// Electron-bound safeStorage blobs, validates every domain's SHA-256 & JSON integrity, and publishes
// `gorca-migration-commit.json` atomically without mutating SourceRoot's workspace data.
func ImportFromOrcaSource(ctx context.Context, opts ImportOptions) (*MigrationCommit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(opts.SourceRoot) == "" || strings.TrimSpace(opts.CandidateRoot) == "" {
		return nil, errors.New("profile: SourceRoot and CandidateRoot are required")
	}
	sourceAbs, err := filepath.Abs(opts.SourceRoot)
	if err != nil {
		return nil, err
	}
	sourceReal, err := filepath.EvalSymlinks(sourceAbs)
	if err != nil {
		return nil, fmt.Errorf("profile: resolve source root: %w", err)
	}
	candAbs, err := filepath.Abs(opts.CandidateRoot)
	if err != nil {
		return nil, err
	}
	if err := orcad.EnsurePrivateDir(candAbs); err != nil {
		return nil, fmt.Errorf("profile: secure candidate root: %w", err)
	}

	if opts.ConfirmCutover && !opts.RequireExclusiveFence {
		return nil, errors.New("profile: ConfirmCutover requires RequireExclusiveFence")
	}
	if opts.RequireExclusiveFence && IsGorcaProfileRoot(sourceReal) {
		return nil, ErrSourceIsGorcaProfile
	}
	if err := checkPendingSourceServeUpdate(sourceReal); err != nil {
		return nil, err
	}

	var fence *orcad.AccessLease
	fenceReleased := false
	releaseFence := func() {
		if fence != nil && !fenceReleased {
			fenceReleased = true
			fence.Release()
		}
	}
	if opts.RequireExclusiveFence {
		if opts.ConfirmCutover {
			tryAutoRetireDetachedSourceOrcad(ctx, sourceReal)
		}
		if blockers := orcad.InspectLiveProfileBlockers(sourceReal); len(blockers) > 0 {
			return nil, &BlockerError{Blockers: blockers}
		}
		fence, err = orcad.AcquireProfileStateMaintenance(sourceReal)
		if err != nil {
			if blockers := orcad.InspectLiveProfileBlockers(sourceReal); len(blockers) > 0 {
				return nil, &BlockerError{Blockers: blockers}
			}
			return nil, fmt.Errorf("profile: acquire source maintenance fence: %w", err)
		}
		defer releaseFence()
	}

	// Sweep any leftover `.import-staging-*` directories from an earlier interrupted run.
	sweepInterruptedStagingDirs(candAbs)

	genID, err := orcad.NewUUIDv4()
	if err != nil {
		return nil, err
	}
	stageDir := filepath.Join(candAbs, ".import-staging-"+genID)
	if err := orcad.EnsurePrivateDir(stageDir); err != nil {
		return nil, fmt.Errorf("profile: create protected staging dir: %w", err)
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stageDir)
		}
	}()

	idx, isLegacyOnly, err := readSourceIndexOrLegacy(sourceReal)
	if err != nil {
		return nil, err
	}

	// Step 1: Stage every profile (folding WAL via VACUUM INTO and reassembling split + automationRuns rows
	// into canonical profile_state_documents so move-intent fingerprints match upstream readProfileProjectTransferState).
	for _, summary := range idx.Profiles {
		if err := stageSingleProfile(ctx, sourceReal, stageDir, summary, isLegacyOnly); err != nil {
			return nil, err
		}
	}

	// Step 2: Replay pending cross-profile move intents BEFORE Gorca-specific safeStorage scrubbing alters domain hashes!
	if !isLegacyOnly {
		if err := recoverPendingMovesOnStagedRoot(ctx, sourceReal, stageDir); err != nil {
			return nil, err
		}
	}

	// Step 3: Scrub Electron-bound safeStorage ciphertext blobs & switch candidate DBs to WAL mode.
	for _, summary := range idx.Profiles {
		dbPath := filepath.Join(stageDir, "profiles", summary.ID, profileDatabase)
		if err := scrubAndFinalizeStagedDatabase(ctx, dbPath); err != nil {
			return nil, err
		}
	}

	// Step 4: Stage durable non-volatile sidecars and outgoing saved server catalog (never copying volatile locks/sockets/PIDs/logs).
	if err := stageDurableSidecars(ctx, sourceReal, stageDir); err != nil {
		return nil, err
	}
	if err := stageOutgoingCatalogFiles(sourceReal, stageDir); err != nil {
		return nil, err
	}
	var (
		prepRot        paired.PreparedHostIdentityRotation
		ptyRetirement  SourcePtyRetirementRecord
		transferredPub string
	)
	if opts.ConfirmCutover {
		// Retire any idle source Orca PTY daemon via paired control+stream `shutdownIfIdle` (or prove clean exit);
		// abort BEFORE touching source identity if a source PTY daemon still owns active shells!
		ptyRetirement, err = RetireSourceTerminalDaemons(ctx, sourceReal, opts.SourceRoot, sourceAbs)
		if err != nil {
			return nil, err
		}
		prepRot, err = paired.PrepareHostIdentityRotation()
		if err != nil {
			return nil, err
		}
		transferredPub, err = stageIncomingIdentityAndRollbackBundle(sourceReal, stageDir, genID, idx, prepRot)
		if err != nil {
			return nil, err
		}
	}

	// Step 5: Validate every staged profile database and compute final SHA-256 digests.
	committedProfiles := make([]CommittedProfile, 0, len(idx.Profiles))
	for _, summary := range idx.Profiles {
		dbPath := filepath.Join(stageDir, "profiles", summary.ID, profileDatabase)
		rev, dbSHA, vErr := verifyStagedDatabaseFull(ctx, dbPath, summary.ID)
		if vErr != nil {
			return nil, vErr
		}
		srcKind := "sqlite-v3"
		if isLegacyOnly || !fileExistsRegular(filepath.Join(sourceReal, "profiles", summary.ID, profileDatabase)) {
			srcKind = "legacy-json"
		}
		committedProfiles = append(committedProfiles, CommittedProfile{
			ID:            summary.ID,
			Name:          summary.Name,
			Kind:          summary.Kind,
			Revision:      rev,
			DatabaseSHA:   dbSHA,
			SourceStorage: srcKind,
		})
	}

	idxBytes, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(stageDir, profileIndexName), idxBytes); err != nil {
		return nil, err
	}

	// Re-verify exclusive source maintenance fence right before publishing!
	if fence != nil {
		if err := fence.AssertActive(); err != nil {
			return nil, fmt.Errorf("profile: source maintenance fence lost during staging: %w", err)
		}
	}

	var actJournal *CutoverJournal
	if opts.ConfirmCutover {
		txID, _ := orcad.NewUUIDv4()
		actJournal = &CutoverJournal{
			TransactionID:                     txID,
			Intent:                            "activate",
			State:                             "prepared",
			SourceRoot:                        sourceReal,
			CandidateRoot:                     candAbs,
			SourceGenerationHash:              digest([]byte(sourceReal)),
			TargetGenerationID:                genID,
			TransferredHostPublicKeyB64:       transferredPub,
			ExpectedRotatedSourcePublicKeyB64: prepRot.PublicKeyB64,
			SourcePtyRetirement:               ptyRetirement,
		}
		journalMu.Lock()
		jErr := writeCutoverJournal(candAbs, actJournal)
		journalMu.Unlock()
		if jErr != nil {
			return nil, jErr
		}
	}

	if opts.FaultBeforePublish != nil {
		if faultErr := opts.FaultBeforePublish(); faultErr != nil {
			return nil, faultErr
		}
	}

	commit := &MigrationCommit{
		SchemaVersion:    1,
		GenerationID:     genID,
		SourceRootHash:   digest([]byte(sourceReal)),
		ActiveProfileID:  idx.ActiveProfileID,
		CutoverHandedOff: opts.ConfirmCutover,
		Profiles:         committedProfiles,
		CommittedAt:      time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := publishStagedTreeAndCommit(stageDir, candAbs, commit); err != nil {
		return nil, err
	}
	_ = orcad.WritePrivateFileAtomic(filepath.Join(candAbs, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"))
	if opts.ConfirmCutover {
		actJournal.State = "source_fencing"
		journalMu.Lock()
		_ = writeCutoverJournal(candAbs, actJournal)
		journalMu.Unlock()

		if opts.FaultAfterCommitBeforeSourceFence != nil {
			if faultErr := opts.FaultAfterCommitBeforeSourceFence(); faultErr != nil {
				published = true
				_ = os.RemoveAll(stageDir)
				return nil, faultErr
			}
		}

		if err := fenceSourceIdentityWithPreparedRotation(sourceReal, idx, prepRot); err != nil {
			// Release our held source maintenance fence BEFORE calling RollbackSourceCutoverWithMode so it never self-deadlocks!
			releaseFence()
			if rbErr := RollbackSourceCutoverWithMode(ctx, candAbs, sourceReal, true); rbErr == nil {
				_ = os.Remove(filepath.Join(candAbs, CommitMarkerFile))
				_ = os.Remove(filepath.Join(candAbs, CommitMarkerFile+".bak"))
			} else {
				// Leave CommitMarkerFile + source_fencing journal intact so ReconcilePendingCutoverJournal recovers on restart!
				published = true
			}
			return nil, err
		}
		actJournal.State = "committed"
		journalMu.Lock()
		_ = writeCutoverJournal(candAbs, actJournal)
		journalMu.Unlock()
	}
	published = true
	_ = os.RemoveAll(stageDir)
	return commit, nil
}

func checkPendingSourceServeUpdate(sourceRoot string) error {
	for _, rel := range []string{
		filepath.Join(".orca-remote", "orcad-pending-activation.json"),
		"serve-orcad-pending-intent.json",
	} {
		p := filepath.Join(sourceRoot, rel)
		if st, err := os.Lstat(p); err == nil {
			if st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("profile: source Orca has a pending supervised server update (%s); finish or clear the update before importing", filepath.ToSlash(rel))
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("profile: inspect source update state %s: %w", filepath.ToSlash(rel), err)
		}
	}
	return nil
}

func readSourceIndexOrLegacy(sourceRoot string) (profileIndex, bool, error) {
	idx, _, idxErr := readActiveProfile(sourceRoot)
	if idxErr == nil {
		return idx, false, nil
	}
	ok, legErr := legacyOnly(sourceRoot)
	if legErr != nil {
		return profileIndex{}, false, legErr
	}
	if !ok {
		return profileIndex{}, false, idxErr
	}
	nowMS := time.Now().UnixMilli()
	return profileIndex{
		SchemaVersion:   1,
		ActiveProfileID: defaultProfileID,
		Profiles: []profileSummary{{
			ID:           defaultProfileID,
			Name:         "Personal",
			Kind:         "local",
			CreatedAt:    nowMS,
			UpdatedAt:    nowMS,
			LastOpenedAt: nowMS,
			Avatar:       profileAvatar{Kind: "initials", Initials: "P", Color: "neutral"},
		}},
	}, true, nil
}

func stageSingleProfile(ctx context.Context, sourceRoot, stageRoot string, summary profileSummary, withoutIndex bool) error {
	stageProfDir := filepath.Join(stageRoot, "profiles", summary.ID)
	if err := orcad.EnsurePrivateDir(stageProfDir); err != nil {
		return err
	}
	stageDBPath := filepath.Join(stageProfDir, profileDatabase)

	srcProfDir := filepath.Join(sourceRoot, "profiles", summary.ID)
	if withoutIndex {
		srcProfDir = sourceRoot
	}
	srcDBPath := filepath.Join(srcProfDir, profileDatabase)
	info, err := os.Lstat(srcDBPath)
	if errors.Is(err, os.ErrNotExist) {
		if err := legacyAuthorityClear(srcProfDir); err != nil {
			return err
		}
		hasProfLegacy := fileExistsRegular(filepath.Join(srcProfDir, legacyStateFile))
		hasRootLegacy := summary.ID == defaultProfileID && fileExistsRegular(filepath.Join(sourceRoot, legacyStateFile))
		var rawBlob []byte
		if !withoutIndex && !hasProfLegacy && !hasRootLegacy {
			// Unopened empty secondary profile declared in `orca-profile-index.json`.
			rawBlob = []byte("{}")
		} else {
			rawBlob, err = readVerifiedLegacyBlob(ctx, sourceRoot, srcProfDir, summary, withoutIndex)
			if err != nil {
				return err
			}
		}
		if err := materializeLegacyJSONIntoSQLite(ctx, stageDBPath, summary.ID, rawBlob); err != nil {
			return err
		}
	} else if err != nil {
		return fmt.Errorf("profile: authoritative database unavailable (%s): %w", summary.ID, err)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("profile: authoritative database is not a regular file (%s)", summary.ID)
	} else {
		if err := onlineBackupSQLiteAndReassemble(ctx, srcDBPath, srcProfDir, stageDBPath, summary.ID); err != nil {
			return err
		}
	}

	if err := orcad.WritePrivateFileAtomic(filepath.Join(stageProfDir, profileDatabase+".authority"), []byte("sqlite\n")); err != nil {
		return err
	}
	browserMetaSrc := filepath.Join(srcProfDir, "browser-session-meta.json")
	if !fileExistsRegular(browserMetaSrc) && summary.ID == defaultProfileID {
		browserMetaSrc = filepath.Join(sourceRoot, "browser-session-meta.json")
	}
	if fileExistsRegular(browserMetaSrc) {
		raw, rErr := os.ReadFile(browserMetaSrc)
		if rErr != nil {
			return fmt.Errorf("profile: read browser-session-meta.json (%s): %w", summary.ID, rErr)
		}
		if json.Valid(raw) {
			if err := orcad.WritePrivateFileAtomic(filepath.Join(stageProfDir, "browser-session-meta.json"), raw); err != nil {
				return err
			}
		}
	}
	return nil
}

func onlineBackupSQLiteAndReassemble(ctx context.Context, srcDBPath, srcProfDir, stageDBPath, profileID string) error {
	srcDB, err := sql.Open("sqlite", sqliteReadOnlyURI(srcDBPath))
	if err != nil {
		return fmt.Errorf("profile: open source SQLite (%s): %w", profileID, err)
	}
	defer srcDB.Close()
	srcDB.SetMaxOpenConns(1)
	if _, err := srcDB.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return err
	}

	roTx, err := srcDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	if err := validateDatabase(ctx, roTx, profileID); err != nil {
		_ = roTx.Rollback()
		return err
	}
	rev, err := readRevision(ctx, roTx)
	if err != nil {
		_ = roTx.Rollback()
		return err
	}
	if err := verifyCoexistingLegacyJSONAcceptance(ctx, roTx, srcProfDir, rev); err != nil {
		_ = roTx.Rollback()
		return err
	}
	if err := roTx.Commit(); err != nil {
		return err
	}

	// VACUUM INTO writes directly inside `stageProfDir` (which already carries a 0700 / protected OICI owner DACL)
	// without loading the entire SQLite DB into process memory.
	escapedStage := strings.ReplaceAll(stageDBPath, "'", "''")
	if _, err := srcDB.ExecContext(ctx, "VACUUM INTO '"+escapedStage+"'"); err != nil {
		return fmt.Errorf("profile: SQLite online backup (VACUUM INTO) failed for %s: %w", profileID, err)
	}
	if err := orcad.RestrictPathOwnerOnly(stageDBPath, false); err != nil {
		return fmt.Errorf("profile: restrict staged database (%s): %w", profileID, err)
	}

	// Reassemble split domains + automationRuns rows immediately so move-intent hashes see full canonical documents.
	stageDB, err := sql.Open("sqlite", stageDBPath)
	if err != nil {
		return err
	}
	defer stageDB.Close()
	stageDB.SetMaxOpenConns(1)
	if _, err := stageDB.ExecContext(ctx, "PRAGMA journal_mode = WAL; PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return err
	}
	tx, err := stageDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := refreshStagedSplitAndAutomationDomains(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = stageDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

func scrubAndFinalizeStagedDatabase(ctx context.Context, stageDBPath string) error {
	stageDB, err := sql.Open("sqlite", stageDBPath)
	if err != nil {
		return err
	}
	defer stageDB.Close()
	stageDB.SetMaxOpenConns(1)
	if _, err := stageDB.ExecContext(ctx, "PRAGMA journal_mode = WAL; PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return err
	}

	tx, err := stageDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := scrubMachineBoundSafeStorageBlobsTx(ctx, tx); err != nil {
		return err
	}
	if err := scrubBotLookAroundTx(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = stageDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return orcad.RestrictPathOwnerOnly(stageDBPath, false)
}

func refreshStagedSplitAndAutomationDomains(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT domain,payload,domain_version,revision,updated_at,content_hash FROM profile_state_documents`)
	if err != nil {
		return err
	}
	var docs []documentRow
	for rows.Next() {
		var r documentRow
		if err := rows.Scan(&r.domain, &r.payload, &r.version, &r.revision, &r.updatedAt, &r.contentHash); err != nil {
			rows.Close()
			return err
		}
		docs = append(docs, r)
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, r := range docs {
		if splitDomains[r.domain] {
			split, ok, sErr := readSplitDocument(ctx, tx, r)
			if sErr != nil {
				return sErr
			}
			if ok {
				if _, err := tx.ExecContext(ctx, `UPDATE profile_state_documents SET payload=?,domain_version=?,revision=?,updated_at=?,content_hash=? WHERE domain=?`,
					string(split.payload), split.version, split.revision, split.updatedAt, split.contentHash, r.domain); err != nil {
					return err
				}
				if err := clearSplitDomainPartsTx(ctx, tx, r.domain); err != nil {
					return err
				}
			}
		}
	}

	// Reassemble normalized `automationRuns` rows (`presence == 'rows'`) or remove `'null'` placeholder (`presence == 'absent'`).
	var presence string
	var domVer, arRev, arUpdated int64
	err = tx.QueryRowContext(ctx, `SELECT presence, domain_version, revision, updated_at FROM profile_state_automation_runs_meta WHERE domain = 'automationRuns'`).Scan(&presence, &domVer, &arRev, &arUpdated)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		switch presence {
		case "rows":
			runRows, qErr := tx.QueryContext(ctx, `SELECT payload, content_hash FROM profile_state_automation_runs ORDER BY ordinal`)
			if qErr != nil {
				return qErr
			}
			var parts []string
			for runRows.Next() {
				var p, h string
				if sErr := runRows.Scan(&p, &h); sErr != nil {
					runRows.Close()
					return sErr
				}
				if digest([]byte(p)) != h {
					runRows.Close()
					return errors.New("profile: automationRuns row hash mismatch")
				}
				parts = append(parts, p)
			}
			if cErr := runRows.Close(); cErr != nil {
				return cErr
			}
			assembled := "[" + strings.Join(parts, ",") + "]"
			assembledHash := digest([]byte(assembled))
			if domVer < 1 {
				domVer = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash)
VALUES('automationRuns',?,?,?,?,?)
ON CONFLICT(domain) DO UPDATE SET payload=excluded.payload,domain_version=excluded.domain_version,revision=excluded.revision,updated_at=excluded.updated_at,content_hash=excluded.content_hash`,
				assembled, domVer, arRev, arUpdated, assembledHash); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE profile_state_automation_runs_meta SET presence='document', content_hash=? WHERE domain='automationRuns'`, assembledHash); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_automation_runs`); err != nil {
				return err
			}
		case "absent":
			if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_documents WHERE domain = 'automationRuns'`); err != nil {
				return err
			}
		}
	}
	return nil
}

// scrubMachineBoundSafeStorageBlobsTx recursively removes Electron-bound safeStorage ciphertext fields from
// candidate `settings` and `sshPtyConsumerRecoveries` so Gorca never treats undecryptable Electron blobs as valid tokens,
// while leaving 100% of source Orca untouched.
func scrubMachineBoundSafeStorageBlobsTx(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_documents WHERE domain = 'githubCache'`); err != nil {
		return err
	}
	for _, domain := range []string{"settings", "sshPtyConsumerRecoveries", "bots", "mcpServers", "accounts"} {
		var rawPayload string
		err := tx.QueryRowContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = ?`, domain).Scan(&rawPayload)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		var parsed any
		if uErr := json.Unmarshal([]byte(rawPayload), &parsed); uErr != nil {
			return fmt.Errorf("profile: unmarshal %s for safeStorage scrub: %w", domain, uErr)
		}
		scrubbed, changed := scrubEncryptedFieldsRecursive(parsed)
		if changed {
			clean, mErr := json.Marshal(scrubbed)
			if mErr != nil {
				return mErr
			}
			if _, err := tx.ExecContext(ctx, `UPDATE profile_state_documents SET payload=?, content_hash=? WHERE domain=?`,
				string(clean), digest(clean), domain); err != nil {
				return err
			}
		}
	}
	return nil
}

// scrubBotLookAroundTx drops every bot's Look around setting from the staged `bots` domain: a
// bot arriving from another profile (Orca's, or a GOrca one) is off until its owner turns Look
// around on here. The domain is a list of records, or the older {"bots": [...]} form.
func scrubBotLookAroundTx(ctx context.Context, tx *sql.Tx) error {
	var rawPayload string
	err := tx.QueryRowContext(ctx, `SELECT payload FROM profile_state_documents WHERE domain = 'bots'`).Scan(&rawPayload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var parsed any
	if uErr := json.Unmarshal([]byte(rawPayload), &parsed); uErr != nil {
		return fmt.Errorf("profile: unmarshal bots for the Look around scrub: %w", uErr)
	}
	var list []any
	switch node := parsed.(type) {
	case []any:
		list = node
	case map[string]any:
		list, _ = node["bots"].([]any)
	}
	changed := false
	for _, rec := range list {
		if m, ok := rec.(map[string]any); ok {
			if _, has := m["lookAround"]; has {
				delete(m, "lookAround")
				changed = true
			}
		}
	}
	if !changed {
		return nil
	}
	clean, mErr := json.Marshal(parsed)
	if mErr != nil {
		return mErr
	}
	_, err = tx.ExecContext(ctx, `UPDATE profile_state_documents SET payload=?, content_hash=? WHERE domain='bots'`, string(clean), digest(clean))
	return err
}

func scrubEncryptedFieldsRecursive(v any) (any, bool) {
	switch node := v.(type) {
	case map[string]any:
		changed := false
		for k, child := range node {
			lower := strings.ToLower(k)
			if strings.HasSuffix(lower, "encrypted") || strings.Contains(lower, "safestorage") ||
				strings.Contains(lower, "secret") || strings.Contains(lower, "apikey") ||
				strings.Contains(lower, "api_key") || strings.Contains(lower, "cookie") ||
				strings.Contains(lower, "password") {
				delete(node, k)
				changed = true
				continue
			}
			if nextChild, cChanged := scrubEncryptedFieldsRecursive(child); cChanged {
				node[k] = nextChild
				changed = true
			}
		}
		return node, changed
	case []any:
		changed := false
		for i, elem := range node {
			if nextElem, eChanged := scrubEncryptedFieldsRecursive(elem); eChanged {
				node[i] = nextElem
				changed = true
			}
		}
		return node, changed
	default:
		return v, false
	}
}

func readVerifiedLegacyBlob(ctx context.Context, root, profDir string, summary profileSummary, withoutIndex bool) ([]byte, error) {
	if _, err := readLegacyWorkspace(ctx, root, profDir, summary, withoutIndex); err != nil {
		return nil, err
	}
	source := filepath.Join(profDir, legacyStateFile)
	if summary.ID == defaultProfileID && profDir != root {
		if _, err := os.Lstat(source); errors.Is(err, os.ErrNotExist) {
			source = filepath.Join(root, legacyStateFile)
		}
	}
	return os.ReadFile(source)
}

func materializeLegacyJSONIntoSQLite(ctx context.Context, stageDBPath, profileID string, rawBlob []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(rawBlob, &top); err != nil {
		return fmt.Errorf("profile: invalid legacy JSON: %w", err)
	}
	defaults := map[string]string{
		"repos":                     "[]",
		"projects":                  "[]",
		"projectHostSetups":         "[]",
		"projectGroups":             "[]",
		"folderWorkspaces":          "[]",
		"worktreeMeta":              "{}",
		"workspaceSession":          "{}",
		"workspaceSessionsByHostId": "{}",
		"remoteLayoutSnapshots":     "{}",
	}
	for k, def := range defaults {
		if len(top[k]) == 0 || string(top[k]) == "null" {
			top[k] = json.RawMessage(def)
		}
	}
	delete(top, "schemaVersion")
	delete(top, "githubCache")

	if err := orcad.WritePrivateFileAtomic(stageDBPath, nil); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", stageDBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	nowMS := time.Now().UnixMilli()
	if _, err := db.ExecContext(ctx, `
PRAGMA journal_mode=WAL;
PRAGMA user_version=3;
CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);
CREATE TABLE profile_state_documents (
  domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs_meta (
  domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL,
  domain_version INTEGER NOT NULL, revision INTEGER NOT NULL,
  updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL
);
CREATE TABLE profile_state_automation_runs (
  run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL,
  payload TEXT NOT NULL, content_hash TEXT NOT NULL,
  revision INTEGER NOT NULL, updated_at INTEGER NOT NULL
);`); err != nil {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO profile_state_meta(key,value) VALUES ('profile_id',?),('revision','1')`, profileID); err != nil {
		return err
	}
	keys := make([]string, 0, len(top))
	for k := range top {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		payload := top[k]
		if !json.Valid(payload) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,1,?,?)`,
			k, string(payload), nowMS, digest(payload)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, _ = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return nil
}

func verifyStagedDatabaseFull(ctx context.Context, dbPath, profileID string) (int64, string, error) {
	db, err := sql.Open("sqlite", sqliteReadOnlyURI(dbPath))
	if err != nil {
		return 0, "", err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	if err := validateDatabase(ctx, tx, profileID); err != nil {
		return 0, "", err
	}
	rev, err := readRevision(ctx, tx)
	if err != nil {
		return 0, "", err
	}
	rows, err := tx.QueryContext(ctx, `SELECT domain,payload,domain_version,revision,updated_at,content_hash FROM profile_state_documents`)
	if err != nil {
		return 0, "", err
	}
	for rows.Next() {
		var r documentRow
		if err := rows.Scan(&r.domain, &r.payload, &r.version, &r.revision, &r.updatedAt, &r.contentHash); err != nil {
			rows.Close()
			return 0, "", err
		}
		if err := validateDocument(r); err != nil {
			rows.Close()
			return 0, "", err
		}
	}
	if err := rows.Close(); err != nil {
		return 0, "", err
	}
	if _, err := readDocuments(ctx, tx, rev); err != nil {
		return 0, "", err
	}
	_ = tx.Commit()
	_ = db.Close()

	f, err := os.Open(dbPath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	rawDB, err := io.ReadAll(f)
	if err != nil {
		return 0, "", err
	}
	return rev, digest(rawDB), nil
}

func stageDurableSidecars(ctx context.Context, sourceRoot, stageDir string) error {
	usagePath := filepath.Join(sourceRoot, "orca-usage-worktree-history.json")
	if fileExistsRegular(usagePath) {
		raw, err := os.ReadFile(usagePath)
		if err != nil {
			return fmt.Errorf("profile: read orca-usage-worktree-history.json: %w", err)
		}
		if json.Valid(raw) {
			if err := orcad.WritePrivateFileAtomic(filepath.Join(stageDir, "orca-usage-worktree-history.json"), raw); err != nil {
				return err
			}
		}
	}
	for _, dirName := range []string{"terminal-history", "agent-session-attachments"} {
		srcDir := filepath.Join(sourceRoot, dirName)
		if st, err := os.Lstat(srcDir); err == nil && st.IsDir() {
			if err := copyDirectoryPrivate(srcDir, filepath.Join(stageDir, dirName)); err != nil {
				return err
			}
		}
	}
	for _, dbName := range []string{"agent-session-domain.db", "agent-session-journal.db", "orchestration.db"} {
		dbSrc := filepath.Join(sourceRoot, dbName)
		if !fileExistsRegular(dbSrc) {
			continue
		}
		dbDst := filepath.Join(stageDir, dbName)
		srcDB, err := sql.Open("sqlite", sqliteReadOnlyURI(dbSrc))
		if err != nil {
			return fmt.Errorf("profile: open %s: %w", dbName, err)
		}
		srcDB.SetMaxOpenConns(1)
		if _, err := srcDB.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
			_ = srcDB.Close()
			return fmt.Errorf("profile: configure %s busy_timeout: %w", dbName, err)
		}
		escaped := strings.ReplaceAll(dbDst, "'", "''")
		_, vacErr := srcDB.ExecContext(ctx, "VACUUM INTO '"+escaped+"'")
		_ = srcDB.Close()
		if vacErr != nil {
			return fmt.Errorf("profile: snapshot %s: %w", dbName, vacErr)
		}
		if err := orcad.RestrictPathOwnerOnly(dbDst, false); err != nil {
			return fmt.Errorf("profile: restrict %s: %w", dbName, err)
		}
		if dstDB, oErr := sql.Open("sqlite", dbDst); oErr == nil {
			_, _ = dstDB.ExecContext(ctx, "PRAGMA journal_mode = WAL; PRAGMA wal_checkpoint(TRUNCATE)")
			_ = dstDB.Close()
		}
	}
	return nil
}

func copyDirectoryPrivate(srcDir, dstDir string) error {
	if err := orcad.EnsurePrivateDir(dstDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		sPath := filepath.Join(srcDir, e.Name())
		dPath := filepath.Join(dstDir, e.Name())
		info, lErr := os.Lstat(sPath)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				continue
			}
			return lErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			if err := copyDirectoryPrivate(sPath, dPath); err != nil {
				return err
			}
			continue
		}
		if info.Mode().IsRegular() && info.Size() <= 32<<20 {
			f, oErr := os.Open(sPath)
			if oErr != nil {
				if errors.Is(oErr, os.ErrNotExist) {
					continue
				}
				return oErr
			}
			data, rErr := io.ReadAll(io.LimitReader(f, (32<<20)+1))
			_ = f.Close()
			if rErr != nil {
				return rErr
			}
			if int64(len(data)) <= 32<<20 {
				if err := orcad.WritePrivateFileAtomic(dPath, data); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func publishStagedTreeAndCommit(stageDir, candRoot string, commit *MigrationCommit) (retErr error) {
	targetProfiles := filepath.Join(candRoot, "profiles")
	backupProfiles := filepath.Join(candRoot, ".profiles-prev-backup")
	targetIndex := filepath.Join(candRoot, profileIndexName)
	backupIndex := filepath.Join(candRoot, ".index-prev-backup")
	targetCommit := filepath.Join(candRoot, CommitMarkerFile)
	backupCommit := filepath.Join(candRoot, ".commit-prev-backup")

	_ = os.RemoveAll(backupProfiles)
	_ = os.Remove(backupIndex)
	_ = os.Remove(backupCommit)

	hadProfiles, hadIndex, hadCommit := false, false, false
	defer func() {
		if retErr != nil {
			if hadProfiles {
				_ = os.RemoveAll(targetProfiles)
				_ = os.Rename(backupProfiles, targetProfiles)
			} else {
				_ = os.RemoveAll(targetProfiles)
			}
			if hadIndex {
				_ = os.Rename(backupIndex, targetIndex)
			} else {
				_ = os.Remove(targetIndex)
			}
			if hadCommit {
				_ = os.Rename(backupCommit, targetCommit)
			} else {
				_ = os.Remove(targetCommit)
			}
		} else {
			_ = os.RemoveAll(backupProfiles)
			_ = os.Remove(backupIndex)
			_ = os.Remove(backupCommit)
		}
	}()

	if _, err := os.Lstat(targetProfiles); err == nil {
		if err := os.Rename(targetProfiles, backupProfiles); err != nil {
			return fmt.Errorf("profile: rotate previous candidate profiles: %w", err)
		}
		hadProfiles = true
	}
	if _, err := os.Lstat(targetIndex); err == nil {
		if err := os.Rename(targetIndex, backupIndex); err != nil {
			return fmt.Errorf("profile: rotate previous candidate index: %w", err)
		}
		hadIndex = true
	}
	if _, err := os.Lstat(targetCommit); err == nil {
		if err := os.Rename(targetCommit, backupCommit); err != nil {
			return fmt.Errorf("profile: rotate previous commit marker: %w", err)
		}
		hadCommit = true
	}

	if err := os.Rename(filepath.Join(stageDir, "profiles"), targetProfiles); err != nil {
		return fmt.Errorf("profile: publish staged profiles: %w", err)
	}

	idxBytes, err := os.ReadFile(filepath.Join(stageDir, profileIndexName))
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(targetIndex, idxBytes); err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(targetIndex+".bak", idxBytes); err != nil {
		return err
	}

	if sp := filepath.Join(stageDir, "orca-usage-worktree-history.json"); fileExistsRegular(sp) {
		raw, rErr := os.ReadFile(sp)
		if rErr != nil {
			return rErr
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(candRoot, "orca-usage-worktree-history.json"), raw); err != nil {
			return err
		}
	}
	for _, dbName := range []string{"agent-session-domain.db", "agent-session-journal.db", "orchestration.db"} {
		if sp := filepath.Join(stageDir, dbName); fileExistsRegular(sp) {
			dstDB := filepath.Join(candRoot, dbName)
			_ = os.Remove(dstDB)
			_ = os.Remove(dstDB + "-wal")
			_ = os.Remove(dstDB + "-shm")
			if err := os.Rename(sp, dstDB); err != nil {
				return fmt.Errorf("profile: publish %s: %w", dbName, err)
			}
			if err := orcad.RestrictPathOwnerOnly(dstDB, false); err != nil {
				return err
			}
		}
	}
	for _, dirName := range []string{"terminal-history", "agent-session-attachments"} {
		if st, err := os.Lstat(filepath.Join(stageDir, dirName)); err == nil && st.IsDir() {
			_ = os.RemoveAll(filepath.Join(candRoot, dirName))
			if err := os.Rename(filepath.Join(stageDir, dirName), filepath.Join(candRoot, dirName)); err != nil {
				return fmt.Errorf("profile: publish %s: %w", dirName, err)
			}
		}
	}

	for _, outFile := range outgoingCatalogMembers {
		if sp := filepath.Join(stageDir, outFile); fileExistsRegular(sp) {
			raw, rErr := os.ReadFile(sp)
			if rErr != nil {
				return rErr
			}
			if err := orcad.WritePrivateFileAtomic(filepath.Join(candRoot, outFile), raw); err != nil {
				return err
			}
		}
	}
	if st, err := os.Lstat(filepath.Join(stageDir, CutoverRollbackDirName)); err == nil && st.IsDir() {
		dstRollback := filepath.Join(candRoot, CutoverRollbackDirName)
		_ = os.RemoveAll(dstRollback)
		if err := os.Rename(filepath.Join(stageDir, CutoverRollbackDirName), dstRollback); err != nil {
			return fmt.Errorf("profile: publish cutover rollback archive: %w", err)
		}
		for _, inFile := range incomingIdentityMembers {
			if sp := filepath.Join(stageDir, inFile); fileExistsRegular(sp) {
				raw, rErr := os.ReadFile(sp)
				if rErr != nil {
					return rErr
				}
				if err := orcad.WritePrivateFileAtomic(filepath.Join(candRoot, inFile), raw); err != nil {
					return err
				}
			} else {
				// Remove stale pre-cutover candidate identity member (e.g. temporary `mobile-ws-fallback-port.json`)
				// when source Orca did not carry that file (e.g. source used default port 6768)!
				_ = os.Remove(filepath.Join(candRoot, inFile))
			}
		}
	}

	commitBytes, err := json.MarshalIndent(commit, "", "  ")
	if err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(targetCommit, commitBytes); err != nil {
		return err
	}
	return nil
}

func sweepInterruptedStagingDirs(candRoot string) {
	entries, err := os.ReadDir(candRoot)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), ".import-staging-") {
			_ = os.RemoveAll(filepath.Join(candRoot, e.Name()))
		}
	}
}
