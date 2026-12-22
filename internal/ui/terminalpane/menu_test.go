package terminalpane

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/linkguard"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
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
	tt := ui.NewTester(func() {
		Render(ViewProps{Session: rx.Const(sess), Palette: theme.Colors, OnAction: func(action string) { chosen = action }})
	}, 400, 260)
	tt.Frame()
	for _, want := range []string{"Rename", "Split Right", "Split Down", "Copy ID", "Close"} {
		tt.RightClickAt(ui.Point{X: 95, Y: 45})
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
	tt.RightClickAt(ui.Point{X: 398, Y: 257})
	if !tt.HasText("Close") {
		t.Fatal("menu did not reopen near the window edge")
	}
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("Close") {
		t.Fatal("Escape did not dismiss the menu")
	}
	cols, _ := term.Size()
	x := float32(400) / float32(cols)
	tt.Press(ui.Point{X: x / 2, Y: 7}, 0)
	tt.MoveTo(ui.Point{X: 4.5 * x, Y: 7})
	tt.Release(ui.Point{X: 4.5 * x, Y: 7})
	if got := tt.Clipboard(); got != "hell" {
		t.Fatalf("selection clipboard = %q, want hell", got)
	}
}

func TestTerminalHoverAndClickLinks(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	var urls, paths []string
	sess := &PaneSession{}
	term, err := terminal.New(terminal.Options{Conn: conn, OnHoverLink: sess.hoverLink, OpenLink: func(link string) bool {
		return linkguard.Open(link, linkguard.Callbacks{
			OpenSafeURL:  func(url string) { urls = append(urls, url) },
			OpenFilePath: func(path string) { paths = append(paths, path) },
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	const url, folder = "https://example.org/docs", "./ref/orca"
	term.Feed([]byte(url + " " + folder))
	sess.Term = term
	tt := ui.NewTester(func() { showSession(sess) }, 400, 200)
	settle(tt)
	tt.Advance(terminalLinkSettle)
	cols, _ := term.Size()
	cell := float32(400) / float32(cols)
	for _, tc := range []struct {
		link string
		col  int
		path bool
	}{
		{url, 2, false},
		{folder, len(url) + 3, true},
	} {
		x := (float32(tc.col) + 0.5) * cell
		tt.HoldModifiers(ui.Cmd)
		tt.MoveTo(ui.Point{X: x, Y: 7})
		if got, isPath, _ := term.HoveredLink(); got != tc.link || isPath != tc.path || tt.Cursor() != s.CursorPointer {
			t.Fatalf("hover at %q: link=%q path=%t cursor=%v", tc.link, got, isPath, tt.Cursor())
		}
		tt.Advance(terminalLinkHoverDelay)
		if tt.HasText("https://example.org") == tc.path {
			t.Fatalf("expected a web preview only for the HTTP link, hovering %q: %v", tc.link, tt.Texts())
		}
		clickWith(tt, ui.Cmd, ui.Point{X: x, Y: 7})
		tt.HoldModifiers(0)
	}
	// The destination card is passive until explicitly keyboard-focused.
	// An unmodified click over it still belongs to a TUI tracking the mouse.
	term.Feed([]byte("\x1b[?1000h\x1b[?1006h"))
	hoverPreviewLink(tt)
	tt.Advance(terminalLinkHoverDelay)
	tt.HoldModifiers(0)
	if !tt.HasText("https://example.org") {
		t.Fatal("preview did not stay visible after releasing the modifier")
	}
	tt.ClickAt(ui.Point{X: 25, Y: 40})
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var report [4]byte
	if _, err := io.ReadFull(peer, report[:]); err != nil || string(report[:]) != "\x1b[<0" {
		t.Fatalf("click on passive preview did not send a primary mouse report: %q, %v", report, err)
	}
	if !slices.Equal(urls, []string{url}) || !slices.Equal(paths, []string{folder}) {
		t.Fatalf("opened urls=%q paths=%q", urls, paths)
	}
}

func TestTerminalClickGNULocation(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	var opened string
	term, err := terminal.New(terminal.Options{Conn: conn, OpenLink: func(link string) bool {
		return linkguard.Open(link, linkguard.Callbacks{OpenFilePath: func(path string) { opened = path }})
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()

	sess := &PaneSession{Term: term}
	tester := ui.NewTester(func() { showSession(sess) }, 400, 200)
	tester.Frame()
	cols, _ := term.Size()
	cell := float32(400) / float32(cols)
	term.Feed([]byte("psql:seed.sql:3: ERROR: syntax error"))
	tester.Frame()
	clickWith(tester, ui.Cmd, ui.Point{X: 1.5 * cell, Y: 7})
	if opened != "" {
		t.Fatalf("the program prefix opened a link: %q", opened)
	}
	clickWith(tester, ui.Cmd, ui.Point{X: 6.5 * cell, Y: 7})
	if opened != "seed.sql:3" {
		t.Fatalf("file link = %q, want seed.sql:3", opened)
	}
}

func TestTerminalCommandBackspaceClearsInputAndReturnsToLivePrompt(t *testing.T) {
	if runtime.GOOS != "darwin" || testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires macOS and libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	m := NewManager(nil, ManagerCallbacks{})
	var sess PaneSession
	term, err := terminal.New(terminal.Options{
		Conn:     conn,
		Keybinds: terminalKeybinds(),
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return m.handleTerminalKey(sess.Term, mods, key)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess.Term = term
	tt := ui.NewTester(func() {
		showSession(&sess)
	}, 400, 260)
	tt.ClickAt(ui.Point{X: 25, Y: 25})
	// The live prompt uses a unique color, distinct from the older scrollback.
	// Check pixels: terminal.Text also includes text hidden above the viewport.
	term.Feed([]byte(strings.Repeat("older output\r\n", 48) + "\x1b[38;2;255;0;204mPROMPT>\x1b[0m cd gorc"))
	tt.Key(0, ui.KeyTab)
	term.Feed([]byte("a/"))
	promptVisible := func() bool {
		tt.Frame()
		img := tt.Image()
		for i := 0; i < len(img.Pix); i += 4 {
			if img.Pix[i] > 205 && img.Pix[i+1] < 90 && img.Pix[i+2] > 150 {
				return true
			}
		}
		return false
	}
	if !promptVisible() {
		t.Fatal("live prompt did not render after completion")
	}
	tt.Key(ui.Super, ui.KeyHome)
	if promptVisible() {
		t.Fatal("scrollback did not move off the live prompt")
	}
	tt.Key(ui.Super|ui.Shift, ui.KeyBackspace)
	tt.Key(ui.Super, ui.KeyBackspace)
	term.Feed([]byte("\x1b[9D\x1b[K")) // zsh's line edit: erase the completed input without redrawing the prompt.
	if !promptVisible() {
		t.Fatal("Cmd+Backspace left the live prompt hidden until another key")
	}
	tt.Key(0, ui.KeyBackspace)
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var input [3]byte
	if _, err := io.ReadFull(peer, input[:]); err != nil || input != [3]byte{'\t', 0x15, 0x7f} {
		t.Fatalf("PTY input = % x, %v; want Tab, Ctrl+U and plain Backspace", input, err)
	}
}

func TestTerminalFontDrawsDistinctNerdGlyphs(t *testing.T) {
	font := terminalFont(18)
	face := ui.Font{Family: font.Family, Size: font.Size}
	primary, _, _ := strings.Cut(font.Family, ",")
	plain := ui.Font{Family: primary, Size: font.Size}
	if ui.Shape("M", face)[0].Advance != ui.Shape("M", plain)[0].Advance {
		t.Fatal("Nerd Font fallback changed the primary monospace metrics")
	}
	symbol, drawFace := "\uf120", face
	var canvas ui.Element
	// The VT painter shapes styled runs, not isolated symbols. Keep an ASCII
	// neighbor and disable kerning as MyGo's macOS terminal does.
	drawFace.Features = "kern=0"
	tt := ui.NewTester(func() {
		canvas = ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Draw(func(p *ui.Painter, _ ui.Rect) {
			for _, glyph := range ui.Shape("M"+symbol, drawFace) {
				if glyph.Cluster == 1 {
					glyph.X = 0
					p.Glyphs([]ui.Glyph{glyph}, 10, 24, theme.Dark.TextPrimary)
				}
			}
		})
	}, 64, 40)
	first := bytes.Clone(tt.Image().Pix)
	symbol = "\U000f02dc"
	canvas.Repaint()
	tt.Frame()
	second := bytes.Clone(tt.Image().Pix)
	symbol = ""
	canvas.Repaint()
	tt.Frame()
	empty := tt.Image().Pix
	if bytes.Equal(first, second) || bytes.Equal(first, empty) || bytes.Equal(second, empty) {
		t.Fatal("BMP and supplementary Nerd Font symbols must draw distinct visible glyphs")
	}
	if runtime.GOOS == "darwin" {
		// A tofu glyph is also visible and can differ from a real symbol.
		// Compare against the exact glyph shaped directly from the bundled face.
		drawFace.Family = terminalSymbolsFamily
		for _, sample := range []struct {
			symbol string
			pixels []byte
		}{{"\uf120", first}, {"\U000f02dc", second}} {
			symbol = sample.symbol
			canvas.Repaint()
			tt.Frame()
			if !bytes.Equal(sample.pixels, tt.Image().Pix) {
				t.Fatalf("terminal cascade did not use the bundled glyph for %U", []rune(symbol)[0])
			}
		}
	}
}

func TestMacTerminalDefaultFitsOrcaGrid(t *testing.T) {
	if runtime.GOOS != "darwin" || testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires macOS and libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	manager := NewManager(nil, ManagerCallbacks{})
	term, err := terminal.New(terminal.Options{Conn: conn, Font: terminalFont(manager.fontSize)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Feed([]byte("\x1b[1;36mOMP\x1b[0m  ──  \uf120 Ready  \U000f02dc  /work/tree  0123456789"))
	sess := &PaneSession{Term: term}
	tt := ui.NewTester(func() { showSession(sess) }, 652, 648)
	for _, scale := range []float32{1, 2} {
		tt.SetScale(scale)
		// 80×40 cells at 8×16 DIPs, plus MyGo's 6×4 DIP padding per side.
		if cols, rows := term.Size(); cols != 80 || rows != 40 {
			t.Fatalf("OMP viewport at scale %.0f = %d×%d; want 80×40", scale, cols, rows)
		}
	}
}

func TestIdleTerminalFollowsWindowResize(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	var term *terminal.Terminal
	applied := make(chan [2]int, 1)
	wire := make(chan [2]int, 1)
	allowResize := make(chan struct{}, 1)
	var conn *OrcadTermConn
	conn = NewOrcadTermConn(resizeHookSender{fakeMuxSender: &fakeMuxSender{}, onResize: func(cols, rows int) {
		wire <- [2]int{cols, rows}
		conn.mu.Lock()
		seenSnapshot := conn.seenFirstSnap
		conn.mu.Unlock()
		if seenSnapshot {
			resized, _ := json.Marshal(orcarpc.ResizedPayload{Cols: cols, Rows: rows})
			conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpResized, StreamID: 1, Payload: resized})
		}
	}}, 1, func(cols, rows int) {
		<-allowResize
		applyTerminalSize(term, cols, rows)
		applied <- [2]int{cols, rows}
	}, nil)
	defer conn.Close()
	var err error
	term, err = terminal.New(terminal.Options{Conn: conn, ResizeByConn: true, Font: terminalFont(13)})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	defer close(allowResize)

	sess := &PaneSession{Term: term, Conn: conn}
	tt := ui.NewTester(func() {
		showSession(sess)
	}, 400, 260)
	wait := func(ch <-chan [2]int) [2]int {
		t.Helper()
		select {
		case size := <-ch:
			return size
		case <-time.After(time.Second):
			t.Fatal("terminal did not resize")
			return [2]int{}
		}
	}
	settle(tt)
	initial := wait(wire)
	snap, err := json.Marshal(orcarpc.SnapshotStartPayload{Cols: initial[0], Rows: initial[1]})
	if err != nil {
		t.Fatal(err)
	}
	allowResize <- struct{}{}
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: snap})
	wait(applied)
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})
	tt.Frame()
	tt.Resize(620, 400)
	settle(tt)
	resized := wait(wire)
	allowResize <- struct{}{}
	if resized[0] <= initial[0] || resized[1] <= initial[1] || wait(applied) != resized {
		t.Fatalf("terminal did not fit the grown window: %v → %v", initial, resized)
	}
	// Do not force another frame: an idle PTY has supplied no output to wake the UI.
	if !tt.FrameRequested() {
		t.Fatal("applying an idle PTY resize did not schedule a redraw")
	}
	tt.Resize(400, 260)
	settle(tt)
	shrunk := wait(wire)
	allowResize <- struct{}{}
	if shrunk != initial || wait(applied) != initial {
		t.Fatalf("terminal did not return to its original viewport %v", initial)
	}
}

func TestTerminalFontSizeCycleWithZshPromptDoesNotDuplicatePrompt(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	sender := &fakeMuxSender{}
	var termRef *terminal.Terminal
	var conn *OrcadTermConn

	// Simulate orcad's FIFO resize boundary, then zsh redrawing its prompt
	// (including right-prompt space padding) in response to SIGWINCH.
	onWireResize := func(cols, rows int) {
		resJSON, _ := json.Marshal(orcarpc.ResizedPayload{Cols: cols, Rows: rows})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{
			Opcode:   orcarpc.OpResized,
			StreamID: 1,
			Payload:  resJSON,
		})
		prompt := fmt.Sprintf("\r\x1b]133;A;cl=line;redraw=1\a➜  c67ml-carta2%s\x1b]133;B\a", strings.Repeat(" ", max(1, cols-16)))
		conn.HandleFrame(orcarpc.TerminalStreamFrame{
			Opcode:   orcarpc.OpOutput,
			StreamID: 1,
			Payload:  []byte(prompt),
		})
	}

	conn = NewOrcadTermConn(resizeHookSender{fakeMuxSender: sender, onResize: onWireResize}, 1, func(cols, rows int) {
		if termRef != nil {
			termRef.Resize(cols, rows)
		}
	}, nil)
	defer conn.Close()

	lightTerm, darkTerm := theme.TerminalThemes()
	term, err := terminal.New(terminal.Options{
		Conn:             conn,
		ResizeByConn:     true,
		ShellIntegration: true,
		NoExitMessage:    true,
		Font:             terminalFont(13),
		Theme:            lightTerm,
		DarkTheme:        darkTerm,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	termRef = term

	spJSON, _ := json.Marshal(orcarpc.SnapshotStartPayload{Cols: 80, Rows: 24})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotStart, StreamID: 1, Payload: spJSON})
	initialPrompt := "\x1b]133;A;cl=line;redraw=1\a➜  c67ml-carta2" + strings.Repeat(" ", 64) + "\x1b]133;B\a"
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotChunk, StreamID: 1, Payload: []byte(initialPrompt)})
	conn.HandleFrame(orcarpc.TerminalStreamFrame{Opcode: orcarpc.OpSnapshotEnd, StreamID: 1})

	sess := &PaneSession{Term: term, Conn: conn}
	tt := ui.NewTester(func() {
		showSession(sess)
	}, 520, 360)
	tt.Frame()
	tt.Frame()

	for _, sz := range []int{14, 15, 16, 18, 20, 22, 18, 15, 13} {
		term.SetFont(terminalFont(sz))
		tt.Frame()
		tt.Frame()
		// Rendering frames alone does not wait for the resize and reader goroutines.
		deadline := time.Now().Add(2 * time.Second)
		for {
			tt.Frame()
			got := term.Text()
			count := strings.Count(got, "c67ml-carta2")
			if count == 1 {
				break
			}
			if count > 1 || time.Now().After(deadline) {
				t.Fatalf("at font size %dpt, got %d prompts in terminal buffer:\n%q", sz, count, got)
			}
			time.Sleep(time.Millisecond)
		}
	}
}

type resizeHookSender struct {
	*fakeMuxSender
	onResize func(cols, rows int)
}

func (r resizeHookSender) SendResize(streamID uint32, cols, rows int) error {
	_ = r.fakeMuxSender.SendResize(streamID, cols, rows)
	if r.onResize != nil {
		r.onResize(cols, rows)
	}
	return nil
}

func TestTerminalMenuOffersContinueInChatOnlyWhenAsked(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	term, err := terminal.New(terminal.Options{Conn: conn, RightClick: terminal.RightClickIgnore})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess := &PaneSession{Term: term}
	var chosen string
	offered := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		Render(ViewProps{Session: rx.Const(sess), Palette: theme.Colors, OnAction: func(action string) { chosen = action }, ContinueInChat: offered.Get})
	}, 400, 260)
	tt.Frame()
	tt.RightClickAt(ui.Point{X: 95, Y: 45})
	if !tt.HasText("Copy ID") || tt.HasText("Continue in chat") {
		t.Fatalf("a terminal without a chat hand-off shows %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	offered.Set(true)
	tt.RightClickAt(ui.Point{X: 95, Y: 45})
	if err := tt.Click("Continue in chat"); err != nil {
		t.Fatal(err)
	}
	if chosen != "Continue in chat" || tt.HasText("Copy ID") {
		t.Fatalf("the hand-off row dispatched %q and left the menu open=%v", chosen, tt.HasText("Copy ID"))
	}
}
