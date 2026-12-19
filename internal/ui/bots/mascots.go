package bots

import (
	"embed"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"sync"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Bot mascot artwork and look, ported from Orca's src/shared/bot-mascots and
// src/shared/bots/bot-avatar-{color,outfit}.ts (Copyright (c) 2026 Lovecast Inc., MIT License; see
// NOTICE). The ids, colors and outfits are stored on bots ("mascot:<id>", avatarColor,
// avatarOutfit) and must never be renamed.
//
//go:embed mascots/*.webp mascots/rim/*.webp mascots/outfits/*.json mascots/outfits/large/*.json mascots/outfits/*/*.webp
var mascotFS embed.FS

// MascotIDs is Orca's BOT_MASCOT_IDS, in its canonical order.
var MascotIDs = []string{
	"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1",
	"K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "S2", "T1",
}

// PickableMascotIDs are the mascots a new bot can pick, in carousel order. Orca retired S2 from
// the picker; a bot that already has S2 keeps showing it.
var PickableMascotIDs = []string{
	"A1", "B1", "D1", "E1", "F1", "G1", "H1", "H2", "I1", "J1",
	"K2", "L2", "M1", "N1", "O1", "P3", "Q1", "R3", "T1",
}

// DefaultMascotColor is the mascots' own sky blue, shown when a bot has no color.
const DefaultMascotColor = "#b3dbf4"

// MascotColors are the picker's swatches, the default first (Orca's BOT_AVATAR_COLORS).
var MascotColors = []string{
	DefaultMascotColor, "#ffffff", "#c9b8e8", "#f4c4cf", "#f8cfa8", "#f6e3a1",
	"#c5dfb5", "#b5e3d8", "#8fa3b8", "#3a3f4b", "#1f2126",
}

// MascotColorNames labels each swatch in the picker.
var MascotColorNames = map[string]string{
	DefaultMascotColor: "Sky", "#ffffff": "White", "#c9b8e8": "Lavender", "#f4c4cf": "Pink",
	"#f8cfa8": "Peach", "#f6e3a1": "Butter", "#c5dfb5": "Sage", "#b5e3d8": "Mint",
	"#8fa3b8": "Slate", "#3a3f4b": "Graphite", "#1f2126": "Ink",
}

// MascotOutfits are what a mascot can wear, in the picker's order (Orca's BOT_AVATAR_OUTFITS).
var MascotOutfits = []string{"tie", "detective", "hard-hat", "reviewer", "night-shift", "artist", "scientist", "party", "security"}

// IsMascotOutfit reports whether id is an outfit this version knows to draw.
func IsMascotOutfit(id string) bool {
	for _, o := range MascotOutfits {
		if o == id {
			return true
		}
	}
	return false
}

var mascotKnown = func() map[string]bool {
	m := make(map[string]bool, len(MascotIDs))
	for _, id := range MascotIDs {
		m[id] = true
	}
	return m
}()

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

// IsDarkMascotColor reports whether a tile color is dark enough that the mascot needs its light
// rim (Orca's isDarkBotAvatarColor: relative luminance below 0.18).
func IsDarkMascotColor(color string) bool {
	if len(color) != 7 || color[0] != '#' {
		return false
	}
	lum := 0.0
	for i, k := range []float64{0.2126, 0.7152, 0.0722} {
		v, err := strconv.ParseUint(color[1+i*2:3+i*2], 16, 8)
		if err != nil {
			return false
		}
		c := float64(v) / 255
		if c <= 0.04045 {
			c /= 12.92
		} else {
			c = math.Pow((c+0.055)/1.055, 2.4)
		}
		lum += k * c
	}
	return lum < 0.18
}

// ---------- bitmaps ----------

type mascotBitmaps struct {
	base, rim *ui.Bitmap
}

var (
	mascotMu      sync.Mutex
	mascotBase    = map[string]*ui.Bitmap{}
	mascotRim     = map[string]*ui.Bitmap{}
	outfitSheets  = map[string]*ui.Bitmap{} // "small|<outfit>" or "large|<outfit>"
	outfitLayers  = map[string]outfitLayerFile{}
	outfitLarge   = map[string]outfitLayerFile{}
	mascotDecoded = map[string]bool{}
	layersOnce    sync.Once
)

// outfitLayerFile is one outfit's placement JSON (small/large share the shape; the small file also
// carries the face redraw, which this port draws from its baked faceRect bitmap).
type outfitLayerFile struct {
	Layers map[string]outfitLayerJSON `json:"layers"`
}

type outfitLayerJSON struct {
	Rect     []float32 `json:"rect"`
	At       []float32 `json:"at"`
	FaceRect []float32 `json:"faceRect"`
}

func decodeMascot(id string) (mascotBitmaps, bool) {
	if !mascotKnown[id] {
		return mascotBitmaps{}, false
	}
	mascotMu.Lock()
	defer mascotMu.Unlock()
	if mascotDecoded[id] {
		return mascotBitmaps{base: mascotBase[id], rim: mascotRim[id]}, mascotBase[id] != nil
	}
	raw, err := mascotFS.ReadFile("mascots/" + id + ".webp")
	if err == nil {
		mascotBase[id], _ = ui.DecodeBitmap(raw)
	}
	if rim, err := mascotFS.ReadFile("mascots/rim/" + id + "-rim.webp"); err == nil {
		mascotRim[id], _ = ui.DecodeBitmap(rim)
	}
	mascotDecoded[id] = true
	return mascotBitmaps{base: mascotBase[id], rim: mascotRim[id]}, mascotBase[id] != nil
}

func loadOutfitLayers() {
	for _, o := range MascotOutfits {
		read := func(rel string, into map[string]outfitLayerFile) {
			raw, err := mascotFS.ReadFile(rel)
			if err != nil {
				return
			}
			var f outfitLayerFile
			if json.Unmarshal(raw, &f) == nil {
				into[o] = f
			}
		}
		read("mascots/outfits/"+o+".json", outfitLayers)
		read("mascots/outfits/large/"+o+".json", outfitLarge)
	}
}

func outfitSheet(outfit, size string) *ui.Bitmap {
	key := size + "|" + outfit
	mascotMu.Lock()
	if b, ok := outfitSheets[key]; ok {
		mascotMu.Unlock()
		return b
	}
	mascotMu.Unlock()
	raw, err := mascotFS.ReadFile("mascots/outfits/" + size + "/" + outfit + ".webp")
	if err != nil {
		return nil
	}
	b, _ := ui.DecodeBitmap(raw)
	mascotMu.Lock()
	outfitSheets[key] = b
	mascotMu.Unlock()
	return b
}

// mascotLook is one mascot's picture as layers: the base bitmap on its tile color, the rim when
// the color is dark, the face an outfit redraws, and the outfit's art over it.
type mascotLook struct {
	id     string
	color  string // tile color, always set (DefaultMascotColor when none)
	outfit string
	large  bool
}

// outfitArt is a sprite slice (sheet pixels) drawn at `at` of the 128 px tile.
type outfitArt struct {
	sheet *ui.Bitmap
	rect  [4]float32
	at    [4]float32
}

func (l mascotLook) layers() (base, rim, face *ui.Bitmap, faceRect [4]float32, outfit outfitArt) {
	bm, ok := decodeMascot(l.id)
	if !ok {
		return
	}
	base = bm.base
	if IsDarkMascotColor(l.color) {
		rim = bm.rim
	}
	if l.outfit == "" || !IsMascotOutfit(l.outfit) {
		return
	}
	layersOnce.Do(loadOutfitLayers)
	size := "small"
	if l.large {
		size = "large"
	}
	sheet := outfitSheet(l.outfit, size)
	if sheet == nil {
		return
	}
	var layer outfitLayerJSON
	if l.large {
		lf, ok := outfitLarge[l.outfit]
		if !ok {
			return
		}
		layer = lf.Layers[l.id]
	} else {
		lf, ok := outfitLayers[l.outfit]
		if !ok {
			return
		}
		layer = lf.Layers[l.id]
	}
	if len(layer.Rect) != 4 {
		return
	}
	outfit = outfitArt{sheet: sheet, rect: [4]float32{layer.Rect[0], layer.Rect[1], layer.Rect[2], layer.Rect[3]}}
	if l.large {
		// The large sheet bakes art for a 384 px tile; the small file's `at` places it on 128.
		if small, ok := outfitLayers[l.outfit]; ok && len(small.Layers[l.id].At) == 4 {
			a := small.Layers[l.id].At
			outfit.at = [4]float32{a[0], a[1], a[2], a[3]}
		}
	} else if len(layer.At) == 4 {
		a := layer.At
		outfit.at = [4]float32{a[0], a[1], a[2], a[3]}
	}
	// A face redraw is baked into the sheet as its own sprite (small) or into the large sheet
	// (faceRect), drawn in place of the mascot's own face.
	var fr []float32
	if l.large {
		fr = layer.FaceRect
	} else if len(layer.FaceRect) == 4 {
		fr = layer.FaceRect
	}
	if len(fr) == 4 && sheet != nil {
		face = sheet
		faceRect = [4]float32{fr[0], fr[1], fr[2], fr[3]}
	}
	return
}

// MascotImageSource returns the mascot's plain bitmap (no outfit), for callers that need an
// ImageSource rather than a drawn tile. It returns nil for unknown ids.
func MascotImageSource(id string) ui.ImageSource {
	bm, ok := decodeMascot(id)
	if !ok {
		return nil
	}
	return bm.base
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

// drawMascotLook paints a mascot look into rect r (the tile) with the painter. Layers are drawn
// over the tile color: dark-background rim, mascot body, redrawn face, then outfit art.
func drawMascotLook(p *ui.Painter, r ui.Rect, l mascotLook) {
	base, rim, face, faceRect, outfit := l.layers()
	draw := func(b *ui.Bitmap, src ui.Rect) {
		if b == nil {
			return
		}
		p.ImageRegion(b, src, r, ui.ImageOptions{})
	}
	if rim != nil {
		w, h := rim.Size()
		draw(rim, ui.Rect{W: float32(w), H: float32(h)})
	}
	if base != nil {
		w, h := base.Size()
		draw(base, ui.Rect{W: float32(w), H: float32(h)})
	}
	if face != nil && outfit.sheet != nil {
		// The face sprite is a full-tile bitmap: draw it scaled to the tile.
		p.ImageRegion(face, ui.Rect{X: faceRect[0], Y: faceRect[1], W: faceRect[2], H: faceRect[3]}, r, ui.ImageOptions{})
	}
	if outfit.sheet != nil && outfit.at[2] > 0 {
		at := outfit.at
		dst := ui.Rect{
			X: r.X + r.W*at[0]/128, Y: r.Y + r.H*at[1]/128,
			W: r.W * at[2] / 128, H: r.H * at[3] / 128,
		}
		p.ImageRegion(outfit.sheet, ui.Rect{X: outfit.rect[0], Y: outfit.rect[1], W: outfit.rect[2], H: outfit.rect[3]}, dst, ui.ImageOptions{})
	}
}

// renderMascotTile draws a mascot portrait on its tile. It reports false when the id is unknown or
// its bitmap could not be decoded, leaving the caller free to draw its fallback.
func renderMascotTile(c *ui.Context, id string, size, radius float32, p theme.Palette) bool {
	return RenderMascotLook(c, id, "", "", size, radius, p)
}

// RenderMascotLook draws a mascot with its tile color and outfit at size. Sizes over about 48 px
// wear the large art bake, like Orca. It reports false when the id is unknown.
func RenderMascotLook(c *ui.Context, id, color, outfit string, size, radius float32, p theme.Palette) bool {
	if !mascotKnown[id] {
		return false
	}
	if len(color) != 7 || color[0] != '#' {
		color = DefaultMascotColor
	} else if _, err := strconv.ParseUint(color[1:], 16, 24); err != nil {
		color = DefaultMascotColor
	}
	if radius <= 0 {
		radius = MascotTileRadius(size)
	}
	look := mascotLook{id: id, color: color, outfit: outfit, large: size > 48}
	ui.Box(c).Size(size, size).Radius(radius).Background(ui.Hex(color)).Shrink(0).Clip().Draw(func(pa *ui.Painter, r ui.Rect) {
		drawMascotLook(pa, r, look)
	})
	return true
}

// RenderMascotAvatar draws a mascot portrait by id for callers outside the bots package (for
// example a chat row). It returns false when the id is unknown.
func RenderMascotAvatar(c *ui.Context, id string, size float32, p theme.Palette) bool {
	return RenderMascotLook(c, id, "", "", size, MascotTileRadius(size), p)
}
