package chatpane

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// testPNG is a wide picture: red, with a blue band across its middle.
func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{220, 40, 40, 255}
			if y > h/3 && y < 2*h/3 {
				c = color.RGBA{40, 80, 220, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// awaitShown runs frames until s shows, as a picture read off the UI thread takes a while.
func awaitShown(t *testing.T, tester *ui.Tester, s string) ui.Rect {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		tester.Frame()
		if at, ok := tester.Find(s); ok {
			return at
		}
		if time.Now().After(deadline) {
			t.Fatalf("%q never showed: %v", s, tester.Texts())
		}
	}
}

// settleBlue runs frames until the middle of box shows the picture's band.
func settleBlue(t *testing.T, tester *ui.Tester, box ui.Rect) {
	t.Helper()
	x, y := int(box.X+box.W/2), int(box.Y+box.H/2)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		tester.Frame()
		if c := tester.Image().RGBAAt(x, y); c.B > 180 && c.R < 90 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("no picture at %d,%d: %v", x, y, tester.Image().RGBAAt(x, y))
		}
	}
}

func sentPictures(t *testing.T, files ...string) *SessionState {
	t.Helper()
	blocks := []obj{{"type": "text", "text": "What is wrong here?"}}
	for _, file := range files {
		blocks = append(blocks, obj{"type": "image-ref", "path": file})
	}
	return newChat(t, snapshot(t, false, nil, row("u1", 1, obj{"kind": "message", "role": "user", "blocks": blocks})))
}

// A sent picture shows as a tile, opens large, and is read once however often its row is made.
func TestSentPictureShowsAsAThumbnailAndOpens(t *testing.T) {
	const file = "/host/agent-session-attachments/u/shot.png"
	data := testPNG(t, 1200, 700)
	var reads atomic.Int32
	cb := &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana"), ReadPicture: func(path string) ([]byte, error) {
		reads.Add(1)
		if path != file {
			return nil, fmt.Errorf("asked for %q", path)
		}
		return data, nil
	}}
	s := sentPictures(t, file, "/host/agent-session-attachments/u/notes.txt")
	tester := pane(t, s, cb, 900, 640)
	tile := awaitShown(t, tester, "View image: shot.png")
	if tile.W != sentPictureSize || tile.H != sentPictureSize {
		t.Fatalf("tile %+v", tile)
	}
	settleBlue(t, tester, tile)
	if !tester.HasText("notes.txt") {
		t.Fatalf("a file that is no picture lost its name: %v", tester.Texts())
	}
	savePNG(t, "chat-sent-picture", tester)

	again := pane(t, s, cb, 900, 640)
	settleBlue(t, again, awaitShown(t, again, "View image: shot.png"))
	if n := reads.Load(); n != 1 {
		t.Fatalf("read %d times", n)
	}

	if err := tester.Click("View image: shot.png"); err != nil {
		t.Fatal(err)
	}
	awaitShown(t, tester, "Image: shot.png")
	settleBlue(t, tester, ui.Rect{X: 0, Y: 0, W: 900, H: 640})
	tester.Advance(time.Second)
	tester.Frame()
	savePNG(t, "chat-picture-viewer", tester)
	tester.Key(0, ui.KeyEscape)
	tester.Advance(time.Second)
	tester.Frame()
	if _, ok := tester.Find("Image: shot.png"); ok {
		t.Fatal("Escape left the viewer open")
	}
}

