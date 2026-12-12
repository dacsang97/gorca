package orcad

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Canonical Windows shell identifiers matching Orca's BuiltInWindowsTerminalShell
// contract (`ref/orca/src/shared/shell/launch/windows-terminal-shell.ts`).
const (
	WindowsShellPowerShell = "powershell.exe"
	WindowsShellPwsh       = "pwsh.exe"
	WindowsShellCmd        = "cmd.exe"
	WindowsShellWSL        = "wsl.exe"
	WindowsShellGitBash    = "git-bash"
)

// TerminalShellChoice describes one selectable terminal shell for desktop and rich clients.
type TerminalShellChoice struct {
	ID        string `json:"id"`
	Shell     string `json:"shell"`
	Label     string `json:"label"`
	Path      string `json:"path,omitempty"`
	IsDefault bool   `json:"isDefault,omitempty"`
}

var windowsShellOverrideCanonicalNames = map[string]string{
	"powershell.exe": WindowsShellPowerShell,
	"powershell":     WindowsShellPowerShell,
	"pwsh.exe":       WindowsShellPwsh,
	"pwsh":           WindowsShellPwsh,
	"cmd.exe":        WindowsShellCmd,
	"cmd":            WindowsShellCmd,
	"wsl.exe":        WindowsShellWSL,
	"wsl":            WindowsShellWSL,
	"bash.exe":       "bash.exe",
	"bash":           "bash.exe",
	"git-bash":       WindowsShellGitBash,
}

// CanonicalizeWindowsShellOverride maps accepted Windows shell aliases (case-insensitive)
// to their canonical names matching Orca's WindowsShellOverrideParam contract.
func CanonicalizeWindowsShellOverride(raw string) (string, bool) {
	canon, ok := windowsShellOverrideCanonicalNames[strings.ToLower(strings.TrimSpace(raw))]
	return canon, ok
}

// IsWindowsGitBashShell reports whether shell refers to Orca's Git Bash marker.
func IsWindowsGitBashShell(shell string) bool {
	return strings.EqualFold(strings.TrimSpace(shell), WindowsShellGitBash)
}

// IsWSLShellName reports whether shell names WSL (`wsl` or `wsl.exe`).
func IsWSLShellName(shell string) bool {
	base := windowsBaseLower(shell)
	return base == "wsl.exe" || base == "wsl"
}

// WindowsShellLabel returns Orca's standard menu label for a canonical Windows shell ID.
func WindowsShellLabel(shell string) string {
	switch strings.ToLower(strings.TrimSpace(shell)) {
	case WindowsShellPowerShell, "powershell":
		return "PowerShell"
	case WindowsShellPwsh, "pwsh":
		return "PowerShell 7"
	case WindowsShellCmd, "cmd":
		return "CMD Prompt"
	case WindowsShellGitBash:
		return "Git Bash"
	case WindowsShellWSL, "wsl":
		return "WSL"
	default:
		return shell
	}
}

