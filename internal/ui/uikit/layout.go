package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Toolbar renders a standardized 34px pane/inspector sub-header with a bottom 1px hairline divider
// (never a 4-sided box border inside clipped sheets).
func Toolbar(p theme.Palette, children func()) {
	ui.Column().Style(s.Width(s.Fill), s.NoShrink(true), s.Background(p.BgPanel)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(theme.ToolbarH), s.Padding(0, 12, 0, 12), s.Gap(8), s.Align(s.Center)).Children(children)
		theme.HDivider(p.BorderSubtle)
	})
}

// SectionHeader renders a calm 30px sidebar section header ("Spaces", "Agents"). countText, which may
// be nil, follows the title, such as "4" or "4 / 63" while a filter narrows the section; "" hides it.
func SectionHeader(title string, countText func() string, p theme.Palette, trailing func()) {
	ui.Row().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 5, 0, 8), s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar)).Children(func() {
		ui.Row().Style(s.Gap(5), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() { sectionTitle(title, countText, p) })
		if trailing != nil {
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(trailing)
		}
	})
}

func sectionTitle(title string, countText func() string, p theme.Palette) {
	ui.Text(title).Style(s.FontSize(theme.FontXS+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextMuted), s.SingleLine(true))
	if countText != nil {
		ui.Show(func() bool { return countText() != "" }, func() {
			ui.Text(countText).Style(s.FontSize(theme.FontXS), s.FontWeight(s.Weight(theme.WeightMedium)), s.FontFeatures("tnum"), s.TextColor(p.TextMuted), s.Opacity(0.85), s.SingleLine(true))
		})
	}
}

// SectionFold makes a section header's title a button that folds the whole section.
type SectionFold struct {
	Collapsed func() bool
	// Label is the spoken action and the tooltip, e.g. "Collapse Projects".
	Label    func() string
	OnToggle func()
}

// SectionHeaderFold is SectionHeader whose title folds its section. The arrow shows while the section
// is folded or the header is hovered. accessory draws right after the title, outside the fold button.
func SectionHeaderFold(title string, countText func() string, p theme.Palette, fold SectionFold, accessory, trailing func()) {
	ui.Row().Group().Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 5, 0, 4), s.Gap(6), s.Align(s.Center), s.NoShrink(true), s.Background(p.BgSidebar)).Children(func() {
		ui.Row().Style(s.Gap(2), s.Align(s.Center), s.Grow(1), s.MinWidth(0)).Children(func() {
			ui.ButtonBase().Label(fold.Label).Tooltip(fold.Label).OnClick(fold.OnToggle).
				Style(s.Height(22), s.Padding(0, 4), s.Radius(theme.RadiusSM), s.MinWidth(0), s.Cursor(s.CursorPointer), s.Hover(s.Background(p.FillTertiary))).
				Children(func() {
					ui.Row().Style(s.Gap(5), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						sectionTitle(title, countText, p)
						ui.Icon(func() *ui.SVG {
							if fold.Collapsed() {
								return icons.ChevronRight
							}
							return icons.ChevronDown
						}).Style(s.Width(12), s.Height(12), s.NoShrink(true), s.TextColor(p.TextMuted), s.Opacity(func() float32 {
							if fold.Collapsed() {
								return 1
							}
							return 0
						}), s.GroupHover(s.Opacity(1)))
					})
				})
			if accessory != nil {
				accessory()
			}
		})
		if trailing != nil {
			ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(trailing)
		}
	})
}

// SectionGroup groups settings under a shared heading and caption.
func SectionGroup(title, caption string, p theme.Palette, body func()) {
	SectionGroupWith(title, caption, p, nil, body)
}

// SectionGroupWith is SectionGroup with heading drawn after its title, for a
// count badge or an action that belongs to the whole group.
func SectionGroupWith(title, caption string, p theme.Palette, heading, body func()) {
	ui.Column().Style(s.Width(s.Fill)).Children(func() {
		if title != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(0, 2, 8, 2), s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(title).Style(s.FontSize(theme.FontSettingsHeading), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
				if heading != nil {
					heading()
				}
			})
		}
		ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusLG), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip)).Children(body)
		if caption != "" {
			ui.Box().Style(s.Width(s.Fill), s.Padding(8, 2, 0, 2)).Children(func() {
				ui.Text(caption).Style(s.FontSize(theme.FontSettingsDetail), s.TextColor(p.TextMuted), s.Pretty(true))
			})
		}
	})
}

