package linkguard

import (
	"strings"
	"testing"
)

func TestOpenFailClosedSecurity(t *testing.T) {
	var openedURLs []string
	var openedFiles []string
	var rejected []string

	cb := Callbacks{
		OpenSafeURL:    func(u string) { openedURLs = append(openedURLs, u) },
		OpenFilePath:   func(p string) { openedFiles = append(openedFiles, p) },
		OnRejectedLink: func(l, r string) { rejected = append(rejected, l+" ("+r+")") },
	}

	blocked := []string{
		"file://evil.host/share/payload.exe",
		"smb://evil.host/share/payload.exe",
		"ms-msdt:id PCWDiagnostic",
		"ssh://attacker@host",
		"javascript:alert(1)",
		"https://user:secret@evil.com/path",
		"https://ok.dev/bad\x00byte",
	}
	for _, b := range blocked {
		if !Open(b, cb) {
			t.Fatalf("Open(%q) returned false — MUST ALWAYS return true (fail-closed)!", b)
		}
	}
	if len(openedURLs) != 0 || len(openedFiles) != 0 {
		t.Fatalf("blocked links leaked into openers: urls=%v files=%v", openedURLs, openedFiles)
	}
	if len(rejected) != len(blocked) {
		t.Fatalf("expected %d rejections, got %d: %v", len(blocked), len(rejected), rejected)
	}

	if !Open("https://docs.orca.dev/guide", cb) {
		t.Fatalf("must return true for safe https")
	}
	if len(openedURLs) != 1 || openedURLs[0] != "https://docs.orca.dev/guide" {
		t.Fatalf("safe https URL not opened: %v", openedURLs)
	}

	if !Open("internal/ui/shell/app_view.go:42:10", cb) {
		t.Fatalf("must return true for workspace path")
	}
	if len(openedFiles) != 1 || !strings.Contains(openedFiles[0], "app_view.go:42:10") {
		t.Fatalf("workspace path not routed to editor: %v", openedFiles)
	}

	for _, local := range []struct{ link, want string }{
		{"file:///var/folders/x/a%20b.png", "/var/folders/x/a b.png"},
		{"file://localhost/tmp/shot.png", "/tmp/shot.png"},
	} {
		openedFiles = nil
		Open(local.link, cb)
		if len(openedFiles) != 1 || openedFiles[0] != local.want {
			t.Fatalf("local file URL %q not routed as path %q: %v", local.link, local.want, openedFiles)
		}
	}
	if len(rejected) != len(blocked) {
		t.Fatalf("local file URLs must not be rejected: %v", rejected)
	}
}
