package shell

import "testing"

func TestOpenLocalFileOutsideWorkspaceOpensOnlyViewOnlyFiles(t *testing.T) {
	cases := []struct {
		path               string
		wantOpen, wantShow bool
	}{
		{"/private/var/folders/x/T/shot.PNG", true, false},
		{"/tmp/report.pdf", true, false},
		{"/tmp/run.command", false, true},
		{"/Applications/Evil.app", false, true},
		{"/tmp/install.sh", false, true},
	}
	for _, tc := range cases {
		var opened, shown string
		err := openLocalFileOutsideWorkspace(tc.path,
			func(p string) error { opened = p; return nil },
			func(p string) { shown = p })
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.path, err)
		}
		if (opened == tc.path) != tc.wantOpen || (shown == tc.path) != tc.wantShow {
			t.Fatalf("%s: opened=%q shown=%q, want open=%v reveal=%v", tc.path, opened, shown, tc.wantOpen, tc.wantShow)
		}
	}
}

func TestIsOutsideWorkspacePath(t *testing.T) {
	for p, want := range map[string]bool{
		"/private/var/folders/x/T/shot.png": true,
		`C:\Users\me\shot.png`:              true,
		"C:/Users/me/shot.png":              true,
		"internal/ui/shell/app_view.go":     false,
		"docs/README.md":                    false,
	} {
		if got := isOutsideWorkspacePath(p); got != want {
			t.Fatalf("isOutsideWorkspacePath(%q) = %v, want %v", p, got, want)
		}
	}
}
