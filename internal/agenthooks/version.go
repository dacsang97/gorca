package agenthooks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	MinCodexVersion  = "0.129.0"
	MinClaudeVersion = "1.0.62"
	MinPiVersion     = "0.50.0"
	MinOmpVersion    = "10.0.0"
)

var (
	semverRe        = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	versionTokenRe  = regexp.MustCompile(`\b\d+\.\d+\.\d+[0-9A-Za-z.+-]*`)
	claudeVersionRe = regexp.MustCompile(`(?i)\b(\d+\.\d+\.\d+[0-9A-Za-z.+-]*)[ \t]+\(Claude Code\)`)
	ompSlashVerRe   = regexp.MustCompile(`(?i)\bomp/v?(\d+\.\d+\.\d+[0-9A-Za-z.+-]*)`)
)

type semverTuple struct {
	major int
	minor int
	patch int
}

type cachedVersionProbe struct {
	fingerprint string
	version     string
	probedAt    time.Time
}

var (
	versionCacheMu sync.Mutex
	versionCache   = make(map[string]cachedVersionProbe)
)

// ProviderDisplayName returns the user-facing name for a supported provider.
func ProviderDisplayName(provider string) string {
	switch provider {
	case ProviderCodex:
		return "Codex"
	case ProviderClaude:
		return "Claude Code"
	case ProviderPi:
		return "Pi"
	case ProviderOmp:
		return "Oh My Pi"
	case ProviderAntigravity:
		return "Antigravity"
	default:
		return provider
	}
}

// UserBinaryDirs covers installers outside a desktop app's inherited PATH.
// Preserve the executable name when it is a multi-command shim like Vite Plus.
func UserBinaryDirs(home string) []string {
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".npm-global", "bin"),
		filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".cargo", "bin"),
		filepath.Join(home, ".local", "share", "vite-plus", "bin"),
	}
}

// ResolveProviderBinary locates an installed CLI executable using the same override and
// search path rules as Gorca's `+` menu launcher (`GORCA_<ID>_BIN`, `PATH`, common user dirs).
func ResolveProviderBinary(provider, homeDir string) string {
	envOverride := "GORCA_" + strings.ToUpper(provider) + "_BIN"
	if p := strings.TrimSpace(os.Getenv(envOverride)); filepath.IsAbs(p) {
		return ResolveAbsoluteBinaryOverride(p)
	}
	binName := providerBinaryName(provider)
	if p, err := exec.LookPath(binName); err == nil && executableExists(p) {
		return p
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	dirs := UserBinaryDirs(homeDir)
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	names := []string{binName}
	if runtime.GOOS == "windows" {
		names = []string{binName + ".exe", binName + ".cmd", binName + ".bat", binName}
	}
	for _, dir := range dirs {
		for _, n := range names {
			cand := filepath.Join(dir, n)
			if executableExists(cand) {
				return cand
			}
		}
	}
	return ""
}

// providerBinaryName is the executable a provider's CLI runs as.
func providerBinaryName(provider string) string {
	if provider == ProviderAntigravity {
		return "agy"
	}
	return provider
}

// ResolveAbsoluteBinaryOverride prefers Windows PATHEXT matches over a literal
// extensionless path, which may be a POSIX shim alongside a Windows launcher.
func ResolveAbsoluteBinaryOverride(path string) string {
	if runtime.GOOS == "windows" {
		if resolved, err := exec.LookPath(path); err == nil {
			return resolved
		}
	}
	if executableExists(path) {
		return path
	}
	return ""
}

func executableExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

// ProbeCLIVersion runs `<binaryPath> --version` with a bounded timeout and isolated scratch
// home for Codex, caching results per `(realPath, size, mtime)` for 2 minutes.
func ProbeCLIVersion(provider, binaryPath string) string {
	return probeCLIVersion(context.Background(), provider, binaryPath)
}

func probeCLIVersion(parent context.Context, provider, binaryPath string) string {
	if binaryPath == "" {
		return ""
	}
	realPath := binaryPath
	if resolved, err := filepath.EvalSymlinks(binaryPath); err == nil {
		realPath = resolved
	}
	st, err := os.Stat(realPath)
	if err != nil {
		return ""
	}
	fp := realPath + "|" + strconv.FormatInt(st.Size(), 10) + "|" + strconv.FormatInt(st.ModTime().UnixNano(), 10)

	versionCacheMu.Lock()
	if hit, ok := versionCache[provider+"|"+realPath]; ok && hit.fingerprint == fp && time.Since(hit.probedAt) < 2*time.Minute {
		versionCacheMu.Unlock()
		return hit.version
	}
	versionCacheMu.Unlock()

	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()

	var scratchDir string
	if provider == ProviderCodex {
		scratchDir, _ = os.MkdirTemp("", "gorca-codex-ver-*")
		if scratchDir != "" {
			defer os.RemoveAll(scratchDir)
		}
	}

	cmd := exec.CommandContext(ctx, binaryPath, "--version")
	// A CLI wrapper can leave a child holding the output pipe after cancellation.
	cmd.WaitDelay = 250 * time.Millisecond
	orcad.HideConsoleWindow(cmd)
	env := os.Environ()
	binDir := filepath.Dir(binaryPath)
	env = append(env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	// A background probe must not install a missing tool through a lazy shim.
	env = append(env,
		"MISE_OFFLINE=1",
		"MISE_AUTO_INSTALL=0",
		"MISE_EXEC_AUTO_INSTALL=0",
		"MISE_NOT_FOUND_AUTO_INSTALL=0",
		"AQUA_DISABLE_LAZY_INSTALL=true",
	)
	if scratchDir != "" {
		env = append(env, "CODEX_HOME="+scratchDir)
	}
	cmd.Env = env

	out, _ := cmd.CombinedOutput()
	if parent.Err() != nil {
		return ""
	}
	ver := ParseProviderVersionOutput(provider, string(out))

	versionCacheMu.Lock()
	versionCache[provider+"|"+realPath] = cachedVersionProbe{
		fingerprint: fp,
		version:     ver,
		probedAt:    time.Now(),
	}
	versionCacheMu.Unlock()
	return ver
}

// ParseProviderVersionOutput extracts the SemVer string from `<cli> --version` output.
func ParseProviderVersionOutput(provider, output string) string {
	var candidate string
	switch provider {
	case ProviderClaude:
		if m := claudeVersionRe.FindStringSubmatch(output); m != nil {
			candidate = m[1]
		}
	case ProviderOmp:
		if m := ompSlashVerRe.FindStringSubmatch(output); m != nil {
			candidate = m[1]
		} else {
			candidate = versionTokenRe.FindString(output)
		}
	default:
		candidate = versionTokenRe.FindString(output)
	}
	candidate = strings.TrimRight(candidate, ".")
	if semverRe.MatchString(candidate) {
		return candidate
	}
	return ""
}

func parseSemver(v string) (semverTuple, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(v))
	if len(m) < 4 {
		return semverTuple{}, false
	}
	maj, err1 := strconv.Atoi(m[1])
	minV, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return semverTuple{}, false
	}
	return semverTuple{major: maj, minor: minV, patch: pat}, true
}