// ParseWSLUNCPath extracts the distro name and Linux path from `\\wsl$\<distro>\...`
// or `\\wsl.localhost\<distro>\...` paths.
func ParseWSLUNCPath(p string) (distro, linuxPath string, ok bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	lower := strings.ToLower(norm)
	var rest string
	switch {
	case strings.HasPrefix(lower, `\\wsl$\`):
		rest = norm[len(`\\wsl$\`):]
	case strings.HasPrefix(lower, `\\wsl.localhost\`):
		rest = norm[len(`\\wsl.localhost\`):]
	default:
		return "", "", false
	}
	if rest == "" {
		return "", "", false
	}
	idx := strings.IndexByte(rest, '\\')
	if idx < 0 {
		return rest, "/", true
	}
	distro = rest[:idx]
	if distro == "" {
		return "", "", false
	}
	tail := strings.ReplaceAll(rest[idx:], `\`, "/")
	if tail == "" {
		tail = "/"
	}
	return distro, tail, true
}

func windowsBaseLower(p string) string {
	s := strings.TrimSpace(p)
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.ToLower(s)
}

func winJoin(elem ...string) string {
	var cleaned []string
	for _, e := range elem {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		cleaned = append(cleaned, strings.ReplaceAll(e, "/", `\`))
	}
	if len(cleaned) == 0 {
		return ""
	}
	out := cleaned[0]
	for _, part := range cleaned[1:] {
		out = strings.TrimRight(out, `\`) + `\` + strings.TrimLeft(part, `\`)
	}
	return out
}

func winDir(p string) string {
	s := strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
	idx := strings.LastIndexByte(s, '\\')
	if idx < 0 {
		return ""
	}
	if idx == 2 && s[1] == ':' {
		return s[:3]
	}
	return s[:idx]
}

func isWindowsAbsPath(p string) bool {
	s := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && s[2] == '\\' {
		return true
	}
	return strings.HasPrefix(s, `\\`)
}

// ---------- Git Bash Detection (matching ref/orca git-bash-paths.ts) ----------

var (
	gitForWindowsBashRE = regexp.MustCompile(`(?i)(?:^|\\)(?:git|portablegit|apps\\git\\(?:current|\d[^\\]*))(?:\\usr)?\\bin\\bash\.exe$`)
	pwshVersionDirRE    = regexp.MustCompile(`(?i)^(\d+)(-preview)?$`)
	pwshPreviewPathRE   = regexp.MustCompile(`(?i)[\\/]\d+-preview[\\/]|[\\/]Microsoft\.PowerShellPreview_|[\\/]pwsh-preview\.exe$`)
	windowsAppsAliasRE  = regexp.MustCompile(`(?i)[\\/]Microsoft[\\/]WindowsApps[\\/]`)
)

// IsGitForWindowsBashPath reports whether p matches a Git for Windows bash.exe layout
// (excluding WSL's System32\bash.exe and unrelated Cygwin/MSYS2 binaries).
func IsGitForWindowsBashPath(p string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
	return gitForWindowsBashRE.MatchString(norm)
}

func readEnvAny(getenv func(string) string, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
	}
	return ""
}

// GitBashCandidatePaths enumerates candidate Git for Windows bash.exe locations in priority order.
func GitBashCandidatePaths(getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}
	var candidates []string
	seen := make(map[string]struct{})
	push := func(p string) {
		p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
		if p == "" {
			return
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		candidates = append(candidates, p)
	}

	roots := []string{
		readEnvAny(getenv, "ProgramFiles", "PROGRAMFILES"),
		readEnvAny(getenv, "ProgramW6432", "PROGRAMW6432"),
		readEnvAny(getenv, "ProgramFiles(x86)", "PROGRAMFILES(X86)"),
		readEnvAny(getenv, "LOCALAPPDATA", "LocalAppData"),
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		push(winJoin(root, "Git", "bin", "bash.exe"))
		push(winJoin(root, "Git", "usr", "bin", "bash.exe"))
		push(winJoin(root, "Programs", "Git", "bin", "bash.exe"))
		push(winJoin(root, "Programs", "Git", "usr", "bin", "bash.exe"))
	}
	if gitRoot := readEnvAny(getenv, "GIT_INSTALL_ROOT"); gitRoot != "" {
		push(winJoin(gitRoot, "bin", "bash.exe"))
	}

	if pathVal := readEnvAny(getenv, "Path", "PATH"); pathVal != "" {
		for _, rawSeg := range strings.Split(pathVal, ";") {
			seg := strings.Trim(strings.TrimSpace(rawSeg), `"`)
			if seg == "" {
				continue
			}
			direct := winJoin(seg, "bash.exe")
			if IsGitForWindowsBashPath(direct) {
				push(direct)
			}
			base := windowsBaseLower(seg)
			parent := winDir(seg)
			parentBase := windowsBaseLower(parent)
			switch {
			case base == "cmd" && (parentBase == "git" || parentBase == "portablegit"):
				push(winJoin(parent, "bin", "bash.exe"))
				push(winJoin(parent, "usr", "bin", "bash.exe"))
			case base == "shims" && parentBase == "scoop":
				push(winJoin(parent, "apps", "git", "current", "bin", "bash.exe"))
			case base == "git" || base == "portablegit":
				push(winJoin(seg, "bin", "bash.exe"))
				push(winJoin(seg, "usr", "bin", "bash.exe"))
			}
		}
	}
	return candidates
}

