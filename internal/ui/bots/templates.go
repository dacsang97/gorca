package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// TemplateMatches reports whether a template matches a search: every word must appear in its
// name, line, category, connectors, skills or description.
func TemplateMatches(tpl BotTemplate, query string) bool {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(words) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		tpl.Name, tpl.Line, tpl.Category, tpl.Does, tpl.Watches,
		strings.Join(tpl.Connectors, " "), strings.Join(tpl.Skills, " "),
	}, " "))
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// FilterTemplateGroups keeps the templates matching query, dropping empty categories.
func FilterTemplateGroups(groups []BotTemplateGroup, query string) []BotTemplateGroup {
	out := make([]BotTemplateGroup, 0, len(groups))
	for _, g := range groups {
		kept := make([]BotTemplate, 0, len(g.Templates))
		for _, tpl := range g.Templates {
			if TemplateMatches(tpl, query) {
				kept = append(kept, tpl)
			}
		}
		if len(kept) > 0 {
			out = append(out, BotTemplateGroup{Category: g.Category, Label: g.Label, Templates: kept})
		}
	}
	return out
}

// FindTemplate looks up a template by id in the loaded groups.
func FindTemplate(groups []BotTemplateGroup, id string) *BotTemplate {
	for gi := range groups {
		for ti := range groups[gi].Templates {
			if groups[gi].Templates[ti].ID == id {
				tpl := groups[gi].Templates[ti]
				return &tpl
			}
		}
	}
	return nil
}

// TemplateCount counts the templates in the loaded groups (for empty/loading notes).
func TemplateCount(groups []BotTemplateGroup) int {
	n := 0
	for _, g := range groups {
		n += len(g.Templates)
	}
	return n
}

// renderTemplatesModal is the template gallery: search, categories, every entry, and picking
// one fills the New bot draft's purpose, name and picture.
func renderTemplatesModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	uikit.Modal(c, &s.TemplateOpen, p, uikit.ModalProps{
		Title:      "Bot templates",
		Subtitle:   "Start from a template. Its schedules stay off until you turn them on.",
		Width:      680,
		Height:     600,
		OkText:     "Close",
		CancelText: "Back",
	}, func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				inp := uikit.Input(c.Key("template-search"), &s.TemplateQuery, p, uikit.InputProps{
					Label: "Search templates", Placeholder: "Search templates", Clearable: true, Size: theme.SizeSM,
				})
				if inp.Changed() {
					s.Suggested = nil
				}
			})
			if uikit.Button(c.Key("template-suggest"), "Suggest", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnSuggestTemplate != nil {
				cb.OnSuggestTemplate(strings.TrimSpace(s.TemplateQuery))
			}
		})
		if s.TemplatesErr != "" {
			ui.Text(c, s.TemplatesErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
		}
		if len(s.Templates) == 0 {
			ui.Text(c, "No templates loaded.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			return
		}
		if len(s.Suggested) > 0 {
			ui.Text(c, "Suggested").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
			for _, tpl := range s.Suggested {
				renderTemplateRow(c, s, tpl, "suggest-"+tpl.ID, p)
			}
		}
		groups := FilterTemplateGroups(s.Templates, s.TemplateQuery)
		if len(groups) == 0 {
			ui.Text(c, "No templates match “"+strings.TrimSpace(s.TemplateQuery)+"”.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			return
		}
		for _, g := range groups {
			ui.Text(c, g.Label).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
			for _, tpl := range g.Templates {
				renderTemplateRow(c, s, tpl, "tpl-"+tpl.ID, p)
			}
		}
	})
}

func renderTemplateRow(c *ui.Context, s *State, tpl BotTemplate, key string, p theme.Palette) {
	selected := s.NewBot.TemplateID == tpl.ID
	row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(8, 10).Radius(theme.RadiusSM).Label(tpl.Name).Cursor(ui.CursorPointer)
	if selected {
		row.Background(p.BgActive)
	} else if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tpl.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				if len(tpl.Connectors) > 0 {
					uikit.Tag(c, strings.Join(tpl.Connectors, " · "), p, uikit.TagProps{Tone: uikit.ToneNeutral})
				}
			})
			ui.Text(c, tpl.Line).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
			if tpl.NeedsSetup != "" {
				ui.Text(c, "Needs setup: "+tpl.NeedsSetup).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
		})
	})
	if row.Clicked() {
		s.ApplyTemplate(tpl)
	}
}
