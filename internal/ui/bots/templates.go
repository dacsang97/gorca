package bots

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
)

type templateBrowser struct {
	query, category, selected string
	detail                    bool
	reveal                    int  // counts the times the list was asked to show its selected row
	link                      bool // the From a link panel is open
	linkText, linkErr         string
}

// choose selects a template and has the list show it. "" is the first one that matches.
func (v *templateBrowser) choose(id string) { v.selected, v.reveal = id, v.reveal+1 }

// current is the selected template among rows, or the first.
func (v *templateBrowser) current(rows []*bottemplates.Template) int {
	return max(0, slices.IndexFunc(rows, func(t *bottemplates.Template) bool { return t.ID == v.selected }))
}

func (v *templateBrowser) matches() []*bottemplates.Template {
	var rows []*bottemplates.Template
	words := strings.Fields(strings.ToLower(v.query))
	for i := range bottemplates.Catalog {
		t := &bottemplates.Catalog[i]
		if v.category != "" && v.category != t.Category {
			continue
		}
		if t.Matches(words) {
			rows = append(rows, t)
		}
	}
	return rows
}

func (d *NewBotDraft) useTemplate(t *bottemplates.Template) {
	d.Template = t
	d.Name = t.Name
	d.picture, d.png = nil, nil
	d.Avatar = "mascot:" + t.Mascot
	d.Tint = indexOf(templateCategories, t.Category) % len(botTints)
	d.Purpose.Set(t.Line + "\n\n" + t.First)
	d.WithSkill = t.Skill != ""
	d.WithSchedules = make([]bool, len(t.Schedules))
	for i := range d.WithSchedules {
		d.WithSchedules[i] = true
	}
	d.Panel = ""
	d.Submitted = false
}

var templateCategories = []string{"Coding", "Releases", "Support", "Planning", "Ops", "Personal"}
