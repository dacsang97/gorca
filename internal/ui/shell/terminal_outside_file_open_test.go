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
