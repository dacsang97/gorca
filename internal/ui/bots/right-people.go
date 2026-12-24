package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

// panelPeople is who can ask the bot: the owner's list of people (and Discord roles), each from
// the connector they ask through, with removing and adding. Only the owner's own GOrca changes
// it; orcad checks that again.
func (v *view) panelPeople() {
	ui.ScrollView().Key("panel-people").Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(10, 10, 14, 10), style.Gap(8)).Children(func() {
			v.remade(func() string {
				b := ui.Untrack(v.bot)
				return fmt.Sprint(v.s.BotIsDesktop(b), b.Name, b.Members, v.s.Panel.people.source)
			}, v.people)
		})
	})
}

func (v *view) people() {
	s, p, b := v.s, v.p, ui.Untrack(v.bot)
	draft := &s.Panel.people
	uikit.SectionHeader("Who can ask "+b.Name, countText(func() int { return len(b.Members) }), p, nil)
	if len(b.Members) == 0 {
		v.panelNote("Only you. Anyone you add can ask " + b.Name + " to work on this computer as you: run commands, change files and use your connected accounts. Add only people you trust.")
	}
	replace := func(next []Member) {
		if v.cb.OnMembers != nil {
			v.cb.OnMembers(b, next)
		}
	}
	desktop := s.BotIsDesktop(b)
	locked := !desktop || v.cb.OnMembers == nil
	for _, m := range b.Members {
		v.person(m, locked, func() {
			var keep []Member
			for _, other := range b.Members {
				if other.ID != m.ID || other.Source != m.Source {
					keep = append(keep, other)
				}
			}
			replace(keep)
		})
	}
	if !desktop {
		v.panelNote("Change who can ask from the GOrca app on the computer that runs this bot.")
		return
	}
	theme.HDivider(p.BorderSubtle)
	ui.Text("Add someone").Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary))
	labels := make([]string, len(peopleSources))
	for i, src := range peopleSources {
		labels[i] = src.label
	}
	chosen, changed := control(v, func() int { return draft.source }, func(i int) { draft.source = i })
	uikit.Segmented(chosen, labels, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true, LabelPrefix: "Add from ", OnChange: changed}).Key("people-source")
	src := peopleSources[min(draft.source, len(peopleSources)-1)]
	v.input(func() string { return draft.id }, func(id string) { draft.id = id }, uikit.InputProps{Placeholder: src.idLabel, Label: "Person id from " + src.label}).Key("people-id")
	if src.source == "discord" {
		v.input(func() string { return draft.name }, func(name string) { draft.name = name }, uikit.InputProps{Placeholder: "Name", Label: "Name for this person"}).Key("people-name")
	}
	person := func() (id, name string, listed bool) {
		id, name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(draft.id), "@")), strings.TrimSpace(draft.name)
		if src.source == "github" {
			name = id // orcad looks the login up and keeps its numeric id
		}
		for _, m := range b.Members {
			listed = listed || m.Source == src.source && strings.EqualFold(m.ID, id)
		}
		return id, name, listed
	}
	v.action("people-add", "Add person", v.read(func() bool {
		id, name, listed := person()
		return id == "" || name == "" || listed || v.cb.OnMembers == nil
	}), func() {
		id, name, _ := person()
		draft.id, draft.name = "", ""
		replace(append(append([]Member{}, b.Members...), Member{ID: id, Name: name, Source: src.source}))
	})
	ui.Show(v.read(func() bool { _, _, listed := person(); return listed }), func() { v.panelNote("They are on the list already.") })
	v.panelNote("Discord people and roles can also be picked from the Discord row in Connectors.")
}

func (v *view) person(m Member, locked bool, remove func()) {
	p := v.p
	ui.Row().Style(fill, style.Padding(6, 8), style.Gap(8), style.Align(style.Center)).Children(func() {
		ui.Icon(icons.Users).Style(square(15), style.TextColor(p.TextSecondary))
		ui.Column().Style(grow, style.Gap(2)).Children(func() {
			ui.Text(firstNonEmptyString(m.Name, m.ID)).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine)
			ui.Text(memberSourceLabel(m)).Style(v.small(p.TextMuted), style.SingleLine(true))
		})
		v.action("people-remove-"+m.Source+"-"+m.ID, "Remove", func() bool { return locked }, remove)
	})
}