func defaultIsRealExecutable(p string) bool {
	if windowsAppsAliasRE.MatchString(p) {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// ResolveGitBashPathWith resolves Git Bash using injectable env and file-existence probes.
func ResolveGitBashPathWith(getenv func(string) string, exists func(string) bool) string {
	if exists == nil {
		exists = func(p string) bool {
			st, err := os.Stat(p)
			return err == nil && !st.IsDir()
		}
	}
	for _, cand := range GitBashCandidatePaths(getenv) {
		if IsGitForWindowsBashPath(cand) && exists(cand) {
			return cand
		}
	}
	return ""
}

const shellProbeCacheTTL = 30 * time.Second

var gitBashCache struct {
	mu      sync.Mutex
	path    string
	checked time.Time
}

// ResolveGitBashPath returns the detected Git for Windows bash.exe path on Windows, or "".
func ResolveGitBashPath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	gitBashCache.mu.Lock()
	defer gitBashCache.mu.Unlock()
	if !gitBashCache.checked.IsZero() && time.Since(gitBashCache.checked) < shellProbeCacheTTL {
		return gitBashCache.path
	}
	p := ResolveGitBashPathWith(os.Getenv, nil)
	gitBashCache.path = p
	gitBashCache.checked = time.Now()
	return p
}

// ---------- PowerShell (pwsh.exe & powershell.exe) and cmd.exe Detection ----------

// ResolvePwshPathWith locates PowerShell 7+ (pwsh.exe) across standard MSI, per-user,
// PATH, dotnet tools, and Scoop installs, preferring highest stable major version first
// and skipping 0-byte WindowsApps alias stubs.
func ResolvePwshPathWith(
	getenv func(string) string,
	listDir func(string) []string,
	isRealExe func(string) bool,
) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if listDir == nil {
		listDir = func(dir string) []string {
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil
			}
			out := make([]string, 0, len(entries))
			for _, e := range entries {
				out = append(out, e.Name())
			}
			return out
		}
	}
	if isRealExe == nil {
		isRealExe = defaultIsRealExecutable
	}

	var ordered []string
	seen := make(map[string]struct{})
	add := func(p string) {
		p = strings.ReplaceAll(strings.TrimSpace(p), "/", `\`)
		if p == "" {
			return
		}
		key := strings.ToLower(p)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		ordered = append(ordered, p)
	}

	addVersioned := func(roots ...string) {
		type verCand struct {
			major   int
			preview bool
			order   int
			path    string
		}
		var found []verCand
		seq := 0
		for _, root := range roots {
			if root == "" {
				continue
			}
			for _, name := range listDir(root) {
				m := pwshVersionDirRE.FindStringSubmatch(name)
				if m == nil {
					continue
				}
				major, _ := strconv.Atoi(m[1])
				found = append(found, verCand{
					major:   major,
					preview: m[2] != "",
					order:   seq,
					path:    winJoin(root, name, "pwsh.exe"),
				})
				seq++
			}
		}
		sort.SliceStable(found, func(i, j int) bool {
			if found[i].preview != found[j].preview {
				return !found[i].preview
			}
			if found[i].major != found[j].major {
				return found[i].major > found[j].major
			}
			return found[i].order < found[j].order
		})
		for _, f := range found {
			add(f.path)
		}
	}

	var programRoots []string
	for _, names := range [][]string{
		{"ProgramW6432", "PROGRAMW6432"},
		{"ProgramFiles", "PROGRAMFILES"},
		{"ProgramFiles(x86)", "PROGRAMFILES(X86)"},
	} {
		if root := readEnvAny(getenv, names...); root != "" {
			programRoots = append(programRoots, winJoin(root, "PowerShell"))
		}
	}
	addVersioned(programRoots...)

	if localAppData := readEnvAny(getenv, "LOCALAPPDATA", "LocalAppData"); localAppData != "" {
		addVersioned(winJoin(localAppData, "Microsoft", "PowerShell"))
	}

	if pathVal := readEnvAny(getenv, "Path", "PATH"); pathVal != "" {
		for _, rawSeg := range strings.Split(pathVal, ";") {
			seg := strings.Trim(strings.TrimSpace(rawSeg), `"`)
			if isWindowsAbsPath(seg) {
				add(winJoin(seg, "pwsh.exe"))
			}
		}
	}

	if home := readEnvAny(getenv, "USERPROFILE", "UserProfile"); home != "" {
		add(winJoin(home, ".dotnet", "tools", "pwsh.exe"))
		add(winJoin(home, "scoop", "apps", "pwsh", "current", "pwsh.exe"))
	}

	firstPreview := ""
	for _, cand := range ordered {
		target := cand
		if windowsAppsAliasRE.MatchString(cand) {
			if resolved, err := filepath.EvalSymlinks(cand); err == nil && resolved != "" {
				target = resolved
			}
		}
		if !isRealExe(target) {
			continue
		}
		if !pwshPreviewPathRE.MatchString(target) {
			return target
		}
		if firstPreview == "" {
			firstPreview = target
		}
	}
	return firstPreview
}

