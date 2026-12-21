package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// Orca's picture carousel (BotPictureCarousel + BotPictureLook): the current mascot large with its
// wrapped neighbours dimmed beside it, arrows to move, then the color swatches and outfits under
// it. Movement changes the caller's draft, not the saved bot.

type mascotCarouselProps struct {
	keyPrefix   string
	avatar      string         // "mascot:<id>", an upload marker, or ""
	custom      ui.ImageSource // an uploaded picture, shown as its own face after the mascots
	customValue string         // original upload marker, legacy emoji, or "" for a new upload
	color       string
	outfit      string
	// setLook saves a color ("" for the default) or outfit ("" for none); nil hides both rows.
	setLook func(color, outfit string)
	choose  func(avatar string)
	// pickCurrent runs when the current face itself is clicked (Orca: the picture is chosen as
	// shown, and the host popover closes); nil does nothing.
	pickCurrent func()
}

func mascotIndexOf(avatar string) int {
	id, ok := ParseMascotAvatar(avatar)
	if !ok {
		return 0
	}
	return max(0, slices.Index(mascots, id))
}

func outfitLabel(outfit string) string {
	if outfit == "" {
		return "None"
	}
	parts := strings.Split(outfit, "-")
	for i, part := range parts {
		if part != "" {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, " ")
}

// renderMascotCarousel draws the mascot and any saved or pending custom picture.
func renderMascotCarousel(c *ui.Context, p theme.Palette, props mascotCarouselProps) {
	faces := len(mascots)
	hasCustom := props.custom != nil || props.customValue != ""
	if hasCustom {
		faces++
	}
	index := mascotIndexOf(props.avatar)
	showingCustom := hasCustom && props.avatar == props.customValue
	if showingCustom {
		index = faces - 1
	}
	step := func(delta int) {
		next := ((index+delta)%faces + faces) % faces
		if next == index {
			return
		}
		if hasCustom && next == faces-1 {
			props.choose(props.customValue)
			return
		}
		props.choose("mascot:" + mascots[next])
	}

	desc := ""
	if showingCustom {
		desc = "Your picture"
	} else {
		desc = fmt.Sprintf("Mascot %d of %d", index+1, len(mascots))
	}

	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		if uikit.ActionIcon(c.Key(props.keyPrefix+"-prev"), icons.ChevronLeft, p, uikit.ActionIconProps{
			BoxSize: 28, GlyphSize: 15, Title: "Previous picture", Tooltip: "Previous picture",
		}).Clicked() {
			step(-1)
		}
		// The strip: the current face large, its neighbours small and dimmed.
		ui.Box(c).Grow(1).Height(120).Clip().Children(func() {
			ui.Row(c).FillWidth().Height(120).Justify(ui.Center).AlignItems(ui.Center).Gap(8).Children(func() {
				prev := ((index-1)%faces + faces) % faces
				next := (index + 1) % faces
				if faces > 2 {
					renderCarouselFace(c, p, props, prev, 48, 0.4, func() { step(-1) })
				}
				renderCarouselFace(c, p, props, index, 112, 1, props.pickCurrent)
				if faces > 2 {
					renderCarouselFace(c, p, props, next, 48, 0.4, func() { step(1) })
				}
			})
		})
		if uikit.ActionIcon(c.Key(props.keyPrefix+"-next"), icons.ChevronRight, p, uikit.ActionIconProps{
			BoxSize: 28, GlyphSize: 15, Title: "Next picture", Tooltip: "Next picture",
		}).Clicked() {
			step(1)
		}
	})
	ui.Text(c, desc).FontSize(theme.FontXS).TextColor(p.TextMuted)

	if props.setLook == nil || showingCustom {
		return
	}
	// Colors: the swatches, the default first.
	ui.Row(c).FillWidth().Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Color").FontSize(theme.FontXS).TextColor(p.TextMuted)
		for _, swatch := range MascotColors {
			swatch := swatch
			current := props.color
			if current == "" {
				current = DefaultMascotColor
			}
			dot := ui.ButtonBase(c.Key(props.keyPrefix+"-color-"+strings.TrimPrefix(swatch, "#"))).Size(16, 16).Radius(8).
				Background(ui.Hex(swatch)).Border(1, p.BorderSubtle).Cursor(ui.CursorPointer).Label("Color " + MascotColorNames[swatch])
			if swatch == current {
				dot.Border(2, p.Accent)
			}
			if dot.Clicked() {
				if swatch == DefaultMascotColor {
					props.setLook("", props.outfit)
				} else {
					props.setLook(swatch, props.outfit)
				}
			}
		}
	})
	// Outfits: nothing, then each one.
	ui.Row(c).FillWidth().Gap(4).Wrap().AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Outfit").FontSize(theme.FontXS).TextColor(p.TextMuted)
		for _, o := range append([]string{""}, MascotOutfits...) {
			o := o
			if uikit.Button(c.Key(props.keyPrefix+"-outfit-"+o), outfitLabel(o), p, uikit.ButtonProps{
				Size: theme.SizeSM, Variant: uikit.BtnGhost, Active: props.outfit == o, Label: "Outfit " + outfitLabel(o),
			}).Clicked() {
				props.setLook(props.color, o)
			}
		}
	})
}

