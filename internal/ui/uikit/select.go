package uikit

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type Option[T comparable] struct {
	Value   T
	Label   string
	Leading func(*ui.Context) // Optional 16 DIP icon
}

type SelectProps struct {
	Label    string
	Size     theme.Size
	Block    bool
	Disabled bool
	Tabular  bool
}

// Select keeps the native listbox, keyboard navigation and focus restoration.
// The trigger may abbreviate the selected option in a narrow form.
func Select[T comparable](c *ui.Context, value *T, text string, options []Option[T], p theme.Palette, props SelectProps) ui.Element {
	sel := ui.SelectBase(c, value)
	b := sel.Trigger
	height, pad, gap, font := theme.ControlLG, theme.Space3, theme.Space2, theme.FontMD
	switch props.Size {
	case theme.SizeSM:
		height, pad, gap, font = theme.ControlSM, theme.Space2, theme.Space1, theme.FontSM
	case theme.SizeForm:
		height = theme.ControlForm
	}
	label := props.Label
	if label == "" {
		label = text
	}
	disabled := props.Disabled || len(options) == 0
	b.Label(label).Value(text).Height(height).PaddingX(pad).Radius(theme.RadiusMD).Disabled(disabled).
		AlignItems(ui.Center).Transition(theme.FieldTransition)
	if props.Block {
		b.FillWidth().MinWidth(0)
	}
	bg := p.BgInput
	if disabled {
		b.Cursor(ui.CursorNotAllowed)
		if sel.Open() {
			sel.SetOpen(false)
		}
	} else {
		b.Cursor(ui.CursorPointer)
		if p.IsDark && b.Hovered() {
			bg = p.InputBorder.Alpha(.5)
		}
	}
	b.Background(bg)
	outline(b, p, p.InputBorder)
	b.Children(func() {
		row := ui.Row(c).Gap(gap).AlignItems(ui.Center)
		if props.Block {
			row.Grow(1).MinWidth(0)
		}
		row.Children(func() {
			for _, opt := range options {
				if opt.Value == *value && opt.Leading != nil {
					opt.Leading(c)
					break
				}
			}
			t := ui.Text(c, text).FontSize(font).FontWeight(theme.WeightRegular).TextColor(p.TextPrimary).SingleLine()
			if props.Block {
				t.Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
			}
			if props.Tabular {
				t.FontFeatures("tnum")
			}
			ui.Icon(c, icons.ChevronDown).Size(16, 16).Shrink(0).TextColor(p.TextMuted.Alpha(.5))
		})
	})
	selectTypeahead(c, sel, options)
	sel.Popup(func(panel ui.Element) {
		bounds := b.Bounds()
		winW, winH := c.Size()
		width := max(128, bounds.W)
		for _, opt := range options {
			w, _ := c.MeasureText(0, ui.Span{Text: opt.Label, Size: theme.FontMD})
			// Row insets, checkmark gutter, panel padding and stroke.
			if opt.Leading != nil {
				w += 24
			}
			width = max(width, w+8+32+10)
		}
		room := max(bounds.Y, winH-bounds.Y-bounds.H)
		panel.Width(min(width, winW-16)).MarginTop(4).Padding(4).Radius(theme.RadiusMD).Border(1, p.FloatingBorder).Background(p.BgElevated)
		if p.IsDark {
			panel.Shadow(0, 20, 44, 0, ui.RGBA(0, 0, 0, .42))
		} else {
			panel.Shadow(0, 16, 36, 0, ui.RGBA(0, 0, 0, .24))
		}
		ui.Scroll(c).FillWidth().Height(min(float32(len(options))*theme.ControlForm, max(theme.ControlForm, room-20))).Children(func() {
			for _, opt := range options {
				item := sel.Item(opt.Value).Label(opt.Label).FillWidth().Height(theme.ControlForm).Shrink(0).PaddingX(8).Radius(theme.RadiusSM).AlignItems(ui.Center).Cursor(ui.CursorDefault)
				fg := p.TextPrimary
				if item.Highlighted() {
					item.Background(p.BgAccent)
					fg = p.SecondaryText
				}
				item.Children(func() {
					if opt.Leading != nil {
						opt.Leading(c)
						ui.Box(c).Width(8).Shrink(0)
					}
					ui.Text(c, opt.Label).FontSize(theme.FontMD).TextColor(fg).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
					ui.Box(c).Width(8).Shrink(0)
					if opt.Value == *value {
						ui.Icon(c, icons.Check).Size(16, 16).TextColor(fg).Shrink(0)
					} else {
						ui.Box(c).Width(16).Shrink(0)
					}
				})
			}
		})
	})
	return b
}

// Handle text between frames, then update the native highlight during build.
func selectTypeahead[T comparable](c *ui.Context, sel ui.SelectParts[T], options []Option[T]) {
	type search struct {
		prefix, pending string
		last            time.Time
	}
	state := ui.Local(sel.Trigger, "select-search", func() search { return search{} })
	if !sel.Open() {
		*state = search{}
		return
	}
	sel.Trigger.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputText || ev.Text == "" {
			return false
		}
		state.pending += strings.ToLower(ev.Text)
		return true
	})
	if state.pending == "" {
		return
	}
	now := c.Now()
	if now.Sub(state.last) > time.Second {
		state.prefix = ""
	}
	state.prefix += state.pending
	state.last, state.pending = now, ""
	for _, opt := range options {
		if strings.HasPrefix(strings.ToLower(opt.Label), state.prefix) {
			sel.Highlight(opt.Value)
			return
		}
	}
	state.prefix = ""
}
