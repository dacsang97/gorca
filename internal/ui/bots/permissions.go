package bots

import (
	"slices"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FullAccess is the permission mode that runs a bot's tools without asking.
const FullAccess = orcarpc.PermFullAccess

// PermissionChoice is one permission mode the owner may pick for a bot.
type PermissionChoice struct {
	ID, Name, Detail string
	// DefaultNote explains how Default resolved from Settings -> Agents (including fallback clamping).
	DefaultNote string
	IsDefault   bool
	// Retired marks the bot's current mode where its agent no longer offers it: shown as it is
	// until the owner picks another.
	Retired  bool
	Disabled bool
}

// PermissionName is a mode's name as Settings and the composer show it.
func PermissionName(mode string) string {
	return orcarpc.PermissionModeLabel(mode)
}

// agentPermissionModes returns the canonical modes offered for a bot on agent.
func agentPermissionModes(agent string) []string {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return []string{FullAccess}
	}
	return orcarpc.AgentChatPermissionModes(agent)
}

// PermissionChoices returns the permission choices for agent with current pinned mode ("" = Default),
// using Ask as the fallback default when host settings are not provided.
func PermissionChoices(agent, current string) []PermissionChoice {
	return PermissionChoicesForHost(agent, current, orcarpc.AgentPermissions{Default: orcarpc.PermAsk}, true)
}

// PermissionChoicesForHost builds Orca's dynamic per-agent permission radio choices, marking the
// resolved host default from Settings -> Agents (and explaining any fallback clamp).
func PermissionChoicesForHost(agent, current string, hostPerms orcarpc.AgentPermissions, hostKnown bool) []PermissionChoice {
	if orcarpc.ChatAsksNoApprovals(agent) {
		return []PermissionChoice{{
			ID:       FullAccess,
			Name:     PermissionName(FullAccess),
			Detail:   orcarpc.BotAgentShortLabel(agent) + " runs tools without approval prompts.",
			Disabled: true,
		}}
	}
	resolved := orcarpc.ResolveNewChatPermission(agent, hostPerms)
	defaultTooltip := func(resolvedLabel string) string {
		if resolved.FellBackFrom != "" {
			return "From Settings → Agents. " + orcarpc.BotAgentShortLabel(agent) + " has no " + PermissionName(resolved.FellBackFrom) + ", so it starts in " + resolvedLabel + "."
		}
		return "From Settings → Agents (" + resolvedLabel + ")."
	}

	var out []PermissionChoice
	offered := agentPermissionModes(agent)
	normCur := orcarpc.NormalizeBotPermissionMode(current)
	if normCur != "" && normCur != orcarpc.PermOwn && !slices.Contains(offered, normCur) {
		out = append(out, PermissionChoice{
			ID:      current,
			Name:    PermissionName(normCur),
			Detail:  "Kept from before; " + agentName(agent) + " bots no longer offer it. Choose another mode to change it.",
			Retired: true,
		})
	}
	if hostKnown && resolved.Choice == orcarpc.PermOwn {
		out = append(out, PermissionChoice{
			ID:          orcarpc.PermOwn,
			Name:        PermissionName(orcarpc.PermOwn),
			Detail:      orcarpc.PermissionModeDescription(agent, orcarpc.PermOwn),
			IsDefault:   true,
			DefaultNote: defaultTooltip(PermissionName(orcarpc.PermOwn)),
		})
	}
	for _, id := range offered {
		isDef := hostKnown && resolved.Choice == id
		note := ""
		if isDef {
			note = defaultTooltip(PermissionName(id))
		}
		out = append(out, PermissionChoice{
			ID:          id,
			Name:        PermissionName(id),
			Detail:      permissionDetail(agent, id),
			IsDefault:   isDef,
			DefaultNote: note,
		})
	}
	return out
}

func permissionDetail(agent, mode string) string {
	n := orcarpc.NormalizeBotPermissionMode(mode)
	if n == FullAccess {
		return "Run commands, edit files anywhere and read URLs without asking, in every chat and automation of this bot."
	}
	return orcarpc.PermissionModeDescription(agent, n)
}

func agentName(agent string) string {
	return orcarpc.BotAgentShortLabel(agent)
}

// permissionIcon is a mode's glyph, matching Orca: Hand (ask), FilePenLine (accept-edits),
// ShieldCheck (auto), ShieldAlert (full-access), Gear (own).
func permissionIcon(mode string) *ui.SVG {
	switch orcarpc.NormalizeBotPermissionMode(mode) {
	case orcarpc.PermOwn:
		return icons.Gear
	case orcarpc.PermAcceptEdits:
		return icons.FilePenLine
	case orcarpc.PermAuto:
		return icons.ShieldCheck
	case orcarpc.PermPlan:
		return icons.PencilRuler
	case FullAccess:
		return icons.ShieldAlert
	}
	return icons.Hand
}

