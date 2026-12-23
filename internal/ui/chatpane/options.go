package chatpane

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func findModel(models []orcarpc.ChatModel, id string) *orcarpc.ChatModel {
	if id == "" {
		return nil
	}
	for i := range models {
		if models[i].ID == id {
			return &models[i]
		}
	}
	return nil
}

func defaultModel(models []orcarpc.ChatModel) *orcarpc.ChatModel {
	for i := range models {
		if models[i].IsDefault {
			return &models[i]
		}
	}
	return nil
}

// modelName is how a model reads in a list: by its label, else by its id.
func modelName(m *orcarpc.ChatModel) string {
	if m.Label != "" {
		return m.Label
	}
	return m.ID
}

// modelInForce is the model the next turn runs on: the pick, else the one
// the live conversation reports, else the agent's default. Nil when the
// host does not list it.
func modelInForce(o *orcarpc.ChatSessionOptions) *orcarpc.ChatModel {
	if o.Current.Model != "" {
		return findModel(o.Models, o.Current.Model)
	}
	if m := findModel(o.Models, o.Current.ReportedModel); m != nil {
		return m
	}
	return defaultModel(o.Models)
}

func effortName(e orcarpc.ChatEffort) string {
	if e.Label != "" {
		return e.Label
	}
	return e.Value
}

// effortIndex is the place of the level value among efforts, or -1.
func effortIndex(efforts []orcarpc.ChatEffort, value string) int {
	if value == "" {
		return -1
	}
	for i, e := range efforts {
		if e.Value == value {
			return i
		}
	}
	return -1
}

// firstEffort is the first of values that efforts has, "" when it has none
// of them: a level picked for another model does not apply to this one.
func firstEffort(efforts []orcarpc.ChatEffort, values ...string) string {
	for _, value := range values {
		if effortIndex(efforts, value) >= 0 {
			return value
		}
	}
	return ""
}

// effortInForce is the level the next turn runs model at: the pick, else
// what the live conversation reports, else the model's default.
func effortInForce(o *orcarpc.ChatSessionOptions, model *orcarpc.ChatModel) string {
	return firstEffort(model.Efforts, o.Current.Effort, o.Current.ReportedEffort, model.DefaultEffort)
}

// offersFast reports whether the chat can run model, the one in force, in
// fast mode.
func offersFast(o *orcarpc.ChatSessionOptions, model *orcarpc.ChatModel) bool {
	return o.FastModeSupport.Supported && (model == nil || model.SupportsFastMode)
}

var permissionSeparators = strings.NewReplacer("-", "", "_", "")

// permissionLabel names a permission mode, whichever way the host spells it.
func permissionLabel(mode string) string {
	switch strings.ToLower(permissionSeparators.Replace(mode)) {
	case "ask", "default":
		return "Ask every time"
	case "acceptedits":
		return "Accept edits"
	case "auto":
		return "Auto"
	case "fullaccess":
		return "Full access"
	}
	return mode
}

// compactBarWidth is the bar's width under which its choices lose their words.
const compactBarWidth = 440

// choiceGlyph is the mark that leads a choice of the composer's bar.
// colored draws it with its own colors, as a brand mark needs.
type choiceGlyph struct {
	svg     *ui.SVG
	colored bool
}

// choice is a button of the composer's bar of choices. Its functions are
// followed.
type choice struct {
	glyph func() choiceGlyph
	// text and detail are the words beside the glyph, which a compact bar
	// leaves out.
	text, detail   func() string
	label, tooltip func() string
	// opens marks a choice that opens a popup with a chevron.
	opens            bool
	active, disabled func() bool
}

