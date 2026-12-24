//go:build linux

package orcad

import (
	"path/filepath"
	"testing"
)

// GOrca keeps its profile, and reads the stock Orca profile it imports, under $XDG_CONFIG_HOME
// (~/.config when it is unset). These are where data already is for existing Linux users, so they
// must not move: the test pins them.
func TestLinuxProfilesFollowXDGConfigHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ORCA_USER_DATA_PATH", "")
	t.Setenv("ORCA_USER_DATA", "")

	t.Setenv("XDG_CONFIG_HOME", "")
	prod, err := ProductionRuntimeProfile()
	if err != nil || prod != filepath.Join(home, ".config", "GOrca", "orcad-profile") {
		t.Fatalf("ProductionRuntimeProfile() = %q, %v", prod, err)
	}
	stock, err := ResolveUserDataDir()
	if err != nil || stock != filepath.Join(home, ".config", "orca") {
		t.Fatalf("ResolveUserDataDir() = %q, %v", stock, err)
	}

	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	prod, err = ProductionRuntimeProfile()
	if err != nil || prod != filepath.Join(cfg, "GOrca", "orcad-profile") {
		t.Fatalf("ProductionRuntimeProfile() with XDG_CONFIG_HOME = %q, %v", prod, err)
	}
	stock, err = ResolveUserDataDir()
	if err != nil || stock != filepath.Join(cfg, "orca") {
		t.Fatalf("ResolveUserDataDir() with XDG_CONFIG_HOME = %q, %v", stock, err)
	}
}
