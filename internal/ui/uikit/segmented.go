package uikit

import (
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// SegmentedProps configures a Segmented sliding pill control.
type SegmentedProps struct {
	Size  theme.Size
	Block bool
}

type segmentedMatch struct {
	selected *int
}

// Segmented renders a Lobe × Herdr segmented control with an animated sliding pill indicator and 0.98 press response.
func Segmented(c *ui.Context, selected *int, options []string, p theme.Palette, props SegmentedProps) ui.Element {
	itemH, padX, fontSz, trackRad, pillRad := float32(24), float32(10), theme.FontSM, theme.RadiusMD, theme.RadiusSM
	switch props.Size {
	case theme.SizeSM:
		itemH, padX, fontSz, trackRad, pillRad = 22, 8, theme.FontXS, theme.RadiusSM, theme.RadiusXS
	case theme.SizeLG:
		itemH, padX, fontSz, trackRad, pillRad = 30, 14, theme.FontBase, theme.RadiusLG, theme.RadiusMD
	}

	parts := ui.SegmentedBase(c, selected, len(options))
	track := parts.Track.Padding(2).Gap(2).Radius(trackRad).
		Background(p.FillTertiary).Border(1, p.BorderSubtle)
	if props.Block {
		track.FillWidth()
	}

	slide := ui.ElementTransition{
		Duration: 200 * time.Millisecond,
		Ease:     theme.EaseOut,
		Match:    segmentedMatch{selected},
	}

	pillBg := p.BgElevated
	if !p.IsDark {
		pillBg = p.BgPanel
	}

	track.Children(func() {
		for i, opt := range options {
			isActive := i == *selected
			seg := parts.Segment(i).
				Height(itemH).PaddingX(padX).Radius(pillRad).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(opt).Cursor(ui.CursorPointer)
			if props.Block {
				seg.Grow(1).Basis(0)
			}

			fg := p.TextSecondary
			weight := theme.WeightMedium
			if isActive {
				fg = p.TextPrimary
				weight = theme.WeightSemibold
			} else if seg.Hovered() || seg.Focused() {
				fg = p.TextPrimary
			}
			if seg.Pressed() {
				seg.Scale(0.98, 0.98)
			}

			seg.Children(func() {
				if isActive {
					ind := ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Radius(pillRad).Background(pillBg).ZIndex(-1).Transition(slide)
					p.Elevate(ind, theme.ElevationTooltip)
				}
				ui.Text(c, opt).FontSize(fontSz).FontWeight(weight).TextColor(fg).SingleLine()
			})
		}
	})
	return track
}
