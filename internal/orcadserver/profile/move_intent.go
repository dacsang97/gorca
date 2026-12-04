package profile

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	moveIntentFilenameRe = regexp.MustCompile(`^[0-9a-f-]{36}\.json$`)
	moveHashHex64Re      = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type moveIntentV1 struct {
	Version                int    `json:"version"`
	ID                     string `json:"id"`
	SourceProfileID        string `json:"sourceProfileId"`
	TargetProfileID        string `json:"targetProfileId"`
	ExpectedSourceRevision int64  `json:"expectedSourceRevision"`
	ExpectedTargetRevision int64  `json:"expectedTargetRevision"`
	SourceBeforeHash       string `json:"sourceBeforeHash"`
	TargetBeforeHash       string `json:"targetBeforeHash"`
	SourceAfterHash        string `json:"sourceAfterHash"`
	TargetAfterHash        string `json:"targetAfterHash"`
	SourceAfterJSON        string `json:"sourceAfterJson"`
	TargetAfterJSON        string `json:"targetAfterJson"`
}

type moveDomainHash struct {
	Domain string `json:"domain"`
	Hash   string `json:"hash"`
}

type moveDomainReplacement struct {
	Domain  string  `json:"domain"`
	Payload *string `json:"payload"`
}

type moveDomainChanges struct {
	ExpectedRevision int64                   `json:"expectedRevision"`
	Before           []moveDomainHash        `json:"before"`
	AfterHash        string                  `json:"afterHash"`
	Replacements     []moveDomainReplacement `json:"replacements"`
}

type moveIntentV2 struct {
	Version         int               `json:"version"`
	ID              string            `json:"id"`
	SourceProfileID string            `json:"sourceProfileId"`
	TargetProfileID string            `json:"targetProfileId"`
	Source          moveDomainChanges `json:"source"`
	Target          moveDomainChanges `json:"target"`
}

// ComputeMoveDomainsV2Fingerprint computes `sha256("orca-profile-move-domains-v2:" + JSON.stringify(sortedPairs))`
// matching upstream `profile-project-domain-changes.ts` byte-for-byte.
func ComputeMoveDomainsV2Fingerprint(domainHashes map[string]string) string {
	keys := make([]string, 0, len(domainHashes))
	for k := range domainHashes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pairs := make([][2]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, [2]string{k, domainHashes[k]})
	}
	encoded, _ := json.Marshal(pairs)
	return digest(append([]byte("orca-profile-move-domains-v2:"), encoded...))
}

func recoverPendingMovesOnStagedRoot(ctx context.Context, sourceRoot, stagedRoot string) error {
	intentsDir := filepath.Join(sourceRoot, "profile-move-intents")
	entries, err := os.ReadDir(intentsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("profile: read profile-move-intents: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !moveIntentFilenameRe.MatchString(e.Name()) {
			return fmt.Errorf("profile: invalid move intent entry: %s", e.Name())
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(intentsDir, name))
		if err != nil {
			return fmt.Errorf("profile: read move intent %s: %w", name, err)
		}
		expectedID := strings.TrimSuffix(name, ".json")
		if err := applySingleMoveIntentOnStagedRoot(ctx, stagedRoot, expectedID, raw); err != nil {
			return err
		}
	}
	return nil
}

func applySingleMoveIntentOnStagedRoot(ctx context.Context, stagedRoot, expectedID string, raw []byte) error {
	var header struct {
		Version         int    `json:"version"`
		ID              string `json:"id"`
		SourceProfileID string `json:"sourceProfileId"`
		TargetProfileID string `json:"targetProfileId"`
	}
	if json.Unmarshal(raw, &header) != nil || header.ID != expectedID ||
		!profileIDPattern.MatchString(header.SourceProfileID) ||
		!profileIDPattern.MatchString(header.TargetProfileID) ||
		header.SourceProfileID == header.TargetProfileID {
		return fmt.Errorf("profile: malformed move intent %s", expectedID)
	}

	srcDBPath := filepath.Join(stagedRoot, "profiles", header.SourceProfileID, profileDatabase)
	dstDBPath := filepath.Join(stagedRoot, "profiles", header.TargetProfileID, profileDatabase)
	if !fileExistsRegular(srcDBPath) || !fileExistsRegular(dstDBPath) {
		return fmt.Errorf("profile: move intent %s references missing SQLite participant profile", expectedID)
	}

	switch header.Version {
	case 2:
		var v2 moveIntentV2
		if json.Unmarshal(raw, &v2) != nil {
			return fmt.Errorf("profile: malformed v2 move intent %s", expectedID)
		}
		if err := validateV2DomainChanges(v2.Source); err != nil {
			return fmt.Errorf("profile: invalid v2 move intent %s source changes: %w", expectedID, err)
		}
		if err := validateV2DomainChanges(v2.Target); err != nil {
			return fmt.Errorf("profile: invalid v2 move intent %s target changes: %w", expectedID, err)
		}
		return replayMoveIntentV2(ctx, srcDBPath, dstDBPath, v2)
	case 1:
		var v1 moveIntentV1
		if json.Unmarshal(raw, &v1) != nil {
			return fmt.Errorf("profile: malformed v1 move intent %s", expectedID)
		}
		if err := validateV1MoveIntent(v1); err != nil {
			return fmt.Errorf("profile: invalid v1 move intent %s: %w", expectedID, err)
		}
		return replayMoveIntentV1(ctx, srcDBPath, dstDBPath, v1)
	default:
		return fmt.Errorf("profile: unsupported move intent version %d (%s)", header.Version, expectedID)
	}
}

