package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// peopleDraft is the person being added: from which connector, and who.
type peopleDraft struct {
	source int // index into peopleSources
	id     string
	name   string
}

var peopleSources = []struct{ source, label, idLabel string }{
	{"discord", "Discord", "Discord user id, or & and a role id"},
	{"github", "GitHub", "GitHub login"},
}

func memberSourceLabel(m Member) string {
	switch {
	case m.Source == "discord" && strings.HasPrefix(m.ID, "&"):
		return "Discord role"
	case m.Source == "discord":
		return "Discord"
	case m.Source == "github":
		return "GitHub"
	}
	return m.Source
}

// renderPanelPeople is who can ask the bot: the owner's list of people (and Discord roles), each
// from the connector they ask through, with removing and adding. Only the owner's own GOrca
// changes it; orcad checks that again.
func renderPanelPeople(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, d := cb.Palette, &s.Panel
	draft := &d.people
	ui.Scroll(c.Key("panel-people")).Fill().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 10, 14, 10).Gap(8).Children(func() {
			uikit.SectionHeader(c, "Who can ask "+b.Name, len(b.Members), p, nil)
			if len(b.Members) == 0 {
				panelNote(c, "Only you. Anyone you add can ask "+b.Name+" to work on this computer as you: run commands, change files and use your connected accounts. Add only people you trust.", p)
			}
			replace := func(next []Member) {
				if cb.OnMembers != nil {
					cb.OnMembers(b, next)
				}
			}
			for _, m := range b.Members {
				panelPerson(c, p, m, !s.IsDesktop || cb.OnMembers == nil, func() {
					var keep []Member
					for _, other := range b.Members {
						if other.ID != m.ID || other.Source != m.Source {
							keep = append(keep, other)
						}
					}
					replace(keep)
				})
			}
			if !s.IsDesktop {
				panelNote(c, "Change who can ask from the GOrca app on the computer that runs this bot.", p)
				return
			}
			theme.HDivider(c, p.BorderSubtle)
			ui.Text(c, "Add someone").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			labels := make([]string, len(peopleSources))
			for i, src := range peopleSources {
				labels[i] = src.label
			}
			uikit.Segmented(c.Key("people-source"), &draft.source, labels, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true, LabelPrefix: "Add from "})
			src := peopleSources[min(draft.source, len(peopleSources)-1)]
			uikit.Input(c.Key("people-id"), &draft.id, p, uikit.InputProps{Placeholder: src.idLabel, Label: "Person id from " + src.label})
			if src.source == "discord" {
				uikit.Input(c.Key("people-name"), &draft.name, p, uikit.InputProps{Placeholder: "Name", Label: "Name for this person"})
			}
			id, name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(draft.id), "@")), strings.TrimSpace(draft.name)
			if src.source == "github" {
				name = id // orcad looks the login up and keeps its numeric id
			}
			listed := false
			for _, m := range b.Members {
				listed = listed || m.Source == src.source && strings.EqualFold(m.ID, id)
			}
			if action(c, "people-add", "Add person", p, id == "" || name == "" || listed || cb.OnMembers == nil) {
				draft.id, draft.name = "", ""
				replace(append(append([]Member{}, b.Members...), Member{ID: id, Name: name, Source: src.source}))
			}
			if listed {
				panelNote(c, "They are on the list already.", p)
			}
			panelNote(c, "Discord people and roles can also be picked from the Discord row in Connectors.", p)
		})
	})
}

func panelPerson(c *ui.Context, p theme.Palette, m Member, locked bool, remove func()) {
	ui.Row(c).FillWidth().Padding(6, 8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icons.Users).Size(15, 15).Shrink(0).TextColor(p.TextSecondary)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, firstNonEmptyString(m.Name, m.ID)).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
			ui.Text(c, memberSourceLabel(m)).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine()
		})
		if action(c, "people-remove-"+m.Source+"-"+m.ID, "Remove", p, locked) {
			remove()
		}
	})
}
