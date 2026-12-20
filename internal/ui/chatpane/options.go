package chatpane

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
	if m := findModel(o.Models, o.Current.Model); m != nil {
		return m
	}
	if o.Current.Model == "" {
		if m := findModel(o.Models, o.Current.ReportedModel); m != nil {
			return m
		}
		return defaultModel(o.Models)
	}
	return nil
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

// permissionLabel names a permission mode, whichever way the host spells it.
func permissionLabel(mode string) string {
	switch strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(mode)) {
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

func samePermission(a, b string) bool {
	return a != "" && b != "" && permissionLabel(a) == permissionLabel(b)
}

// optionBar is how the composer's bar of choices shows them.
type optionBar struct {
	p       theme.Palette
	enabled bool
	// compact shows each choice as its glyph alone, where the pane is too
	// narrow for their words beside Send.
	compact bool
}

// compactBarWidth is the bar's width under which its choices lose their words.
const compactBarWidth = 440

// renderModeOptions is the start of the composer's bar of choices for the
// next turn: how freely it runs, where the chat has permission modes.
func renderModeOptions(c *ui.Context, s *SessionState, bar optionBar, cb Callbacks) {
	o := s.f.options
	if o == nil || len(o.PermissionModes) == 0 {
		return
	}
	p := bar.p
	label := "Permissions"
	if o.Current.PermissionMode != "" {
		label = permissionLabel(o.Current.PermissionMode)
	}
	const title = "Permissions"
	m := ui.MenuBase(c.Key("mode"), &s.modeMenu)
	props := uikit.ButtonProps{
		Variant:      uikit.BtnGhost,
		Size:         theme.SizeSM,
		Icon:         icons.Shield,
		TrailingIcon: icons.ChevronDown,
		Label:        title + ": " + label,
		Tooltip:      title,
		Active:       s.modeMenu,
		Disabled:     !bar.enabled,
	}
	text := label
	if bar.compact {
		// The glyph alone: the tooltip says what the words did.
		text, props.TrailingIcon, props.Tooltip = "", nil, props.Label
	}
	// A long name gives way before Send leaves the bar.
	uikit.StyleButton(c, m.Trigger, text, p, props).MaxWidth(220).Shrink(1).MinWidth(0)
	m.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 200, p)
		ui.Text(c, title).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
			TextColor(p.TextMuted).SingleLine().Padding(4, 9)
		for _, mode := range o.PermissionModes {
			if permissionRow(c.Key(mode), m, permissionLabel(mode), samePermission(mode, o.Current.PermissionMode), p).Clicked() {
				s.pick("permissionMode", mode, cb)
			}
		}
	})
}

// permissionRow is one mode of the permissions menu, checked when it is in force.
func permissionRow(c *ui.Context, m ui.MenuParts, label string, selected bool, p theme.Palette) ui.Element {
	item := m.RadioItem(selected).Label(label).
		MinHeight(30).PaddingX(9).Radius(theme.RadiusXS).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
	if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		item.Background(p.FillTertiary)
	}
	item.Children(func() {
		ui.Text(c, label).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0)
		if selected {
			ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
		}
	})
	return item
}
