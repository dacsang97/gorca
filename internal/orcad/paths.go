package orcad

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	PrimaryRuntimeMetadataFile   = "orca-runtime.json"
	CommitMarkerFile             = "gorca-migration-commit.json"
	PairedPortForwardsMirrorFile = "gorca-paired-port-forwards.json"
)

// HasCommittedMigration reports whether candidateRoot contains a valid committed migration marker.
func HasCommittedMigration(candidateRoot string) bool {
	if strings.TrimSpace(candidateRoot) == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(candidateRoot, CommitMarkerFile))
	if err != nil {
		return false
	}
	var m struct {
		SchemaVersion   int    `json:"schemaVersion"`
		ActiveProfileID string `json:"activeProfileId"`
	}
	return json.Unmarshal(raw, &m) == nil && m.SchemaVersion == 1 && strings.TrimSpace(m.ActiveProfileID) != ""
}

// WriteMirroredPairedPortForwards atomically persists the active profile's pairedPortForwards
// domain as a 0600 sidecar JSON file so remote-only desktop clients can restore forwards without SQLite.
func WriteMirroredPairedPortForwards(candidateRoot string, raw json.RawMessage) error {
	if strings.TrimSpace(candidateRoot) == "" {
		return nil
	}
	path := filepath.Join(candidateRoot, PairedPortForwardsMirrorFile)
	if len(raw) == 0 || string(raw) == "null" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return WritePrivateFileAtomic(path, raw)
}

// ReadMirroredPairedPortForwards reads the 0600 pairedPortForwards sidecar mirror if present.
func ReadMirroredPairedPortForwards(candidateRoot string) (json.RawMessage, error) {
	if strings.TrimSpace(candidateRoot) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(candidateRoot, PairedPortForwardsMirrorFile))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if !json.Valid(raw) {
		return nil, nil
	}
	return json.RawMessage(raw), nil
}

// RuntimeTransport describes a transport entry inside orca-runtime.json.
type RuntimeTransport struct {
	Kind     string `json:"kind"` // "unix" | "named-pipe" | "websocket"
	Endpoint string `json:"endpoint"`
}

// RuntimeMetadata matches ref/orca/src/shared/remote-runtime/bootstrap/runtime-bootstrap.ts.
type RuntimeMetadata struct {
	RuntimeID        string             `json:"runtimeId"`
	PID              int                `json:"pid"`
	Transports       []RuntimeTransport `json:"transports"`
	Transport        *RuntimeTransport  `json:"transport,omitempty"` // legacy singular transport
	AuthToken        string             `json:"authToken"`
	StartedAt        int64              `json:"startedAt"`
	HelperGeneration string             `json:"helperGeneration,omitempty"`
	HelperPTY        string             `json:"helperPty,omitempty"`
	// Older, single-host runtimes published the staged PTY here while busy.
	PendingHelperPTY   string `json:"pendingHelperPty,omitempty"`
	RuntimeImageSHA256 string `json:"runtimeImageSha256,omitempty"`
}

// FindTransport returns the first transport matching any of the requested kinds.
func (m *RuntimeMetadata) FindTransport(kinds ...string) (RuntimeTransport, bool) {
	if m == nil {
		return RuntimeTransport{}, false
	}
	for _, t := range m.Transports {
		for _, k := range kinds {
			if t.Kind == k {
				return t, true
			}
		}
	}
	if m.Transport != nil {
		for _, k := range kinds {
			if m.Transport.Kind == k {
				return *m.Transport, true
			}
		}
	}
	return RuntimeTransport{}, false
}

// ResolveUserDataDir resolves the Orca profile root using the exact precedence
// ORCA_USER_DATA_PATH > ORCA_USER_DATA > platform Orca default.
func ResolveUserDataDir() (string, error) {
	if p := strings.TrimSpace(os.Getenv("ORCA_USER_DATA_PATH")); p != "" {
		return filepath.Clean(p), nil
	}
	if p := strings.TrimSpace(os.Getenv("ORCA_USER_DATA")); p != "" {
		return filepath.Clean(p), nil
	}
	return defaultPlatformOrcaUserDataDir()
}

func defaultPlatformOrcaUserDataDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("orcad: resolve home dir: %w", err)
		}
		return filepath.Join(home, "Library", "Application Support", "orca"), nil
	case "windows":
		if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
			return filepath.Join(appData, "orca"), nil
		}
		cfg, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("orcad: resolve AppData: %w", err)
		}
		return filepath.Join(cfg, "orca"), nil
	default:
		cfg, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("orcad: resolve config dir: %w", err)
		}
		return filepath.Join(cfg, "orca"), nil
	}
}

func RuntimeMetadataPath(userDataDir string) string {
	return filepath.Join(userDataDir, PrimaryRuntimeMetadataFile)
}

func ReadRuntimeMetadata(userDataDir string) (*RuntimeMetadata, error) {
	data, err := os.ReadFile(RuntimeMetadataPath(userDataDir))
	if err != nil {
		return nil, err
	}
	var meta RuntimeMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("orcad: parse %s: %w", PrimaryRuntimeMetadataFile, err)
	}
	if meta.RuntimeID == "" || meta.PID <= 0 || meta.StartedAt <= 0 {
		return nil, errors.New("orcad: runtime metadata missing runtimeId, pid, or startedAt")
	}
	return &meta, nil
}

// EnsurePrivateDir creates dir with owner-only permissions (0700 on Unix; protected owner DACL on Windows).
func EnsurePrivateDir(dir string) error {
	if runtime.GOOS != "windows" {
		if st, err := os.Lstat(dir); err == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("orcad: refusing symlink private directory: %s", dir)
			}
			if st.IsDir() && st.Mode().Perm() == 0o700 {
				return nil
			}
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return restrictPathOwnerOnly(dir, true)
}

// RestrictPathOwnerOnly restricts an existing file or directory to the current OS owner
// (0600/0700 on Unix; protected SY+BA+owner DACL on Windows).
func RestrictPathOwnerOnly(path string, isDir bool) error {
	return restrictPathOwnerOnly(path, isDir)
}

// ReadMachineIdentity returns the stable OS machine identity string (if available) for hostDescriptor HMAC binding.
func ReadMachineIdentity() string {
	if v := readMachineIdentity(); v != nil {
		return *v
	}
	return ""
}

// IsTailnetIPv4 reports whether ip falls inside CGNAT / Tailscale 100.64.0.0/10.
func IsTailnetIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

var tailscaleIPv6Prefix = netip.MustParsePrefix("fd7a:115c:a1e0::/48")

// DetectTailscaleIPv4 returns the first CGNAT IPv4 address on an active
// adapter identified as Tailscale, or "" if no such adapter is found.
func DetectTailscaleIPv4() string {
	return detectInterfaceIPv4(tailscaleInterfaceIPv4)
}

func tailscaleInterfaceIPv4(name string, addrs []net.Addr) string {
	if len(name) >= len("tailscale") && strings.EqualFold(name[:len("tailscale")], "tailscale") {
		return firstInterfaceIPv4(addrs, IsTailnetIPv4)
	}
	// macOS Network Extensions share utun names. The Tailscale IPv6 prefix
	// distinguishes them from other VPNs that also use CGNAT IPv4.
	for _, addr := range addrs {
		if ip, ok := netip.AddrFromSlice(interfaceIP(addr)); ok && tailscaleIPv6Prefix.Contains(ip) {
			return firstInterfaceIPv4(addrs, IsTailnetIPv4)
		}
	}
	return ""
}

// DetectPrivateLANIPv4 inspects local network interfaces and returns the first
// active RFC1918 private LAN IPv4 address (10/8, 172.16/12, 192.168/16), or "".
func DetectPrivateLANIPv4() string {
	return detectInterfaceIPv4(func(_ string, addrs []net.Addr) string {
		return firstInterfaceIPv4(addrs, net.IP.IsPrivate)
	})
}

func detectInterfaceIPv4(selectIPv4 func(string, []net.Addr) string) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		if ip := selectIPv4(iface.Name, addrs); ip != "" {
			return ip
		}
	}
	return ""
}

func firstInterfaceIPv4(addrs []net.Addr, match func(net.IP) bool) string {
	for _, addr := range addrs {
		if ip := interfaceIP(addr).To4(); ip != nil && match(ip) {
			return ip.String()
		}
	}
	return ""
}

func interfaceIP(addr net.Addr) net.IP {
	switch addr := addr.(type) {
	case *net.IPNet:
		return addr.IP
	case *net.IPAddr:
		return addr.IP
	default:
		return nil
	}
}

