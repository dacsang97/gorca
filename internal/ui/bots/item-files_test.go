package bots

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func TestItemCommentImageOnlyPreview(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "b", MachineID: "host"}})
	s.Details["b"] = &Detail{Items: []Item{{Number: 3, Title: "Ship", Status: "doing"}}}
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetRGBA(x, y, color.RGBA{B: 255, A: 255})
		}
	}
	var data bytes.Buffer
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	const path = "/host/uploads/blue.png"
	cb := Callbacks{Palette: theme.Dark, LoadItemEvents: func(_ Bot, _ Item, done func([]ItemEvent, bool, error)) {
		e := ItemEvent{ID: 4, Kind: "comment"}
		e.Actor.Kind = "owner"
		e.Body.Images = []string{path}
		done([]ItemEvent{e}, false, nil)
	}}
	cb.ReadItemPicture = func(host, file string) ([]byte, error) {
		if host != "host" || file != path {
			return nil, image.ErrFormat
		}
		return data.Bytes(), nil
	}
	tt := mountBot(t, s, cb, "b", func(v *view) { v.itemPage(3) }, 480, 700)
	const label = "View image: blue.png"
	tile, ok := tt.Find(label)
	if !ok {
		t.Fatal(tt.Texts())
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		tt.Frame()
		c := tt.Image().RGBAAt(int(tile.X+tile.W/2), int(tile.Y+tile.H/2))
		if c.B > 230 && c.R < 15 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("thumbnail never rendered: %v", tt.Texts())
		}
		time.Sleep(time.Millisecond)
	}
	clicker(t, tt)(label)
	if _, ok := tt.Find("Image: blue.png"); !ok {
		t.Fatal("missing full image viewer")
	}
}

func TestItemCommentAttachmentKeysAndLateSuccess(t *testing.T) {
	s := NewState()
	b := Bot{ID: "b", Name: "Scout", MachineID: "one"}
	s.SetBots([]Bot{b})
	s.Details["b"] = &Detail{Items: []Item{{Number: 3, Title: "Ship", Status: "doing"}}}
	var sent []ItemAttachment
	var picked func([]ItemAttachment)
	const key = "item-b-3"
	cb := Callbacks{Palette: theme.Dark}
	cb.PickItemFiles = func(_ Bot, done func([]ItemAttachment)) { picked = done }
	cb.OnItemFiles = func(_ Bot, _ Item, k, text string, files []ItemAttachment) {
		if k != key || text != "" {
			t.Fatalf("file-only send: %q %q", k, text)
		}
		sent = files
	}
	tt := mountBot(t, s, cb, "b", func(v *view) { v.itemPage(3) }, 480, 700)
	click := clicker(t, tt)
	click("Attach files")
	files := []ItemAttachment{{Name: "plan.txt", Path: "/tmp/plan.txt"}}
	picked(files)
	settle(tt)
	box, _ := tt.Find("Reply to item")
	if !tt.DropFiles(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2}, "/tmp/old.png") {
		t.Fatal("dock refused file drop")
	}
	settle(tt)
	click("Remove old.png")
	click("Reply to item")
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, []byte("\x89PNG")))))
	tt.Command("paste")
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if len(sent) != 2 || sent[0].Path != "/tmp/plan.txt" || string(sent[1].Data) != "\x89PNG" {
		t.Fatalf("file-only send: %+v", sent)
	}
	click("Remove plan.txt")
	click("Attach files")
	picked(files)
	settle(tt)
	s.ClearItemFiles(key, sent)
	settle(tt)
	if !tt.HasText("plan.txt") || tt.HasText(sent[1].Name) {
		t.Fatalf("late completion removed re-pick or kept sent file: %v", tt.Texts())
	}
	click("Attach files")
	b.MachineID = "two"
	s.SetBots([]Bot{b})
	s.Rev.Touch()
	settle(tt)
	picked(files)
	settle(tt)
	if tt.HasText("plan.txt") {
		t.Fatal("attachment crossed machines")
	}
	click("Attach files")
	var many []ItemAttachment
	for range 11 {
		many = append(many, files[0])
	}
	picked(many)
	settle(tt)
	click("Reply to item")
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if len(sent) != 10 {
		t.Fatalf("sent %d attachments", len(sent))
	}
}
