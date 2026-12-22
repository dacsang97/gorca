package terminalpane

import (
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/linkguard"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func TestTerminalPreviewDestination(t *testing.T) {
	for _, tc := range []struct {
		raw, origin, item string
		hidden            bool
	}{
		{raw: "http://docs.example.org:8080", origin: "http://docs.example.org:8080"},
		{raw: "HTTPS://Example.ORG/account/private-token?signature=secret#session", origin: "https://example.org", hidden: true},
		{raw: "https://example.org/%E2%80%AEunexpected?secret#hidden", origin: "https://example.org", hidden: true},
		{raw: "https://github.com/Orca-Test/repo.go/issues/123#issuecomment-4", origin: "https://github.com", item: "Orca-Test/repo.go · Issue #123", hidden: true},
		{raw: "https://GITHUB.COM/owner/repo/pull/42/", origin: "https://github.com", item: "owner/repo · Pull request #42"},
		{raw: "https://github.com.example.org/owner/repo/issues/123", origin: "https://github.com.example.org", hidden: true},
		{raw: "https://github.com./owner/repo/issues/123", origin: "https://github.com.", hidden: true},
		{raw: "https://github.com:443/owner/repo/pull/42", origin: "https://github.com:443", hidden: true},
		{raw: "http://github.com/owner/repo/pull/42", origin: "http://github.com", hidden: true},
		{raw: "https://github.com/owner/repo/pull/42/files", origin: "https://github.com", hidden: true},
		{raw: "https://github.com/ow%6eer/repo/issues/123", origin: "https://github.com", hidden: true},
		{raw: "https://github.com/owner/../issues/123", origin: "https://github.com", hidden: true},
		{raw: "https://github.com/owner/repo/issues/0", origin: "https://github.com", hidden: true},
		{raw: "https://github.com/owner/repo/issues/99999999999999", origin: "https://github.com", hidden: true},
		{raw: "https://github.com@public.example.org/owner/repo/pull/42"},
		{raw: "https://:secret@github.com/owner/repo/pull/42"},
		{raw: "https://@github.com/owner/repo/pull/42"},
		{raw: "https://github.com\\@example.org/owner/repo/pull/42"},
		{raw: "https://example.org:bad/docs"},
		{raw: "https://example.org:65536/docs"},
		{raw: "https://example.org:/docs"},
		{raw: "https://example.org/%zz"},
		{raw: "https://ex..org/docs"},
		{raw: "https://example.org/line\nbreak"},
		{raw: "https://example.org/\u202efile"},
		{raw: "https://gіthub.com/owner/repo/pull/42"}, // Cyrillic і
		{raw: "https://İ.example.org/docs"},
		{raw: "https://LOCALHOST./docs"},
		{raw: "https://service.local./docs"},
		{raw: "https://service.internal/docs"},
		{raw: "https://home.arpa/docs"},
		{raw: "https://router.home.arpa/docs"},
		{raw: "https://192.168.1.1/docs"},
		{raw: "https://0x7f.0.0.0x1/docs"},
		{raw: "https://[::1]/docs"},
		{raw: "https://[fe80::1%25en0]/docs"},
		{raw: "https:///example.org/docs"},
		{raw: "javascript:alert(1)"},
		{raw: "file:///tmp/a.go"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			got, ok := previewLinkDestination(tc.raw)
			want := linkDestination{origin: tc.origin, item: tc.item, hidden: tc.hidden}
			if ok != (tc.origin != "") || got != want {
				t.Fatalf("destination = %+v, %v; want %+v", got, ok, want)
			}
		})
	}
}

func TestTerminalPreviewKeyboard(t *testing.T) {
	const raw = "https://example.org/sensitive?token=secret#private"
	const origin = "https://example.org"
	const openLabel = "Open link to " + origin
	var opened []string
	tabs := 0
	open := func(link string) bool {
		return linkguard.Open(link, linkguard.Callbacks{OpenSafeURL: func(url string) {
			opened = append(opened, url)
		}})
	}
	sess, tt, _ := newTerminalPreviewTester(t, terminal.Options{
		OpenLink: open,
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			if mods == 0 && key == ui.KeyTab {
				tabs++
				return true
			}
			return false
		},
	})
	// An OSC 8 label need not disclose the underlying URL.
	sess.Term.Feed([]byte("\x1b]8;;" + raw + "\x1b\\Documentation\x1b]8;;\x1b\\"))
	tt.ClickAt(ui.Point{X: 375, Y: 100})
	tt.Key(0, ui.KeyTab)
	if tabs != 1 || tt.HasText(origin) {
		t.Fatal("Tab without a preview did not stay with the terminal")
	}

	hoverPreviewLink(tt)
	tt.Advance(terminalLinkHoverDelay - 50*time.Millisecond)
	if tt.HasText(origin) {
		t.Fatal("preview appeared before the hover dwell")
	}
	tt.Advance(50 * time.Millisecond)
	if !tt.HasText(origin) || len(opened) != 0 {
		t.Fatalf("hover should show the origin without opening it: texts=%v opened=%v", tt.Texts(), opened)
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "sensitive") || strings.Contains(text, "secret") || strings.Contains(text, "private") {
			t.Fatalf("preview disclosed a hidden URL detail: %q", text)
		}
	}
	tt.HoldModifiers(0)
	tt.Key(0, ui.KeyTab)
	if !tt.Focused(openLabel) || tabs != 1 {
		t.Fatal("Tab with a preview did not focus its action")
	}
	tt.Key(0, ui.KeyEscape)
	if !tt.Focused("Terminal") || tt.HasText(origin) || len(opened) != 0 {
		t.Fatal("Escape did not dismiss the card and restore terminal focus without opening the link")
	}
	tt.Key(0, ui.KeyTab)
	if tabs != 2 {
		t.Fatal("terminal did not get Tab again after dismissal")
	}

	hoverPreviewLink(tt)
	tt.Advance(terminalLinkHoverDelay)
	tt.HoldModifiers(0)
	// Input can invalidate the card before a new frame unregisters it.
	sess.observePreviewInput(ui.InputEvent{Kind: ui.InputText})
	tt.Key(0, ui.KeyTab)
	if tabs != 3 || !tt.Focused("Terminal") || tt.HasText(origin) {
		t.Fatal("a stale card stole Tab from the terminal")
	}

	hoverPreviewLink(tt)
	tt.Advance(terminalLinkHoverDelay)
	tt.HoldModifiers(0)
	tt.Key(0, ui.KeyTab)
	tt.SetWindowActive(false)
	tt.SetWindowActive(true)
	tt.Key(0, ui.KeyTab)
	if tabs != 4 || !tt.Focused("Terminal") || tt.HasText(origin) {
		t.Fatal("window blur did not dismiss the card and return typing to the terminal")
	}

	hoverPreviewLink(tt)
	tt.Advance(terminalLinkHoverDelay)
	tt.HoldModifiers(0)
	tt.Key(0, ui.KeyTab)
	tt.Key(0, ui.KeyEnter)
	if !slices.Equal(opened, []string{raw}) || !tt.Focused("Terminal") || tt.HasText(origin) {
		t.Fatalf("explicit activation did not open the original URL and return to the terminal: %v", opened)
	}
}