// ResolvePwshPath returns the installed PowerShell 7 executable path, or "".
func ResolvePwshPath() string {
	if runtime.GOOS == "windows" {
		if p := ResolvePwshPathWith(os.Getenv, nil, nil); p != "" {
			return p
		}
		if p, err := exec.LookPath("pwsh.exe"); err == nil && defaultIsRealExecutable(p) {
			return p
		}
		return ""
	}
	if p, err := exec.LookPath("pwsh"); err == nil {
		return p
	}
	return ""
}

// ResolveWindowsPowerShellPath returns inbox Windows PowerShell 5.1 path on Windows, or "".
func ResolveWindowsPowerShellPath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	sysRoot := readEnvAny(os.Getenv, "SystemRoot", "WINDIR", "windir")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	inbox := winJoin(sysRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if defaultIsRealExecutable(inbox) {
		return inbox
	}
	if p, err := exec.LookPath("powershell.exe"); err == nil {
		return p
	}
	return ""
}

// ResolveWindowsCmdPath returns cmd.exe path on Windows, or "".
func ResolveWindowsCmdPath() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if comspec := readEnvAny(os.Getenv, "ComSpec", "COMSPEC"); comspec != "" {
		if st, err := os.Stat(comspec); err == nil && !st.IsDir() {
			return comspec
		}
	}
	sysRoot := readEnvAny(os.Getenv, "SystemRoot", "WINDIR", "windir")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	cand := winJoin(sysRoot, "System32", "cmd.exe")
	if st, err := os.Stat(cand); err == nil && !st.IsDir() {
		return cand
	}
	if p, err := exec.LookPath("cmd.exe"); err == nil {
		return p
	}
	return ""
}

// ResolveWindowsPowerShellLaunch picks pwsh.exe or powershell.exe given implementation preference
// ("auto", "pwsh", "pwsh.exe", "powershell", "powershell.exe") and available executables.
func ResolveWindowsPowerShellLaunch(requestedShell, implementation, pwshPath, powershellPath string) string {
	impl := strings.ToLower(strings.TrimSpace(implementation))
	reqBase := windowsBaseLower(requestedShell)

	prefersPwsh := false
	switch {
	case reqBase == "pwsh.exe" || reqBase == "pwsh":
		prefersPwsh = true
	case impl == "" || impl == "auto" || impl == "pwsh" || impl == "pwsh.exe":
		prefersPwsh = true
	}
	if prefersPwsh && pwshPath != "" {
		return pwshPath
	}
	if powershellPath != "" {
		return powershellPath
	}
	return pwshPath
}

// ---------- WSL Detection (safe against Windows 11 24H2 inbox installer trap) ----------

const (
	wslServiceAbsentExitCode = 1060 // ERROR_SERVICE_DOES_NOT_EXIST
	wslProbeTimeout          = 4 * time.Second
	wslNegativeCacheTTL      = 45 * time.Second
	wslDistrosCacheTTL       = 30 * time.Second
)

// ParseWSLDistros decodes wsl.exe --list --quiet output (UTF-16LE / NUL-padded or UTF-8),
// trims default-distro asterisks, and filters internal docker-desktop distros.
func ParseWSLDistros(raw []byte) []string {
	// Strip UTF-16LE / UTF-8 BOMs and NUL bytes (wsl.exe outputs UTF-16LE on Windows).
	s := strings.ReplaceAll(string(raw), "\x00", "")
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.TrimPrefix(s, "\xff\xfe")
	s = strings.TrimPrefix(s, "\xfe\xff")
	var out []string
	seen := make(map[string]struct{})
	for _, line := range strings.Split(s, "\n") {
		name := strings.TrimSpace(strings.TrimRight(line, "\r"))
		name = strings.TrimSpace(strings.TrimPrefix(name, "*"))
		if name == "" {
			continue
		}
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "docker-desktop") {
			continue
		}
		if _, dup := seen[lower]; dup {
			continue
		}
		seen[lower] = struct{}{}
		out = append(out, name)
	}
	return out
}

