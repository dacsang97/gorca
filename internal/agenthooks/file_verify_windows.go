//go:build windows

package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
)

func validatePrivateDiscoveryFile(path string) error {
	parent := filepath.Dir(path)
	dirInfo, err := os.Lstat(parent)
	if err != nil {
		return fmt.Errorf("agenthooks: lstat discovery dir: %w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
		return fmt.Errorf("agenthooks: discovery parent %q must be a non-symlink directory", parent)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("agenthooks: lstat discovery file: %w", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("agenthooks: discovery file %q must be a regular non-symlink file", path)
	}
	return nil
}