func validateV2DomainChanges(changes moveDomainChanges) error {
	if changes.ExpectedRevision < 0 || len(changes.Replacements) == 0 || !moveHashHex64Re.MatchString(changes.AfterHash) {
		return errors.New("malformed revision, replacements, or afterHash")
	}
	beforeMap := make(map[string]string, len(changes.Before))
	for _, b := range changes.Before {
		if b.Domain == "" || !moveHashHex64Re.MatchString(b.Hash) || beforeMap[b.Domain] != "" {
			return errors.New("malformed before domain manifest")
		}
		beforeMap[b.Domain] = b.Hash
	}
	simAfter := make(map[string]string, len(beforeMap))
	for k, v := range beforeMap {
		simAfter[k] = v
	}
	seenRep := make(map[string]bool, len(changes.Replacements))
	for _, r := range changes.Replacements {
		if r.Domain == "" || seenRep[r.Domain] {
			return errors.New("malformed replacement domain")
		}
		seenRep[r.Domain] = true
		if r.Payload == nil {
			delete(simAfter, r.Domain)
		} else {
			if !json.Valid([]byte(*r.Payload)) {
				return fmt.Errorf("invalid replacement JSON for %s", r.Domain)
			}
			simAfter[r.Domain] = digest([]byte(*r.Payload))
		}
	}
	beforeFP := ComputeMoveDomainsV2Fingerprint(beforeMap)
	afterFP := ComputeMoveDomainsV2Fingerprint(simAfter)
	if afterFP != changes.AfterHash || beforeFP == changes.AfterHash {
		return errors.New("domain changes do not match their fingerprint")
	}
	return nil
}

func validateV1MoveIntent(v1 moveIntentV1) error {
	if v1.ExpectedSourceRevision < 0 || v1.ExpectedTargetRevision < 0 ||
		!moveHashHex64Re.MatchString(v1.SourceBeforeHash) ||
		!moveHashHex64Re.MatchString(v1.TargetBeforeHash) ||
		!moveHashHex64Re.MatchString(v1.SourceAfterHash) ||
		!moveHashHex64Re.MatchString(v1.TargetAfterHash) ||
		v1.SourceBeforeHash == v1.SourceAfterHash ||
		v1.TargetBeforeHash == v1.TargetAfterHash {
		return errors.New("malformed v1 hashes or revisions")
	}
	if digest([]byte(v1.SourceAfterJSON)) != v1.SourceAfterHash || digest([]byte(v1.TargetAfterJSON)) != v1.TargetAfterHash {
		return errors.New("v1 afterJson payload does not match afterHash")
	}
	return nil
}

