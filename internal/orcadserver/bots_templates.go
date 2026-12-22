package orcadserver

import (
	"encoding/json"
	"strings"

	"github.com/dacsang97/gorca/internal/bottemplates"
)

// Keep RPC discovery and desktop creation on the same local catalog.
func localBotTemplates(raw json.RawMessage, list bool) (any, error) {
	var p struct {
		Query string
		Limit int
	}
	if !list && len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid template query")
	}
	type group struct {
		Category  string `json:"category"`
		Label     string `json:"label"`
		Templates []any  `json:"templates"`
	}
	groups := []*group{}
	byCategory := map[string]*group{}
	rows := []any{}
	words := strings.Fields(strings.ToLower(p.Query))
	for _, t := range bottemplates.Catalog {
		if len(words) > 0 && !t.Matches(words) {
			continue
		}
		skills := []string{}
		if t.Skill != "" {
			skills = append(skills, t.Skill)
		}
		schedules := []any{}
		for _, s := range t.Schedules {
			schedules = append(schedules, map[string]string{"when": s.When, "what": s.What, "rrule": s.RRule})
		}
		row := map[string]any{"id": t.ID, "category": t.Category, "name": t.Name, "line": t.Line, "firstChat": t.First, "mascot": t.Mascot, "example": t.Example, "skills": skills, "schedules": schedules, "connectors": []string{}, "events": []any{}}
		rows = append(rows, row)
		if !list {
			if p.Limit > 0 && len(rows) >= p.Limit {
				break
			}
			continue
		}
		g := byCategory[t.Category]
		if g == nil {
			g = &group{Category: t.Category, Label: t.Category}
			byCategory[t.Category] = g
			groups = append(groups, g)
		}
		g.Templates = append(g.Templates, row)
	}
	out := map[string]any{"templates": rows}
	if list {
		out["groups"] = groups
	}
	return out, nil
}
