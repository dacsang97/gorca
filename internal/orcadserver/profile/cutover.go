package profile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
)

const (
	CutoverRollbackDirName   = "source-cutover-rollback"
	CutoverJournalFileName   = "cutover-journal.json"
	PreparedRotationFileName = "prepared-source-rotation.json"
)

var (
	ErrSourcePtyBusy                  = errors.New("profile: source Orca terminal daemon still owns active sessions; close active terminals and retry cutover")
	ErrRollbackPostCutoverWritesExist = errors.New("profile: refusing rollback because workspace data was modified in Gorca after cutover; Go state preserved")
	ErrAmbiguousCutoverOwner          = errors.New("profile: cutover journal owner mismatch on source Orca; refusing ambiguous recovery")

	journalMu sync.Mutex
)

var incomingIdentityMembers = []string{
	paired.KeypairFileName,
	paired.DevicesFileName,
	paired.HostInstallationFileName,
	paired.HostInstanceFileName,
	paired.FallbackPortFileName,
	paired.NetworkSourcePolicyFileName,
	paired.RelayRevokeOutboxFileName,
	paired.AltRelayRevokeOutboxFileName,
	paired.PushUnregisterOutboxFileName,
	paired.RelayedPhoneServersFileName,
}

var outgoingCatalogMembers = []string{
	"orca-environments.json",
	"orca-environment-sidecar.json",
	"wsl-host-deployments.json",
	"remote-runtime-e2ee-v2-hosts.json",
}

// SourcePtyRetirementRecord records verified retirement or clean-exit proof for source Orca's PTY daemon.
type SourcePtyRetirementRecord struct {
	Outcome          string `json:"outcome"`
	CheckedProtocols []int  `json:"checkedProtocols"`
	VerifiedAt       string `json:"verifiedAt"`
}

// CutoverJournal tracks durable transaction state across activation, crash recovery, post-cutover writes, and rollback.
type CutoverJournal struct {
	SchemaVersion                     int                       `json:"schemaVersion"`
	TransactionID                     string                    `json:"transactionId"`
	Intent                            string                    `json:"intent"` // "activate" | "rollback"
	State                             string                    `json:"state"`  // "prepared" | "source_fencing" | "committed" | "rolled_back" | "aborted"
	SourceRoot                        string                    `json:"sourceRoot"`
	CandidateRoot                     string                    `json:"candidateRoot"`
	SourceGenerationHash              string                    `json:"sourceGenerationHash"`
	TargetGenerationID                string                    `json:"targetGenerationId"`
	TransferredHostPublicKeyB64       string                    `json:"transferredHostPublicKeyB64,omitempty"`
	ExpectedRotatedSourcePublicKeyB64 string                    `json:"expectedRotatedSourcePublicKeyB64,omitempty"`
	SourcePtyRetirement               SourcePtyRetirementRecord `json:"sourcePtyRetirement"`
	PostActivationMutations           int                       `json:"postActivationMutations"`
	MutationKinds                     []string                  `json:"mutationKinds,omitempty"`
	UpdatedAt                         string                    `json:"updatedAt"`
}

// CutoverRollbackEntry records one backed-up source identity or cloud-session file in `manifest.json`.
type CutoverRollbackEntry struct {
	RelPath string `json:"relPath"`
	Existed bool   `json:"existed"`
	SHA256  string `json:"sha256,omitempty"`
}

// CutoverRollbackManifest is written atomically inside `<candRoot>/source-cutover-rollback/manifest.json`
// BEFORE source Orca's host identity is rotated or its cloud session is detached.
type CutoverRollbackManifest struct {
	SchemaVersion int                    `json:"schemaVersion"`
	GenerationID  string                 `json:"generationId"`
	SourceRoot    string                 `json:"sourceRoot"`
	CreatedAt     string                 `json:"createdAt"`
	Entries       []CutoverRollbackEntry `json:"entries"`
}

