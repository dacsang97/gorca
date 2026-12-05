package terminalpane

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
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

func TestTerminalFontSizeCycleWithZshPromptDoesNotDuplicatePrompt(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	sender := &fakeMuxSender{}
	var termRef *terminal.Terminal
	var conn *OrcadTermConn

	// Simulate zsh redrawing its prompt (including right-prompt space padding) whenever OpResize arrives.
	onWireResize := func(cols, rows int) {
		prompt := fmt.Sprintf("\r\x1b]133;A;cl=line;redraw=1\a➜  c67ml-carta2%s\x1b]133;B\a", strings.Repeat(" ", max(1, cols-16)))
		conn.HandleFrame(orcarpc.TerminalStreamFrame{
			Opcode:   orcarpc.OpOutput,
			StreamID: 1,
			Payload:  []byte(prompt),
		})
		resJSON, _ := json.Marshal(orcarpc.ResizedPayload{Cols: cols, Rows: rows})
		conn.HandleFrame(orcarpc.TerminalStreamFrame{
			Opcode:   orcarpc.OpResized,
			StreamID: 1,
			Payload:  resJSON,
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
		Font:             terminal.Font{Size: 13},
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
	tt := ui.NewTester(func(c *ui.Context) {
		RenderWithStatus(c, sess, "", theme.Light, nil, nil, nil, nil)
	}, 520, 360)
	tt.Frame()
	tt.Frame()

	for _, sz := range []float32{14, 15, 16, 18, 20, 22, 18, 15, 13} {
		term.SetFont(terminal.Font{Size: sz})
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
				t.Fatalf("at font size %.0fpt, got %d prompts in terminal buffer:\n%q", sz, count, got)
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
