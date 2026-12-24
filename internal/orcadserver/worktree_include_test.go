package orcadserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

func TestParseAndMatchWorktreeInclude(t *testing.T) {
	rules := parseWorktreeInclude([]byte(`
# comment
.env.local
config/**/*.json
!config/secret.json
/root-only.txt
local-dir/
`))
	cases := []struct {
		path string
		want bool
	}{
		{".env.local", true},
		{"sub/.env.local", true},
		{"config/a/b.json", true},
		{"config/secret.json", false},
		{"root-only.txt", true},
		{"nested/root-only.txt", false},
		{"local-dir/file.txt", true},
		{"local-dir/sub/file.txt", true},
		{".git/config", false},
		{"../escape", false},
		{"other.txt", false},
	}
	for _, tc := range cases {
		if got := matchWorktreeInclude(rules, tc.path); got != tc.want {
			t.Errorf("match(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestApplyWorktreeInclude_CopiesSkipsAndIgnoresSymlinks(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	wt := filepath.Join(tmp, "wt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wt, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run(repo, "init")
	run(repo, "config", "user.email", "test@example.com")
	run(repo, "config", "user.name", "Test")

	writeFile := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Without .worktreeinclude, behavior is unchanged.
	if res, ok := applyWorktreeInclude(ctx, repo, wt); ok || res != nil {
		t.Fatalf("expected (nil, false) without .worktreeinclude, got (%v, %v)", res, ok)
	}

	writeFile(filepath.Join(repo, ".gitignore"), ".env.local\nconfig/*.json\nlink.env\n")
	writeFile(filepath.Join(repo, ".worktreeinclude"), ".env.local\nconfig/*.json\n!config/skip.json\nlink.env\n")
	writeFile(filepath.Join(repo, ".env.local"), "SECRET=1\n")
	writeFile(filepath.Join(repo, "config", "dev.json"), `{"dev":true}`)
	writeFile(filepath.Join(repo, "config", "skip.json"), `{"skip":true}`)
	writeFile(filepath.Join(repo, "tracked.txt"), "tracked")
	if err := os.Symlink(filepath.Join(repo, ".env.local"), filepath.Join(repo, "link.env")); err != nil {
		t.Fatal(err)
	}
	run(repo, "add", ".gitignore", ".worktreeinclude", "tracked.txt")
	run(repo, "commit", "-m", "init")

	// Pre-create config/dev.json in wt? No, test .env.local copied and pre-existing file skipped.
	writeFile(filepath.Join(wt, "config", "dev.json"), "existing")

	res, ok := applyWorktreeInclude(ctx, repo, wt)
	if !ok || res == nil {
		t.Fatal("expected worktree include to run")
	}
	sort.Strings(res.Copied)
	sort.Strings(res.Skipped)
	if !reflect.DeepEqual(res.Copied, []string{".env.local"}) {
		t.Fatalf("copied = %v, want [.env.local]", res.Copied)
	}
	if !reflect.DeepEqual(res.Skipped, []string{"config/dev.json", "link.env"}) {
		t.Fatalf("skipped = %v, want [config/dev.json link.env]", res.Skipped)
	}
	if len(res.Failed) != 0 {
		t.Fatalf("failed = %v, want empty", res.Failed)
	}
	got, err := os.ReadFile(filepath.Join(wt, ".env.local"))
	if err != nil || string(got) != "SECRET=1\n" {
		t.Fatalf("copied .env.local = %q, err=%v", got, err)
	}
	// Pre-existing destination must not be overwritten.
	gotExisting, err := os.ReadFile(filepath.Join(wt, "config", "dev.json"))
	if err != nil || string(gotExisting) != "existing" {
		t.Fatalf("existing config/dev.json = %q, err=%v", gotExisting, err)
	}
	// Excluded file must not be copied.
	if _, err := os.Stat(filepath.Join(wt, "config", "skip.json")); !os.IsNotExist(err) {
		t.Fatalf("config/skip.json should not be copied, err=%v", err)
	}
}
