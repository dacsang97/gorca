package agenthooks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/orcad"
)

type pristineBackupRecord struct {
	TargetPath string `json:"targetPath"`
	RawBytes   []byte `json:"rawBytes"`
}

type pristineBackupStore struct {
	dir string
}

func newPristineBackupStore(stateDir string) *pristineBackupStore {
	if strings.TrimSpace(stateDir) == "" {
		return nil
	}
	return &pristineBackupStore{dir: filepath.Join(stateDir, "backups")}
}

func (b *pristineBackupStore) backupPath(targetPath string) string {
	clean, err := filepath.Abs(targetPath)
	if err != nil {
		clean = filepath.Clean(targetPath)
	}
	sum := sha256.Sum256([]byte(clean))
	return filepath.Join(b.dir, hex.EncodeToString(sum[:16])+".json")
}

func (b *pristineBackupStore) recordPreInstall(targetPath string, rawBytes []byte) {
	if b == nil || len(rawBytes) == 0 {
		return
	}
	if err := orcad.EnsurePrivateDir(b.dir); err != nil {
		return
	}
	p := b.backupPath(targetPath)
	if _, err := os.Stat(p); err == nil {
		// Retain the earliest pre-Gorca snapshot until Remove consumes it.
		return
	}
	encoded, err := json.Marshal(pristineBackupRecord{
		TargetPath: targetPath,
		RawBytes:   rawBytes,
	})
	if err != nil {
		return
	}
	_ = orcad.WritePrivateFileAtomic(p, encoded)
}

// restoreIfEquivalent restores the exact pre-install bytes (whitespace, key order, trailing
// newline) when stripping GOrca's entries yields a JSON value semantically identical to the
// pre-install file; otherwise preserves any intervening user edits.
func (b *pristineBackupStore) restoreIfEquivalent(targetPath string, strippedBytes []byte) ([]byte, bool) {
	if b == nil {
		return nil, false
	}
	p := b.backupPath(targetPath)
	rawRec, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var rec pristineBackupRecord
	if json.Unmarshal(rawRec, &rec) != nil || len(rec.RawBytes) == 0 {
		return nil, false
	}
	_ = os.Remove(p)

	var origVal, strippedVal map[string]any
	if json.Unmarshal(rec.RawBytes, &origVal) != nil || json.Unmarshal(strippedBytes, &strippedVal) != nil {
		return nil, false
	}
	// Treat an omitted empty `hooks: {}` and explicit `hooks: {}` as equivalent when original lacked `hooks`.
	if _, origHadHooks := origVal["hooks"]; !origHadHooks {
		if hm, ok := strippedVal["hooks"].(map[string]any); ok && len(hm) == 0 {
			delete(strippedVal, "hooks")
		}
	}
	cOrig, err1 := marshalJSONNoEscapeCompact(origVal)
	cStrip, err2 := marshalJSONNoEscapeCompact(strippedVal)
	if err1 != nil || err2 != nil || !bytes.Equal(cOrig, cStrip) {
		return nil, false
	}
	return rec.RawBytes, true
}

// Suite coordinates setup, repair, removal, and status inspection across the allowlisted
// providers (`codex`, `claude`, `pi`, `omp`, `antigravity`).
type Suite struct {
	mu          sync.Mutex
	homeDirFunc func() (string, error)
	goos        string
	backups     *pristineBackupStore
}

// NewSuite constructs a provider adapter suite backed by `stateDir` for pristine round-trip backups.
func NewSuite(stateDir string) *Suite {
	return &Suite{
		homeDirFunc: os.UserHomeDir,
		goos:        runtime.GOOS,
		backups:     newPristineBackupStore(stateDir),
	}
}

// SetHomeAndOS overrides home directory and OS target for isolated temporary-home tests.
func (s *Suite) SetHomeAndOS(homeDir, goos string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.homeDirFunc = func() (string, error) { return homeDir, nil }
	if goos != "" {
		s.goos = goos
	}
}

