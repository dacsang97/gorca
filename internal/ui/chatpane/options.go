package chatpane

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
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

func effortLabel(efforts []orcarpc.ChatEffort, value string) string {
	for _, e := range efforts {
		if e.Value == value {
			if e.Label != "" {
				return e.Label
			}
			break
		}
	}
	return value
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
// next turn, each shown only where the chat has it: permissions and fast
// mode, which say how freely the turn runs.
func renderModeOptions(c *ui.Context, s *SessionState, bar optionBar, cb Callbacks) {
	o := s.f.options
	if o == nil {
		return
	}
	p := bar.p

	if len(o.PermissionModes) > 0 {
		label := "Permissions"
		if o.Current.PermissionMode != "" {
			label = permissionLabel(o.Current.PermissionMode)
		}
		optionMenu(c.Key("mode"), &s.modeMenu, icons.Shield, false, label, "Permissions", 200, bar, func(m ui.MenuParts) {
			for _, mode := range o.PermissionModes {
				if optionRow(c.Key(mode), m, permissionLabel(mode), "", samePermission(mode, o.Current.PermissionMode), p).Clicked() {
					s.pick("permissionMode", mode, cb)
				}
			}
		})
	}

	fast := o.FastModeSupport.Supported
	if model := modelInForce(o); model != nil {
		fast = fast && model.SupportsFastMode
	}
	if fast {
		on := o.Current.FastMode
		text := "Fast"
		if bar.compact {
			text = ""
		}
		btn := uikit.Button(c.Key("fast"), text, p, uikit.ButtonProps{
			Variant:  uikit.BtnGhost,
			Size:     theme.SizeSM,
			Icon:     icons.ChatFast,
			Label:    "Fast",
			Active:   on,
			Disabled: !bar.enabled,
			Tooltip:  "Fast mode: quicker replies",
		}).Checked(on)
		if btn.Clicked() {
			value := "true"
			if on {
				value = "false"
			}
			s.pick("fastMode", value, cb)
		}
	}
}

// renderModelOptions is the end of the bar, beside Send: the model and its
// effort, which say what runs the turn.
func renderModelOptions(c *ui.Context, s *SessionState, bar optionBar, cb Callbacks) {
	o := s.f.options
	if o == nil {
		return
	}
	p := bar.p
	model := modelInForce(o)

	if len(o.Models) > 0 {
		ids := make([]string, len(o.Models))
		for i := range o.Models {
			ids[i] = o.Models[i].ID
		}
		order, providers := modelgroup.Arrange(ids)
		label := "Model"
		glyph, colored := icons.Sparkles, false
		switch {
		case model != nil:
			label = model.Label
			if at := slices.Index(order, slices.Index(ids, model.ID)); at >= 0 && providers[at] != "" {
				// Several providers can list a model of this name: the mark says which.
				glyph, colored = icons.ProviderSpec(providers[at])
			}
		case o.Current.Model != "":
			label = o.Current.Model
		case o.Current.ReportedModel != "":
			label = o.Current.ReportedModel
		}
		optionMenu(c.Key("model"), &s.modelMenu, glyph, colored, label, "Model", 260, bar, func(m ui.MenuParts) {
			caption := ""
			if d := defaultModel(o.Models); d != nil {
				caption = d.Label
			}
			if optionRow(c.Key("default"), m, "Default", caption, o.Current.Model == "", p).Clicked() {
				s.pick("model", "", cb)
			}
			for at, i := range order {
				mod := &o.Models[i]
				if group := providers[at]; group != "" && (at == 0 || providers[at-1] != group) {
					ui.Row(c.Key("provider:"+group)).Padding(6, 9, 2, 9).Gap(6).AlignItems(ui.Center).Children(func() {
						icons.RenderProvider(c, group, 12, p.TextMuted)
						ui.Text(c, modelgroup.Label(group)).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
					})
				}
				item := optionRow(c.Key(mod.ID), m, mod.Label, "", o.Current.Model == mod.ID, p)
				if o.Current.Model == mod.ID && !s.modelMenuShown {
					item.ScrollIntoView()
				}
				if item.Clicked() {
					s.pick("model", mod.ID, cb)
				}
			}
		})
		s.modelMenuShown = s.modelMenu
	}

	if model != nil && len(model.Efforts) > 0 {
		picked := o.Current.Effort
		if !hasEffort(model.Efforts, picked) {
			// A pick made for another model does not apply to this one.
			picked = ""
		}
		label := "Effort"
		switch {
		case picked != "":
			label = effortLabel(model.Efforts, picked)
		case hasEffort(model.Efforts, o.Current.ReportedEffort):
			label = effortLabel(model.Efforts, o.Current.ReportedEffort)
		case hasEffort(model.Efforts, model.DefaultEffort):
			label = effortLabel(model.Efforts, model.DefaultEffort)
		}
		optionMenu(c.Key("effort"), &s.effortMenu, icons.ChatEffort, false, label, "Effort", 200, bar, func(m ui.MenuParts) {
			caption := ""
			if hasEffort(model.Efforts, model.DefaultEffort) {
				caption = effortLabel(model.Efforts, model.DefaultEffort)
			}
			if optionRow(c.Key("default"), m, "Default", caption, picked == "", p).Clicked() {
				s.pick("effort", "", cb)
			}
			for _, e := range model.Efforts {
				if optionRow(c.Key(e.Value), m, effortLabel(model.Efforts, e.Value), "", picked == e.Value, p).Clicked() {
					s.pick("effort", e.Value, cb)
				}
			}
		})
	}
}

func hasEffort(efforts []orcarpc.ChatEffort, value string) bool {
	if value == "" {
		return false
	}
	for _, e := range efforts {
		if e.Value == value {
			return true
		}
	}
	return false
}

// optionMenu is one choice of the options bar: a quiet button showing the
// value in force, which opens the menu build fills.
func optionMenu(c *ui.Context, open *bool, glyph *ui.SVG, colored bool, label, title string, width float32, bar optionBar, build func(m ui.MenuParts)) {
	p := bar.p
	m := ui.MenuBase(c, open)
	props := uikit.ButtonProps{
		Variant:      uikit.BtnGhost,
		Size:         theme.SizeSM,
		Icon:         glyph,
		IconColored:  colored,
		TrailingIcon: icons.ChevronDown,
		Label:        title + ": " + label,
		Tooltip:      title,
		Active:       *open,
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
		uikit.StyleMenuPopup(panel, width, p)
		ui.Text(c, title).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).
			TextColor(p.TextMuted).SingleLine().Padding(4, 9)
		// An agent can list a hundred models: the menu scrolls instead of
		// growing past the window.
		ui.Scroll(c).FillWidth().MaxHeight(optionMenuMaxH).Children(func() { build(m) })
	})
}

// optionMenuMaxH fits nine rows, so a cut-off row shows there is more.
const optionMenuMaxH float32 = 280

// optionRow is one value of an option menu, checked when it is in force.
// caption says what a row stands for, as the model "Default" runs.
func optionRow(c *ui.Context, m ui.MenuParts, label, caption string, selected bool, p theme.Palette) ui.Element {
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
		if caption != "" {
			ui.Text(c, caption).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).SingleLine().Shrink(0)
		}
		if selected {
			ui.Icon(c, icons.Check).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
		}
	})
	return item
}