// RetireSourceTerminalDaemons inspects `<sourceRoot>/daemon/daemon-v{67..63}.{pid,token,sock}`
// (and Windows `\\.\pipe\orca-terminal-host-v<ver>-<sha256(runtimeDir)[:12]>`) matching stock Orca:
//   - If already exited (no live matching process), records `already_exited` without waiting for an impossible ACK.
//   - If live and idle, authenticates paired `control`+`stream` with the same client ID, sends `shutdownIfIdle`,
//     verifies `retiring: true` from the expected daemon identity, and waits until the process exits (`retired_idle`).
//   - If live and busy (owns active shells/relays), aborts cutover cleanly with `ErrSourcePtyBusy`!
//
// Optional aliasRoots (such as an unexpanded Windows 8.3 short path or symlink path passed before EvalSymlinks)
// are also probed when deriving hashed socket/pipe endpoints, because stock Node Orca hashes its raw stateDir string.
func RetireSourceTerminalDaemons(ctx context.Context, sourceRoot string, aliasRoots ...string) (SourcePtyRetirementRecord, error) {
	runtimeDir := filepath.Join(sourceRoot, "daemon")
	aliasRuntimeDirs := make([]string, 0, len(aliasRoots))
	for _, a := range aliasRoots {
		if strings.TrimSpace(a) == "" {
			continue
		}
		ad := filepath.Join(a, "daemon")
		if ad != runtimeDir && !slices.Contains(aliasRuntimeDirs, ad) {
			aliasRuntimeDirs = append(aliasRuntimeDirs, ad)
		}
	}
	protocols, err := discoverSourceDaemonProtocols(runtimeDir, aliasRuntimeDirs...)
	if err != nil {
		return SourcePtyRetirementRecord{}, err
	}
	overallOutcome := string(ptyhost.RetirementAlreadyExited)

	for _, ver := range protocols {
		pidPath := filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.pid", ver))
		tokenPath := filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.token", ver))
		endpoint := selectStockDaemonEndpoint(runtimeDir, aliasRuntimeDirs, ver)

		if ver < 63 {
			// Legacy pre-v63 daemon files discovered: verify dead, otherwise fail closed!
			outcome, lErr := ptyhost.CoordinateDaemonRetirement(ctx, ver, endpoint, tokenPath, pidPath)
			if lErr != nil || outcome != ptyhost.RetirementAlreadyExited {
				return SourcePtyRetirementRecord{}, fmt.Errorf("profile: unsupported live legacy source PTY daemon v%d; quit Orca terminals before cutover", ver)
			}
			continue
		}

		outcome, err := ptyhost.CoordinateDaemonRetirement(ctx, ver, endpoint, tokenPath, pidPath)
		if err != nil {
			return SourcePtyRetirementRecord{}, fmt.Errorf("profile: retire source PTY daemon v%d: %w", ver, err)
		}
		switch outcome {
		case ptyhost.RetirementDeferredBusy:
			return SourcePtyRetirementRecord{}, fmt.Errorf("%w (protocol v%d)", ErrSourcePtyBusy, ver)
		case ptyhost.RetirementRetiredIdle:
			overallOutcome = string(ptyhost.RetirementRetiredIdle)
		}
	}
	return SourcePtyRetirementRecord{
		Outcome:          overallOutcome,
		CheckedProtocols: protocols,
		VerifiedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

// ForceRetireSourceTerminalDaemons retires all discovered source PTY daemons on `<sourceRoot>/daemon`,
// closing active shells and terminating stubborn verified `orca-terminal-host` helper processes when
// the user explicitly requests quitting Orca and its background terminals.
func ForceRetireSourceTerminalDaemons(ctx context.Context, sourceRoot string, aliasRoots ...string) (SourcePtyRetirementRecord, error) {
	runtimeDir := filepath.Join(sourceRoot, "daemon")
	aliasRuntimeDirs := make([]string, 0, len(aliasRoots))
	for _, a := range aliasRoots {
		if strings.TrimSpace(a) == "" {
			continue
		}
		ad := filepath.Join(a, "daemon")
		if ad != runtimeDir && !slices.Contains(aliasRuntimeDirs, ad) {
			aliasRuntimeDirs = append(aliasRuntimeDirs, ad)
		}
	}
	protocols, err := discoverSourceDaemonProtocols(runtimeDir, aliasRuntimeDirs...)
	if err != nil {
		return SourcePtyRetirementRecord{}, err
	}
	overallOutcome := string(ptyhost.RetirementAlreadyExited)
	for _, ver := range protocols {
		pidPath := filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.pid", ver))
		tokenPath := filepath.Join(runtimeDir, fmt.Sprintf("daemon-v%d.token", ver))
		endpoint := selectStockDaemonEndpoint(runtimeDir, aliasRuntimeDirs, ver)
		outcome, fErr := ptyhost.ForceRetireDaemon(ctx, ver, endpoint, tokenPath, pidPath)
		if fErr != nil {
			return SourcePtyRetirementRecord{}, fmt.Errorf("profile: force-retire source PTY daemon v%d: %w", ver, fErr)
		}
		if outcome == ptyhost.RetirementDeferredBusy {
			return SourcePtyRetirementRecord{}, fmt.Errorf("%w (protocol v%d)", ErrSourcePtyBusy, ver)
		}
		if outcome == ptyhost.RetirementRetiredIdle {
			overallOutcome = string(ptyhost.RetirementRetiredIdle)
		}
	}
	return SourcePtyRetirementRecord{
		Outcome:          overallOutcome,
		CheckedProtocols: protocols,
		VerifiedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

// QuitSourceOrcaResult summarizes verified source Orca processes and terminal daemons retired by QuitSourceOrca.
type QuitSourceOrcaResult struct {
	OK               bool   `json:"ok"`
	SourceRoot       string `json:"sourceRoot"`
	StoppedProcesses int    `json:"stoppedProcesses"`
	TerminalsOutcome string `json:"terminalsOutcome"`
}

func isRecognizedOrcaProfileDir(realDir string) bool {
	for _, marker := range []string{
		profileIndexName,
		legacyStateFile,
		".profile-state-access",
		orcad.OrcadLockFileName,
		"orca-runtime.json",
		"daemon",
	} {
		if _, err := os.Lstat(filepath.Join(realDir, marker)); err == nil {
			return true
		}
	}
	return false
}

// QuitSourceOrca gracefully closes and, if still alive (e.g. minimized to the Windows system tray),
// terminates verified source Orca processes (`Orca.exe`, detached `orcad`, browser sidecars, and
// optionally active `orca-terminal-host` daemons) owning sourceRoot without touching unrelated apps.
func QuitSourceOrca(ctx context.Context, sourceRoot string, closeTerminals bool) (*QuitSourceOrcaResult, error) {
	if strings.TrimSpace(sourceRoot) == "" {
		return nil, errors.New("profile: sourceRoot is required")
	}
	sourceAbs, err := filepath.Abs(sourceRoot)
	if err != nil {
		return nil, err
	}
	sourceReal, err := filepath.EvalSymlinks(sourceAbs)
	if err != nil {
		return nil, fmt.Errorf("profile: resolve source root: %w", err)
	}
	if !isRecognizedOrcaProfileDir(sourceReal) {
		return nil, fmt.Errorf("profile: %s is not a recognized Orca profile directory", sourceReal)
	}

	stopFiles := []string{orcad.StopRequestPath(sourceReal)}
	if sidecarDir := filepath.Join(sourceReal, "browser-sidecar-profile"); sidecarDir != sourceReal {
		if st, sErr := os.Stat(sidecarDir); sErr == nil && st.IsDir() {
			stopFiles = append(stopFiles, orcad.StopRequestPath(sidecarDir))
		}
	}
	for _, sf := range stopFiles {
		_ = orcad.WritePrivateFileAtomic(sf, []byte("stop\n"))
	}
	defer func() {
		for _, sf := range stopFiles {
			_ = os.Remove(sf)
		}
	}()

	roots := orcad.InspectVerifiedProfileProcesses(sourceReal)
	stopped, termErr := orcad.TerminateVerifiedProcessTree(ctx, roots, 1500*time.Millisecond)
	if termErr != nil {
		return nil, termErr
	}

	var (
		ptyRec SourcePtyRetirementRecord
		ptyErr error
	)
	if closeTerminals {
		ptyRec, ptyErr = ForceRetireSourceTerminalDaemons(ctx, sourceReal, sourceRoot, sourceAbs)
	} else {
		ptyRec, ptyErr = RetireSourceTerminalDaemons(ctx, sourceReal, sourceRoot, sourceAbs)
	}
	if ptyErr != nil {
		return nil, ptyErr
	}

	if blockers := orcad.InspectLiveProfileBlockers(sourceReal); len(blockers) > 0 {
		// Second sweep in case a restarting helper grabbed a participant lease during shutdown.
		moreRoots := orcad.InspectVerifiedProfileProcesses(sourceReal)
		if moreStopped, mErr := orcad.TerminateVerifiedProcessTree(ctx, moreRoots, 800*time.Millisecond); mErr == nil {
			stopped += moreStopped
		}
		if blockers = orcad.InspectLiveProfileBlockers(sourceReal); len(blockers) > 0 {
			return nil, &BlockerError{Blockers: blockers}
		}
	}

	return &QuitSourceOrcaResult{
		OK:               true,
		SourceRoot:       sourceReal,
		StoppedProcesses: stopped,
		TerminalsOutcome: ptyRec.Outcome,
	}, nil
}

func discoverSourceDaemonProtocols(runtimeDir string, aliasRuntimeDirs ...string) ([]int, error) {
	seen := map[int]bool{68: true, 67: true, 66: true, 65: true, 64: true, 63: true}
	scanDir := func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("profile: scan source PTY daemon dir %s: %w", dir, err)
		}
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasPrefix(name, "daemon-v") {
				continue
			}
			rest := strings.TrimPrefix(name, "daemon-v")
			dot := strings.IndexByte(rest, '.')
			if dot <= 0 {
				continue
			}
			var ver int
			if _, sErr := fmt.Sscanf(rest[:dot], "%d", &ver); sErr == nil && ver > 0 && ver <= 999 {
				seen[ver] = true
			}
		}
		return nil
	}
	if err := scanDir(runtimeDir); err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		for _, dirToHash := range append([]string{runtimeDir}, aliasRuntimeDirs...) {
			sum := sha256.Sum256([]byte(dirToHash))
			suffix := hex.EncodeToString(sum[:])[:12]
			shortDir := fmt.Sprintf("/tmp/.orca-daemon-%d/%s", os.Getuid(), suffix)
			if err := scanDir(shortDir); err != nil {
				return nil, err
			}
		}
	}
	out := make([]int, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b int) int { return b - a })
	return out, nil
}