func TestTerminalPreviewDismissesWithoutReopening(t *testing.T) {
	for _, tc := range []struct {
		name  string
		close func(*ui.Tester, *PaneSession, *ui.Signal[bool])
	}{
		{"pointer leaves", func(tt *ui.Tester, _ *PaneSession, _ *ui.Signal[bool]) { tt.MoveTo(ui.Point{X: 340, Y: 70}) }},
		{"window blur", func(tt *ui.Tester, _ *PaneSession, _ *ui.Signal[bool]) { tt.SetWindowActive(false) }},
		{"resize", func(tt *ui.Tester, _ *PaneSession, _ *ui.Signal[bool]) { tt.Resize(450, 210) }},
		{"remote grid resize", func(tt *ui.Tester, sess *PaneSession, _ *ui.Signal[bool]) {
			tt.HoldModifiers(0)
			cols, rows := sess.Term.Size()
			applyTerminalSize(sess.Term, cols-1, rows)
			sess.gridChanged()
			tt.Frame()
		}},
		{"scroll", func(tt *ui.Tester, _ *PaneSession, _ *ui.Signal[bool]) {
			tt.HoldModifiers(0)
			tt.Scroll(ui.Point{X: 25, Y: 7}, 0, -60)
		}},
		{"drag", func(tt *ui.Tester, _ *PaneSession, _ *ui.Signal[bool]) {
			tt.HoldModifiers(0)
			tt.Press(ui.Point{X: 18, Y: 7}, 0)
			tt.MoveTo(ui.Point{X: 36, Y: 7})
			tt.Release(ui.Point{X: 36, Y: 7})
		}},
		{"link changes under stationary pointer", func(tt *ui.Tester, sess *PaneSession, _ *ui.Signal[bool]) {
			sess.Term.Feed([]byte("\r\x1b[2Khttps://another.org"))
			tt.Frame()
		}},
		{"terminal unmounts and remounts", func(tt *ui.Tester, _ *PaneSession, visible *ui.Signal[bool]) {
			visible.Set(false)
			tt.Frame()
			visible.Set(true)
			tt.Frame()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess, tt, visible := newTerminalPreviewTester(t, terminal.Options{})
			sess.Term.Feed([]byte("https://example.org"))
			hoverPreviewLink(tt)
			tt.Advance(terminalLinkHoverDelay)
			if !tt.HasText("https://example.org") {
				t.Fatal("preview did not appear")
			}
			tc.close(tt, sess, visible)
			tt.Advance(2 * terminalLinkHoverDelay)
			if tt.HasText("https://example.org") || tt.HasText("https://another.org") {
				t.Fatalf("stale or replacement preview appeared without a new hover: %v", tt.Texts())
			}
		})
	}
}

func newTerminalPreviewTester(t *testing.T, opts terminal.Options) (*PaneSession, *ui.Tester, *ui.Signal[bool]) {
	t.Helper()
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	opts.Conn = conn
	sess := &PaneSession{openLink: opts.OpenLink}
	opts.OnScroll = func(int) bool { sess.dismissLinkPreview(); return false }
	opts.OnHoverLink = sess.hoverLink
	onKey := opts.OnKey
	opts.OnKey = func(mods ui.Modifiers, key ui.Key) bool {
		return sess.takeLinkPreviewKey(mods, key) || onKey != nil && onKey(mods, key)
	}
	term, err := terminal.New(opts)
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	sess.Term = term
	visible := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Show(visible, func() { showSession(sess) })
	}, 400, 200)
	tt.Frame()
	return sess, tt, visible
}

func hoverPreviewLink(tt *ui.Tester) {
	tt.Advance(terminalLinkSettle)
	tt.HoldModifiers(ui.Cmd)
	tt.MoveTo(ui.Point{X: 18, Y: 7})
	tt.MoveTo(ui.Point{X: 25, Y: 7})
}