// A picture that cannot be read says so in its place, and a press reads it again.
func TestUnreadablePictureCanBeReadAgain(t *testing.T) {
	data, offline := testPNG(t, 90, 90), atomic.Bool{}
	offline.Store(true)
	s := sentPictures(t, "/u/shot.png", "/u/broken.png")
	tester := pane(t, s, &Callbacks{Palette: theme.Light, ReadPicture: func(path string) ([]byte, error) {
		if path == "/u/broken.png" {
			return []byte("\x89PNG"), nil
		}
		if offline.Load() {
			return nil, errors.New("offline")
		}
		return data, nil
	}}, 900, 640)
	awaitShown(t, tester, "Preview unavailable: broken.png")
	box := awaitShown(t, tester, "Preview unavailable: shot.png")
	if box.W != sentPictureSize || box.H != sentPictureSize {
		t.Fatalf("the tile moved: %+v", box)
	}
	offline.Store(false)
	if err := tester.Click("Preview unavailable: shot.png"); err != nil {
		t.Fatal(err)
	}
	settleBlue(t, tester, awaitShown(t, tester, "View image: shot.png"))
}

// The composer previews dropped and pasted pictures, says which could not go, and removes them.
func TestComposerPreviewsPictures(t *testing.T) {
	s := idleChat(t)
	dropped := filepath.Join(t.TempDir(), "dropped.png")
	if err := os.WriteFile(dropped, testPNG(t, 640, 360), 0o600); err != nil {
		t.Fatal(err)
	}
	tester := pane(t, s, &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana"), OnPickFiles: func(string) {}}, 900, 640)
	tester.Frame()
	s.attachPaths([]string{dropped, "/tmp/notes.txt"})
	s.attach(PendingAttachment{Name: "pasted-3.png", MimeType: "image/png", Data: testPNG(t, 64, 64)})
	for _, name := range []string{"dropped.png", "pasted-3.png"} {
		tile := awaitShown(t, tester, "View image: "+name)
		if tile.W != draftPictureSize || tile.H != draftPictureSize {
			t.Fatalf("%s: tile %+v", name, tile)
		}
		settleBlue(t, tester, tile)
	}
	savePNG(t, "chat-draft-pictures", tester)
	s.attachments[2].State.SetError("upload failed")
	s.Rev.Touch()
	settleBlue(t, tester, awaitShown(t, tester, "View image: dropped.png"))
	awaitShown(t, tester, "View image: pasted-3.png")
	if err := tester.Click("Remove dropped.png"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(s.attachments) != 2 || s.attachments[0].Name != "notes.txt" || s.attachments[1].Name != "pasted-3.png" {
		t.Fatalf("left: %+v", s.attachments)
	}
}

// A group takes pictures and no other files, sends them, and shows those of its posts.
func TestGroupTakesPictures(t *testing.T) {
	data := testPNG(t, 300, 200)
	var sent []PendingAttachment
	s := NewSessionState("group:g/", "", "")
	posts := []GroupPost{{ID: "p1", Text: "", Images: []string{"/u/mockup.png"}}}
	tt := newGroupView(t, s, GroupRoom{Name: "Crew", Posts: posts}, Callbacks{
		OnPickFiles: func(string) {},
		ReadPicture: func(string) ([]byte, error) { return data, nil },
		OnSend:      func(_, _, _ string, files []PendingAttachment) { sent = files },
	})
	settleBlue(t, tt.Tester, awaitShown(t, tt.Tester, "View image: mockup.png"))
	if _, ok := tt.Find("Attach image"); !ok {
		t.Fatalf("no Attach image: %v", tt.Texts())
	}
	shot := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(shot, data, 0o600); err != nil {
		t.Fatal(err)
	}
	box, _ := tt.Find("Message")
	if !tt.DropFiles(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}, shot, "/tmp/notes.txt") {
		t.Fatal("the group did not take dropped files")
	}
	settleBlue(t, tt.Tester, awaitShown(t, tt.Tester, "View image: shot.png"))
	if !strings.Contains(s.f.notice, "notes.txt") || len(s.attachments) != 1 {
		t.Fatalf("notice %q, %d attached", s.f.notice, len(s.attachments))
	}
	savePNG(t, "group-pictures", tt.Tester)
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 || sent[0].Path != shot {
		t.Fatalf("sent %+v", sent)
	}
}