func selectStockDaemonEndpoint(runtimeDir string, aliasRuntimeDirs []string, protocolVersion int) string {
	primary := stockDaemonSocketEndpoint(runtimeDir, protocolVersion)
	if stockEndpointExists(primary) {
		return primary
	}
	for _, ad := range aliasRuntimeDirs {
		cand := stockDaemonSocketEndpoint(ad, protocolVersion)
		if cand != primary && stockEndpointExists(cand) {
			return cand
		}
	}
	if runtime.GOOS != "windows" && protocolVersion >= 68 {
		for _, dir := range append([]string{runtimeDir}, aliasRuntimeDirs...) {
			plain := filepath.Join(dir, "daemon.sock")
			if stockEndpointExists(plain) {
				return plain
			}
			sum := sha256.Sum256([]byte(dir))
			suffix := hex.EncodeToString(sum[:])[:12]
			shortPlain := fmt.Sprintf("/tmp/.orca-daemon-%d/%s/daemon.sock", os.Getuid(), suffix)
			if stockEndpointExists(shortPlain) {
				return shortPlain
			}
		}
	}
	return primary
}

func stockEndpointExists(endpoint string) bool {
	if runtime.GOOS == "windows" {
		_, err := os.Stat(endpoint)
		return err == nil || !errors.Is(err, os.ErrNotExist)
	}
	_, err := os.Lstat(endpoint)
	return err == nil || !errors.Is(err, os.ErrNotExist)
}

