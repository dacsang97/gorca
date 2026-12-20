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
	// LabelPrefix comes before each option in its accessible name, so like
	// controls in a list tell apart.
	LabelPrefix string
}

type segmentedMatch struct {
	selected *int
}

// Segmented renders Orca tabs with a sliding selection.
func Segmented(c *ui.Context, selected *int, options []string, p theme.Palette, props SegmentedProps) ui.Element {
	itemH, fontSz := theme.ControlMD, theme.FontMD
	if props.Size == theme.SizeSM {
		itemH, fontSz = 22, theme.FontSM
	}
	parts := ui.SegmentedBase(c, selected, len(options))
	track := parts.Track.Padding(3).Radius(theme.RadiusLG).
		Background(p.BgSurfaceAlt)
	if props.Block {
		track.FillWidth()
	}

	slide := ui.ElementTransition{
		Duration: 200 * time.Millisecond,
		Ease:     theme.EaseOut,
		Match:    segmentedMatch{selected},
	}

	pillBg := p.BgInput
	if !p.IsDark {
		pillBg = p.BgPanel
	}

	track.Children(func() {
		for i, opt := range options {
			isActive := i == *selected
			seg := parts.Segment(i).
				Height(itemH).PaddingX(theme.Space2).Radius(theme.RadiusMD).
				AlignItems(ui.Center).Justify(ui.Center).
				Label(props.LabelPrefix + opt).Cursor(ui.CursorPointer)
			if props.Block {
				seg.Grow(1).Basis(0)
			}

			fg := p.TextPrimary.Alpha(.6)
			if isActive || seg.Hovered() || seg.FocusVisible() {
				fg = p.TextPrimary
			}
			seg.Children(func() {
				if isActive {
					ind := ui.Box(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).
						Radius(theme.RadiusMD).Background(pillBg).ZIndex(-1).Transition(slide)
					if p.IsDark {
						ind.Border(1, p.InputBorder)
					}
					controlShadow(ind)
				}
				ui.Text(c, opt).FontSize(fontSz).FontWeight(theme.WeightMedium).TextColor(fg).SingleLine()
			})
		}
	})
	return track
}
