package bots

import (
	"embed"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Bot mascot artwork, ported from Orca's mobile/assets/bot-mascots/*.webp
// (Copyright (c) 2026 Lovecast Inc., MIT License; see NOTICE). The ids are stored on bots as
// "mascot:<id>" and must never be renamed.
//
//go:embed mascots/*.webp
var mascotFS embed.FS

// MascotIDs is Orca's BOT_MASCOT_IDS, in its canonical order.
var MascotIDs = []string{
	"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1",
	"K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "S2", "T1",
}

// PickableMascotIDs are the mascots a new bot can pick. Orca retired S2 from the picker; a bot
// that already has S2 keeps showing it.
var PickableMascotIDs = []string{
	"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1",
	"K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "T1",
}

const defaultMascotColorHex = "#b3dbf4"

var (
	mascotMu     sync.Mutex
	mascotImages = map[string]ui.ImageSource{}
	mascotKnown  = func() map[string]bool {
		m := make(map[string]bool, len(MascotIDs))
		for _, id := range MascotIDs {
			m[id] = true
		}
		return m
	}()
)

// ParseMascotAvatar returns the mascot id of a "mascot:<id>" avatar, when it names a known mascot.
func ParseMascotAvatar(avatar string) (string, bool) {
	if !strings.HasPrefix(avatar, "mascot:") {
		return "", false
	}
	id := strings.TrimPrefix(avatar, "mascot:")
	if !mascotKnown[id] {
		return "", false
	}
	return id, true
}

// IsMascotID reports whether id is one of Orca's mascot ids.
func IsMascotID(id string) bool { return mascotKnown[id] }

// MascotImageSource decodes and caches one embedded mascot bitmap. It returns nil for unknown ids
// or undecodable assets, so callers fall back to their tile instead of crashing.
func MascotImageSource(id string) ui.ImageSource {
	if !mascotKnown[id] {
		return nil
	}
	mascotMu.Lock()
	defer mascotMu.Unlock()
	if src, ok := mascotImages[id]; ok {
		return src
	}
	raw, err := mascotFS.ReadFile("mascots/" + id + ".webp")
	if err != nil {
		return nil
	}
	src, err := ui.DecodeImage(raw)
	if err != nil {
		return nil
	}
	mascotImages[id] = src
	return src
}

// MascotTileRadius returns the corner radius Orca uses for a mascot tile at the given size.
func MascotTileRadius(size float32) float32 {
	switch {
	case size >= 100:
		return 14
	case size >= 48:
		return 12
	case size >= 28:
		return 8
	default:
		return 6
	}
}

// renderMascotTile draws a mascot portrait on its sky-blue tile. It reports false when the id is
// unknown or its bitmap could not be decoded, leaving the caller free to draw its fallback.
func renderMascotTile(c *ui.Context, id string, size, radius float32, p theme.Palette) bool {
	src := MascotImageSource(id)
	if src == nil {
		return false
	}
	if radius <= 0 {
		radius = MascotTileRadius(size)
	}
	ui.Row(c).Size(size, size).Radius(radius).Shrink(0).Clip().
		Background(ui.Hex(defaultMascotColorHex)).AlignItems(ui.Center).Justify(ui.Center).
		Children(func() {
			ui.Image(c, src).Size(size, size)
		})
	return true
}

// RenderMascotAvatar draws a mascot portrait by id for callers outside the bots package (for
// example a chat row). It returns false when the id is unknown.
func RenderMascotAvatar(c *ui.Context, id string, size float32, p theme.Palette) bool {
	return renderMascotTile(c, id, size, MascotTileRadius(size), p)
}