const NativeManifestFileName = "gorca-native-manifest.json"

// NativeOrcadManifest seals the target OS/arch and SHA-256 digests of every staged native helper in `orcad/`.
type NativeOrcadManifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	Target        string            `json:"target"`
	Version       string            `json:"version"`
	Files         map[string]string `json:"files"`
}

// NativeOrcadBundle holds verified absolute paths to the pure-Go `orcad`, pure-Go `orca` CLI,
// and Rust `orca-terminal-host` + `orca-sidecar` executables (zero Node/Bun).
type NativeOrcadBundle struct {
	Dir                string
	OrcadBinary        string
	OrcaCLIBinary      string
	ConPTYDir          string
	PtyHostBinary      string
	WatcherBinary      string
	WebClientRoot      string
	HelperGeneration   string
	Bundled            bool
	RuntimeImageSHA256 string
	CLIImageSHA256     string
	ConPTYDLLSHA256    string
	OpenConsoleSHA256  string
}

// VerifyNativeOrcadBundle validates a staged `orcad/` (or `orcad-go/`) directory fail-closed:
//   - refuses any legacy `orcad.js` or sibling `runtimes/node-*`
//   - verifies regular-file executable presence and native binary header (PE x64 / Mach-O arm64)
//   - verifies every SHA-256 digest in `gorca-native-manifest.json` (mandatory when `requireManifest == true`).
func VerifyNativeOrcadBundle(dir string, requireManifest bool) (NativeOrcadBundle, error) {
	return verifyNativeOrcadBundle(dir, requireManifest, false, runtime.GOOS, runtime.GOARCH)
}

// VerifyPackagedOrcad checks the embedded Go daemon without requiring downloaded helpers.
func VerifyPackagedOrcad(dir string) (NativeOrcadBundle, error) {
	return VerifyPackagedOrcadForTarget(dir, runtime.GOOS, runtime.GOARCH)
}

// VerifyPackagedOrcadForTarget checks a packaged Go daemon staged for targetOS/targetArch
// (allowing cross-OS release packaging, e.g. verifying a windows-amd64 bundle on Linux).
func VerifyPackagedOrcadForTarget(dir, targetOS, targetArch string) (NativeOrcadBundle, error) {
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	if targetArch == "" {
		targetArch = runtime.GOARCH
	}
	return verifyNativeOrcadBundle(dir, true, true, targetOS, targetArch)
}