// barChoice gives b the look of a choice of the composer's bar. Where the
// pane is too narrow for the words beside Send, the glyph shows alone. b
// stays the same element, for a popup to stay anchored to it.
func (v *view) barChoice(b ui.Element, props choice) ui.Element {
	mark := style.Of(style.Width(12), style.Height(12), style.NoShrink(true))
	words := func(of func() string) func() string {
		return func() string {
			if of == nil || v.compactBar.Get() {
				return ""
			}
			return of()
		}
	}
	b.Children(func() {
		if props.glyph == nil {
			return
		}
		ui.DynamicOn(props.glyph, func(g choiceGlyph) {
			if g.colored {
				ui.Image(g.svg).Style(mark)
			} else {
				ui.Icon(g.svg).Style(mark)
			}
		})
	})
	uikit.StyleButton(b, words(props.text), v.p, uikit.ButtonProps{
		Variant: uikit.BtnGhost, Size: theme.SizeSM, Detail: words(props.detail), Active: props.active, Disabled: props.disabled,
	})
	if props.opens {
		b.Children(func() {
			ui.Show(rx.Not(v.compactBar.Get), func() { ui.Icon(icons.ChevronDown).Style(mark) })
		})
	}
	return b.Style(style.PaddingX(6), style.Gap(theme.Space1), style.When(v.compactBar, style.Gap(0))).
		Label(props.label).Tooltip(props.tooltip)
}

// noMode is a permission mode no host has: none is in force.
const noMode = "\x00"

// renderModeOptions is the start of the composer's bar of choices for the
// next turn: how freely it runs, where the chat has permission modes.
func (v *view) renderModeOptions() {
	s, p := v.s, v.p
	modes := ui.NewMemoFunc(func() []string {
		s.shown.Track()
		if s.f.options == nil {
			return nil
		}
		return s.f.options.PermissionModes
	}, slices.Equal)
	// inForce is the name of the mode the next turn runs in.
	inForce := follow(s, func() string {
		if o := s.f.options; o != nil && o.Current.PermissionMode != "" {
			return permissionLabel(o.Current.PermissionMode)
		}
		return noMode
	})
	const title = "Permissions"
	name := func() string {
		if at := inForce.Get(); at != noMode {
			return at
		}
		return title
	}
	ui.Show(func() bool { return len(modes.Get()) > 0 }, func() {
		m := ui.MenuBase(s.modeMenu)
		// A long name gives way before Send leaves the bar.
		v.barChoice(m.Trigger, choice{
			glyph: func() choiceGlyph { return choiceGlyph{svg: icons.Shield} },
			text:  name,
			label: func() string { return title + ": " + name() },
			tooltip: func() string {
				if v.compactBar.Get() {
					// The glyph alone: the tooltip says what the words did.
					return title + ": " + name()
				}
				return title
			},
			opens:    true,
			active:   s.modeMenu.Get,
			disabled: rx.Not(v.canSend.Get),
		}).Style(style.MaxWidth(220), style.Shrink(1), style.MinWidth(0))
		m.Popup(func(panel ui.Element) {
			uikit.StyleMenuPopup(panel, 200, p)
			ui.Text(title).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextMuted), style.SingleLine(true), style.Padding(4, 9))
			chosen := rx.Mirror(inForce.Get)
			ui.For(modes, func(mode string) string { return mode }, func(mode string) {
				permissionRow(m, chosen, permissionLabel(mode), p).OnClick(func() { s.pick("permissionMode", mode, v.cb) })
			})
		})
	})
}

// permissionRow is one mode of the permissions menu, checked when it is in force.
func permissionRow(m *ui.MenuParts, chosen *ui.Signal[string], label string, p theme.Palette) ui.Element {
	lit := style.Background(p.FillTertiary)
	return m.RadioItem(chosen, label).Label(label).
		Style(style.MinHeight(30), style.PaddingX(9), style.Radius(theme.RadiusXS), style.Gap(8), style.Align(style.Center), style.AlignSelf(style.Stretch),
			style.Hover(lit), style.Focused(lit), style.Pressed(style.Background(p.FillSecondary)), theme.MenuItemTransition).
		Children(func() {
			ui.Text(label).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
			ui.Show(func() bool { return chosen.Get() == label }, func() {
				ui.Icon(icons.Check).Style(style.Width(12), style.Height(12), style.TextColor(p.TextSecondary), style.NoShrink(true))
			})
		})
}
