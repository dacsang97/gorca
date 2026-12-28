package uikit

import (
	"math"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ModelsStatus says how far the host is with listing an agent's models.
type ModelsStatus int

const (
	ModelsReady ModelsStatus = iota
	ModelsLoading
	ModelsSignedOut
	ModelsCLIMissing
	ModelsFailed
)

// ModelsNote says why agent's model list is missing or may be incomplete,
// "" when there is nothing to say. listed says the host listed some models.
func ModelsNote(status ModelsStatus, agent string, listed bool) string {
	switch status {
	case ModelsLoading:
		if !listed {
			return "Loading models…"
		}
	case ModelsSignedOut:
		return "Sign in to " + agent + " to load its models."
	case ModelsCLIMissing:
		return "Install " + agent + " on this machine to load its models."
	case ModelsFailed:
		return "Could not load " + agent + " models."
	case ModelsReady:
		if !listed {
			return agent + " lists no models. It starts on its own default."
		}
	}
	return ""
}

// ModelSearch is the words of a model search, in lower case.
type ModelSearch []string

func NewModelSearch(query string) ModelSearch {
	return strings.Fields(strings.ToLower(query))
}

// Matches reports whether every word is in label or in id.
func (s ModelSearch) Matches(label, id string) bool {
	if len(s) == 0 {
		return true
	}
	label, id = strings.ToLower(label), strings.ToLower(id)
	for _, word := range s {
		if !strings.Contains(label, word) && !strings.Contains(id, word) {
			return false
		}
	}
	return true
}

// ProviderHeading heads the models of one provider in a model list.
func ProviderHeading(provider string, p theme.Palette) {
	ui.Row().Style(style.Padding(6, 9, 2, 9), style.Gap(6), style.Align(style.Center)).Children(func() {
		icons.RenderProvider(provider, 12, p.TextMuted)
		ui.Text(modelgroup.Label(provider)).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true))
	})
}

// ModelRowFlushH is the height of a flush model row.
const ModelRowFlushH float32 = 36

// ModelRowProps configures a row of a model list. Function fields are followed; nil is false.
type ModelRowProps struct {
	Label  string
	Detail func() string
	// Checked marks the choice in force. Highlighted marks the row the arrow
	// keys are on, which Reveal scrolls into view.
	Checked, Highlighted, Reveal func() bool
	// Flush draws the row from edge to edge of its list, ModelRowFlushH
	// tall, with a label that gives way where the list is narrow.
	Flush bool
	// Lead draws a mark before the label.
	Lead func()
}

// ModelRow draws a row of a model list: its label, a faint detail, and a
// check on the choice in force.
func ModelRow(p theme.Palette, props ModelRowProps) ui.Element {
	checked := func() bool { return rx.On(props.Checked) }
	tint := style.Background(p.FillTertiary)
	item := ui.ButtonBase().Label(props.Label).Role(ui.RoleMenuItemRadio).FocusRing(false).Checked(checked).
		Style(style.Gap(8), style.Align(style.Center), style.AlignSelf(style.Stretch), style.Cursor(style.CursorPointer), theme.MenuItemTransition,
			style.Hover(tint), style.Pressed(style.Background(p.FillSecondary)))
	if props.Flush {
		item.Style(style.Height(ModelRowFlushH), style.PaddingX(10))
	} else {
		item.Style(style.Height(theme.ControlMD), style.PaddingX(9), style.Radius(theme.RadiusXS))
	}
	if props.Highlighted != nil {
		item.Style(style.When(props.Highlighted, tint))
		ui.Watch(func() bool { return props.Highlighted() && rx.On(props.Reveal) }, func(reveal, _ bool) {
			if reveal {
				item.ScrollIntoView(ui.ScrollIntoViewOptions{})
			}
		})
	}
	return item.Children(func() {
		if props.Lead != nil {
			props.Lead()
		}
		label := ui.Text(props.Label).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
		detailText := props.Detail
		if detailText == nil {
			detailText = rx.Const("")
		}
		detail := ui.Text(detailText).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.Ellipsis("…"))
		if props.Flush {
			// The detail gives way first.
			label.Style(style.Shrink(1), style.MinWidth(0), style.Ellipsis("…"))
			detail.Style(style.Shrink(4))
		} else {
			label.Style(style.NoShrink(true))
		}
		ui.Show(checked, func() {
			ui.Icon(icons.Check).Style(style.Width(13), style.Height(13), style.TextColor(p.TextSecondary), style.NoShrink(true))
		})
	})
}