func verifyNativeOrcadBundle(dir string, requireManifest, runtimeOnly bool, targetOS, targetArch string) (NativeOrcadBundle, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return NativeOrcadBundle{}, err
	}
	st, err := os.Lstat(absDir)
	if err != nil || !st.IsDir() {
		return NativeOrcadBundle{}, fmt.Errorf("orcad: native bundle directory unavailable: %s", absDir)
	}
	// Anti-Node/JS guard: refuse if any JS bundle or Node/Bun runtime exists in absDir, parent Resources, or sibling runtimes!
	if err := enforceZeroNodeJSBundleGuard(absDir); err != nil {
		return NativeOrcadBundle{}, err
	}

	ext := ""
	if targetOS == "windows" {
		ext = ".exe"
	}
	reqBins := []string{
		"gorcad" + ext,
		"gorca" + ext,
		"orca-terminal-host" + ext,
		"orca-sidecar" + ext,
	}
	if runtimeOnly {
		if _, _, cliErr := LstatRegularNoSymlink(absDir, "gorca"+ext); cliErr == nil {
			reqBins = reqBins[:2]
		} else {
			reqBins = reqBins[:1]
		}
	}

	for _, rel := range reqBins {
		p, fi, sErr := LstatRegularNoSymlink(absDir, rel)
		if sErr != nil {
			return NativeOrcadBundle{}, fmt.Errorf("orcad: missing or invalid native helper %s: %w", rel, sErr)
		}
		if targetOS != "windows" && fi.Mode()&0o111 == 0 {
			return NativeOrcadBundle{}, fmt.Errorf("orcad: native helper %s is not executable", rel)
		}
		if hErr := verifyNativeBinaryHeader(p, targetOS, targetArch, true); hErr != nil {
			return NativeOrcadBundle{}, hErr
		}
		if requireManifest && targetOS == "darwin" && runtime.GOOS == "darwin" {
			if cErr := VerifyDarwinCodesign(p); cErr != nil {
				return NativeOrcadBundle{}, cErr
			}
		}
	}

	_, _, manStatErr := LstatRegularNoSymlink(absDir, NativeManifestFileName)
	var manRaw []byte
	var manErr error
	if manStatErr != nil {
		manErr = manStatErr
	} else {
		manRaw, manErr = os.ReadFile(filepath.Join(absDir, NativeManifestFileName))
	}
	var parsedManifest *NativeOrcadManifest
	var orcadSHA256 string
	var cliSHA256 string
	var conptyDLLSHA256 string
	var openConsoleSHA256 string
	if manErr != nil {
		if requireManifest || !errors.Is(manErr, os.ErrNotExist) {
			return NativeOrcadBundle{}, fmt.Errorf("orcad: read %s: %w", NativeManifestFileName, manErr)
		}
	} else {
		var man NativeOrcadManifest
		if err := json.Unmarshal(manRaw, &man); err != nil || man.SchemaVersion != 1 || len(man.Files) == 0 {
			return NativeOrcadBundle{}, fmt.Errorf("orcad: invalid %s", NativeManifestFileName)
		}
		wantTarget := targetOS + "-" + targetArch
		if man.Target != wantTarget {
			return NativeOrcadBundle{}, fmt.Errorf("orcad: manifest target mismatch: got %q, want %q", man.Target, wantTarget)
		}
		for _, rel := range reqBins {
			relSlash := filepath.ToSlash(rel)
			if strings.TrimSpace(man.Files[relSlash]) == "" {
				return NativeOrcadBundle{}, fmt.Errorf("orcad: %s missing SHA-256 entry for %s", NativeManifestFileName, relSlash)
			}
		}
		for relSlash, wantSHA := range man.Files {
			fullPath, _, lErr := LstatRegularNoSymlink(absDir, relSlash)
			if lErr != nil {
				return NativeOrcadBundle{}, fmt.Errorf("orcad: unsafe or missing path %q in %s: %w", relSlash, NativeManifestFileName, lErr)
			}
			data, hErr := readHashableNativeBinary(fullPath)
			if hErr != nil {
				return NativeOrcadBundle{}, fmt.Errorf("orcad: verify %s: %w", relSlash, hErr)
			}
			gotSigSHA, hErr := SignatureInvariantBytesDigestHex(data)
			if hErr != nil {
				return NativeOrcadBundle{}, fmt.Errorf("orcad: verify %s: %w", relSlash, hErr)
			}
			wantTrim := strings.TrimSpace(wantSHA)
			isOrcadBin := relSlash == reqBins[0]
			isCLIBin := len(reqBins) >= 2 && relSlash == reqBins[1]
			isConPTYDLL := targetOS == "windows" && relSlash == "conpty/conpty.dll"
			isOpenConsole := targetOS == "windows" && relSlash == "conpty/OpenConsole.exe"
			sigMatches := strings.EqualFold(gotSigSHA, wantTrim)
			if isOrcadBin || isCLIBin || isConPTYDLL || isOpenConsole || !sigMatches {
				sum := sha256.Sum256(data)
				rawSHA := hex.EncodeToString(sum[:])
				if isOrcadBin {
					orcadSHA256 = rawSHA
				}
				if isCLIBin {
					cliSHA256 = rawSHA
				}
				if isConPTYDLL {
					conptyDLLSHA256 = rawSHA
				}
				if isOpenConsole {
					openConsoleSHA256 = rawSHA
				}
				if !sigMatches && !strings.EqualFold(rawSHA, wantTrim) {
					return NativeOrcadBundle{}, fmt.Errorf("orcad: SHA-256 mismatch for %s (got %s, want %s)", relSlash, gotSigSHA, wantTrim)
				}
			}
		}
		parsedManifest = &man
	}

	conptyDir := ""
	if targetOS == "windows" {
		if _, _, dllErr := LstatRegularNoSymlink(absDir, "conpty/conpty.dll"); dllErr == nil {
			if _, _, ocErr := LstatRegularNoSymlink(absDir, "conpty/OpenConsole.exe"); ocErr == nil {
				conptyDir = filepath.Join(absDir, "conpty")
			}
		}
	}

	if runtimeOnly {
		orcadBin := filepath.Join(absDir, reqBins[0])
		cliBin := orcadBin
		if len(reqBins) >= 2 {
			cliBin = filepath.Join(absDir, reqBins[1])
		}
		return NativeOrcadBundle{
			Dir:                absDir,
			OrcadBinary:        orcadBin,
			OrcaCLIBinary:      cliBin,
			ConPTYDir:          conptyDir,
			Bundled:            true,
			RuntimeImageSHA256: orcadSHA256,
			CLIImageSHA256:     cliSHA256,
			ConPTYDLLSHA256:    conptyDLLSHA256,
			OpenConsoleSHA256:  openConsoleSHA256,
		}, nil
	}
	webRoot := ""
	for _, relBase := range []string{"mobile-web", "out/mobile-web"} {
		if _, _, wErr := LstatRegularNoSymlink(absDir, relBase+"/manifest.json"); wErr == nil {
			cand := filepath.Join(absDir, filepath.FromSlash(relBase))
			if parsedManifest != nil {
				if err := verifyDirectoryCoveredByManifest(absDir, cand, parsedManifest.Files); err != nil {
					return NativeOrcadBundle{}, err
				}
			}
			webRoot = cand
			break
		}
	}

	return NativeOrcadBundle{
		Dir:                absDir,
		OrcadBinary:        filepath.Join(absDir, "gorcad"+ext),
		OrcaCLIBinary:      filepath.Join(absDir, "gorca"+ext),
		ConPTYDir:          conptyDir,
		PtyHostBinary:      filepath.Join(absDir, "orca-terminal-host"+ext),
		WatcherBinary:      filepath.Join(absDir, "orca-sidecar"+ext),
		WebClientRoot:      webRoot,
		Bundled:            manErr == nil,
		RuntimeImageSHA256: orcadSHA256,
		CLIImageSHA256:     cliSHA256,
		ConPTYDLLSHA256:    conptyDLLSHA256,
		OpenConsoleSHA256:  openConsoleSHA256,
	}, nil
}

