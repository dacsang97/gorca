package bots

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestGeneratePictureForNewAndExistingBots(t *testing.T) {
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	s := NewState()
	b := Bot{ID: "bot", Name: "Scout", AvatarRevision: 3}
	s.StartNewBot()
	s.NewBot.Name = "New"
	var pending func([]byte, error)
	var agent string
	var uploaded bool
	cb := Callbacks{Palette: theme.Dark, SettingsAgents: func() map[string]bool { return map[string]bool{"codex": true, "antigravity": true} }, LocalActions: LocalActions{
		GenerateAvatar: func(_ context.Context, id, desc string, finish func([]byte, error)) { agent = id; pending = finish },
		UploadAvatar:   func(bot Bot, data []byte) { uploaded = bot.AvatarRevision == 3 && bytes.Equal(data, picture.Bytes()) },
	}}
	tt := ui.NewTester(func() {
		ui.Show(func() bool { s.Rev.Track(); return s.NewBot != nil }, func() { RenderNewBot(s, cb, cb.SettingsAgents) },
			func() { newView(s, cb).about(func() Bot { return b }).settings() })
	}, 700, 950)
	tt.Frame()
	click := clicker(t, tt)
	click("Change picture")
	click("Describe the picture")
	tt.Type("fox")
	tt.Frame()
	click("Generate")
	if agent != "codex" {
		t.Fatal(agent, tt.Texts())
	}
	click("Cancel generation")
	pending(picture.Bytes(), nil)
	if s.NewBot.generator.preview != nil {
		t.Fatal("canceled result applied")
	}
	click("Antigravity")
	click("Generate")
	if agent != "antigravity" {
		t.Fatal(agent, tt.Texts())
	}
	pending(picture.Bytes(), nil)
	settle(tt)
	click("Use picture")
	req, err := s.NewBot.request(nil)
	if err != "" || !bytes.Equal(req.PicturePNG, picture.Bytes()) {
		t.Fatal(err)
	}
	s.NewBot = nil
	s.Panel.openPreferences(b, "Picture")
	s.Panel.prefs.generator.description = "owl"
	s.Rev.Touch()
	settle(tt)
	click("Generate")
	pending(picture.Bytes(), nil)
	settle(tt)
	if uploaded {
		t.Fatal("saved before confirmation")
	}
	click("Use picture")
	if !uploaded {
		t.Fatal("did not save selected picture")
	}
	checkReactive(t, tt)
}
