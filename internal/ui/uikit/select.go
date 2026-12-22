package uikit

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Option is one choice of a Select.
type Option[T comparable] struct {
	Value   T
	Label   string
	Leading func() // Optional 16 DIP icon
}

type SelectProps[T comparable] struct {
	Label    string
	Size     theme.Size
	Block    bool
	Disabled func() bool
	Tabular  bool
	// Text is what the trigger shows, which may abbreviate the selected
	// option in a narrow form; nil shows the option's label.
	Text     func() string
	OnChange func(value T) // Runs after the user picks an option
}

var (
	selectHover  = s.LightDark(theme.Light.BgInput, theme.Dark.InputBorder.Alpha(.5))
	selectShadow = s.Shadow(
		s.BoxShadow{Y: 20, Blur: 44, Color: s.LightDark(s.Transparent, s.RGBA(0, 0, 0, .42))},
		s.BoxShadow{Y: 16, Blur: 36, Color: s.LightDark(s.RGBA(0, 0, 0, .24), s.Transparent)})
)

// Select keeps the native listbox, keyboard navigation, type-ahead and focus restoration. It follows
// value and options.
func Select[T comparable](value *ui.Signal[T], options func() []Option[T], p theme.Palette, props SelectProps[T]) ui.Element {
	c := ui.Current()
	sel := ui.SelectBase(value)
	height, pad, gap, font := theme.ControlLG, theme.Space3, theme.Space2, theme.FontMD
	switch props.Size {
	case theme.SizeSM:
		height, pad, gap, font = theme.ControlSM, theme.Space2, theme.Space1, theme.FontSM
	case theme.SizeForm:
		height = theme.ControlForm
	}
	chosen := func() (Option[T], bool) {
		v := value.Get()
		for _, opt := range options() {
			if opt.Value == v {
				return opt, true
			}
		}
		return Option[T]{}, false
	}
	text := props.Text
	if text == nil {
		text = func() string { opt, _ := chosen(); return opt.Label }
	}
	disabled := func() bool { return rx.On(props.Disabled) || len(options()) == 0 }

	b := sel.Trigger.Value(text).Disabled(disabled).Style(s.Height(height), s.PaddingX(pad), s.Radius(theme.RadiusMD), s.Align(s.Center),
		s.Background(p.BgInput), s.Hover(s.Background(selectHover)), outline(p.InputBorder), theme.FieldTransition,
		s.Cursor(s.CursorPointer), s.Disabled(s.Cursor(s.CursorNotAllowed), s.Background(p.BgInput)))
	if props.Label != "" {
		b.Label(props.Label)
	} else {
		b.Label(text)
	}
	if props.Block {
		b.Style(s.Width(s.Fill), s.MinWidth(0))
	}
	if props.OnChange != nil {
		b.OnChange(func() { props.OnChange(value.Peek()) })
	}
	ui.Watch(func() bool { return sel.Open() && disabled() }, func(stale, _ bool) {
		if stale {
			sel.Close()
		}
	})
	b.Children(func() {
		row := ui.Row().Style(s.Gap(gap), s.Align(s.Center))
		if props.Block {
			row.Style(s.Grow(1), s.MinWidth(0))
		}
		row.Children(func() {
			ui.DynamicOn(value.Get, func(T) {
				leading := ui.Untrack(func() func() { opt, _ := chosen(); return opt.Leading })
				if leading != nil {
					leading()
				}
			})
			t := ui.Text(text).Style(s.FontSize(font), s.FontWeight(s.Weight(theme.WeightRegular)), s.TextColor(p.TextPrimary), s.SingleLine(true))
			if props.Block {
				t.Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Ellipsis("…"))
			}
			if props.Tabular {
				t.Style(s.FontFeatures("tnum"))
			}
			ui.Icon(icons.ChevronDown).Style(s.Width(16), s.Height(16), s.NoShrink(true), s.TextColor(p.TextMuted.Alpha(.5)))
		})
	})
	sel.Popup(func(panel ui.Element) {
		opts := ui.Untrack(options)
		bounds, win := b.Bounds(), c.Size().Peek()
		width := max(128, bounds.W)
		for _, opt := range opts {
			w := ui.ShapeText(opt.Label, s.FontSize(theme.FontMD), 0).Width
			// Row insets, checkmark gutter, panel padding and stroke.
			if opt.Leading != nil {
				w += 24
			}
			width = max(width, w+8+32+10)
		}
		room := max(bounds.Y, win.Height-bounds.Y-bounds.H)
		panel.Style(s.Width(min(width, win.Width-16)), s.Padding(4), s.Radius(theme.RadiusMD), s.BorderWidth(1), s.BorderColor(p.FloatingBorder), s.Background(p.BgElevated), selectShadow)
		look := s.Of(s.Width(s.Fill), s.Height(theme.ControlForm), s.NoShrink(true), s.PaddingX(8), s.Radius(theme.RadiusSM), s.Align(s.Center), s.Cursor(s.CursorDefault),
			s.TextColor(p.TextPrimary), s.Focused(s.Background(p.BgAccent), s.TextColor(p.SecondaryText)))
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(min(float32(len(opts))*theme.ControlForm, max(theme.ControlForm, room-20)))).Children(func() {
			for _, opt := range opts {
				sel.Item(opt.Value).Label(opt.Label).Style(look).Children(func() {
					if opt.Leading != nil {
						opt.Leading()
						ui.Box().Style(s.Width(8), s.NoShrink(true))
					}
					ui.Text(opt.Label).Style(s.FontSize(theme.FontMD), s.SingleLine(true), s.Grow(1), s.Shrink(1), s.MinWidth(0), s.Ellipsis("…"))
					ui.Icon(icons.Check).Style(s.Width(16), s.Height(16), s.MarginLeft(8), s.NoShrink(true), s.Invisible(func() bool { return value.Get() != opt.Value }))
				})
			}
		})
	}, ui.Placement{Offset: 4})
	return b
}