func replayMoveIntentV2(ctx context.Context, srcDBPath, dstDBPath string, v2 moveIntentV2) error {
	srcRev, srcHashes, err := readStagedProfileDomainHashes(ctx, srcDBPath)
	if err != nil {
		return err
	}
	dstRev, dstHashes, err := readStagedProfileDomainHashes(ctx, dstDBPath)
	if err != nil {
		return err
	}

	srcBefore := matchesV2Before(srcRev, srcHashes, v2.Source)
	srcAfter := ComputeMoveDomainsV2Fingerprint(srcHashes) == v2.Source.AfterHash && srcRev == v2.Source.ExpectedRevision+1
	dstBefore := matchesV2Before(dstRev, dstHashes, v2.Target)
	dstAfter := ComputeMoveDomainsV2Fingerprint(dstHashes) == v2.Target.AfterHash && dstRev == v2.Target.ExpectedRevision+1

	switch {
	case srcAfter && dstAfter:
		return nil // Both already committed.
	case srcBefore && dstBefore:
		return nil // Neither committed; safe no-op.
	case srcBefore && dstAfter:
		// Target committed, source did not yet commit: replay source replacements onto staged source DB!
		if err := applyV2DomainChanges(ctx, srcDBPath, v2.Source); err != nil {
			return err
		}
		_, updatedHashes, err := readStagedProfileDomainHashes(ctx, srcDBPath)
		if err != nil {
			return err
		}
		if ComputeMoveDomainsV2Fingerprint(updatedHashes) != v2.Source.AfterHash {
			return fmt.Errorf("profile: replayed move intent %s source fingerprint mismatch", v2.ID)
		}
		return nil
	case srcBefore && !dstAfter && !dstBefore:
		return fmt.Errorf("profile: move intent %s aborted (unrecognized target profile state)", v2.ID)
	case dstAfter && !srcAfter:
		return fmt.Errorf("profile: move intent %s conflicts with a concurrent source profile write", v2.ID)
	case srcAfter && dstBefore:
		return fmt.Errorf("profile: move intent %s invalid (source committed without target commit)", v2.ID)
	default:
		return fmt.Errorf("profile: move intent %s aborted (unrecognized participant state)", v2.ID)
	}
}

func matchesV2Before(rev int64, actualHashes map[string]string, changes moveDomainChanges) bool {
	if rev != changes.ExpectedRevision {
		return false
	}
	beforeMap := make(map[string]string, len(changes.Before))
	for _, item := range changes.Before {
		beforeMap[item.Domain] = item.Hash
	}
	return ComputeMoveDomainsV2Fingerprint(actualHashes) == ComputeMoveDomainsV2Fingerprint(beforeMap)
}

func applyV2DomainChanges(ctx context.Context, dbPath string, changes moveDomainChanges) error {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var revStr string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&revStr); err != nil {
		return err
	}
	curRev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || curRev != changes.ExpectedRevision {
		return fmt.Errorf("profile: expected revision %d, got %d", changes.ExpectedRevision, curRev)
	}
	nextRev := curRev + 1
	nowMS := time.Now().UnixMilli()

	for _, rep := range changes.Replacements {
		if rep.Payload == nil {
			if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_documents WHERE domain = ?`, rep.Domain); err != nil {
				return err
			}
		} else {
			if !json.Valid([]byte(*rep.Payload)) {
				return fmt.Errorf("profile: invalid replacement JSON for %s", rep.Domain)
			}
			h := digest([]byte(*rep.Payload))
			if _, err := tx.ExecContext(ctx, `
INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash)
VALUES(?,?,1,?,?,?)
ON CONFLICT(domain) DO UPDATE SET payload=excluded.payload,revision=excluded.revision,updated_at=excluded.updated_at,content_hash=excluded.content_hash`,
				rep.Domain, *rep.Payload, nextRev, nowMS, h); err != nil {
				return err
			}
		}
		if err := clearSplitDomainPartsTx(ctx, tx, rep.Domain); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile_state_meta SET value = ? WHERE key = 'revision'`, strconv.FormatInt(nextRev, 10)); err != nil {
		return err
	}
	return tx.Commit()
}

func replayMoveIntentV1(ctx context.Context, srcDBPath, dstDBPath string, v1 moveIntentV1) error {
	srcRev, srcCompactHash, err := readStagedCompactSnapshotHash(ctx, srcDBPath)
	if err != nil {
		return err
	}
	dstRev, dstCompactHash, err := readStagedCompactSnapshotHash(ctx, dstDBPath)
	if err != nil {
		return err
	}

	srcBefore := srcRev == v1.ExpectedSourceRevision && srcCompactHash == v1.SourceBeforeHash
	srcAfter := srcRev == v1.ExpectedSourceRevision+1 && srcCompactHash == v1.SourceAfterHash
	dstBefore := dstRev == v1.ExpectedTargetRevision && dstCompactHash == v1.TargetBeforeHash
	dstAfter := dstRev == v1.ExpectedTargetRevision+1 && dstCompactHash == v1.TargetAfterHash

	switch {
	case srcAfter && dstAfter:
		return nil
	case srcBefore && dstBefore:
		return nil
	case srcBefore && dstAfter:
		if err := replaceAllDomainsFromSnapshotJSON(ctx, srcDBPath, v1.ExpectedSourceRevision, v1.SourceAfterJSON); err != nil {
			return err
		}
		_, updatedHash, err := readStagedCompactSnapshotHash(ctx, srcDBPath)
		if err != nil || updatedHash != v1.SourceAfterHash {
			return fmt.Errorf("profile: v1 move intent %s source afterHash mismatch", v1.ID)
		}
		return nil
	case srcBefore && !dstAfter && !dstBefore:
		return fmt.Errorf("profile: v1 move intent %s aborted (unrecognized target profile state)", v1.ID)
	case dstAfter && !srcAfter:
		return fmt.Errorf("profile: v1 move intent %s conflicts with a concurrent source profile write", v1.ID)
	case srcAfter && dstBefore:
		return fmt.Errorf("profile: v1 move intent %s invalid (source committed without target commit)", v1.ID)
	default:
		return fmt.Errorf("profile: v1 move intent %s aborted (unrecognized participant state)", v1.ID)
	}
}

