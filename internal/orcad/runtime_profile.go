package orcad

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ProfileOverride accepts the old GOrca setting during upgrades. Stock Orca
// variables can describe the import source, never a new GOrca destination.
func ProfileOverride() string {
	for _, key := range []string{"GORCA_PROFILE", "GORCA_USER_DATA_PATH", "GORCA_USER_DATA", "GORCA_GO_ORCAD_PROFILE"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func RuntimeProfile() (string, error) {
	if dir := ProfileOverride(); dir != "" {
		return filepath.Abs(dir)
	}
	// Old terminals exported only ORCA_USER_DATA_PATH. Require evidence of
	// ownership before following it, even if Orca is already running.
	for _, key := range []string{"ORCA_USER_DATA_PATH", "ORCA_USER_DATA"} {
		if dir := strings.TrimSpace(os.Getenv(key)); dir != "" && HasCommittedMigration(dir) {
			return filepath.Abs(dir)
		}
	}
	return ProductionRuntimeProfile()
}

// DevRuntimeProfile deliberately ignores the launching terminal's profile.
// Resolve existing parents as well as the leaf so symlink aliases cannot put
// developer writes inside an installed app's profile.
func DevRuntimeProfile() (string, error) {
	dir := strings.TrimSpace(os.Getenv("GORCA_DEV_PROFILE"))
	if dir == "" {
		var err error
		dir, err = DefaultDevRuntimeProfile()
		if err != nil {
			return "", err
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := CheckDevProfile(abs); err != nil {
		return "", err
	}
	return abs, nil
}

func CheckDevProfile(dir string) error {
	prod, err := ProductionRuntimeProfile()
	if err != nil {
		return err
	}
	stock, err := defaultPlatformOrcaUserDataDir()
	if err != nil {
		return err
	}
	candidate, err := canonicalProfilePath(dir)
	if err != nil {
		return err
	}
	roots := []string{prod, stock}
	for _, key := range []string{"GORCA_PROFILE", "GORCA_USER_DATA_PATH", "GORCA_USER_DATA"} {
		if custom := strings.TrimSpace(os.Getenv(key)); custom != "" {
			roots = append(roots, custom)
		}
	}
	for _, root := range roots {
		other, err := canonicalProfilePath(root)
		if err != nil {
			return err
		}
		sep := string(filepath.Separator)
		if strings.HasPrefix(candidate+sep, other+sep) || strings.HasPrefix(other+sep, candidate+sep) {
			return errors.New("GORCA_DEV_PROFILE overlaps an installed profile. Choose a separate directory")
		}
	}
	return nil
}

func canonicalProfilePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var tail string
	for {
		real, err := filepath.EvalSymlinks(path)
		if err == nil {
			full := filepath.Join(real, tail)
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				full = strings.ToLower(full)
			}
			return full, nil
		}
		if !os.IsNotExist(err) || filepath.Dir(path) == path {
			return "", err
		}
		tail = filepath.Join(filepath.Base(path), tail)
		path = filepath.Dir(path)
	}
}

func CLIBinaryOverride() string {
	if value := strings.TrimSpace(os.Getenv("GORCA_CLI_BIN")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("GORCA_ORCA_CLI_BIN"))
}

func DaemonBinaryOverride() string {
	if value := strings.TrimSpace(os.Getenv("GORCA_DAEMON_BIN")); value != "" {
		return value
	}
	return strings.TrimSpace(os.Getenv("GORCA_ORCAD_BIN"))
}
