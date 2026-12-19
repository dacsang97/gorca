package orcad

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeProfilesStaySeparate(t *testing.T) {
	base := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(k, base)
	}
	for _, k := range []string{"GORCA_USER_DATA_PATH", "GORCA_USER_DATA", "GORCA_PROFILE", "GORCA_GO_ORCAD_PROFILE", "GORCA_DEV_PROFILE"} {
		t.Setenv(k, "")
	}
	prod, err := ProductionRuntimeProfile()
	if err != nil {
		t.Fatal(err)
	}
	stock, err := defaultPlatformOrcaUserDataDir()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ORCA_USER_DATA_PATH", stock)
	t.Setenv("ORCA_USER_DATA", stock)
	if got, err := RuntimeProfile(); err != nil || got != prod {
		t.Fatalf("production = %s, %v", got, err)
	}
	t.Setenv("GORCA_GO_ORCAD_PROFILE", prod)
	t.Setenv("GORCA_PROFILE", prod)
	dev, err := DevRuntimeProfile()
	if err != nil || dev != filepath.Join(base, ".gorca", "dev-orcad-profile") {
		t.Fatalf("dev = %s, %v", dev, err)
	}
	for _, p := range []string{prod, stock, filepath.Dir(prod), filepath.Join(prod, "sub")} {
		t.Setenv("GORCA_DEV_PROFILE", p)
		if _, err := DevRuntimeProfile(); err == nil {
			t.Fatalf("accepted overlap %s", p)
		}
	}
	separate := filepath.Join(base, "custom")
	t.Setenv("GORCA_DEV_PROFILE", separate)
	if got, err := DevRuntimeProfile(); err != nil || got != separate {
		t.Fatalf("custom dev = %s, %v", got, err)
	}
	t.Setenv("GORCA_PROFILE", separate)
	if _, err := DevRuntimeProfile(); err == nil {
		t.Fatal("accepted custom production profile as dev")
	}
	t.Setenv("GORCA_PROFILE", prod)
	if err := os.MkdirAll(prod, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if os.Symlink(prod, alias) == nil {
		t.Setenv("GORCA_DEV_PROFILE", filepath.Join(alias, "sub"))
		if _, err := DevRuntimeProfile(); err == nil {
			t.Fatal("accepted production via symlink")
		}
	}
}