// ResolveBundledNativeOrcad locates a verified pure-Go `orcad/` (or `orcad-go/`) bundle
// across `GORCA_ORCAD_BIN`, `searchDirs`, executable Resources, or workspace `resources/<os>-<arch>/`.
func ResolveBundledNativeOrcad(requireManifest bool, searchDirs ...string) (NativeOrcadBundle, error) {
	if !requireManifest {
		if envBin := strings.TrimSpace(DaemonBinaryOverride()); envBin != "" {
			return VerifyNativeOrcadBundle(filepath.Dir(envBin), false)
		}
	}
	var bases []string
	bases = append(bases, searchDirs...)
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		bases = append(bases,
			exeDir,
			filepath.Join(exeDir, "resources"),
			filepath.Join(exeDir, "..", "Resources"),
		)
	}
	if !requireManifest {
		if cwd, err := os.Getwd(); err == nil {
			bases = append(bases, filepath.Join(cwd, "resources", runtime.GOOS+"-"+runtime.GOARCH))
		}
	}
	var lastErr error
	for _, base := range bases {
		if strings.TrimSpace(base) == "" {
			continue
		}
		for _, sub := range []string{"gorcad", "orcad", "orcad-go", "."} {
			candDir := filepath.Join(base, sub)
			if st, err := os.Stat(candDir); err != nil || !st.IsDir() {
				continue
			}
			b, vErr := VerifyNativeOrcadBundle(candDir, requireManifest)
			if requireManifest && vErr != nil {
				b, vErr = VerifyPackagedOrcad(candDir)
			}
			if vErr == nil {
				return b, nil
			}
			lastErr = vErr
		}
	}
	if lastErr != nil {
		return NativeOrcadBundle{}, lastErr
	}
	return NativeOrcadBundle{}, errors.New("orcad: could not locate verified native Go orcad bundle in resources")
}