var wslProbeCache struct {
	mu                 sync.Mutex
	known              bool
	permanent          bool
	available          bool
	checked            time.Time
	distros            []string
	distrosChecked     time.Time
	wslExePath         string
}

func runHiddenCommand(ctx context.Context, name string, args ...string) ([]byte, int, error) {
	probeCtx, cancel := context.WithTimeout(ctx, wslProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, name, args...)
	HideConsoleWindow(cmd)
	out, err := cmd.Output()
	if err == nil {
		return out, 0, nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return out, exitErr.ExitCode(), err
	}
	return out, -1, err
}

func checkWSLServiceInstalled(ctx context.Context) (present bool, confirmedAbsent bool) {
	sysRoot := readEnvAny(os.Getenv, "SystemRoot", "WINDIR", "windir")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	scExe := winJoin(sysRoot, "System32", "sc.exe")
	absentCount := 0
	for _, svc := range []string{"WSLService", "LxssManager"} {
		_, code, err := runHiddenCommand(ctx, scExe, "query", svc)
		if err == nil && code == 0 {
			return true, false
		}
		if code == wslServiceAbsentExitCode {
			absentCount++
		}
	}
	return false, absentCount == 2
}

// DetectWSLAvailability checks whether WSL is installed and usable on Windows without
// invoking inbox wsl.exe when neither WSLService nor LxssManager is registered.
func DetectWSLAvailability(ctx context.Context) (available bool, wslPath string) {
	if runtime.GOOS != "windows" {
		return false, ""
	}
	wslProbeCache.mu.Lock()
	if wslProbeCache.known && (wslProbeCache.permanent || time.Since(wslProbeCache.checked) < wslNegativeCacheTTL) {
		avail, p := wslProbeCache.available, wslProbeCache.wslExePath
		wslProbeCache.mu.Unlock()
		return avail, p
	}
	wslProbeCache.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	present, confirmedAbsent := checkWSLServiceInstalled(ctx)
	if confirmedAbsent {
		wslProbeCache.mu.Lock()
		wslProbeCache.known = true
		wslProbeCache.permanent = true
		wslProbeCache.available = false
		wslProbeCache.wslExePath = ""
		wslProbeCache.checked = time.Now()
		wslProbeCache.mu.Unlock()
		return false, ""
	}

	wslExe, err := exec.LookPath("wsl.exe")
	if err != nil {
		wslProbeCache.mu.Lock()
		wslProbeCache.known = true
		wslProbeCache.permanent = false
		wslProbeCache.available = false
		wslProbeCache.wslExePath = ""
		wslProbeCache.checked = time.Now()
		wslProbeCache.mu.Unlock()
		return false, ""
	}

	_, code, runErr := runHiddenCommand(ctx, wslExe, "--status")
	avail := runErr == nil && code == 0
	// WSL1-only installs can return -444 (0xFFFFFE44) for missing WSL2 kernel; confirm via --list --quiet.
	if !avail && present && (code == -444 || code == 4294966852) {
		if out, lCode, lErr := runHiddenCommand(ctx, wslExe, "--list", "--quiet"); lErr == nil && lCode == 0 && len(ParseWSLDistros(out)) > 0 {
			avail = true
		}
	}

	wslProbeCache.mu.Lock()
	wslProbeCache.known = true
	wslProbeCache.permanent = avail
	wslProbeCache.available = avail
	if avail {
		wslProbeCache.wslExePath = wslExe
	} else {
		wslProbeCache.wslExePath = ""
	}
	wslProbeCache.checked = time.Now()
	wslProbeCache.mu.Unlock()
	return avail, wslProbeCache.wslExePath
}

