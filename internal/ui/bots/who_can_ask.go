package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// RenderWhoCanAskSection draws the owner's Who can ask list for a bot: who can ask, what they
// reach through it, warnings with Keep only me, add/remove people, and waiting access requests.
// It is rendered inside Settings (appended after the existing sections); callbacks fire only on
// explicit clicks.
func RenderWhoCanAskSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	uikit.SectionGroup(c, "Who can ask "+b.Name, whoCanAskNote(b), p, func() {
		// The explanation reads as short blocks with room between them: who can ask, the warning,
		// what is reachable, and the closing advice.
		ui.Column(c).FillWidth().Padding(12, 14, 4, 14).Gap(10).Children(func() {
			if len(b.Members) == 0 {
				ui.Text(c, "Only you can ask "+b.Name+".").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			} else {
				others := make([]string, 0, len(b.Members))
				for _, m := range b.Members {
					others = append(others, memberLabel(m))
				}
				ui.Text(c, "You and "+strings.Join(others, ", ")+" can ask "+b.Name+".").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
			}
			ui.Text(c, "Anyone you add can use "+b.Name+" to work on this computer as you: run commands, open and change files, and use your connected accounts. They act as you on this computer.").
				FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			ui.Column(c).FillWidth().Gap(4).Children(func() {
				ui.Text(c, "What "+b.Name+" can reach").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary)
				for _, line := range accessReachLines(b) {
					ui.Text(c, "· "+line).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
				}
			})
			ui.Text(c, "Add only people you’d trust at their keyboard.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			if s.AccessErr != "" {
				ui.Text(c, s.AccessErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
			}
		})

		// Members with Remove and the Keep only me escape hatch.
		if len(b.Members) > 0 {
			for _, m := range b.Members {
				m := m
				uikit.SettingRow(c, memberLabel(m), "Asks from "+firstNonempty(m.Source, "a connector")+" · acts as you", nil, p, func() {
					key := "member-remove-" + b.ID + "-" + m.Source + "-" + m.ID
					if uikit.Button(c.Key(key), "Remove", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnRemoveMember != nil {
						cb.OnRemoveMember(b, m)
					}
				})
			}
			key := "keep-only-me-" + b.ID
			if uikit.Button(c.Key(key), "Keep only me", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() && cb.OnKeepOnlyMe != nil {
				cb.OnKeepOnlyMe(b)
			}
		}

		// Add someone by connector identity. A column of full-width fields, so the form also fits
		// the narrow right sidebar.
		ui.Column(c).FillWidth().Padding(8, 14, 12, 14).Gap(6).Children(func() {
			ui.Text(c, "Add someone").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			ui.Text(c, "Their id from the connector (for example a Discord user id or GitHub numeric id).").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			uikit.Input(c.Key("member-id-"+b.ID), &s.MemberDraftID, p, uikit.InputProps{Label: "Person id", Placeholder: "Person id"})
			uikit.Input(c.Key("member-name-"+b.ID), &s.MemberDraftName, p, uikit.InputProps{Label: "Name", Placeholder: "Name"})
			src := firstNonempty(s.MemberDraftSrc, "discord")
			uikit.Input(c.Key("member-source-"+b.ID), &src, p, uikit.InputProps{Label: "Connector", Placeholder: "discord"})
			s.MemberDraftSrc = src
			if uikit.Button(c.Key("member-add-"+b.ID), "Add person", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: strings.TrimSpace(s.MemberDraftID) == ""}).Clicked() && cb.OnAddMember != nil {
				src := strings.TrimSpace(firstNonempty(s.MemberDraftSrc, "discord"))
				m := BotMember{ID: strings.TrimSpace(s.MemberDraftID), Name: strings.TrimSpace(firstNonempty(s.MemberDraftName, s.MemberDraftID)), Source: src}
				cb.OnAddMember(b, m)
				s.MemberDraftID, s.MemberDraftName, s.MemberDraftSrc = "", "", ""
			}
		})

		RenderAccessRequests(c, s, b, p, cb)
	})
}

func whoCanAskNote(b Bot) string {
	if len(b.Members) == 0 {
		return "By default, only you can ask " + b.Name + "."
	}
	return fmt.Sprintf("%d other %s can ask %s too.", len(b.Members), plural(len(b.Members), "person", "people"), b.Name)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func memberLabel(m BotMember) string {
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = m.ID
	}
	if m.Source != "" {
		return name + " (" + m.Source + ")"
	}
	return name
}

func firstNonempty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func accessReachLines(b Bot) []string {
	mode := b.PermissionMode
	if mode == "" {
		mode = "default"
	}
	return []string{
		"Your files, commands and accounts on this computer (as you, as far as the permission below allows)",
		"New conversations start in " + permLabel(mode),
		"If it asks, whoever asked can approve its prompts.",
	}
}