// SettingRow renders a flat horizontal setting item (min_h 52, px 16, py 12) inside a SectionGroup.
func SettingRow[S ui.StringValue](title string, detail S, icon *ui.SVG, p theme.Palette, control func()) {
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(52), s.Padding(12, 16), s.Gap(12), s.Align(s.Center)).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(15), s.Height(15), s.TextColor(p.TextMuted), s.NoShrink(true))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Text(title).Style(s.FontSize(theme.FontMD), s.TextColor(p.TextPrimary))
			if !emptyText(detail) {
				ui.Text(detail).Style(s.FontSize(theme.FontSettingsDetail), s.TextColor(p.TextMuted), s.Pretty(true))
			}
		})
		if control != nil {
			ui.Row().Style(s.NoShrink(true), s.Gap(8), s.Align(s.Center)).Children(control)
		}
	})
}

// AlertProps configures a semantic inline Alert / Banner.
type AlertProps struct {
	Tone        Tone
	Description func() string
	Actions     func()
	OnDismiss   func()
	Flush       bool // Zero corner radius + bottom divider for full-bleed top-of-sheet banners
}

// Alert renders a unified semantic banner (replacing 4 incompatible ad-hoc banner styles).
func Alert[S ui.StringValue](title S, p theme.Palette, props AlertProps) ui.Element {
	accent, soft, bdr, glyph := alertPalette(p, props.Tone)
	bg := soft.Over(p.BgPanel)
	if props.Flush {
		bg = soft
	}

	root := ui.Column().Style(s.Width(s.Fill), s.NoShrink(true))
	root.Children(func() {
		box := ui.Row().Style(s.Width(s.Fill), s.Padding(9, 12, 9, 12), s.Gap(10), s.Align(s.Center), s.Background(bg))
		if !props.Flush {
			box.Style(s.Radius(theme.RadiusMD), s.BorderWidth(1), s.BorderColor(bdr))
		}
		box.Children(func() {
			ui.Icon(glyph).Style(s.Width(15), s.Height(15), s.TextColor(accent), s.NoShrink(true))
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(title).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.Balance(true))
				if props.Description != nil {
					ui.Show(func() bool { return props.Description() != "" }, func() {
						ui.Text(props.Description).Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.TextSecondary), s.Pretty(true))
					})
				}
			})
			if props.Actions != nil {
				ui.Row().Style(s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(props.Actions)
			}
			if props.OnDismiss != nil {
				Button("Dismiss", p, ButtonProps{Variant: BtnDefault, Size: theme.SizeSM}).OnClick(props.OnDismiss)
			}
		})
		if props.Flush {
			theme.HDivider(bdr)
		}
	})
	return root
}

func alertPalette(p theme.Palette, t Tone) (accent, soft, border s.Color, glyph *ui.SVG) {
	switch t {
	case ToneSuccess:
		return p.Success, p.SuccessSoft, p.SuccessBorder, icons.CircleCheck
	case ToneWarning:
		return p.Warning, p.WarningSoft, p.WarningBorder, icons.TriangleAlert
	case ToneDanger:
		return p.Danger, p.DangerSoft, p.DangerBorder, icons.CircleX
	default:
		return p.Info, p.InfoSoft, p.InfoBorder, icons.Info
	}
}

// EmptyState renders a calm, deliberate empty/zero state with optional icon tile and primary CTA.
func EmptyState[T, D ui.StringValue](icon *ui.SVG, title T, desc D, actionLabel string, p theme.Palette, onAction func()) {
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Column().Style(s.MaxWidth(340), s.Gap(10), s.Align(s.Center)).Children(func() {
			if icon != nil {
				ui.Row().Style(s.Width(36), s.Height(36), s.Radius(theme.RadiusMD+2), s.Background(p.FillTertiary), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					if icon == icons.LoaderCircle {
						Spinner(17, p.TextMuted)
					} else {
						ui.Icon(icon).Style(s.Width(17), s.Height(17), s.TextColor(p.TextMuted))
					}
				})
			}
			ui.Text(title).Style(s.FontSize(theme.FontBase+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.TextAlign(s.Center), s.Balance(true))
			if !emptyText(desc) {
				ui.Text(desc).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted), s.TextAlign(s.Center), s.Pretty(true))
			}
			if actionLabel != "" && onAction != nil {
				ui.Box().Style(s.Height(2))
				Button(actionLabel, p, ButtonProps{Variant: BtnPrimary}).OnClick(onAction)
			}
		})
	})
}

