package bots

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FullAccess is the permission mode that runs a bot's tools without asking.
const FullAccess = "full-access"

// PermissionChoice is one permission mode the owner may pick for a bot.
type PermissionChoice struct {
	ID, Name, Detail string
	// Retired marks the bot's current mode where its agent no longer offers it: shown as it is
	// until the owner picks another.
	Retired bool
}

// PermissionName is a mode's name as Settings and the composer show it.
func PermissionName(mode string) string {
	switch mode {
	case "acceptEdits":
		return "Accept edits"
	case "plan":
		return "Plan"
	case FullAccess:
		return "Full access"
	}
	return "Ask for approval"
}

// agentPermissionModes are the modes orcad lets an owner choose for a bot on agent (its
// botAgentPermissionModes): Oh My Pi and Codex bots have Ask for approval and Full access.
func agentPermissionModes(agent string) []string {
	switch agent {
	case "claude":
		return []string{"default", "acceptEdits", "plan", FullAccess}
	case "codex", "omp":
		return []string{"default", FullAccess}
	}
	return []string{"default"}
}

// PermissionChoices are the modes to offer for a bot on agent whose mode is current; a current mode
// the agent no longer offers comes first, marked, so the bot never looks safer than it runs.
func PermissionChoices(agent, current string) []PermissionChoice {
	if current == "" {
		current = "default"
	}
	var out []PermissionChoice
	offered := agentPermissionModes(agent)
	if !slices.Contains(offered, current) {
		out = append(out, PermissionChoice{ID: current, Name: PermissionName(current), Detail: "Kept from before; " + agentName(agent) + " bots no longer offer it. Choose another mode to change it.", Retired: true})
	}
	for _, id := range offered {
		out = append(out, PermissionChoice{ID: id, Name: PermissionName(id), Detail: permissionDetail(agent, id)})
	}
	return out
}

func permissionDetail(agent, mode string) string {
	switch mode {
	case "acceptEdits":
		return "Allow file edits. Other actions still ask."
	case "plan":
		return "Read and plan without making changes."
	case FullAccess:
		return "Run commands, edit files anywhere and read URLs without asking, in every chat and automation of this bot."
	}
	if agent == "omp" {
		return "Oh My Pi asks before each tool call, including reads and file edits."
	}
	return "Ask before running tools or making changes."
}

func agentName(agent string) string {
	switch agent {
	case "claude":
		return "Claude"
	case "codex":
		return "Codex"
	case "omp":
		return "Oh My Pi"
	}
	return agent
}

// permissionIcon is a mode's glyph, Orca's: a hand to ask, an alert shield for Full access.
func permissionIcon(mode string) *ui.SVG {
	switch mode {
	case "acceptEdits":
		return icons.FilePenLine
	case "plan":
		return icons.PencilRuler
	case FullAccess:
		return icons.ShieldAlert
	}
	return icons.Hand
}

// modeOf is the bot's permission mode, which PermissionChoices offers too.
func modeOf(b Bot) string { return choose(b.PermissionMode == "", "default", b.PermissionMode) }

