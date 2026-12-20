// Package bottemplates contains local adaptations of Orca's built-in templates.
package bottemplates

import (
	"embed"
	"encoding/json"
	"strings"
)

//go:embed catalog.json skills/*.txt
var files embed.FS

type (
	Schedule struct{ When, What, RRule string }
	Template struct {
		ID, Category, Name, Mascot, Line, First, Skill string
		Example                                        [2]string
		Schedules                                      []Schedule
	}
)

var Catalog = loadCatalog()

func loadCatalog() []Template {
	raw, err := files.ReadFile("catalog.json")
	if err != nil {
		panic(err)
	}
	var rows []Template
	if err = json.Unmarshal(raw, &rows); err != nil {
		panic(err)
	}
	return rows
}

func Find(id string) *Template {
	for i := range Catalog {
		if Catalog[i].ID == id {
			return &Catalog[i]
		}
	}
	return nil
}

func (t Template) SkillText() ([]byte, error) {
	return files.ReadFile("skills/" + t.Skill + ".txt")
}

// Matches checks all lower-case search words against the gallery fields.
func (t *Template) Matches(words []string) bool {
	text := strings.ToLower(strings.Join([]string{t.Name, t.Line, t.Category, t.Skill, t.First}, " "))

	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}
