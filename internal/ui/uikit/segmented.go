package uikit

import (
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// SegmentedProps configures a segmented mode switcher.
type SegmentedProps struct {
	Size  theme.Size
	Block bool
	// LabelPrefix comes before each option in its accessible name, so like
	// controls in a list tell apart.
	LabelPrefix string
	OnChange    func(selected int) // Runs after the user picks a segment
}

type segmentedMatch struct{ selected *ui.Signal[int] }

var (
	pillFill   = s.LightDark(theme.Light.BgPanel, theme.Dark.BgInput)
	pillBorder = s.LightDark(s.Transparent, theme.Dark.InputBorder)
)

// Segmented renders tabs with a sliding selection.
func Segmented(selected *ui.Signal[int], options []string, p theme.Palette, props SegmentedProps) ui.Element {
	itemH, fontSz := theme.ControlMD, theme.FontMD
	if props.Size == theme.SizeSM {
		itemH, fontSz = 22, theme.FontSM
	}
	parts := ui.SegmentedBase(selected)
	track := parts.Group.Style(s.Padding(3), s.Radius(theme.RadiusLG), s.Background(p.BgSurfaceAlt))
	item := s.Of(s.Height(itemH), s.PaddingX(theme.Space2), s.Radius(theme.RadiusMD), s.Align(s.Center), s.Justify(s.Center),
		s.Cursor(s.CursorPointer), s.TextColor(p.TextPrimary.Alpha(.6)),
		s.Hover(s.TextColor(p.TextPrimary)), s.FocusVisible(s.TextColor(p.TextPrimary)), s.Checked(s.TextColor(p.TextPrimary)))
	if props.Block {
		track.Style(s.Width(s.Fill))
		item = s.Of(item, s.Grow(1), s.Basis(0))
	}
	if props.OnChange != nil {
		track.OnChange(func() { props.OnChange(selected.Peek()) })
	}
	slide := ui.Animate(&ui.Transition{
		Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: theme.EaseOut},
		Position:  true, Size: true, Match: segmentedMatch{selected},
	})
	return track.Children(func() {
		for i, opt := range options {
			parts.Segment().Label(props.LabelPrefix + opt).Style(item).Children(func() {
				ui.Show(func() bool { return selected.Get() == i }, func() {
					ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0), s.Radius(theme.RadiusMD),
						s.Background(pillFill), s.BorderWidth(1), s.BorderColor(pillBorder), s.ZIndex(-1), controlShadow, slide)
				})
				ui.Text(opt).Style(s.FontSize(fontSz), s.FontWeight(s.Weight(theme.WeightMedium)), s.SingleLine(true))
			})
		}
	})
}