// RenderPermissionPicker is the composer's permission control of a bot chat: the mode's icon,
// whose tooltip and accessible name say whose permission it is and the mode in force, opening
// Orca's menu of one-line modes (a mode's description shows on hover). A mode asked for
// and not yet saved (State.PermPending) shows apart from the mode in force; onPick gets the chosen
// mode. enabled may be nil, for never. running is the mode the chat's running turn runs in now,
// "" between turns. A running turn takes the bot's new mode at once where its agent can; while it
// has not, the control says the mode applies to the next message, as Orca's does. It may be nil.
func RenderPermissionPicker(s *State, b Bot, enabled func() bool, running func() string, p theme.Palette, onPick func(mode string)) {
	v := newView(s, Callbacks{Palette: p}).about(func() Bot {
		if now := s.byID(b.ID); now != nil {
			return *now
		}
		return b
	})
	pending := v.read(func() string { return s.PermPending[b.ID] })
	// The running turn's mode while the bot's differs from it, else "".
	held := ui.NewMemo(func() string {
		if running == nil {
			return ""
		}
		if mode := running(); mode != "" && mode != modeOf(v.bot()) {
			return mode
		}
		return ""
	})
	label := func() string {
		text := "Permissions for " + v.bot().Name + ": " + PermissionName(v.bot().PermissionMode)
		if mode := held.Get(); mode != "" {
			text += " applies to your next message; currently using " + PermissionName(mode)
			if v.bot().Agent == "codex" {
				text += ". Codex can't change permissions while a turn runs"
			}
		}
		if mode := pending(); mode != "" {
			text += " (changing to " + PermissionName(mode) + ")"
		}
		return text
	}
	open := ui.NewSignal(false)
	m := ui.MenuBase(open)
	v.styleGhost(m.Trigger, ghost{
		icon:     func() *ui.SVG { return permissionIcon(v.bot().PermissionMode) },
		active:   func() bool { return open.Get() || pending() != "" },
		disabled: func() bool { return !rx.On(enabled) || pending() != "" },
	}).Label(label).Tooltip(label).Key("bot-perm-" + b.ID).Style(style.NoShrink(true))
	ui.Show(func() bool { return held.Get() != "" }, func() {
		ui.Text(func() string { return PermissionName(v.bot().PermissionMode) + " applies to your next message" }).
			// A turn that still runs unasked is the one to notice.
			Style(style.FontSize(theme.FontSM), style.SingleLine(true), style.AlignSelf(style.Center), style.TextColor(func() style.Color {
				if held.Get() == FullAccess {
					return p.Warning
				}
				return p.TextSecondary
			}))
	})
	m.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 288, p)
		chosen := rx.Mirror(func() string { return modeOf(v.bot()) })
		choices := rx.DeriveDeep(func() []PermissionChoice { return PermissionChoices(v.bot().Agent, v.bot().PermissionMode) })
		ui.For(choices, func(ch PermissionChoice) string { return ch.ID }, func(ch PermissionChoice) {
			permissionMenuRow(m, ch, chosen, p).OnClick(func() {
				if ch.ID != modeOf(v.bot()) {
					v.change(func() { onPick(ch.ID) })
				}
			})
		})
	})
}

func permissionMenuRow(m *ui.MenuParts, ch PermissionChoice, chosen *ui.Signal[string], p theme.Palette) ui.Element {
	lit := style.Background(p.FillTertiary)
	ink, iconInk := p.TextPrimary, p.TextSecondary
	if ch.ID == FullAccess {
		ink, iconInk = p.Warning, p.Warning
	}
	return m.RadioItem(chosen, ch.ID).Label(ch.Name).Tooltip(ch.Detail).
		Style(style.MinHeight(26), style.Padding(5, 10), style.Radius(theme.RadiusSM), style.Gap(8), style.Align(style.Center), style.AlignSelf(style.Stretch),
			theme.MenuItemTransition, style.Hover(lit), style.Focused(lit), style.Pressed(style.Background(p.FillSecondary))).
		Children(func() {
			// The dot's room stays when empty, so every row's icon and name line up.
			ui.Row().Style(style.Width(14), style.NoShrink(true), style.Justify(style.Center)).Children(func() {
				ui.Show(func() bool { return chosen.Get() == ch.ID }, func() {
					ui.Box().Style(square(8), style.Radius(theme.RadiusPill), style.Background(p.TextPrimary))
				})
			})
			ui.Row().Style(style.Gap(6), grow, style.Align(style.Center)).Children(func() {
				ui.Icon(permissionIcon(ch.ID)).Style(square(14), style.TextColor(iconInk))
				ui.Text(ch.Name).Style(style.FontSize(theme.FontBase), style.TextColor(ink), style.SingleLine(true))
			})
		})
}