const (
	// StopSliderThumb is the width of a StopSlider's thumb. The first and
	// the last stop sit half of it inside the slider's box.
	StopSliderThumb float32 = 14
	stopSliderH     float32 = 22
)

// StopSliderProps configures a StopSlider. Its functions are followed.
type StopSliderProps struct {
	// Label names the slider for assistive technology.
	Label string
	// Stops is how many stops there are, and Name what each is called.
	// Without stops the slider is the bare track of a choice not on offer.
	Stops func() int
	Name  func(stop int) string
	// At is the stop in force, -1 when none is.
	At func() int
	// OnMove runs with the stop the user moved the slider to.
	OnMove func(stop int)
}

// StopSlider draws a slider with a dot at each of its stops.
func StopSlider(p theme.Palette, props StopSliderProps) ui.Element {
	last := func() float64 { return float64(max(props.Stops()-1, 0)) }
	pos := ui.NewSignal(float64(ui.Untrack(props.At)))
	// With no stop in force the place is off the track, so that a press on
	// any stop moves it.
	ui.Watch(props.At, func(at, _ int) { pos.Set(float64(at)) })
	move := func(stop int) {
		stop = max(0, min(stop, ui.Untrack(props.Stops)-1))
		pos.Set(float64(stop))
		if props.OnMove != nil {
			props.OnMove(stop)
		}
	}
	slider := ui.SliderBase(pos, 0, last, ui.SliderOptions{Step: 1}).Label(props.Label).FocusRing(false).
		Style(style.Grow(1), style.MinWidth(0), style.Height(stopSliderH), style.Padding(0, StopSliderThumb/2, 0, StopSliderThumb/2),
			style.Cursor(style.CursorPointer), style.Disabled(style.Cursor(style.CursorDefault))).
		Disabled(func() bool { return props.Stops() == 0 }).
		OnChange(func() { move(int(math.Round(pos.Peek()))) }).
		// A menu around the slider closes on the arrow keys, so the slider takes them here.
		OnKey(func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 {
				return false
			}
			switch ev.Key {
			case ui.KeyLeft:
				move(ui.Untrack(props.At) - 1)
			case ui.KeyRight:
				move(ui.Untrack(props.At) + 1)
			default:
				return false
			}
			return true
		})
	slider.Value(func() string {
		if at := props.At(); at >= 0 && props.Stops() > 0 {
			return props.Name(at)
		}
		return ""
	})
	// Kept as plain values for the paint: the panel may outlive its
	// component as it exits, after the memos props reads are gone.
	var drawnStops, drawnAt int
	ui.Effect(func() {
		slider.Focused()
		drawnStops, drawnAt = props.Stops(), props.At()
		slider.Repaint()
	})
	return slider.Draw(func(painter *ui.Painter, r ui.Rect) {
		stops, at := drawnStops, drawnAt
		x0, span, mid := r.X+StopSliderThumb/2, r.W-StopSliderThumb, r.Y+r.H/2
		painter.Fill(ui.Rect{X: x0, Y: mid - 1.5, W: span, H: 3}, p.FillSecondary, 1.5)
		if stops == 0 {
			return
		}
		place := func(stop int) float32 {
			if stops == 1 {
				return x0
			}
			return x0 + span*float32(stop)/float32(stops-1)
		}
		thumb := x0
		if at >= 0 {
			thumb = place(at)
			painter.Fill(ui.Rect{X: x0, Y: mid - 1.5, W: thumb - x0, H: 3}, p.TextSecondary, 1.5)
		}
		for stop := range stops {
			ink := p.TextMuted
			if x := place(stop); at >= 0 && x <= thumb {
				ink = p.TextSecondary
			}
			painter.Fill(ui.Rect{X: place(stop) - 2, Y: mid - 2, W: 4, H: 4}, ink, 2)
		}
		if at < 0 {
			return
		}
		if slider.Focused() {
			ring := StopSliderThumb + 6
			painter.Border(ui.Rect{X: thumb - ring/2, Y: mid - ring/2, W: ring, H: ring}, p.BorderFocus, 1.5, ring/2)
		}
		painter.Fill(ui.Rect{X: thumb - StopSliderThumb/2, Y: mid - StopSliderThumb/2, W: StopSliderThumb, H: StopSliderThumb}, p.Solid, StopSliderThumb/2)
	})
}