func stockDaemonSocketEndpoint(runtimeDir string, protocolVersion int) string {
	sum := sha256.Sum256([]byte(runtimeDir))
	suffix := hex.EncodeToString(sum[:])[:12]
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`\\.\pipe\orca-terminal-host-v%d-%s`, protocolVersion, suffix)
	}
	sockName := fmt.Sprintf("daemon-v%d.sock", protocolVersion)
	preferred := filepath.Join(runtimeDir, sockName)
	maxBytes := 107
	if runtime.GOOS == "darwin" {
		maxBytes = 103
	}
	if len([]byte(preferred)) <= maxBytes {
		return preferred
	}
	return fmt.Sprintf("/tmp/.orca-daemon-%d/%s/%s", os.Getuid(), suffix, sockName)
}

func ReadCutoverJournal(candidateRoot string) (*CutoverJournal, error) {
	raw, err := os.ReadFile(filepath.Join(candidateRoot, CutoverJournalFileName))
	if err != nil {
		return nil, err
	}
	var j CutoverJournal
	if err := json.Unmarshal(raw, &j); err != nil || j.SchemaVersion != 1 || j.TransactionID == "" {
		return nil, errors.New("profile: malformed cutover-journal.json")
	}
	return &j, nil
}

type cutoverJournalCacheEntry struct {
	txID       string
	modNano    int64
	recordedWS bool
}

var cutoverJournalCache = make(map[string]cutoverJournalCacheEntry)

func canonicalJournalRoot(candidateRoot string) string {
	if abs, err := filepath.Abs(candidateRoot); err == nil {
		return abs
	}
	return filepath.Clean(candidateRoot)
}

func writeCutoverJournal(candidateRoot string, j *CutoverJournal) error {
	j.SchemaVersion = 1
	j.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(candidateRoot, CutoverJournalFileName)
	if err := orcad.WritePrivateFileAtomic(path, b); err != nil {
		return err
	}
	key := canonicalJournalRoot(candidateRoot)
	var modNano int64
	if st, sErr := os.Stat(path); sErr == nil {
		modNano = st.ModTime().UnixNano()
	}
	if j.State == "committed" && j.PostActivationMutations > 0 && slices.Contains(j.MutationKinds, "workspace_mutated") {
		cutoverJournalCache[key] = cutoverJournalCacheEntry{
			txID:       j.TransactionID,
			modNano:    modNano,
			recordedWS: true,
		}
	} else {
		delete(cutoverJournalCache, key)
	}
	return nil
}

// RecordPostCutoverMutation records any post-activation mutation (workspace edit, device revoke, grant change,
// key rotation, ticket exchange, or relay revoke) in `cutover-journal.json` so rollback never resurrects
// revoked grants or silently discards Go workspace writes.
func RecordPostCutoverMutation(candidateRoot, kind string) {
	if strings.TrimSpace(candidateRoot) == "" || strings.TrimSpace(kind) == "" {
		return
	}
	journalMu.Lock()
	defer journalMu.Unlock()

	key := canonicalJournalRoot(candidateRoot)
	if kind == "workspace_mutated" {
		if entry, ok := cutoverJournalCache[key]; ok && entry.recordedWS {
			path := filepath.Join(candidateRoot, CutoverJournalFileName)
			if st, err := os.Stat(path); err == nil && st.ModTime().UnixNano() == entry.modNano {
				return
			}
			delete(cutoverJournalCache, key)
		}
	}

	j, err := ReadCutoverJournal(candidateRoot)
	if err != nil || j.State != "committed" {
		delete(cutoverJournalCache, key)
		return
	}
	if kind == "workspace_mutated" && j.PostActivationMutations > 0 && slices.Contains(j.MutationKinds, "workspace_mutated") {
		var modNano int64
		if st, sErr := os.Stat(filepath.Join(candidateRoot, CutoverJournalFileName)); sErr == nil {
			modNano = st.ModTime().UnixNano()
		}
		cutoverJournalCache[key] = cutoverJournalCacheEntry{
			txID:       j.TransactionID,
			modNano:    modNano,
			recordedWS: true,
		}
		return
	}
	j.PostActivationMutations++
	if !slices.Contains(j.MutationKinds, kind) {
		j.MutationKinds = append(j.MutationKinds, kind)
	}
	_ = writeCutoverJournal(candidateRoot, j)
}