// renderCarouselFace draws one face of the strip at size; onClick (nil for the current face) moves
// the carousel to it.
func renderCarouselFace(c *ui.Context, p theme.Palette, props mascotCarouselProps, face int, size float32, opacity float32, onClick func()) {
	box := ui.ButtonBase(c.Key(fmt.Sprintf("%s-face-%d", props.keyPrefix, face))).Size(size, size).Shrink(0).
		Radius(MascotTileRadius(size)).Clip().Cursor(ui.CursorPointer)
	if face < len(mascots) {
		box.Label("Mascot " + mascots[face])
	} else {
		box.Label("Your picture")
	}
	if opacity < 1 {
		box.Opacity(opacity)
	}
	box.Children(func() {
		if face >= len(mascots) {
			if props.custom != nil {
				ui.Image(c, props.custom).Size(size, size).Radius(MascotTileRadius(size)).Clip()
			} else if id, ok := ParseMascotAvatar(props.customValue); ok {
				RenderMascotLook(c, id, props.color, props.outfit, size, MascotTileRadius(size))
			} else {
				ui.Row(c).Size(size, size).Radius(MascotTileRadius(size)).Background(p.FillTertiary).AlignItems(ui.Center).Justify(ui.Center).
					Children(func() {
						if strings.HasPrefix(props.customValue, "upload:") || strings.HasPrefix(props.customValue, "mascot:") {
							ui.Icon(c, icons.Bot).Size(size/2, size/2).TextColor(p.TextMuted)
						} else {
							ui.Text(c, props.customValue).FontSize(size * 0.45).TextColor(p.TextPrimary)
						}
					})
			}
			return
		}
		RenderMascotLook(c, mascots[face], props.color, props.outfit, size, MascotTileRadius(size))
	})
	if onClick != nil && box.Clicked() {
		onClick()
	}
}

// pictureLook is the picture being chosen on a bot's Picture page: nothing is saved until Save.
type pictureLook struct {
	avatar, color, outfit string
}

func renderPictureLook(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, prefs := cb.Palette, &s.Panel.prefs
	if prefs.look == nil {
		prefs.look = &pictureLook{avatar: b.Avatar, color: b.AvatarColor, outfit: b.AvatarOutfit}
	}
	d := prefs.look
	// A picture the owner made or uploaded (or one Orca kept as it came) is one more face after the
	// mascots; it has no color or outfit of its own to change.
	var custom ui.ImageSource
	customValue := ""
	if _, mascot := ParseMascotAvatar(b.Avatar); !mascot && b.Avatar != "" {
		customValue = b.Avatar
		if pic := Picture(b.Avatar); pic != nil {
			custom = pic
		}
	}
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		renderMascotCarousel(c, p, mascotCarouselProps{
			keyPrefix: "picture", avatar: d.avatar, custom: custom, customValue: customValue, color: d.color, outfit: d.outfit,
			choose:  func(avatar string) { d.avatar = avatar },
			setLook: func(color, outfit string) { d.color, d.outfit = color, outfit },
		})
		changed := d.avatar != b.Avatar || d.color != b.AvatarColor || d.outfit != b.AvatarOutfit
		ui.Row(c).FillWidth().Gap(8).Children(func() {
			if uikit.Button(c.Key("picture-save"), "Save picture", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: !changed || cb.OnLook == nil}).Clicked() && changed && cb.OnLook != nil {
				cb.OnLook(b, d.avatar, d.color, d.outfit)
				s.Panel.prefs.page, prefs.look = "", nil
			}
			if action(c, "picture-cancel", "Cancel", p, false) {
				s.Panel.prefs.page, prefs.look = "", nil
			}
		})
	})
}
