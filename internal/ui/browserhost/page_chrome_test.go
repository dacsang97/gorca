//go:build !mygo_nowebview

package browserhost

import "testing"

func TestExternalAppLinksAskButNeverRunLocalCode(t *testing.T) {
	for _, raw := range []string{"mailto:me@example.com", "tel:+84123", "vscode://file/x.go", "slack://open", "zoommtg://join"} {
		if !externalAppURL(raw) {
			t.Errorf("%q should be offered to its app", raw)
		}
	}
	for _, raw := range []string{
		"https://example.com", "http://localhost:3000", "file:///C:/Windows/System32/calc.exe",
		"javascript:alert(1)", "data:text/html,x", "ms-msdt:/id PCWDiagnostic", "search-ms:query=x",
		"ms-officecmd:x", "MS-MSDT:x", "vbscript:x", "not a url", "relative/path",
	} {
		if externalAppURL(raw) {
			t.Errorf("%q must never leave the page", raw)
		}
	}
}