func readStagedProfileDomainHashes(ctx context.Context, dbPath string) (int64, map[string]string, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return 0, nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, _ = db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout))
	var revStr string
	if err := db.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&revStr); err != nil {
		return 0, nil, err
	}
	rev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil {
		return 0, nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT domain, content_hash FROM profile_state_documents`)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	out := make(map[string]string)
	for rows.Next() {
		var d, h string
		if err := rows.Scan(&d, &h); err != nil {
			return 0, nil, err
		}
		out[d] = h
	}
	return rev, out, rows.Err()
}

func readStagedCompactSnapshotHash(ctx context.Context, dbPath string) (int64, string, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return 0, "", err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, _ = db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout))
	var revStr string
	if err := db.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&revStr); err != nil {
		return 0, "", err
	}
	rev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil {
		return 0, "", err
	}
	rows, err := db.QueryContext(ctx, `SELECT domain, payload FROM profile_state_documents ORDER BY rowid`)
	if err != nil {
		return 0, "", err
	}
	defer rows.Close()
	var sb strings.Builder
	sb.WriteByte('{')
	first := true
	for rows.Next() {
		var d, p string
		if err := rows.Scan(&d, &p); err != nil {
			return 0, "", err
		}
		if !first {
			sb.WriteByte(',')
		}
		first = false
		dk, _ := json.Marshal(d)
		sb.Write(dk)
		sb.WriteByte(':')
		sb.WriteString(p)
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	sb.WriteByte('}')
	return rev, digest([]byte(sb.String())), nil
}

func replaceAllDomainsFromSnapshotJSON(ctx context.Context, dbPath string, expectedRev int64, rawJSON string) error {
	var top map[string]json.RawMessage
	if json.Unmarshal([]byte(rawJSON), &top) != nil {
		return errors.New("profile: invalid v1 sourceAfterJson")
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = "+strconv.Itoa(profileBusyTimeout)); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var revStr string
	if err := tx.QueryRowContext(ctx, `SELECT value FROM profile_state_meta WHERE key = 'revision'`).Scan(&revStr); err != nil {
		return err
	}
	curRev, err := strconv.ParseInt(revStr, 10, 64)
	if err != nil || curRev != expectedRev {
		return fmt.Errorf("profile: expected revision %d, got %d", expectedRev, curRev)
	}

	nextRev := expectedRev + 1
	nowMS := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_documents`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_automation_runs`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_automation_runs_meta`); err != nil {
		return err
	}
	if err := clearAllDocumentPartsTablesTx(ctx, tx); err != nil {
		return err
	}

	keys := make([]string, 0, len(top))
	for k := range top {
		if k != "schemaVersion" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		payload := string(top[k])
		if _, err := tx.ExecContext(ctx, `INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,?,?,?)`,
			k, payload, nextRev, nowMS, digest(top[k])); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE profile_state_meta SET value = ? WHERE key = 'revision'`, strconv.FormatInt(nextRev, 10)); err != nil {
		return err
	}
	return tx.Commit()
}

func clearSplitDomainPartsTx(ctx context.Context, tx *sql.Tx, domain string) error {
	if domain == "automationRuns" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_automation_runs`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_automation_runs_meta WHERE domain = 'automationRuns'`); err != nil {
			return err
		}
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('profile_state_document_parts','profile_state_document_parts_meta')`).Scan(&count); err != nil {
		return err
	}
	if count == 2 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_document_parts WHERE domain = ?`, domain); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_document_parts_meta WHERE domain = ?`, domain); err != nil {
			return err
		}
	}
	return nil
}

func clearAllDocumentPartsTablesTx(ctx context.Context, tx *sql.Tx) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('profile_state_document_parts','profile_state_document_parts_meta')`).Scan(&count); err != nil {
		return err
	}
	if count == 2 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_document_parts`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM profile_state_document_parts_meta`); err != nil {
			return err
		}
	}
	return nil
}
