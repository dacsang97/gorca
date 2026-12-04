package terminalpane

import (
	"net"
	"os"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalRightClickAndSelection(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, CopyOnSelect: terminal.CopyOnSelectClipboard, RightClick: terminal.RightClickIgnore})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("hello world"))
	sess := &PaneSession{Term: term}
	var chosen string
	tt := ui.NewTester(func(c *ui.Context) {
		RenderWithStatus(c, sess, "", theme.Dark, nil, nil, func(action string) { chosen = action }, nil)
	}, 400, 260)
	tt.Frame()
	for _, want := range []string{"Rename", "Split Right", "Split Down", "Close"} {
		tt.RightClickAt(95, 45)
		if !tt.HasText(want) || tt.HasText("Select All") {
			t.Fatalf("right-click did not show the pane menu with %q: %v", want, tt.Texts())
		}
		if err := tt.Click(want); err != nil {
			t.Fatal(err)
		}
		if chosen != want || tt.HasText("Split Down") {
			t.Fatalf("menu did not dispatch %q and dismiss: %q", want, chosen)
		}
	}
	tt.RightClickAt(398, 257)
	if !tt.HasText("Close") {
		t.Fatal("menu did not reopen near the window edge")
	}
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("Close") {
		t.Fatal("Escape did not dismiss the menu")
	}
	cols, _ := term.Size()
	x := float32(400) / float32(cols)
	tt.Press(x/2, 7)
	tt.Move(4.5*x, 7)
	tt.Release(4.5*x, 7)
	if got := tt.Clipboard(); got != "hell" {
		t.Fatalf("selection clipboard = %q, want hell", got)
	}
}
