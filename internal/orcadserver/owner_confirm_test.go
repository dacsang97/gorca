package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOwnerDialogIconIsTheAppIconOnlyFromAPackagedBundle(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	res := filepath.Join(root, `GO"rca\x.app`, "Contents", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	orcad := filepath.Join(res, "gorcad")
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