func (s *Suite) resolveEnv() (string, string, error) {
	s.mu.Lock()
	fn := s.homeDirFunc
	goos := s.goos
	s.mu.Unlock()
	if fn == nil {
		fn = os.UserHomeDir
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	home, err := fn()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", goos, errors.New("could not resolve user home directory")
	}
	return home, goos, nil
}

// InstallAll installs or repairs adapters for every detected eligible CLI on the host,
// skipping absent or unsupported CLIs without polluting their home folders.
func (s *Suite) InstallAll() ([]ProviderStatus, error) {
	home, goos, err := s.resolveEnv()
	if err != nil {
		return nil, err
	}
	err = s.repair(context.Background(), home, goos)
	return s.InspectAll(true), err
}

// Repair refreshes adapter files without collecting UI status. Orcad cancels
// startup repair on shutdown so provider version checks cannot delay a restart.
func (s *Suite) Repair(ctx context.Context) error {
	home, goos, err := s.resolveEnv()
	if err != nil {
		return err
	}
	return s.repair(ctx, home, goos)
}

func (s *Suite) repair(ctx context.Context, home, goos string) error {
	var errs []error
	for _, p := range SupportedProviders {
		if ctx.Err() != nil {
			break
		}
		pre, eligible := probeProviderPreflight(ctx, p, home, "", true)
		if ctx.Err() != nil {
			break
		}
		if !eligible {
			continue
		}
		var iErr error
		switch p {
		case ProviderCodex:
			iErr = InstallCodexHooks(home, goos, s.backups)
		case ProviderClaude:
			iErr = InstallClaudeHooks(home, goos, pre.Version, s.backups)
		case ProviderPi, ProviderOmp:
			iErr = InstallPiFamilyExtension(p, home)
		case ProviderAntigravity:
			iErr = InstallAntigravityHooks(home, goos, s.backups)
		}
		if iErr != nil {
			errs = append(errs, iErr)
		}
	}

	return errors.Join(append(errs, ctx.Err())...)
}

// RemoveAll unregisters only GOrca-owned entries and artifacts across all providers.
func (s *Suite) RemoveAll() ([]ProviderStatus, error) {
	home, goos, err := s.resolveEnv()
	if err != nil {
		return nil, err
	}
	var errs []error
	if rErr := RemoveCodexHooks(home, goos, s.backups); rErr != nil {
		errs = append(errs, rErr)
	}
	if rErr := RemoveClaudeHooks(home, goos, s.backups); rErr != nil {
		errs = append(errs, rErr)
	}
	if rErr := RemovePiFamilyExtension(ProviderPi, home); rErr != nil {
		errs = append(errs, rErr)
	}
	if rErr := RemovePiFamilyExtension(ProviderOmp, home); rErr != nil {
		errs = append(errs, rErr)
	}
	if rErr := RemoveAntigravityHooks(home, goos, s.backups); rErr != nil {
		errs = append(errs, rErr)
	}
	return s.InspectAll(false), errors.Join(errs...)
}

// InspectAll returns current per-provider setup status in canonical UI display order.
func (s *Suite) InspectAll(enabled bool) []ProviderStatus {
	home, goos, err := s.resolveEnv()
	if err != nil {
		out := make([]ProviderStatus, 0, len(SupportedProviders))
		for _, p := range SupportedProviders {
			out = append(out, ProviderStatus{
				Provider:    p,
				DisplayName: ProviderDisplayName(p),
				State:       "error",
				Detail:      err.Error(),
			})
		}
		return out
	}
	return []ProviderStatus{
		InspectCodexStatus(home, goos, enabled),
		InspectClaudeStatus(home, goos, enabled),
		InspectPiFamilyStatus(ProviderPi, home, enabled),
		InspectPiFamilyStatus(ProviderOmp, home, enabled),
		InspectAntigravityStatus(home, goos, enabled),
	}
}
