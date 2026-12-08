package orcadserver

import (
	"net"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// The older Rust host snapshots an alternate-screen app without switching to that
// screen and appends the switch in Rehydrate/Restore. Replayed as sent, the rows
// land on the primary screen and the client ends on a blank alternate screen.
func TestAltScreenSnapshotFromOlderHostIsNotBlank(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	scrollback := "$ omp\r\n"
	body := "\x1b[0;1mModels\x1b[0m\r\n\x1b[0mall available models\x1b[0m\x1b[3;1H\x1b[?25l"
	rehydrate := "\x1b[0m\x1b[?1049h\x1b[?2004h\x1b[?1003h\x1b[?1006h"
	restore := rehydrate + "\x1b[3;1H\x1b[?25l"

	// A body that switches screens itself, or a primary-screen snapshot, replays as sent.
	for _, tc := range []struct {
		alt  bool
		body string
	}{{true, "\x1b[?1049h" + body}, {false, body}} {
		if got := strings.Join(snapshotParts(tc.alt, scrollback, tc.body, rehydrate, restore, "tail"), ""); got != scrollback+tc.body+rehydrate+restore+"tail" {
			t.Fatalf("alt=%v snapshot reordered: %q", tc.alt, got)
		}
	}

	// Older host: switch first, modes before the rows, one switch only.
	joined := strings.Join(snapshotParts(true, scrollback, body, rehydrate, restore, ""), "")
	if n := strings.Count(joined, "\x1b[?1049h"); n != 1 {
		t.Fatalf("alternate screen entered %d times: %q", n, joined)
	}
	if strings.Index(joined, "\x1b[?1003h") > strings.Index(joined, "Models") {
		t.Fatalf("modes applied after the rows: %q", joined)
	}

	conn, peer := net.Pipe()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(40, 6)
	term.Feed([]byte("\x1bc" + strings.Join(snapshotParts(true, scrollback, body, rehydrate, restore, ""), "")))
	if text := term.Text(); !strings.Contains(text, "Models") || !strings.Contains(text, "all available models") {
		t.Fatalf("alternate-screen snapshot rendered blank: %q", text)
	}
}