func fileSHA256Hex(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func enforceZeroNodeJSBundleGuard(absDir string) error {
	checkEntryName := func(name string, inMobileWeb bool) error {
		low := strings.ToLower(name)
		if low == "orcad.js" || low == "node" || low == "node.exe" || low == "bun" || low == "bun.exe" {
			return fmt.Errorf("orcad: refused legacy JS bundle/runtime %s in %s", name, absDir)
		}
		if !inMobileWeb && (strings.HasSuffix(low, ".cjs") || strings.HasSuffix(low, ".mjs")) {
			return fmt.Errorf("orcad: refused legacy JS module %s in %s", name, absDir)
		}
		return nil
	}
	if entries, err := os.ReadDir(absDir); err == nil {
		for _, ent := range entries {
			if err := checkEntryName(ent.Name(), false); err != nil {
				return err
			}
		}
	}
	if parentEntries, pErr := os.ReadDir(filepath.Join(absDir, "..")); pErr == nil {
		for _, ent := range parentEntries {
			low := strings.ToLower(ent.Name())
			if low == "node" || low == "node.exe" || low == "bun" || low == "bun.exe" || low == "orcad.js" {
				return fmt.Errorf("orcad: refused legacy JS runtime %s alongside %s", ent.Name(), absDir)
			}
		}
	}
	if rtEntries, rtErr := os.ReadDir(filepath.Join(absDir, "..", "runtimes")); rtErr == nil {
		for _, ent := range rtEntries {
			low := strings.ToLower(ent.Name())
			if strings.HasPrefix(low, "node") || strings.HasPrefix(low, "bun") {
				return fmt.Errorf("orcad: refused legacy JS runtime %s alongside %s", ent.Name(), absDir)
			}
		}
	}
	return nil
}

func verifyDirectoryCoveredByManifest(absRoot, subDir string, manifestFiles map[string]string) error {
	return filepath.WalkDir(subDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("orcad: symlink refused inside %s", p)
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(absRoot, p)
		if rErr != nil {
			return rErr
		}
		relSlash := filepath.ToSlash(rel)
		if strings.TrimSpace(manifestFiles[relSlash]) == "" {
			return fmt.Errorf("orcad: unsealed file %s missing from %s", relSlash, NativeManifestFileName)
		}
		return nil
	})
}

func verifyNativeBinaryHeader(path, goos, goarch string, mustBeExecutable bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [512]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err
	}
	switch goos {
	case "windows":
		if n < 64 || hdr[0] != 'M' || hdr[1] != 'Z' {
			return fmt.Errorf("orcad: %s is not a valid Windows PE image", filepath.Base(path))
		}
		peOff := int(binary.LittleEndian.Uint32(hdr[0x3C:0x40]))
		var peHdr [24]byte
		if peOff < 0 || func() error { _, rErr := f.ReadAt(peHdr[:], int64(peOff)); return rErr }() != nil {
			return fmt.Errorf("orcad: %s unreadable PE header", filepath.Base(path))
		}
		if peHdr[0] != 'P' || peHdr[1] != 'E' || peHdr[2] != 0 || peHdr[3] != 0 {
			return fmt.Errorf("orcad: %s missing PE\\0\\0 signature", filepath.Base(path))
		}
		machine := binary.LittleEndian.Uint16(peHdr[4:6])
		if goarch == "amd64" && machine != 0x8664 {
			return fmt.Errorf("orcad: %s PE machine is 0x%04x, want x64 (0x8664)", filepath.Base(path), machine)
		}
		chars := binary.LittleEndian.Uint16(peHdr[22:24])
		if chars&peImageFileExec == 0 {
			return fmt.Errorf("orcad: %s is not an executable PE image", filepath.Base(path))
		}
		if mustBeExecutable && chars&peImageFileDLL != 0 {
			return fmt.Errorf("orcad: %s is a DLL, expected executable PE image", filepath.Base(path))
		}
	case "darwin":
		if n < 32 {
			return fmt.Errorf("orcad: %s is too short to be a Mach-O binary", filepath.Base(path))
		}
		magicLE := binary.LittleEndian.Uint32(hdr[0:4])
		magicBE := binary.BigEndian.Uint32(hdr[0:4])
		wantCPU := uint32(0x0100000c) // CPU_TYPE_ARM64
		if goarch == "amd64" {
			wantCPU = 0x01000007 // CPU_TYPE_X86_64
		}
		if magicBE == machOFatMagicBE {
			nArch := int(binary.BigEndian.Uint32(hdr[4:8]))
			if nArch <= 0 || nArch > 16 || n < 8+nArch*20 {
				return fmt.Errorf("orcad: %s invalid Universal Mach-O header", filepath.Base(path))
			}
			matchedSlice := false
			for i := 0; i < nArch; i++ {
				ent := hdr[8+i*20 : 8+(i+1)*20]
				cpu := binary.BigEndian.Uint32(ent[0:4])
				sOff := int64(binary.BigEndian.Uint32(ent[8:12]))
				if cpu == wantCPU {
					var subHdr [32]byte
					if _, rErr := f.ReadAt(subHdr[:], sOff); rErr != nil {
						return fmt.Errorf("orcad: %s unreadable Mach-O slice", filepath.Base(path))
					}
					if binary.LittleEndian.Uint32(subHdr[0:4]) != machOMagic64 {
						return fmt.Errorf("orcad: %s fat slice is not 64-bit Mach-O", filepath.Base(path))
					}
					if mustBeExecutable && binary.LittleEndian.Uint32(subHdr[12:16]) != machOFileTypeExec {
						return fmt.Errorf("orcad: %s Mach-O slice is not MH_EXECUTE", filepath.Base(path))
					}
					matchedSlice = true
					break
				}
			}
			if !matchedSlice {
				return fmt.Errorf("orcad: %s Universal Mach-O missing %s slice", filepath.Base(path), goarch)
			}
			return nil
		}
		if magicLE != machOMagic64 {
			return fmt.Errorf("orcad: %s is not a 64-bit Mach-O binary (magic 0x%x)", filepath.Base(path), magicLE)
		}
		cpuType := binary.LittleEndian.Uint32(hdr[4:8])
		if cpuType != wantCPU {
			return fmt.Errorf("orcad: %s Mach-O cputype is 0x%x, want 0x%x", filepath.Base(path), cpuType, wantCPU)
		}
		fileType := binary.LittleEndian.Uint32(hdr[12:16])
		if mustBeExecutable && fileType != machOFileTypeExec {
			return fmt.Errorf("orcad: %s Mach-O filetype is 0x%x, want MH_EXECUTE (0x2)", filepath.Base(path), fileType)
		}
	case "linux":
		return verifyELFHeader(filepath.Base(path), hdr[:n], goarch, mustBeExecutable)
	}
	return nil
}

