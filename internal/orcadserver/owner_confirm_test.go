package orcadserver

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestOwnerDialogIconIsTheAppIconOnlyFromAPackagedBundle(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	name := "GOrca.app"
	if runtime.GOOS != "windows" {
		name = `GO"rca\x.app` // a quote and a backslash must come out escaped
	}
	res := filepath.Join(root, name, "Contents", "Resources")
	if err := os.MkdirAll(filepath.Join(res, "gorcad"), 0o755); err != nil {
		t.Fatal(err)
	}
	orcad := filepath.Join(res, "gorcad", "gorcad") // the packaged layout
	if err := os.WriteFile(orcad, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ownerIconClause(orcad); got != "caution" {
		t.Fatalf("without AppIcon.icns the dialog must fall back to caution, got %q", got)
	}
	icon := filepath.Join(res, "AppIcon.icns")
	if err := os.WriteFile(icon, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := `(POSIX file "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(icon) + `" as alias)`
	if got := ownerIconClause(orcad); got != want {
		t.Fatalf("icon clause = %q, want the quoted bundle icon %q", got, want)
	}
	loose := filepath.Join(root, "bin", "gorcad")
	if err := os.MkdirAll(filepath.Dir(loose), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loose, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ownerIconClause(loose); got != "caution" {
		t.Fatalf("a binary outside an app bundle must use caution, got %q", got)
	}
}