// effectivePermissionOf resolves the active mode of b against hostPerms.
func effectivePermissionOf(b Bot, hostPerms orcarpc.AgentPermissions) string {
	if orcarpc.ChatAsksNoApprovals(b.Agent) {
		return FullAccess
	}
	if b.PermissionMode != "" {
		return orcarpc.NormalizeBotPermissionMode(b.PermissionMode)
	}
	return orcarpc.ResolveNewChatPermission(b.Agent, hostPerms).Choice
}

// BotPermissionSummary formats the Bot Settings root row value for Permissions:
// Full access for no-approval agents, pinned mode when set, or "Default · <Resolved>" when inherited.
func BotPermissionSummary(b Bot, hostPerms orcarpc.AgentPermissions, hostKnown bool) string {
	if orcarpc.ChatAsksNoApprovals(b.Agent) {
		return PermissionName(FullAccess)
	}
	if b.PermissionMode != "" {
		return PermissionName(b.PermissionMode)
	}
	if !hostKnown {
		return "Default"
	}
	resolved := orcarpc.ResolveNewChatPermission(b.Agent, hostPerms)
	return "Default · " + PermissionName(resolved.Choice)
}

// modeMatchesWire compares a bot's effective canonical mode against a running turn's wire BotMode.
func sameRuntimeMode(a, b string) bool {
	return orcarpc.NormalizeBotPermissionMode(a) == orcarpc.NormalizeBotPermissionMode(b)
}

// RenderPermissionPicker is the composer's permission control of a bot chat.
// When hostPerms is nil, Ask is used as the host default. Picking Default passes "" to onPick
// (which clears the bot's pinned permissionMode to null); picking a specific mode pins it.
func RenderPermissionPicker(s *State, b Bot, enabled func() bool, running func() string, p theme.Palette, onPick func(mode string), hostPerms ...func() (orcarpc.AgentPermissions, bool)) {
	v := newView(s, Callbacks{Palette: p}).about(func() Bot {
		if now := s.byID(b.ID); now != nil {
			return *now
		}
		return b
	})
	readHost := func() (orcarpc.AgentPermissions, bool) {
		if len(hostPerms) > 0 && hostPerms[0] != nil {
			return hostPerms[0]()
		}
		return orcarpc.AgentPermissions{Default: orcarpc.PermAsk}, true
	}
	effective := func() string {
		hp, _ := readHost()
		return effectivePermissionOf(v.bot(), hp)
	}
	pending, hasPending := func() (string, bool) {
		v.s.Rev.Track()
		val, ok := s.PermPending[b.ID]
		return val, ok
	}, func() bool {
		v.s.Rev.Track()
		_, ok := s.PermPending[b.ID]
		return ok
	}
	// The running turn's mode while the bot's differs from it, else "".
	held := ui.NewMemo(func() string {
		if running == nil {
			return ""
		}
		if mode := running(); mode != "" && !sameRuntimeMode(mode, effective()) {
			return mode
		}
		return ""
	})
	label := func() string {
		cur := v.bot()
		eff := effective()
		text := "Permissions for " + cur.Name + ": " + PermissionName(eff)
		if !s.CanChangeBotPermissions(cur) && !orcarpc.ChatAsksNoApprovals(cur.Agent) {
			title, _ := PermissionLockNotice(cur)
			text += " (" + title + ")"
			return text
		}
		if mode := held.Get(); mode != "" {
			text += " applies to your next message; currently using " + PermissionName(mode)
			if cur.Agent == "codex" {
				text += ". Codex can't change permissions while a turn runs"
			}
		}
		if mode, ok := pending(); ok {
			targetName := "Default"
			if mode != "" {
				targetName = PermissionName(mode)
			}
			text += " (changing to " + targetName + ")"
		}
		return text
	}
	open := ui.NewSignal(false)
	m := ui.MenuBase(open)
	v.styleGhost(m.Trigger, ghost{
		icon:     func() *ui.SVG { return permissionIcon(effective()) },
		active:   func() bool { return open.Get() || hasPending() },
		disabled: func() bool { return !rx.On(enabled) || hasPending() || orcarpc.ChatAsksNoApprovals(v.bot().Agent) },
	}).Label(label).Tooltip(label).Key("bot-perm-" + b.ID).Style(style.NoShrink(true))
	ui.Show(func() bool { return held.Get() != "" }, func() {
		ui.Text(func() string { return PermissionName(effective()) + " applies to your next message" }).
			Style(style.FontSize(theme.FontSM), style.SingleLine(true), style.AlignSelf(style.Center), style.TextColor(func() style.Color {
				if orcarpc.NormalizeBotPermissionMode(held.Get()) == FullAccess {
					return p.Warning
				}
				return p.TextSecondary
			}))
	})
	m.Popup(func(panel ui.Element) {
		width := float32(296)
		if !s.CanChangeBotPermissions(ui.Untrack(v.bot)) {
			width = 320
		}
		uikit.StyleMenuPopup(panel, width, p)
		ui.Show(v.read(func() bool { return !s.CanChangeBotPermissions(v.bot()) }), func() {
			ui.Column().Style(fill, style.Padding(8, 10, 10, 10), style.Gap(4), style.Radius(theme.RadiusSM), style.Background(p.FillQuaternary)).Children(func() {
				ui.Row().Style(style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Icon(icons.Shield).Style(square(13), style.TextColor(p.Warning), style.NoShrink(true))
					ui.Text(v.read(func() string { title, _ := PermissionLockNotice(v.bot()); return title })).
						Style(style.FontSize(theme.FontSM), semibold, style.TextColor(p.TextPrimary))
				})
				ui.Text(v.read(func() string { _, detail := PermissionLockNotice(v.bot()); return detail })).
					Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextSecondary), style.Pretty(true))
			})
			ui.Box().Style(style.Height(4))
			theme.HDivider(p.BorderSubtle)
			ui.Box().Style(style.Height(4))
		})
		chosen := rx.Mirror(func() string {
			cur := v.bot()
			if cur.PermissionMode == "" {
				return "__default__"
			}
			return orcarpc.NormalizeBotPermissionMode(cur.PermissionMode)
		})
		choices := rx.DeriveDeep(func() []PermissionChoice {
			cur := v.bot()
			rowLocked := !s.CanChangeBotPermissions(cur)
			hp, known := readHost()
			list := PermissionChoicesForHost(cur.Agent, cur.PermissionMode, hp, known)
			if !orcarpc.ChatAsksNoApprovals(cur.Agent) {
				resolved := orcarpc.ResolveNewChatPermission(cur.Agent, hp)
				defRow := PermissionChoice{
					ID:     "__default__",
					Name:   "Default (" + PermissionName(resolved.Choice) + ")",
					Detail: "Follows Settings → Agents for " + agentName(cur.Agent) + ".",
				}
				if resolved.FellBackFrom != "" {
					defRow.Detail = "From Settings → Agents. " + agentName(cur.Agent) + " has no " + PermissionName(resolved.FellBackFrom) + ", so it starts in " + PermissionName(resolved.Choice) + "."
				}
				list = append([]PermissionChoice{defRow}, list...)
			}
			if rowLocked {
				for i := range list {
					list[i].Disabled = true
				}
			}
			return list
		})
		ui.For(choices, func(ch PermissionChoice) string { return ch.ID }, func(ch PermissionChoice) {
			permissionMenuRow(m, ch, chosen, p).OnClick(func() {
				if ch.Disabled || !s.CanChangeBotPermissions(v.bot()) {
					return
				}
				pickID := ch.ID
				if pickID == "__default__" {
					pickID = ""
				}
				curPinned := orcarpc.NormalizeBotPermissionMode(v.bot().PermissionMode)
				if pickID != curPinned {
					v.change(func() { onPick(pickID) })
				}
			})
		})
	})
}

