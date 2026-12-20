package uikit

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// Toolbar renders a standardized 34px pane/inspector sub-header with a bottom 1px hairline divider
// (never a 4-sided box border inside clipped sheets).
func Toolbar(c *ui.Context, p theme.Palette, children func()) {
	ui.Column(c).FillWidth().Shrink(0).Background(p.BgPanel).Children(func() {
		ui.Row(c).FillWidth().Height(theme.ToolbarH).PaddingX(12).Gap(8).AlignItems(ui.Center).Children(children)
		theme.HDivider(c, p.BorderSubtle)
	})
}

// SectionHeader renders a calm 30px sidebar section header ("Spaces", "Agents") with tabular item count.
func SectionHeader(c *ui.Context, title string, count int, p theme.Palette, trailing func()) {
	countText := ""
	if count > 0 {
		countText = fmt.Sprintf("%d", count)
	}
	SectionHeaderText(c, title, countText, p, trailing)
}

// SectionHeaderText is SectionHeader with a preformatted count, such as
// "4 / 63" while a filter narrows the section; "" hides the count.
func SectionHeaderText(c *ui.Context, title, countText string, p theme.Palette, trailing func()) {
	ui.Row(c).FillWidth().Height(30).PaddingLeft(8).PaddingRight(5).Gap(6).
		AlignItems(ui.Center).Shrink(0).Background(p.BgSidebar).Children(func() {
		ui.Row(c).Gap(5).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, title).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
			if countText != "" {
				ui.Text(c, countText).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).
					FontFeatures("tnum").TextColor(p.TextMuted).Opacity(0.85).SingleLine()
			}
		})
		if trailing != nil {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(trailing)
		}
	})
}

// SectionGroup renders Herdr's clean single-layer settings group:
//   - Heading outside above the card (13px Semibold, TextPrimary)
//   - Single flat BgSurface card (Radius 11, 1px Border, zero horizontal padding so row dividers span edge-to-edge)
//   - Optional caption outside below the card (12px TextMuted)
func SectionGroup(c *ui.Context, title, caption string, p theme.Palette, body func()) {
	SectionGroupWith(c, title, caption, p, nil, body)
}

// SectionGroupWith is SectionGroup with heading drawn after its title, for a
// count badge or an action that belongs to the whole group.
func SectionGroupWith(c *ui.Context, title, caption string, p theme.Palette, heading, body func()) {
	ui.Column(c).FillWidth().Children(func() {
		if title != "" {
			ui.Row(c).FillWidth().Padding(0, 2, 8, 2).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(13).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
				if heading != nil {
					heading()
				}
			})
		}
		ui.Column(c).FillWidth().Radius(11).Background(p.BgSurface).Border(1, p.Border).Clip().Children(body)
		if caption != "" {
			ui.Box(c).FillWidth().Padding(8, 2, 0, 2).Children(func() {
				ui.Text(c, caption).FontSize(12).TextColor(p.TextMuted).Wrap().Pretty()
			})
		}
	})
}

// SettingRow renders Herdr's flat horizontal setting item (min_h 52, px 16, py 12) inside a SectionGroup.
func SettingRow(c *ui.Context, title, detail string, icon *ui.SVG, p theme.Palette, control func()) {
	ui.Row(c).FillWidth().MinHeight(52).Padding(12, 16).Gap(12).AlignItems(ui.Center).Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(15, 15).TextColor(p.TextMuted).Shrink(0)
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, title).FontSize(13.5).TextColor(p.TextPrimary)
			if detail != "" {
				ui.Text(c, detail).FontSize(12).TextColor(p.TextMuted).Wrap().Pretty()
			}
		})
		if control != nil {
			ui.Row(c).Shrink(0).Gap(8).AlignItems(ui.Center).Children(control)
		}
	})
}

// AlertProps configures a semantic inline Alert / Banner.
type AlertProps struct {
	Tone        Tone
	Description string
	Actions     func()
	OnDismiss   func()
	Flush       bool // Zero corner radius + bottom divider for full-bleed top-of-sheet banners
}

// Alert renders a unified semantic banner (replacing 4 incompatible ad-hoc banner styles).
func Alert(c *ui.Context, title string, p theme.Palette, props AlertProps) ui.Element {
	accent, soft, bdr, glyph := alertPalette(p, props.Tone)
	bg := theme.Mix(p.BgPanel, accent, 0.08)
	if props.Flush {
		bg = soft
	}

	root := ui.Column(c).FillWidth().Shrink(0)
	root.Children(func() {
		box := ui.Row(c).FillWidth().PaddingX(12).PaddingY(9).Gap(10).AlignItems(ui.Center).Background(bg)
		if !props.Flush {
			box.Radius(theme.RadiusMD).Border(1, bdr)
		}
		box.Children(func() {
			ui.Icon(c, glyph).Size(15, 15).TextColor(accent).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap().Balance()
				if props.Description != "" {
					ui.Text(c, props.Description).FontSize(theme.FontXS + 0.5).TextColor(p.TextSecondary).Wrap().Pretty()
				}
			})
			if props.Actions != nil {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(props.Actions)
			}
			if props.OnDismiss != nil {
				if Button(c, "Dismiss", p, ButtonProps{Variant: BtnDefault, Size: theme.SizeSM}).Clicked() {
					props.OnDismiss()
				}
			}
		})
		if props.Flush {
			theme.HDivider(c, bdr)
		}
	})
	return root
}

