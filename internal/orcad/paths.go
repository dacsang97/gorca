package orcad

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const PrimaryRuntimeMetadataFile = "orca-runtime.json"

// RuntimeTransport describes a transport entry inside orca-runtime.json.
type RuntimeTransport struct {
	Kind     string `json:"kind"`     // "unix" | "named-pipe" | "websocket"
	Endpoint string `json:"endpoint"`
}

// RuntimeMetadata matches ref/orca/src/shared/remote-runtime/bootstrap/runtime-bootstrap.ts.
type RuntimeMetadata struct {
	RuntimeID  string             `json:"runtimeId"`
	PID        int                `json:"pid"`
	Transports []RuntimeTransport `json:"transports"`
	Transport  *RuntimeTransport  `json:"transport,omitempty"` // legacy singular transport
	AuthToken  string             `json:"authToken"`
	StartedAt  int64              `json:"startedAt"`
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
	if meta.RuntimeID == "" {
		return nil, errors.New("orcad: runtime metadata missing runtimeId")
	}
	return &meta, nil
}

// EnsurePrivateDir creates dir with mode 0700 (owner rwx only, never 0600 which breaks POSIX traversal).
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(dir, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// IsTailnetIPv4 reports whether ip falls inside CGNAT / Tailscale 100.64.0.0/10.
func IsTailnetIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

// DetectTailscaleIPv4 inspects local network interfaces and returns the first
// active Tailscale IPv4 address (100.64.0.0/10), or "" if Tailscale is not active.
func DetectTailscaleIPv4() string {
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
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if IsTailnetIPv4(ip) {
				return ip.To4().String()
			}
		}
	}
	return ""
}

// BundledOrcadPaths holds resolved paths for launching orcad.js with its pinned Node runtime.
type BundledOrcadPaths struct {
	NodeBinary string
	OrcadJS    string
	Bundled    bool
}

// ResolveBundledOrcad locates orcad/orcad.js and its sibling runtimes/node-<sha256> executable
// from searchDirs (e.g. mygo.PathResources, executable dir, dev ../orca-dacsang97/out).
func ResolveBundledOrcad(searchDirs ...string) (BundledOrcadPaths, error) {
	if envJS := strings.TrimSpace(os.Getenv("GORCA_ORCAD_JS")); envJS != "" {
		nodeBin := strings.TrimSpace(os.Getenv("GORCA_NODE_BIN"))
		if nodeBin == "" {
			if pinned, ok := findSiblingNodeRuntime(filepath.Dir(envJS)); ok {
				nodeBin = pinned
			} else {
				nodeBin = "node"
			}
		}
		return BundledOrcadPaths{NodeBinary: nodeBin, OrcadJS: envJS}, nil
	}

	candidates := make([]string, 0, len(searchDirs)+4)
	candidates = append(candidates, searchDirs...)
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			exeDir,
			filepath.Join(exeDir, "..", "Resources"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "resources", runtime.GOOS+"-"+runtime.GOARCH),
			filepath.Join(cwd, "..", "orca-dacsang97", "out"),
			filepath.Join(cwd, "orca-dacsang97", "out"),
			filepath.Join(cwd, "..", "ref", "orca", "out"),
		)
	}

	for _, base := range candidates {
		orcadDir := filepath.Join(base, "orcad")
		orcadJS := filepath.Join(orcadDir, "orcad.js")
		if info, err := os.Stat(orcadJS); err == nil && !info.IsDir() {
			if pinned, ok := findSiblingNodeRuntime(orcadDir); ok {
				return BundledOrcadPaths{
					NodeBinary: pinned,
					OrcadJS:    orcadJS,
					Bundled:    true,
				}, nil
			}
			return BundledOrcadPaths{
				NodeBinary: "node",
				OrcadJS:    orcadJS,
				Bundled:    false,
			}, nil
		}
	}
	return BundledOrcadPaths{}, errors.New("orcad: could not locate orcad/orcad.js in resources or workspace")
}

// findSiblingNodeRuntime checks <orcadDir>/.runtime-node or scans ../runtimes/node-*/(bin/node|node.exe).
func findSiblingNodeRuntime(orcadDir string) (string, bool) {
	runtimesDir := filepath.Join(orcadDir, "..", "runtimes")
	nodeRel := filepath.Join("bin", "node")
	if runtime.GOOS == "windows" {
		nodeRel = "node.exe"
	}
	if marker, err := os.ReadFile(filepath.Join(orcadDir, ".runtime-node")); err == nil {
		sha := strings.TrimSpace(string(marker))
		if sha != "" {
			candidate := filepath.Join(runtimesDir, "node-"+sha, nodeRel)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, true
			}
		}
	}
	entries, err := os.ReadDir(runtimesDir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "node-") {
			continue
		}
		candidate := filepath.Join(runtimesDir, entry.Name(), nodeRel)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
	}
	return "", false
}
