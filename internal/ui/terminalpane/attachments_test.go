package terminalpane

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
)

func TestTerminalPastesClipboardImagesAndPreservesText(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	defer peer.Close()
	var sess PaneSession
	term, err := terminal.New(terminal.Options{
		Conn: conn,
		OnPaste: func(d transfer.Data) bool {
			return sess.attachments.paste(d, true, sess.Term.Paste)
		},
		OnKey: func(mods ui.Modifiers, key ui.Key) bool {
			return runtime.GOOS != "windows" && mods == ui.Ctrl && key == ui.KeyV && sess.pasteClipboardAttachment()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess.Term = term
	tt := ui.NewTester(func(c *ui.Context) { Render(c, &sess, theme.Dark) }, 400, 260)
	tt.ClickAt(25, 25)
	pasteKey := ui.Cmd
	if runtime.GOOS == "linux" {
		pasteKey = ui.Ctrl | ui.Shift
	}
	readPTY := func() string {
		t.Helper()
		if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var buf [4096]byte
		n, err := peer.Read(buf[:])
		if err != nil {
			t.Fatal(err)
		}
		return string(buf[:n])
	}
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var encoded bytes.Buffer
	if err := bmp.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	imageRep := transfer.Bytes("image/bmp", encoded.Bytes())
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte("typed text")), imageRep)))
	tt.Key(pasteKey, ui.KeyV)
	if got := readPTY(); got != "typed text" {
		t.Fatalf("plain text paste = %q", got)
	}
	tt.SetClipboardData(transfer.New(transfer.NewItem(imageRep)))
	for _, mods := range []ui.Modifiers{pasteKey, ui.Ctrl} {
		tt.Key(mods, ui.KeyV)
		got := readPTY()
		if !strings.HasSuffix(got, " ") || strings.ContainsAny(got, "\r\n") {
			t.Fatalf("pasted path submitted the input or lacked a separator: %q", got)
		}
		file := strings.Trim(strings.TrimSpace(got), "'")
		t.Cleanup(func() { _ = os.Remove(file) })
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := png.Decode(bytes.NewReader(data))
		if err != nil || filepath.Ext(file) != ".png" {
			t.Fatalf("clipboard image was not staged as PNG: %q, %v", file, err)
		}
		if got := color.RGBAModel.Convert(decoded.At(0, 0)); got != (color.RGBA{R: 255, A: 255}) {
			t.Fatalf("staged image pixel = %v", got)
		}
	}
}

func TestTerminalAttachmentDropRoutesPathsToShellHost(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "ảnh O'Brien.png")
	const body = "file bytes"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := transfer.FileData(path)
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan string, 1)
	a := terminalAttachments{upload: func(_ context.Context, b []byte, name string) (string, error) {
		if string(b) != body || name != filepath.Base(path) {
			t.Errorf("uploaded %q with bytes %q", name, b)
		}
		return "/host/tmp/ảnh O'Brien.png", nil
	}}
	if !a.paste(data, false, func(text string) { sent <- text }) {
		t.Fatal("native file payload was not accepted")
	}
	select {
	case got := <-sent:
		if got != `'/host/tmp/ảnh O'\''Brien.png' ` {
			t.Fatalf("remote shell got %q; want the quoted host path", got)
		}
	case <-time.After(time.Second):
		t.Fatal("no path was pasted in the remote shell")
	}
}

func TestTerminalDropStagesMacScreenshotThumbnail(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS screenshot thumbnails only")
	}
	parent := filepath.Join(t.TempDir(), "TemporaryItems", "NSIRD_screencapture")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(parent, "Screenshot.png")
	contents := []byte("screenshot fixture")
	if err := os.WriteFile(source, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	sent := make(chan string, 1)
	(terminalAttachments{}).pastePaths([]string{source}, func(text string) { sent <- text })
	select {
	case got := <-sent:
		staged := strings.TrimSpace(got)
		if source == staged || filepath.Ext(staged) != ".png" {
			t.Fatalf("expected a stable temporary PNG, got %q", got)
		}
		t.Cleanup(func() { _ = os.Remove(staged) })
		if err := os.Remove(source); err != nil {
			t.Fatal(err)
		}
		if body, err := os.ReadFile(staged); err != nil || !bytes.Equal(body, contents) {
			t.Fatalf("staged screenshot = %q, %v", body, err)
		}
	case <-time.After(time.Second):
		t.Fatal("screenshot thumbnail was not staged")
	}
}

func TestTerminalNativeDropPastesHostPaths(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	root := t.TempDir()
	names := []string{"first.png", "second.png"}
	colors := []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}}
	paths := make([]string, len(names))
	for i, name := range names {
		img := image.NewRGBA(image.Rect(0, 0, 16, 10))
		for y := range 10 {
			for x := range 16 {
				img.SetRGBA(x, y, colors[i])
			}
		}
		paths[i] = filepath.Join(root, name)
		var data bytes.Buffer
		if err := png.Encode(&data, img); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(paths[i], data.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	conn, peer := net.Pipe()
	defer peer.Close()
	sess := &PaneSession{attachments: terminalAttachments{
		upload: func(_ context.Context, data []byte, name string) (string, error) {
			if _, err := png.Decode(bytes.NewReader(data)); err != nil {
				return "", err
			}
			return "/remote/tmp/" + name, nil
		},
	}}
	term, err := terminal.New(terminal.Options{Conn: conn, OnDrop: sess.dropAttachmentPaths})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	sess.Term = term
	tt := ui.NewTester(func(c *ui.Context) { Render(c, sess, theme.Dark) }, 540, 320)
	if !tt.DropFiles(50, 70, paths...) {
		t.Fatal("terminal did not accept native file drop")
	}
	if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var wire [256]byte
	n, err := peer.Read(wire[:])
	if err != nil || string(wire[:n]) != "/remote/tmp/first.png /remote/tmp/second.png " {
		t.Fatalf("drop sent %q to remote terminal, err=%v", wire[:n], err)
	}
}

func TestTerminalAttachmentQuotesRemoteWindowsPath(t *testing.T) {
	sent := make(chan string, 1)
	a := terminalAttachments{upload: func(context.Context, []byte, string) (string, error) { return "", nil }}
	a.sendPaths([]string{`C:\Users\O'Brien\AppData\Local\Temp\shot.png`}, func(s string) { sent <- s })
	got := <-sent
	want := `'C:\Users\O''Brien\AppData\Local\Temp\shot.png' `
	if got != want {
		t.Fatalf("remote Windows path quoting = %q, want %q", got, want)
	}
}