func alertPalette(p theme.Palette, t Tone) (accent, soft, border ui.Color, glyph *ui.SVG) {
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
func EmptyState(c *ui.Context, icon *ui.SVG, title, desc, actionLabel string, p theme.Palette, onAction func()) {
	ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		ui.Column(c).MaxWidth(340).Gap(10).AlignItems(ui.Center).Children(func() {
			if icon != nil {
				ui.Row(c).Size(36, 36).Radius(theme.RadiusMD+2).
					Background(p.FillTertiary).Border(1, p.BorderSubtle).
					AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					if icon == icons.LoaderCircle {
						Spinner(c, 17, p.TextMuted)
					} else {
						ui.Icon(c, icon).Size(17, 17).TextColor(p.TextMuted)
					}
				})
			}
			ui.Text(c, title).FontSize(theme.FontBase + 0.5).FontWeight(theme.WeightSemibold).
				TextColor(p.TextPrimary).TextAlign(ui.Center).Wrap().Balance()
			if desc != "" {
				ui.Text(c, desc).FontSize(theme.FontSM).TextColor(p.TextMuted).
					TextAlign(ui.Center).Wrap().Pretty()
			}
			if actionLabel != "" && onAction != nil {
				ui.Box(c).Height(2)
				if Button(c, actionLabel, p, ButtonProps{Variant: BtnPrimary}).Clicked() {
					onAction()
				}
			}
		})
	})
}

// CollapsibleCard renders an expandable section card (for Chat reasoning & tool call outputs)
// with a rotating vector chevron and optional semantic status tag.
func CollapsibleCard(c *ui.Context, title, badge string, badgeTone Tone, expanded *bool, p theme.Palette, onExpand func(), body func()) {
	ui.Column(c).FillWidth().Radius(theme.RadiusMD).
		Background(p.BgSurface).Border(1, p.BorderSubtle).Clip().Children(func() {
		hdr := ui.ButtonBase(c).FillWidth().MinHeight(32).PaddingX(10).PaddingY(6).
			Label(title).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
		if hdr.Hovered() || hdr.Focused() {
			hdr.Background(p.FillTertiary)
		}
		hdr.Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				chev := icons.ChevronRight
				if *expanded {
					chev = icons.ChevronDown
				}
				ui.Icon(c, chev).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
				ui.Text(c, title).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
					TextColor(p.TextSecondary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				if badge != "" {
					Tag(c, badge, p, TagProps{Tone: badgeTone})
				}
			})
		})
		if hdr.Clicked() {
			*expanded = !*expanded
			if *expanded && onExpand != nil {
				onExpand()
			}
		}
		if *expanded && body != nil {
			theme.HDivider(c, p.BorderSubtle)
			ui.Column(c).FillWidth().Padding(10).Gap(6).Background(p.FillQuaternary).Children(body)
		}
	})
}

// StyleMenuPopup elevates a custom context/dropdown menu panel with Lobe's multi-layer shadow + 1px dark ring.
func StyleMenuPopup(panel ui.Element, width float32, p theme.Palette) {
	if width <= 0 {
		width = 188
	}
	panel.Width(width).Padding(4).Radius(theme.RadiusMD).
		Background(p.BgElevated).Transition(theme.PopupTransition)
	p.Elevate(panel, theme.ElevationOverlay)
}

// MenuRow builds a styled item row inside a ui.MenuParts popup.
func MenuRow(c *ui.Context, m ui.MenuParts, icon *ui.SVG, label, hotkey string, danger, disabled bool, p theme.Palette) ui.Element {
	item := m.Item().Label(label).Disabled(disabled).
		Height(30).PaddingX(9).Radius(theme.RadiusXS).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)

	fg, icCol := p.TextPrimary, p.TextSecondary
	if danger {
		fg, icCol = p.Danger, p.Danger
	}
	if disabled {
		fg, icCol = p.TextDisabled, p.TextDisabled
		item.Opacity(0.5)
	} else if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		if danger {
			item.Background(p.DangerSoft)
		} else {
			item.Background(p.FillTertiary)
		}
	}
	item.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(icCol).Shrink(0)
		}
		ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(fg).SingleLine().Grow(1)
		if hotkey != "" {
			Hotkey(c, hotkey, true, p)
		}
	})
	return item
}