func permissionMenuRow(m *ui.MenuParts, ch PermissionChoice, chosen *ui.Signal[string], p theme.Palette) ui.Element {
	lit := style.Background(p.FillTertiary)
	ink, iconInk := p.TextPrimary, p.TextSecondary
	if ch.Disabled {
		ink, iconInk = p.TextSecondary, p.TextMuted
	} else if ch.ID == FullAccess {
		ink, iconInk = p.Warning, p.Warning
	}
	glyphID := ch.ID
	if glyphID == "__default__" {
		glyphID = orcarpc.PermAsk
	}
	row := m.RadioItem(chosen, ch.ID).Label(ch.Name).Tooltip(ch.Detail).Disabled(ch.Disabled).
		Style(style.MinHeight(26), style.Padding(5, 10), style.Radius(theme.RadiusSM), style.Gap(8), style.Align(style.Center), style.AlignSelf(style.Stretch),
			theme.MenuItemTransition)
	if !ch.Disabled {
		row.Style(style.Hover(lit), style.Focused(lit), style.Pressed(style.Background(p.FillSecondary)))
	}
	return row.Children(func() {
		ui.Row().Style(style.Width(14), style.NoShrink(true), style.Justify(style.Center)).Children(func() {
			ui.Show(func() bool { return chosen.Get() == ch.ID }, func() {
				dotInk := p.TextPrimary
				if ch.Disabled {
					dotInk = p.TextSecondary
				}
				ui.Box().Style(square(8), style.Radius(theme.RadiusPill), style.Background(dotInk))
			})
		})
		ui.Row().Style(style.Gap(6), grow, style.Align(style.Center)).Children(func() {
			ui.Icon(permissionIcon(glyphID)).Style(square(14), style.TextColor(iconInk))
			ui.Text(ch.Name).Style(style.FontSize(theme.FontBase), style.TextColor(ink), style.SingleLine(true))
		})
	})
}
