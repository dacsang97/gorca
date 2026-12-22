package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Orca's picture carousel (BotPictureCarousel + BotPictureLook): the current mascot large with its
// wrapped neighbours dimmed beside it, arrows to move, then the color swatches and outfits under
// it. Movement changes the caller's draft, not the saved bot.

// pictureLook is a picture being chosen: an avatar with its color and outfit.
type pictureLook struct {
	avatar, color, outfit string
}

type mascotCarouselProps struct {
	keyPrefix string
	// draft is the picture as chosen so far; it is followed.
	draft       func() pictureLook
	custom      *ui.Bitmap // an uploaded picture, shown as its own face after the mascots
	customValue string     // original upload marker, legacy emoji, or "" for a new upload
	// setLook saves a color ("" for the default) or outfit ("" for none); nil hides both rows.
	setLook func(color, outfit string)
	choose  func(avatar string)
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

// mascotCarousel shows the mascot and any saved or pending custom picture.
func (v *view) mascotCarousel(props mascotCarouselProps) {
	p, draft := v.p, props.draft
	faces := len(mascots)
	hasCustom := props.custom != nil || props.customValue != ""
	if hasCustom {
		faces++
	}
	showingCustom := func() bool { return hasCustom && draft().avatar == props.customValue }
	index := func() int {
		if showingCustom() {
			return faces - 1
		}
		return mascotIndexOf(draft().avatar)
	}
	step := func(delta int) {
		at := ui.Untrack(index)
		next := ((at+delta)%faces + faces) % faces
		if next == at {
			return
		}
		if hasCustom && next == faces-1 {
			props.choose(props.customValue)
			return
		}
		props.choose("mascot:" + mascots[next])
	}
	arrow := func(side string, icon *ui.SVG, title string, delta int) {
		uikit.ActionIcon(icon, p, uikit.ActionIconProps{BoxSize: 28, GlyphSize: 15, Title: title, Tooltip: title}).
			Key(props.keyPrefix + "-" + side).OnClick(func() { v.change(func() { step(delta) }) })
	}

	ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Align(style.Center)).Children(func() {
		arrow("prev", icons.ChevronLeft, "Previous picture", -1)
		// The strip: the current face large, its neighbours small and dimmed.
		ui.Box().Style(style.Grow(1), style.Height(120), style.Overflow(style.Clip)).Children(func() {
			ui.DynamicOn(draft, func(look pictureLook) {
				ui.Row().Style(style.Width(style.Fill), style.Height(120), style.Justify(style.Center), style.Align(style.Center), style.Gap(8)).Children(func() {
					at := ui.Untrack(index)
					if faces > 2 {
						v.carouselFace(props, look, (at-1+faces)%faces, 48, 0.4, func() { step(-1) })
					}
					v.carouselFace(props, look, at, 112, 1, nil)
					if faces > 2 {
						v.carouselFace(props, look, (at+1)%faces, 48, 0.4, func() { step(1) })
					}
				})
			})
		})
		arrow("next", icons.ChevronRight, "Next picture", 1)
	})
	ui.Text(func() string {
		if showingCustom() {
			return "Your picture"
		}
		return fmt.Sprintf("Mascot %d of %d", index()+1, len(mascots))
	}).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))

	if props.setLook == nil {
		return
	}
	ui.Show(func() bool { return !showingCustom() }, func() {
		// Colors: the swatches, the default first.
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.Text("Color").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			for _, swatch := range MascotColors {
				current := func() bool {
					if color := draft().color; color != "" {
						return color == swatch
					}
					return swatch == DefaultMascotColor
				}
				ui.ButtonBase().Key(props.keyPrefix+"-color-"+strings.TrimPrefix(swatch, "#")).Label("Color "+MascotColorNames[swatch]).
					Style(style.Width(16), style.Height(16), style.Radius(8), style.Background(style.Hex(swatch)), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Cursor(style.CursorPointer),
						style.When(current, style.BorderWidth(2), style.BorderColor(p.Accent))).
					OnClick(func() {
						v.change(func() {
							color := swatch
							if color == DefaultMascotColor {
								color = ""
							}
							props.setLook(color, ui.Untrack(draft).outfit)
						})
					})
			}
		})
		// Outfits: nothing, then each one.
		ui.Row().Style(style.Width(style.Fill), style.Gap(4), style.Wrap(true), style.Align(style.Center)).Children(func() {
			ui.Text("Outfit").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			for _, o := range append([]string{""}, MascotOutfits...) {
				uikit.Button(outfitLabel(o), p, uikit.ButtonProps{
					Size: theme.SizeSM, Variant: uikit.BtnGhost, Active: func() bool { return draft().outfit == o }, Label: "Outfit " + outfitLabel(o),
				}).Key(props.keyPrefix + "-outfit-" + o).OnClick(func() {
					v.change(func() { props.setLook(ui.Untrack(draft).color, o) })
				})
			}
		})
	})
}