// CardBadge is the status tag of a CollapsibleCard; an empty Label shows none.
type CardBadge struct {
	Label string
	Tone  Tone
}

// CollapsibleCard renders an expandable section card (for Chat reasoning & tool call outputs) with a
// chevron and an optional semantic status tag, which it follows. body is made each time the card opens.
func CollapsibleCard[S ui.StringValue](title S, badge func() CardBadge, expanded *ui.Signal[bool], p theme.Palette, onExpand func(), body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Overflow(s.Clip)).Children(func() {
		tint := s.Background(p.FillTertiary)
		ui.ButtonBase().Label(title).Expanded(expanded).
			Style(s.Width(s.Fill), s.MinHeight(32), s.Padding(6, 10, 6, 10), s.Cursor(s.CursorPointer), theme.ButtonTransition, s.Hover(tint), s.Focused(tint)).
			OnClick(func() {
				expanded.Set(!expanded.Peek())
				if expanded.Peek() && onExpand != nil {
					onExpand()
				}
			}).
			Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
					Chevron(expanded.Get, 13, p.TextMuted)
					ui.Text(title).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
					if badge != nil {
						ui.DynamicOn(badge, func(b CardBadge) {
							if b.Label != "" {
								Tag(b.Label, p, TagProps{Tone: b.Tone})
							}
						})
					}
				})
			})
		if body != nil {
			ui.Show(expanded, func() {
				theme.HDivider(p.BorderSubtle)
				ui.Column().Style(s.Width(s.Fill), s.Padding(10), s.Gap(6), s.Background(p.FillQuaternary)).Children(body)
			})
		}
	})
}

// Chevron points down while open and right while not.
func Chevron(open func() bool, size float32, col s.Color) ui.Element {
	return ui.Icon(func() *ui.SVG {
		if open() {
			return icons.ChevronDown
		}
		return icons.ChevronRight
	}).Style(s.Width(size), s.Height(size), s.TextColor(col), s.NoShrink(true))
}

// StyleMenuPopup elevates a custom context or dropdown menu panel.
func StyleMenuPopup(panel ui.Element, width float32, p theme.Palette) {
	if width <= 0 {
		width = 188
	}
	panel.Style(s.Width(width), s.Padding(6), s.Radius(theme.RadiusMenu), s.Background(p.BgElevated), theme.PopupTransition, p.Elevate(theme.ElevationMenu))
}

var (
	menuDangerInk   = s.LightDark(theme.Light.Danger.Mix(s.Hex("#000000"), .22), theme.Dark.Danger)
	menuDangerHover = s.LightDark(theme.Light.DangerSoft, theme.Dark.Danger.Alpha(.2))
)

// MenuRow builds a styled item row inside a menu's popup. disabled may be nil.
func MenuRow[S ui.StringValue](m *ui.MenuParts, icon *ui.SVG, label S, hotkey string, danger bool, disabled func() bool, p theme.Palette) ui.Element {
	return StyleMenuRow(m.Item(), icon, label, hotkey, danger, disabled, p)
}

// StyleMenuRow gives MenuRow's look to an item made another way, as a CheckItem.
func StyleMenuRow[S ui.StringValue](item ui.Element, icon *ui.SVG, label S, hotkey string, danger bool, disabled func() bool, p theme.Palette) ui.Element {
	fg, icCol, hover := p.TextPrimary, p.TextMuted, p.BgMenuHover
	if danger {
		fg, icCol, hover = menuDangerInk, menuDangerInk, menuDangerHover
	}
	tint := s.Background(hover)
	item.Label(label).DimDisabled(false).Style(s.Height(26), s.PaddingX(10), s.Radius(theme.RadiusMD), s.Gap(8),
		s.Align(s.Center), s.AlignSelf(s.Stretch), theme.MenuItemTransition,
		s.Hover(tint), s.Focused(tint), s.Disabled(s.Opacity(.4), s.Background(s.Transparent)))
	if disabled != nil {
		item.Disabled(disabled)
	}
	return item.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(15), s.Height(15), s.TextColor(icCol), s.NoShrink(true))
		}
		ui.Text(label).Style(s.FontSize(theme.FontBase), s.TextColor(fg), s.SingleLine(true), s.Grow(1))
		if hotkey != "" {
			Hotkey(hotkey, true, p)
		}
	})
}