// verifyELFHeader checks that hdr, the start of a file, is a little-endian 64-bit ELF image
// for goarch (x86-64 or ARM64), and, when mustBeExecutable, an executable (a position-independent
// executable is one: its type is ET_DYN) and not a relocatable object or a core file.
func verifyELFHeader(name string, hdr []byte, goarch string, mustBeExecutable bool) error {
	const (
		elfClass64  = 2
		elfDataLSB  = 1
		elfTypeExec = 2
		elfTypeDyn  = 3
		machineX64  = 0x3e
		machineARM  = 0xb7
	)
	if len(hdr) < 20 || string(hdr[:4]) != "\x7fELF" {
		return fmt.Errorf("orcad: %s is not an ELF binary", name)
	}
	if hdr[4] != elfClass64 || hdr[5] != elfDataLSB {
		return fmt.Errorf("orcad: %s is not a 64-bit little-endian ELF binary", name)
	}
	wantMachine := uint16(0)
	switch goarch {
	case "amd64":
		wantMachine = machineX64
	case "arm64":
		wantMachine = machineARM
	default:
		return fmt.Errorf("orcad: no ELF machine known for %s", goarch)
	}
	if machine := binary.LittleEndian.Uint16(hdr[18:20]); machine != wantMachine {
		return fmt.Errorf("orcad: %s ELF machine is 0x%04x, want 0x%04x (%s)", name, machine, wantMachine, goarch)
	}
	if kind := binary.LittleEndian.Uint16(hdr[16:18]); mustBeExecutable && kind != elfTypeExec && kind != elfTypeDyn {
		return fmt.Errorf("orcad: %s ELF type is 0x%x, want an executable", name, kind)
	}
	return nil
}

// ProductionRuntimeProfile is the Orcad profile of packaged GOrca: the
// "orcad-profile" folder in the desktop app's user data folder, which mygo
// places at the user config folder joined with the app name.
func ProductionRuntimeProfile() (string, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("orcad: resolve production profile: %w", err)
	}
	return filepath.Join(cfg, "GOrca", "orcad-profile"), nil
}

// DefaultDevRuntimeProfile keeps the original dev data across upgrades.
func DefaultDevRuntimeProfile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("orcad: resolve dev profile: %w", err)
	}
	return filepath.Join(home, ".gorca", "dev-orcad-profile"), nil
}
