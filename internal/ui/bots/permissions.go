package bots

import (
	"slices"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

// RenderPermissionPicker is the composer's permission control of a bot: the mode's icon, whose
// tooltip and accessible name say whose permission it is and the mode in force, opening Orca's
// menu of one-line modes (a mode's description shows on hover). pending is a mode asked for and
// not yet saved (shown apart from the mode in force); onPick gets the chosen mode.
func RenderPermissionPicker(c *ui.Context, s *State, b Bot, pending string, enabled bool, p theme.Palette, onPick func(mode string)) {
	if s.PermMenus == nil {
		s.PermMenus = map[string]*bool{}
	}
	open := s.PermMenus[b.ID]
	if open == nil {
		open = new(bool)
		s.PermMenus[b.ID] = open
	}
	name := PermissionName(b.PermissionMode)
	label := "Permissions for " + b.Name + ": " + name
	if pending != "" {
		label += " (asking for " + PermissionName(pending) + ")"
	}
	m := ui.MenuBase(c.Key("bot-perm-"+b.ID), open)
	uikit.StyleButton(c, m.Trigger, "", p, uikit.ButtonProps{
		Variant:  uikit.BtnGhost,
		Size:     theme.SizeSM,
		Icon:     permissionIcon(b.PermissionMode),
		Label:    label,
		Tooltip:  label,
		Active:   *open || pending != "",
		Disabled: !enabled || pending != "",
	}).Shrink(0)
	m.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 288, p)
		for _, ch := range PermissionChoices(b.Agent, b.PermissionMode) {
			if permissionMenuRow(c.Key("perm-"+ch.ID), m, ch, ch.ID == b.PermissionMode, p).Clicked() && ch.ID != b.PermissionMode {
				onPick(ch.ID)
			}
		}
	})
}

func permissionMenuRow(c *ui.Context, m ui.MenuParts, ch PermissionChoice, selected bool, p theme.Palette) ui.Element {
	item := m.RadioItem(selected).Label(ch.Name).Tooltip(ch.Detail).
		MinHeight(26).PaddingX(10).PaddingY(5).Radius(theme.RadiusSM).Gap(8).
		AlignItems(ui.Center).AlignSelf(ui.Stretch).Transition(theme.MenuItemTransition)
	if item.Pressed() {
		item.Background(p.FillSecondary)
	} else if item.Hovered() || item.Focused() || item.Highlighted() {
		item.Background(p.FillTertiary)
	}
	ink, iconInk := p.TextPrimary, p.TextSecondary
	if ch.ID == FullAccess {
		ink, iconInk = p.Warning, p.Warning
	}
	item.Children(func() {
		// The dot's room stays when empty, so every row's icon and name line up.
		ui.Row(c).Width(14).Shrink(0).Justify(ui.Center).Children(func() {
			if selected {
				ui.Box(c).Size(8, 8).Radius(theme.RadiusPill).Background(p.TextPrimary)
			}
		})
		ui.Row(c).Gap(6).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, permissionIcon(ch.ID)).Size(14, 14).TextColor(iconInk).Shrink(0)
			ui.Text(c, ch.Name).FontSize(theme.FontBase).TextColor(ink).SingleLine()
		})
	})
	return item
}
