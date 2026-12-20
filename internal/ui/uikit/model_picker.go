package uikit

import (
	"math"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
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
func ProviderHeading(c *ui.Context, provider string, p theme.Palette) {
	ui.Row(c).Padding(6, 9, 2, 9).Gap(6).AlignItems(ui.Center).Children(func() {
		icons.RenderProvider(c, provider, 12, p.TextMuted)
		ui.Text(c, modelgroup.Label(provider)).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
	})
}

// ModelRowFlushH is the height of a flush model row.
const ModelRowFlushH float32 = 36

// ModelRowProps configures a row of a model list.
type ModelRowProps struct {
	Label, Detail string
	// Checked marks the choice in force. Highlighted marks the row the arrow
	// keys are on, which Reveal scrolls into view.
	Checked, Highlighted, Reveal bool
	// Flush draws the row from edge to edge of its list, ModelRowFlushH
	// tall, with a label that gives way where the list is narrow.
	Flush bool
	// Lead draws a mark before the label.
	Lead func()
}

// ModelRow draws a row of a model list: its label, a faint detail, and a
// check on the choice in force.
func ModelRow(c *ui.Context, p theme.Palette, props ModelRowProps) ui.Element {
	item := ui.ButtonBase(c).Label(props.Label).Role(ui.RoleMenuItemRadio).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).FocusRing(false).
		Cursor(ui.CursorPointer).Transition(theme.MenuItemTransition).Checked(props.Checked)
	if props.Flush {
		item.Height(ModelRowFlushH).PaddingX(10)
	} else {
		item.Height(theme.ControlMD).PaddingX(9).Radius(theme.RadiusXS)
	}
	switch {
	case item.Pressed():
		item.Background(p.FillSecondary)
	case item.Hovered() || props.Highlighted:
		item.Background(p.FillTertiary)
	}
	if props.Highlighted && props.Reveal {
		item.ScrollIntoView()
	}
	item.Children(func() {
		if props.Lead != nil {
			props.Lead()
		}
		label := ui.Text(c, props.Label).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).SingleLine()
		detail := ui.Text(c, props.Detail).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).
			SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
		if props.Flush {
			// The detail gives way first.
			label.Shrink(1).MinWidth(0).Ellipsis("…")
			detail.Shrink(4)
		} else {
			label.Shrink(0)
		}
		if props.Checked {
			ui.Icon(c, icons.Check).Size(13, 13).TextColor(p.TextSecondary).Shrink(0)
		}
	})
	return item
}

const (
	// StopSliderThumb is the width of a StopSlider's thumb. The first and
	// the last stop sit half of it inside the slider's box.
	StopSliderThumb float32 = 14
	stopSliderH     float32 = 22
)

// StopSliderProps configures a StopSlider.
type StopSliderProps struct {
	// Label names the slider for assistive technology.
	Label string
	// Stops is how many stops there are, and Name what each is called.
	// Without stops the slider is the bare track of a choice not on offer.
	Stops int
	Name  func(stop int) string
	// At is the stop in force, -1 when none is.
	At int
}

// StopSlider draws a slider with a dot at each of its stops. pos keeps its
// place between frames. It returns the stop the user moved it to, -1 when
// they did not move it.
func StopSlider(c *ui.Context, pos *float64, p theme.Palette, props StopSliderProps) (slider ui.Element, moved int) {
	last := props.Stops - 1
	slider = ui.SliderBase(c, pos, 0, float64(max(last, 0))).Step(1).Label(props.Label).FocusRing(false).
		Grow(1).MinWidth(0).Height(stopSliderH).PaddingX(StopSliderThumb / 2)
	track := func(painter *ui.Painter, r ui.Rect) (x0, span, mid float32) {
		x0, span, mid = r.X+StopSliderThumb/2, r.W-StopSliderThumb, r.Y+r.H/2
		painter.Fill(ui.Rect{X: x0, Y: mid - 1.5, W: span, H: 3}, p.FillSecondary, 1.5)
		return x0, span, mid
	}
	if props.Stops == 0 {
		slider.Disabled(true).Draw(func(painter *ui.Painter, r ui.Rect) { track(painter, r) })
		return slider, -1
	}
	slider.Cursor(ui.CursorPointer)
	at, moved := props.At, -1
	set := func(stop int) {
		at = max(0, min(stop, last))
		moved = at
	}
	if slider.Changed() {
		set(int(math.Round(*pos)))
	}
	// A menu around the slider closes on the arrow keys, so the slider takes them here.
	if slider.Shortcut(0, ui.KeyLeft) {
		set(at - 1)
	}
	if slider.Shortcut(0, ui.KeyRight) {
		set(at + 1)
	}
	// With no stop in force the place is off the track, so that a press on
	// any stop moves it.
	*pos = float64(at)
	if at >= 0 {
		slider.Value(props.Name(at))
	}
	focused := slider.Focused()
	slider.Draw(func(painter *ui.Painter, r ui.Rect) {
		x0, span, mid := track(painter, r)
		place := func(stop int) float32 {
			if last == 0 {
				return x0
			}
			return x0 + span*float32(stop)/float32(last)
		}
		thumb := x0
		if at >= 0 {
			thumb = place(at)
			painter.Fill(ui.Rect{X: x0, Y: mid - 1.5, W: thumb - x0, H: 3}, p.TextSecondary, 1.5)
		}
		for stop := range props.Stops {
			ink := p.TextMuted
			if x := place(stop); at >= 0 && x <= thumb {
				ink = p.TextSecondary
			}
			painter.Fill(ui.Rect{X: place(stop) - 2, Y: mid - 2, W: 4, H: 4}, ink, 2)
		}
		if at < 0 {
			return
		}
		if focused {
			ring := StopSliderThumb + 6
			painter.Stroke(ui.Rect{X: thumb - ring/2, Y: mid - ring/2, W: ring, H: ring}, p.BorderFocus, ring/2, 1.5)
		}
		painter.Fill(ui.Rect{X: thumb - StopSliderThumb/2, Y: mid - StopSliderThumb/2, W: StopSliderThumb, H: StopSliderThumb}, p.Solid, StopSliderThumb/2)
	})
	return slider, moved
}