// VersionAtLeast reports whether version >= floor in SemVer major.minor.patch order.
func VersionAtLeast(version, floor string) bool {
	v, ok1 := parseSemver(version)
	f, ok2 := parseSemver(floor)
	if !ok1 || !ok2 {
		return false
	}
	if v.major != f.major {
		return v.major > f.major
	}
	if v.minor != f.minor {
		return v.minor > f.minor
	}
	return v.patch >= f.patch
}

// CheckProviderVersionGate checks whether a detected version meets the minimum floor.
// If version could not be parsed (empty), returns supported=true so shims/wrappers
// are not falsely blocked, while recording empty version in status.
func CheckProviderVersionGate(provider, version string) (supported bool, minFloor string) {
	switch provider {
	case ProviderCodex:
		minFloor = MinCodexVersion
	case ProviderClaude:
		minFloor = MinClaudeVersion
	case ProviderPi:
		minFloor = MinPiVersion
	case ProviderOmp:
		minFloor = MinOmpVersion
	case ProviderAntigravity:
		// agy hooks have no published version floor.
		return true, ""
	default:
		return false, ""
	}
	if strings.TrimSpace(version) == "" {
		return true, minFloor
	}
	return VersionAtLeast(version, minFloor), minFloor
}

func inspectProviderPreflight(provider, homeDir, configPath string, enabled bool) (ProviderStatus, bool) {
	return probeProviderPreflight(context.Background(), provider, homeDir, configPath, enabled)
}

func probeProviderPreflight(ctx context.Context, provider, homeDir, configPath string, enabled bool) (ProviderStatus, bool) {
	st := ProviderStatus{
		Provider:    provider,
		DisplayName: ProviderDisplayName(provider),
		ConfigPath:  configPath,
	}
	binPath := ResolveProviderBinary(provider, homeDir)
	if binPath == "" {
		st.State = "not_installed"
		st.Detail = fmt.Sprintf("%s CLI was not found on PATH.", st.DisplayName)
		return st, false
	}
	st.BinaryPath = binPath
	st.Version = probeCLIVersion(ctx, provider, binPath)
	if ok, floor := CheckProviderVersionGate(provider, st.Version); !ok {
		st.State = "unsupported"
		st.Detail = fmt.Sprintf("%s %s is older than minimum supported %s.", st.DisplayName, st.Version, floor)
		return st, false
	}
	if !enabled {
		st.State = "disabled"
		return st, false
	}
	return st, true
}

func inspectManagedRegularArtifact(path, marker, missingDetail, customDetail string) (bool, string) {
	fi, err := os.Lstat(path)
	if err != nil {
		return false, missingDetail
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return false, customDetail
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return false, missingDetail
	}
	if owned, unmodified := VerifyManagedArtifact(raw, marker); !owned || !unmodified {
		return false, customDetail
	}
	return true, ""
}
