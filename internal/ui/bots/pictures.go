package bots

import (
	"bytes"
	"embed"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/webp"
)

//go:embed mascots/*.webp
var pictures embed.FS

// S2 is retired from the picker, but still appears on imported bots.
var (
	mascots = []string{"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1", "K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "T1"}
	bitmaps sync.Map
)

func Picture(avatar string) *ui.Bitmap {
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

func picturePicker(c *ui.Context, p theme.Palette, selected string, choose func(string)) {
	ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
		for _, id := range mascots {
			avatar := "mascot:" + id
			img := Picture(avatar)
			if img == nil {
				continue
			}
			tile := ui.ButtonBase(c.Key("mascot-"+id)).Size(42, 42).Radius(theme.RadiusMD).Cursor(ui.CursorPointer).Label("Mascot " + id)
			if avatar == selected {
				tile.Background(p.BgActive).Border(1, p.TextPrimary)
			} else if tile.Hovered() {
				tile.Background(p.FillTertiary)
			}
			tile.Children(func() { ui.Image(c, img).Size(38, 38) })
			if tile.Clicked() {
				choose(avatar)
			}
		}
	})
}
