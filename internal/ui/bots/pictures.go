package bots

import (
	"bytes"
	"embed"
	"image/png"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
)

//go:embed mascots/*.webp mascots/rim/*.webp mascots/outfits/*.json mascots/outfits/large/*.json mascots/outfits/*/*.webp
var pictures embed.FS

// S2 is retired from the picker, but still appears on imported bots.
var (
	mascots = []string{"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1", "K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "T1"}
	bitmaps sync.Map
)

func decodePicture(data []byte) *ui.Bitmap {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 512 || cfg.Height > 512 {
		return nil
	}
	im, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	return ui.NewBitmap(im)
}

func CachePicture(key string, data []byte) {
	if strings.HasPrefix(key, "upload:") {
		if bitmap := decodePicture(data); bitmap != nil {
			bitmaps.Store(key, bitmap)
		}
	}
}

// Retain uploaded bitmaps only while a bot refers to that avatar version.
func prunePictures(list []Bot) {
	active := make(map[string]bool, len(list))
	for _, b := range list {
		active[b.Avatar] = true
	}
	bitmaps.Range(func(key, value any) bool {
		id := key.(string)
		if strings.HasPrefix(id, "upload:") && !active[id] {
			bitmaps.Delete(id)
		}
		return true
	})
}

func Picture(avatar string) *ui.Bitmap {
	if strings.HasPrefix(avatar, "upload:") {
		v, _ := bitmaps.Load(avatar)
		pic, _ := v.(*ui.Bitmap)
		return pic
	}

	id, ok := strings.CutPrefix(avatar, "mascot:")
	if !ok || len(id) != 2 {
		return nil
	}
	if cached, ok := bitmaps.Load(id); ok {
		return cached.(*ui.Bitmap)
	}
	data, err := pictures.ReadFile("mascots/" + id + ".webp")
	if err != nil {
		return nil
	}
	im, err := webp.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	bitmap := ui.NewBitmap(im)
	bitmaps.Store(id, bitmap)
	return bitmap
}

// picturePicker offers the mascots, marking the avatar in use.
func (v *view) picturePicker(selected func() string, pick func(avatar string)) {
	p := v.p
	ui.Row().Style(fill, style.Wrap(true), style.Gap(6)).Children(func() {
		for _, id := range mascots {
			avatar := "mascot:" + id
			img := Picture(avatar)
			if img == nil {
				continue
			}
			lit := style.Background(p.BgActive)
			ui.ButtonBase().Key("mascot-"+id).Label("Mascot "+id).
				Style(style.Width(42), style.Height(42), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer), v.hoverFill(),
					style.When(func() bool { return selected() == avatar }, lit, style.BorderWidth(1), style.BorderColor(p.TextPrimary), style.Hover(lit))).
				OnClick(func() { v.change(func() { pick(avatar) }) }).
				Children(func() { ui.Image(img).Style(style.Width(38), style.Height(38)) })
		}
	})
}