// ReconcilePendingCutoverJournal recovers any interrupted cutover or rollback transaction on startup
// BEFORE opening listeners or accepting writes. Fails closed if source ownership is ambiguous.
func ReconcilePendingCutoverJournal(ctx context.Context, candidateRoot string) error {
	journalMu.Lock()
	defer journalMu.Unlock()

	candAbs, err := filepath.Abs(candidateRoot)
	if err != nil {
		return err
	}
	j, err := ReadCutoverJournal(candAbs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if j.State == "committed" || j.State == "rolled_back" || j.State == "aborted" {
		return nil
	}

	if j.Intent == "activate" {
		if !HasCommittedMigration(candAbs) {
			j.State = "aborted"
			return writeCutoverJournal(candAbs, j)
		}
		if strings.TrimSpace(j.SourceRoot) == "" {
			return ErrAmbiguousCutoverOwner
		}
		sourceReal, sErr := filepath.EvalSymlinks(j.SourceRoot)
		if sErr != nil {
			return fmt.Errorf("profile: resolve source root for journal recovery: %w", sErr)
		}
		fence, fErr := orcad.AcquireProfileStateMaintenance(sourceReal)
		if fErr != nil {
			return fmt.Errorf("profile: acquire source maintenance fence for recovery: %w", fErr)
		}
		defer fence.Release()

		srcOrcadLock, lErr := orcad.AcquireOrcadLockUnderMaintenance(sourceReal, "gorca-cutover-recovery")
		if lErr != nil {
			return fmt.Errorf("profile: acquire source orcad.lock for recovery: %w", lErr)
		}
		defer srcOrcadLock.Close()

		// Reconcile any mid-rotation `.next` swap inside sourceReal BEFORE reading public key!
		if rErr := paired.ReconcileHostInstanceIdentity(sourceReal); rErr != nil {
			return fmt.Errorf("profile: reconcile source host instance during recovery: %w", rErr)
		}
		srcPub, exists, rErr := paired.ReadExistingHostPublicKeyB64(sourceReal)
		if rErr != nil {
			return rErr
		}
		alreadyRotated := exists && j.ExpectedRotatedSourcePublicKeyB64 != "" && srcPub == j.ExpectedRotatedSourcePublicKeyB64
		stillTransferred := (exists && srcPub == j.TransferredHostPublicKeyB64) || (!exists && j.TransferredHostPublicKeyB64 == "")
		if !alreadyRotated && !stillTransferred {
			return fmt.Errorf("%w: source pubkey %q matches neither transferred %q nor expected rotated %q",
				ErrAmbiguousCutoverOwner, srcPub, j.TransferredHostPublicKeyB64, j.ExpectedRotatedSourcePublicKeyB64)
		}

		idx, _, _ := readSourceIndexOrLegacy(sourceReal)
		if !alreadyRotated {
			prepRaw, pErr := os.ReadFile(filepath.Join(candAbs, CutoverRollbackDirName, PreparedRotationFileName))
			if pErr != nil {
				return fmt.Errorf("profile: missing prepared source rotation for recovery: %w", pErr)
			}
			var prep paired.PreparedHostIdentityRotation
			if json.Unmarshal(prepRaw, &prep) != nil || prep.PublicKeyB64 == "" {
				return errors.New("profile: corrupt prepared source rotation")
			}
			if err := paired.ApplyPreparedHostIdentityRotationUnderLock(sourceReal, prep, ""); err != nil {
				return fmt.Errorf("profile: finish rotating source host identity during recovery: %w", err)
			}
		}
		// Always enforce fallback-port cleanup and cloud session detachment idempotently!
		_ = os.Remove(filepath.Join(sourceReal, paired.FallbackPortFileName))
		if err := detachAllSourceAccountSessions(sourceReal, idx); err != nil {
			return err
		}
		j.State = "committed"
		return writeCutoverJournal(candAbs, j)
	}

	if j.Intent == "rollback" {
		return fmt.Errorf("%w: interrupted rollback transaction %s requires manual inspection", ErrAmbiguousCutoverOwner, j.TransactionID)
	}
	return nil
}

func stageOutgoingCatalogFiles(sourceRoot, stageDir string) error {
	for _, name := range outgoingCatalogMembers {
		srcPath := filepath.Join(sourceRoot, name)
		if !fileExistsRegular(srcPath) {
			continue
		}
		raw1, err := os.ReadFile(srcPath)
		if err != nil {
			return fmt.Errorf("profile: read %s: %w", name, err)
		}
		raw2, err := os.ReadFile(srcPath)
		if err != nil {
			return fmt.Errorf("profile: re-read %s: %w", name, err)
		}
		if !bytes.Equal(raw1, raw2) {
			return fmt.Errorf("profile: %s changed concurrently during snapshot", name)
		}
		if name == "orca-environments.json" || name == "orca-environment-sidecar.json" {
			var env struct {
				Version int `json:"version"`
			}
			if json.Unmarshal(raw1, &env) != nil || env.Version != 1 {
				return fmt.Errorf("profile: invalid envelope in %s", name)
			}
		} else if !json.Valid(raw1) {
			return fmt.Errorf("profile: invalid JSON in %s", name)
		}
		// Write verbatim raw bytes so unreadable future environment/sidecar entries are preserved 100% intact!
		if err := orcad.WritePrivateFileAtomic(filepath.Join(stageDir, name), raw1); err != nil {
			return err
		}
	}
	return nil
}

func stageIncomingIdentityAndRollbackBundle(sourceRoot, stageDir, generationID string, idx profileIndex, prepRot paired.PreparedHostIdentityRotation) (string, error) {
	if err := paired.ReconcileHostInstanceIdentity(sourceRoot); err != nil {
		return "", fmt.Errorf("profile: reconcile source host instance identity: %w", err)
	}

	rollbackDir := filepath.Join(stageDir, CutoverRollbackDirName)
	filesDir := filepath.Join(rollbackDir, "files")
	if err := orcad.EnsurePrivateDir(filesDir); err != nil {
		return "", err
	}

	relTargets := append([]string(nil), incomingIdentityMembers...)
	relTargets = append(relTargets, "account-session.json.enc")
	for _, p := range idx.Profiles {
		relTargets = append(relTargets, filepath.ToSlash(filepath.Join("profiles", p.ID, "account-session.json.enc")))
	}

	var entries []CutoverRollbackEntry
	for _, relSlash := range relTargets {
		nativeRel := filepath.FromSlash(relSlash)
		srcPath := filepath.Join(sourceRoot, nativeRel)
		st, err := os.Lstat(srcPath)
		if errors.Is(err, os.ErrNotExist) {
			entries = append(entries, CutoverRollbackEntry{RelPath: relSlash, Existed: false})
			continue
		}
		if err != nil {
			return "", fmt.Errorf("profile: stat source identity member %s: %w", relSlash, err)
		}
		if !st.Mode().IsRegular() {
			return "", fmt.Errorf("profile: source identity member %s is not a regular file", relSlash)
		}
		raw1, err := os.ReadFile(srcPath)
		if err != nil {
			return "", fmt.Errorf("profile: read source identity member %s: %w", relSlash, err)
		}
		raw2, err := os.ReadFile(srcPath)
		if err != nil || !bytes.Equal(raw1, raw2) {
			return "", fmt.Errorf("profile: source identity member %s changed during snapshot", relSlash)
		}
		sha := digest(raw1)
		backupTarget := filepath.Join(filesDir, nativeRel)
		if err := orcad.WritePrivateFileAtomic(backupTarget, raw1); err != nil {
			return "", fmt.Errorf("profile: seal rollback backup %s: %w", relSlash, err)
		}
		entries = append(entries, CutoverRollbackEntry{
			RelPath: relSlash,
			Existed: true,
			SHA256:  sha,
		})
	}

	manifest := CutoverRollbackManifest{
		SchemaVersion: 1,
		GenerationID:  generationID,
		SourceRoot:    sourceRoot,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		Entries:       entries,
	}
	manBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return "", err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(rollbackDir, "manifest.json"), manBytes); err != nil {
		return "", err
	}
	prepBytes, err := json.MarshalIndent(prepRot, "", "  ")
	if err != nil {
		return "", err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(rollbackDir, PreparedRotationFileName), prepBytes); err != nil {
		return "", err
	}

	transferredPub, _, err := paired.ReadExistingHostPublicKeyB64(sourceRoot)
	if err != nil {
		return "", err
	}

	// Stage live incoming E2EE keypair, device registry, installation descriptor, fallback port, source policy, and outboxes into stageDir.
	// Note: Electron `account-session.json.enc` is NOT copied into Gorca's active files (only sealed inside `source-cutover-rollback/`).
	for _, name := range incomingIdentityMembers {
		srcBackup := filepath.Join(filesDir, name)
		if !fileExistsRegular(srcBackup) {
			continue
		}
		raw, err := os.ReadFile(srcBackup)
		if err != nil {
			return "", err
		}
		dstName := name
		if name == paired.AltRelayRevokeOutboxFileName && !fileExistsRegular(filepath.Join(filesDir, paired.RelayRevokeOutboxFileName)) {
			dstName = paired.RelayRevokeOutboxFileName
		}
		if err := orcad.WritePrivateFileAtomic(filepath.Join(stageDir, dstName), raw); err != nil {
			return "", err
		}
	}
	return transferredPub, nil
}

