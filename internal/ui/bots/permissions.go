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

// FullAccess is the permission mode that runs a bot's tools without asking. orcad asks the owner
// on the bot's computer before it saves it.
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
		return "Run commands, edit files anywhere and read URLs without asking, in every chat and automation of this bot. You confirm it on this computer."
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

// permissionIcon is the composer glyph of a mode: an alert shield for Full access.
func permissionIcon(mode string) *ui.SVG {
	if mode == FullAccess {
		return icons.ShieldAlert
	}
	return icons.Shield
}

// modeOf is the bot's permission mode, which PermissionChoices offers too.
func modeOf(b Bot) string { return choose(b.PermissionMode == "", "default", b.PermissionMode) }

// RenderPermissionPicker is the composer's permission control of a bot chat: a shield icon whose
// tooltip and accessible name say the mode in force, opening a menu of the modes. A mode asked for
// and not yet saved (State.PermPending) shows apart from the mode in force; onPick gets the chosen
// mode. enabled may be nil, for never.
func RenderPermissionPicker(s *State, b Bot, enabled func() bool, p theme.Palette, onPick func(mode string)) {
	v := newView(s, Callbacks{Palette: p}).about(func() Bot {
		if now := s.byID(b.ID); now != nil {
			return *now
		}
		return b
	})
	pending := v.read(func() string { return s.PermPending[b.ID] })
	label := func() string {
		text := "Permissions: " + PermissionName(v.bot().PermissionMode)
		if mode := pending(); mode != "" {
			text += " (asking for " + PermissionName(mode) + ")"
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
	m.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 280, p)
		ui.Text(func() string { return "Permissions for " + v.bot().Name }).
			Style(style.FontSize(theme.FontXS), semibold, style.TextColor(p.TextMuted), style.SingleLine(true), style.Padding(4, 9))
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
	return m.RadioItem(chosen, ch.ID).Label(ch.Name).
		Style(style.MinHeight(30), style.Padding(5, 9), style.Radius(theme.RadiusXS), style.Gap(8), style.Align(style.Center), style.AlignSelf(style.Stretch),
			theme.MenuItemTransition, style.Hover(lit), style.Focused(lit), style.Pressed(style.Background(p.FillSecondary))).
		Children(func() {
			ui.Icon(permissionIcon(ch.ID)).Style(square(14), style.TextColor(p.TextSecondary))
			ui.Column().Style(style.Gap(2), grow).Children(func() {
				ui.Text(ch.Name).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
				ui.Text(ch.Detail).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
			})
			ui.Show(func() bool { return chosen.Get() == ch.ID }, func() {
				ui.Icon(icons.Check).Style(square(12), style.TextColor(p.TextSecondary))
			})
		})
}
