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

	if got := snapshotParts(true, scrollback, "\x1b[?1049h"+body, rehydrate, restore, "")[1]; got != "" {
		t.Fatalf("entry added to a body that already enters the alternate screen: %q", got)
	}
	if got := snapshotParts(false, scrollback, body, "", "", "")[1]; got != "" {
		t.Fatalf("entry added to a primary-screen snapshot: %q", got)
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
