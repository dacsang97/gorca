//go:build linux

package orcadserver

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// orcad accepts an installed desktop only at the place the Debian package puts it: /opt/<slug>/<slug>,
// where MyGo installs the app of mygo.json (its slug names the folder and the executable).
func TestTheDesktopOfTheDebianPackageIsWhereOrcadLooks(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "mygo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct{ Slug string }
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg.Slug == "" {
		t.Fatalf("mygo.json has no slug: %v", err)
	}
	want := "/opt/" + cfg.Slug + "/" + cfg.Slug
	got := fixedDesktopPathsFor("linux")
	if len(got) != 1 || got[0] != want {
		t.Fatalf("fixedDesktopPathsFor(linux) = %v, want [%s]", got, want)
	}
	if !desktopNames[filepath.Base(want)] {
		t.Fatalf("%q is not a name a desktop executable may have", filepath.Base(want))
	}
}