// carouselFace shows one face of the strip at size; onClick (nil for the current face) moves the
// carousel to it.
func (v *view) carouselFace(props mascotCarouselProps, look pictureLook, face int, size, opacity float32, onClick func()) {
	p := v.p
	label := "Your picture"
	if face < len(mascots) {
		label = "Mascot " + mascots[face]
	}
	box := ui.ButtonBase().Key(fmt.Sprintf("%s-face-%d", props.keyPrefix, face)).Label(label).
		Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Radius(MascotTileRadius(size)), style.Overflow(style.Clip), style.Opacity(opacity), style.Cursor(style.CursorPointer))
	if onClick != nil {
		box.OnClick(func() { v.change(onClick) })
	}
	box.Children(func() {
		if face < len(mascots) {
			RenderMascotLook(mascots[face], look.color, look.outfit, size, MascotTileRadius(size))
		} else if props.custom != nil {
			ui.Image(props.custom).Style(style.Width(size), style.Height(size), style.Radius(MascotTileRadius(size)), style.Overflow(style.Clip))
		} else if id, ok := ParseMascotAvatar(props.customValue); ok {
			RenderMascotLook(id, look.color, look.outfit, size, MascotTileRadius(size))
		} else {
			ui.Row().Style(style.Width(size), style.Height(size), style.Radius(MascotTileRadius(size)), style.Background(p.FillTertiary), centered).Children(func() {
				if strings.HasPrefix(props.customValue, "upload:") || strings.HasPrefix(props.customValue, "mascot:") {
					ui.Icon(icons.Bot).Style(square(size/2), style.TextColor(p.TextMuted))
				} else {
					ui.Text(props.customValue).Style(style.FontSize(size*0.45), style.TextColor(p.TextPrimary))
				}
			})
		}
	})
}

// pictureLookPage is the Picture page's carousel over the bot's saved look, with Save and Cancel:
// nothing is saved until Save. It is made anew as the saved look changes.
func (v *view) pictureLookPage() {
	prefs := v.prefs()
	saved := v.read(func() pictureLook {
		b := v.bot()
		return pictureLook{b.Avatar, b.AvatarColor, b.AvatarOutfit}
	})
	ui.DynamicOn(saved, func(was pictureLook) {
		// A picture the owner made or uploaded (or one Orca kept as it came) is one more face
		// after the mascots; it has no color or outfit of its own to change.
		var custom *ui.Bitmap
		customValue := ""
		if _, mascot := ParseMascotAvatar(was.avatar); !mascot && was.avatar != "" {
			customValue = was.avatar
			if pic := Picture(was.avatar); pic != nil {
				custom = pic
			}
		}
		draft := v.read(func() pictureLook {
			if prefs.look == nil {
				return was
			}
			return *prefs.look
		})
		edit := func(change func(*pictureLook)) {
			look := ui.Untrack(draft)
			change(&look)
			prefs.look = &look
		}
		close := func() { prefs.page, prefs.look = "", nil }
		ui.Column().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			v.mascotCarousel(mascotCarouselProps{
				keyPrefix: "picture", draft: draft, custom: custom, customValue: customValue,
				choose:  func(avatar string) { edit(func(l *pictureLook) { l.avatar = avatar }) },
				setLook: func(color, outfit string) { edit(func(l *pictureLook) { l.color, l.outfit = color, outfit }) },
			})
			ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
				uikit.Button("Save picture", v.p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: func() bool { return draft() == was || v.cb.OnLook == nil }}).
					Key("picture-save").OnClick(func() {
					v.change(func() {
						if look := ui.Untrack(draft); look != was && v.cb.OnLook != nil {
							v.cb.OnLook(v.bot(), look.avatar, look.color, look.outfit)
							close()
						}
					})
				})
				v.action("picture-cancel", "Cancel", nil, close)
			})
		})
	})
}