// ListWSLDistros returns installed user WSL distributions (excluding docker-desktop*).
func ListWSLDistros(ctx context.Context) []string {
	if runtime.GOOS != "windows" {
		return nil
	}
	avail, wslExe := DetectWSLAvailability(ctx)
	if !avail || wslExe == "" {
		return nil
	}
	wslProbeCache.mu.Lock()
	if !wslProbeCache.distrosChecked.IsZero() && time.Since(wslProbeCache.distrosChecked) < wslDistrosCacheTTL {
		cp := append([]string(nil), wslProbeCache.distros...)
		wslProbeCache.mu.Unlock()
		return cp
	}
	wslProbeCache.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	out, code, err := runHiddenCommand(ctx, wslExe, "--list", "--quiet")
	if err != nil || code != 0 {
		return nil
	}
	distros := ParseWSLDistros(out)
	wslProbeCache.mu.Lock()
	wslProbeCache.distros = append([]string(nil), distros...)
	wslProbeCache.distrosChecked = time.Now()
	wslProbeCache.mu.Unlock()
	return distros
}

// ---------- Windows Shell Choice Ordering (matching ref/orca windows-terminal-shell-choices.ts) ----------

// WindowsShellChoicesInput holds detected Windows shell availability and preferences.
type WindowsShellChoicesInput struct {
	DefaultShell      string
	PowerShellImpl    string
	PwshPath          string
	PowerShellPath    string
	CmdPath           string
	GitBashPath       string
	WSLPath           string
	WSLAvailable      bool
	IncludeHostShells bool
	IncludeWSLShell   bool
}

// BuildWindowsTerminalShellChoices returns:
//   - shells: canonical BuiltInWindowsTerminalShell IDs ordered default-first (exact Orca mobile contract)
//   - choices: rich choice objects with label, launch shell, resolved executable path, and default flag
//   - defaultShell: canonical ID of the first (default) shell, or ""
func BuildWindowsTerminalShellChoices(in WindowsShellChoicesInput) (shells []string, choices []TerminalShellChoice, defaultShell string) {
	byID := make(map[string]TerminalShellChoice, 4)
	var orderedIDs []string
	add := func(id, launchShell, label, path string) {
		orderedIDs = append(orderedIDs, id)
		byID[id] = TerminalShellChoice{
			ID:    id,
			Shell: launchShell,
			Label: label,
			Path:  path,
		}
	}

	if in.IncludeHostShells {
		psPath := ResolveWindowsPowerShellLaunch(WindowsShellPowerShell, in.PowerShellImpl, in.PwshPath, in.PowerShellPath)
		if psPath != "" {
			launch := WindowsShellPowerShell
			label := "PowerShell"
			if windowsBaseLower(psPath) == "pwsh.exe" {
				launch = WindowsShellPwsh
				label = "PowerShell 7"
			}
			add(WindowsShellPowerShell, launch, label, psPath)
		}
		if in.CmdPath != "" {
			add(WindowsShellCmd, WindowsShellCmd, "CMD Prompt", in.CmdPath)
		}
		if in.GitBashPath != "" {
			add(WindowsShellGitBash, WindowsShellGitBash, "Git Bash", in.GitBashPath)
		}
	}
	if in.IncludeWSLShell && in.WSLAvailable {
		add(WindowsShellWSL, WindowsShellWSL, "WSL", in.WSLPath)
	}

	if len(orderedIDs) == 0 {
		return []string{}, []TerminalShellChoice{}, ""
	}

	wantDefault := ""
	if canon, ok := CanonicalizeWindowsShellOverride(in.DefaultShell); ok {
		if canon == WindowsShellPwsh {
			canon = WindowsShellPowerShell
		}
		if canon == "bash.exe" {
			canon = WindowsShellGitBash
		}
		wantDefault = canon
	}

	first := orderedIDs[0]
	for _, id := range orderedIDs {
		if id == wantDefault {
			first = id
			break
		}
	}

	shells = make([]string, 0, len(orderedIDs))
	choices = make([]TerminalShellChoice, 0, len(orderedIDs))
	emit := func(id string, isDefault bool) {
		ch := byID[id]
		ch.IsDefault = isDefault
		shells = append(shells, id)
		choices = append(choices, ch)
	}
	emit(first, true)
	for _, id := range orderedIDs {
		if id != first {
			emit(id, false)
		}
	}
	return shells, choices, first
}