// fenceSourceIdentityWithPreparedRotation applies the pre-journaled host identity rotation
// and detaches `account-session.json.enc` while holding exclusive source maintenance + `orcad.lock` fences,
// leaving 100% of `profiles/*/profile-state.db` workspace databases untouched!
func fenceSourceIdentityWithPreparedRotation(sourceRoot string, idx profileIndex, prepRot paired.PreparedHostIdentityRotation) error {
	srcOrcadLock, lErr := orcad.AcquireOrcadLockUnderMaintenance(sourceRoot, "gorca-cutover-fence")
	if lErr != nil {
		return fmt.Errorf("profile: acquire source orcad.lock for cutover: %w", lErr)
	}
	defer srcOrcadLock.Close()

	if err := paired.ApplyPreparedHostIdentityRotationUnderLock(sourceRoot, prepRot, ""); err != nil {
		return fmt.Errorf("profile: rotate source Orca host identity after cutover: %w", err)
	}
	_ = os.Remove(filepath.Join(sourceRoot, paired.FallbackPortFileName))
	return detachAllSourceAccountSessions(sourceRoot, idx)
}

func detachAllSourceAccountSessions(sourceRoot string, idx profileIndex) error {
	removeSessionIfPresent := func(p string) error {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("profile: detach cloud session %s: %w", p, err)
		}
		return nil
	}
	if err := removeSessionIfPresent(filepath.Join(sourceRoot, "account-session.json.enc")); err != nil {
		return err
	}
	seenProf := make(map[string]bool, len(idx.Profiles))
	for _, p := range idx.Profiles {
		seenProf[p.ID] = true
		if err := removeSessionIfPresent(filepath.Join(sourceRoot, "profiles", p.ID, "account-session.json.enc")); err != nil {
			return err
		}
	}
	if entries, err := os.ReadDir(filepath.Join(sourceRoot, "profiles")); err == nil {
		for _, ent := range entries {
			if ent.IsDir() && !seenProf[ent.Name()] {
				if err := removeSessionIfPresent(filepath.Join(sourceRoot, "profiles", ent.Name(), "account-session.json.enc")); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateRollbackRelPath(sourceReal, relPath string) (string, error) {
	if strings.TrimSpace(relPath) == "" || filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) {
		return "", fmt.Errorf("profile: invalid rollback relative path %q", relPath)
	}
	cleanRel := filepath.Clean(filepath.FromSlash(relPath))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("profile: traversal in rollback relative path %q", relPath)
	}
	parts := strings.Split(cleanRel, string(filepath.Separator))
	cur := sourceReal
	for i, seg := range parts {
		cur = filepath.Join(cur, seg)
		if info, err := os.Lstat(cur); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", fmt.Errorf("profile: symlink refused in rollback target %q", relPath)
			}
			if i < len(parts)-1 && !info.IsDir() {
				return "", fmt.Errorf("profile: non-directory parent in rollback target %q", relPath)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return cur, nil
}

// RollbackSourceCutover verifies `<candidateRoot>/source-cutover-rollback/manifest.json` SHA-256 digests,
// enforces post-cutover write & revoke safety rules, restores or syncs compatible security state to source Orca
// under `.profile-state-access/maintenance` + `orcad.lock`, and rotates `candidateRoot`'s host identity!
func RollbackSourceCutover(ctx context.Context, candidateRoot, explicitSourceRoot string) error {
	return RollbackSourceCutoverWithMode(ctx, candidateRoot, explicitSourceRoot, false)
}

// RollbackSourceCutoverWithMode executes `RollbackSourceCutover`, optionally skipping the live candidate
// blocker check when invoked in-process by the owning `orcad` daemon (`inProcess == true`).
func RollbackSourceCutoverWithMode(ctx context.Context, candidateRoot, explicitSourceRoot string, inProcess bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	candAbs, err := filepath.Abs(candidateRoot)
	if err != nil {
		return err
	}
	if !inProcess {
		if blockers := orcad.InspectLiveProfileBlockers(candAbs); len(blockers) > 0 {
			return &BlockerError{Blockers: blockers}
		}
	}

	journalMu.Lock()
	defer journalMu.Unlock()

	existingJournal, jErr := ReadCutoverJournal(candAbs)
	if jErr != nil && !errors.Is(jErr, os.ErrNotExist) {
		return jErr
	}
	if existingJournal != nil {
		// Because source Orca's `profile-state.db` is strictly immutable (100% untouched),
		// any workspace edit made in Gorca after cutover cannot overwrite source DB; refuse rollback safely!
		if slices.Contains(existingJournal.MutationKinds, "workspace_mutated") {
			return ErrRollbackPostCutoverWritesExist
		}
	}

	rollbackDir := filepath.Join(candAbs, CutoverRollbackDirName)
	manRaw, err := os.ReadFile(filepath.Join(rollbackDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("profile: read cutover rollback manifest: %w", err)
	}
	var man CutoverRollbackManifest
	if err := json.Unmarshal(manRaw, &man); err != nil || man.SchemaVersion != 1 || len(man.Entries) == 0 {
		return errors.New("profile: invalid cutover rollback manifest")
	}
	if strings.TrimSpace(man.SourceRoot) == "" {
		return errors.New("profile: rollback manifest source root is empty")
	}
	sourceReal, err := filepath.EvalSymlinks(man.SourceRoot)
	if err != nil {
		return fmt.Errorf("profile: resolve rollback source root: %w", err)
	}
	if strings.TrimSpace(explicitSourceRoot) != "" {
		expReal, eErr := filepath.EvalSymlinks(explicitSourceRoot)
		if eErr != nil {
			return fmt.Errorf("profile: resolve explicit rollback source root: %w", eErr)
		}
		sameRoot := expReal == sourceReal
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			sameRoot = strings.EqualFold(filepath.Clean(expReal), filepath.Clean(sourceReal))
		}
		if !sameRoot {
			return fmt.Errorf("profile: explicit sourceRoot %q does not match sealed cutover sourceRoot %q", expReal, sourceReal)
		}
	}

	// Pre-verify every backup SHA-256 digest BEFORE touching source Orca!
	verifiedPayloads := make(map[string][]byte, len(man.Entries))
	for _, entry := range man.Entries {
		if _, pErr := validateRollbackRelPath(sourceReal, entry.RelPath); pErr != nil {
			return pErr
		}
		if !entry.Existed {
			continue
		}
		bPath := filepath.Join(rollbackDir, "files", filepath.FromSlash(entry.RelPath))
		raw, rErr := os.ReadFile(bPath)
		if rErr != nil {
			return fmt.Errorf("profile: missing rollback payload %s: %w", entry.RelPath, rErr)
		}
		if digest(raw) != entry.SHA256 {
			return fmt.Errorf("profile: rollback payload SHA-256 mismatch for %s", entry.RelPath)
		}
		verifiedPayloads[entry.RelPath] = raw
	}

	// If security mutations (revoke, grant change, key rotation, ticket exchange, relay/push revoke) happened after cutover,
	// NEVER overwrite with the stale pre-cutover device/keypair backup (which would resurrect revoked devices/grants!).
	// Instead, carry Gorca's current verified security files back to source Orca and verify compatibility under fence!
	hasSecurityMutations := existingJournal != nil && existingJournal.PostActivationMutations > 0
	currentSecurityPayloads := make(map[string][]byte)
	if hasSecurityMutations {
		for _, secName := range []string{
			paired.KeypairFileName,
			paired.DevicesFileName,
			paired.HostInstallationFileName,
			paired.RelayRevokeOutboxFileName,
			paired.PushUnregisterOutboxFileName,
			paired.NetworkSourcePolicyFileName,
		} {
			candFile := filepath.Join(candAbs, secName)
			if raw, rErr := os.ReadFile(candFile); rErr == nil {
				if !json.Valid(raw) {
					return fmt.Errorf("profile: current candidate %s is invalid JSON; refusing unsafe rollback", secName)
				}
				currentSecurityPayloads[secName] = raw
			}
		}
	}

	if blockers := orcad.InspectLiveProfileBlockers(sourceReal); len(blockers) > 0 {
		return &BlockerError{Blockers: blockers}
	}
	fence, err := orcad.AcquireProfileStateMaintenance(sourceReal)
	if err != nil {
		return fmt.Errorf("profile: acquire source maintenance fence for rollback: %w", err)
	}
	defer fence.Release()

	srcOrcadLock, lErr := orcad.AcquireOrcadLockUnderMaintenance(sourceReal, "gorca-rollback-fence")
	if lErr != nil {
		return fmt.Errorf("profile: acquire source orcad.lock for rollback: %w", lErr)
	}
	defer srcOrcadLock.Close()

	// Re-validate all target paths & symlink absence AFTER acquiring exclusive source fences (zero TOCTOU)!
	resolvedTargets := make(map[string]string, len(man.Entries))
	for _, entry := range man.Entries {
		dstPath, pErr := validateRollbackRelPath(sourceReal, entry.RelPath)
		if pErr != nil {
			return pErr
		}
		resolvedTargets[entry.RelPath] = dstPath
	}

	// Journal rollback intent under fence BEFORE mutating source files!
	txID, _ := orcad.NewUUIDv4()
	rbJournal := &CutoverJournal{
		TransactionID:        txID,
		Intent:               "rollback",
		State:                "prepared",
		SourceRoot:           sourceReal,
		CandidateRoot:        candAbs,
		SourceGenerationHash: digest([]byte(sourceReal)),
		TargetGenerationID:   man.GenerationID,
	}
	if existingJournal != nil {
		rbJournal.PostActivationMutations = existingJournal.PostActivationMutations
		rbJournal.MutationKinds = existingJournal.MutationKinds
	}
	if err := writeCutoverJournal(candAbs, rbJournal); err != nil {
		return err
	}

	for _, entry := range man.Entries {
		dstPath := resolvedTargets[entry.RelPath]
		if curSec, overridden := currentSecurityPayloads[entry.RelPath]; overridden {
			if err := orcad.WritePrivateFileAtomic(dstPath, curSec); err != nil {
				return fmt.Errorf("profile: sync post-cutover %s to source Orca: %w", entry.RelPath, err)
			}
			continue
		}
		if !entry.Existed {
			_ = os.Remove(dstPath)
			continue
		}
		if err := orcad.WritePrivateFileAtomic(dstPath, verifiedPayloads[entry.RelPath]); err != nil {
			return fmt.Errorf("profile: restore %s to source Orca: %w", entry.RelPath, err)
		}
	}
	// Also sync current relay-revoke and push-unregister outboxes even if they didn't exist prior to cutover!
	for _, outboxName := range []string{paired.RelayRevokeOutboxFileName, paired.PushUnregisterOutboxFileName} {
		if outboxRaw, ok := currentSecurityPayloads[outboxName]; ok {
			dstOutbox, pErr := validateRollbackRelPath(sourceReal, outboxName)
			if pErr == nil {
				_ = orcad.WritePrivateFileAtomic(dstOutbox, outboxRaw)
			}
		}
	}

	// Verify restored/synced source Orca security state parses cleanly before releasing fence!
	if _, vErr := paired.LoadOrCreateHostIdentity(sourceReal); vErr != nil {
		return fmt.Errorf("profile: source Orca identity verification failed during rollback: %w", vErr)
	}
	if _, vErr := paired.LoadDeviceRegistry(sourceReal); vErr != nil {
		return fmt.Errorf("profile: source Orca device registry verification failed during rollback: %w", vErr)
	}

	// Rotate candidate Gorca's host identity so Gorca no longer holds the restored/transferred source identity!
	if err := paired.RotateHostIdentityUnderLock(candAbs, ""); err != nil {
		return fmt.Errorf("profile: rotate candidate host identity on rollback: %w", err)
	}

	// Clear CutoverHandedOff in gorca-migration-commit.json if present.
	commitPath := filepath.Join(candAbs, CommitMarkerFile)
	if rawCommit, cErr := os.ReadFile(commitPath); cErr == nil {
		var mc MigrationCommit
		if json.Unmarshal(rawCommit, &mc) == nil && mc.CutoverHandedOff {
			mc.CutoverHandedOff = false
			if updated, mErr := json.MarshalIndent(mc, "", "  "); mErr == nil {
				_ = orcad.WritePrivateFileAtomic(commitPath, updated)
			}
		}
	}

	rbJournal.State = "rolled_back"
	return writeCutoverJournal(candAbs, rbJournal)
}
