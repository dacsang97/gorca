package terminalpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// Output repaints the terminal's rows. It must not make the pane again, nor
// run what the pane reads of the app.
func TestOutputLeavesTheRestOfThePaneAlone(t *testing.T) {
	sess, _, _ := newTerminalPreviewTester(t, terminal.Options{})
	var rev rx.Rev
	reads, wants := 0, ui.NewSignal(true)
	tt := ui.NewTester(func() {
		Render(ViewProps{
			Palette:    theme.Colors,
			Session:    func() *PaneSession { reads++; rev.Track(); return sess },
			WantsFocus: wants.Get,
		})
	}, 400, 200)
	settle(tt)
	settle(tt)
	mounted, before := sess.mounted, reads
	for range 5 {
		sess.Term.Feed([]byte("more output\r\n"))
		settle(tt)
	}
	if reads != before || sess.mounted != mounted {
		t.Fatalf("output read the app's state %d times, pane made again: %v", reads-before, sess.mounted != mounted)
	}
	// The app changing elsewhere reads the session again and keeps the pane.
	rev.Touch()
	settle(tt)
	if reads == before || sess.mounted != mounted || !tt.Focused("Terminal") {
		t.Fatalf("an unrelated change made the pane again: reads=%d focused=%v", reads-before, tt.Focused("Terminal"))
	}
	clean(t, tt)
}

func TestSearchBarFollowsTheSession(t *testing.T) {
	sess, tt, _ := newTerminalPreviewTester(t, terminal.Options{})
	sess.toggleSearch()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Close search"); !ok {
		t.Fatalf("the shortcut did not open the find bar: %v", tt.Texts())
	}
	if err := tt.Click("Close search"); err != nil {
		t.Fatal(err)
	}
	if sess.SearchOpen || tt.HasText("Find in terminal…") {
		t.Fatal("closing left the find bar on screen")
	}
	clean(t, tt)
}

func TestPlaceholderFollowsTheAttach(t *testing.T) {
	errMsg, retried := ui.NewSignal(""), false
	tt := ui.NewTester(func() {
		Render(ViewProps{Palette: theme.Colors, Session: rx.Const[*PaneSession](nil), Error: errMsg.Get, OnRetry: func() { retried = true }})
	}, 400, 200)
	tt.Frame()
	if !tt.HasText("Connecting to terminal stream…") {
		t.Fatalf("no connecting state: %v", tt.Texts())
	}
	errMsg.Set("stream closed")
	tt.Frame()
	if err := tt.Click("Retry Attach"); err != nil || !retried || !tt.HasText("stream closed") {
		t.Fatalf("error state: click=%v retried=%v texts=%v", err, retried, tt.Texts())
	}
	clean(t, tt)
}
