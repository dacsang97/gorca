package bots

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// templateSkillLines are Orca's BOT_TEMPLATE_SKILL_LINES descriptions shown under "Comes with"
// (Copyright (c) 2026 Lovecast Inc., MIT License; see NOTICE).
var templateSkillLines = map[string]string{
	"pr-review-checklist": "Read a diff for behaviour changes, missing tests and risky edits; cite each finding.",
	"bug-reproduction":    "Write down the exact steps that show the bug before looking for its cause.",
	"ci-failure-triage":   "Tell a flaky check from a real failure or broken infrastructure, and find the commit that started it.",
	"release-readiness":   "What blocks a release and how to list it: checks, reviews, open blockers.",
	"release-notes-style": "Notes for users: new, fixed, changed; leave out refactors and code names.",
	"dependency-upgrade":  "Upgrade one group at a time, read the changelog, run the tests, one pull request each.",
	"security-checklist":  "Secrets, injection, auth checks and unsafe defaults to look for in a change.",
	"issue-triage":        "Label, find duplicates, ask for missing repro details in one comment.",
	"feedback-themes":     "Group feedback into themes with counts and short quotes; link existing issues.",
	"status-brief":        "Changed, blocked, needs a decision: a brief in under ten lines.",
	"spec-format":         "A one-page spec: problem, decision, scope, open questions.",
	"incident-timeline":   "Keep a timestamped timeline, then draft a blameless write-up.",
	"workspace-hygiene":   "When a workspace is done or abandoned, and what to check before removing it.",
}

var templateConnectorNames = map[string]string{
	"github":   "GitHub",
	"slack":    "Slack",
	"linear":   "Linear",
	"google":   "Google",
	"composio": "Apps",
}

var templateCategories = []struct{ Key, Label string }{
	{"coding", "Coding"},
	{"releases", "Releases & CI"},
	{"support", "Support & triage"},
	{"planning", "Planning & docs"},
	{"ops", "Ops"},
	{"personal", "Personal assistant"},
}

var templateCategoryLabels = func() map[string]string {
	m := make(map[string]string, len(templateCategories))
	for _, c := range templateCategories {
		m[c.Key] = c.Label
	}
	return m
}()

func templateCategoryLabel(category string) string {
	if label := templateCategoryLabels[category]; label != "" {
		return label
	}
	return category
}

func templateCategoryIcon(category string) *ui.SVG {
	switch category {
	case "coding":
		return icons.CodeXml
	case "releases":
		return icons.Rocket
	case "support":
		return icons.MessageSquare
	case "planning":
		return icons.FileText
	case "ops":
		return icons.Wrench
	case "personal":
		return icons.UserRoundCheck
	default:
		return icons.LayoutGrid
	}
}

func connectorName(kind string) string {
	if name := templateConnectorNames[kind]; name != "" {
		return name
	}
	return kind
}

// FreeBotName returns name, or "Name 2", "Name 3"… when another bot already has it (Orca's
// freeBotName, bounded by NewBotNameMax).
func FreeBotName(name string, taken []string) string {
	used := make(map[string]bool, len(taken))
	for _, entry := range taken {
		used[strings.ToLower(strings.TrimSpace(entry))] = true
	}
	if !used[strings.ToLower(name)] {
		return name
	}
	for index := 2; ; index++ {
		suffix := fmt.Sprintf(" %d", index)
		base := name
		runes := []rune(base)
		limit := NewBotNameMax - len([]rune(suffix))
		if limit < 0 {
			limit = 0
		}
		if len(runes) > limit {
			base = string(runes[:limit])
		}
		candidate := base + suffix
		if !used[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

// TemplateMatches reports whether a template matches a search: every word must appear in its
// name, line, category, connectors, skills or description.
func TemplateMatches(tpl BotTemplate, query string) bool {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(words) == 0 {
		return true
	}
	skills := append([]string(nil), tpl.Skills...)
	for _, sk := range tpl.Skills {
		if line := templateSkillLines[sk]; line != "" {
			skills = append(skills, line)
		}
	}
	connectors := append([]string(nil), tpl.Connectors...)
	for _, kind := range tpl.Connectors {
		connectors = append(connectors, connectorName(kind))
	}
	hay := strings.ToLower(strings.Join([]string{
		tpl.Name, tpl.Line, tpl.Category, templateCategoryLabel(tpl.Category),
		tpl.Does, tpl.Watches, tpl.FirstChat,
		strings.Join(connectors, " "), strings.Join(skills, " "),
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
	return FilterTemplateGroupsByCategory(groups, query, "")
}

// FilterTemplateGroupsByCategory keeps templates matching query in category ("" means all).
func FilterTemplateGroupsByCategory(groups []BotTemplateGroup, query, category string) []BotTemplateGroup {
	out := make([]BotTemplateGroup, 0, len(groups))
	for _, g := range groups {
		if category != "" && g.Category != category {
			continue
		}
		kept := make([]BotTemplate, 0, len(g.Templates))
		for _, tpl := range g.Templates {
			if TemplateMatches(tpl, query) {
				kept = append(kept, tpl)
			}
		}
		if len(kept) > 0 {
			label := g.Label
			if label == "" || g.Category == "all" {
				label = templateCategoryLabel(g.Category)
				if g.Category == "all" {
					label = "All templates"
				}
			}
			out = append(out, BotTemplateGroup{Category: g.Category, Label: label, Templates: kept})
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

func flattenTemplateGroups(groups []BotTemplateGroup) []BotTemplate {
	out := make([]BotTemplate, 0, TemplateCount(groups))
	for _, g := range groups {
		out = append(out, g.Templates...)
	}
	return out
}

func templateInList(shows []BotTemplate, id string) bool {
	for _, tpl := range shows {
		if tpl.ID == id {
			return true
		}
	}
	return false
}

func splitTemplateEvent(name string) (trigger, action string) {
	if at := strings.Index(name, ": "); at >= 0 {
		action = name[at+2:]
		if action != "" {
			action = strings.ToUpper(action[:1]) + action[1:]
		}
		return name[:at], action
	}
	return name, ""
}

// OpenTemplateFromLink shows the "From a link" panel inside the templates dialog.
func (s *State) OpenTemplateFromLink() {
	s.TemplateFromLink = true
	s.TemplateInPlace = false
	s.TemplateLinkErr = ""
}

// CloseTemplateFromLink returns to the template list.
func (s *State) CloseTemplateFromLink() {
	s.TemplateFromLink = false
	s.TemplateLinkErr = ""
	s.TemplateLinkDraft = ""
}

// SubmitTemplateFromLink applies a local-first template link or bot-config JSON. It handles
// gorca://template/<id> links, ?template=<id> URLs, built-in template ids and bot proposal JSON;
// Orca cloud share links are refused with an honest explanation because GOrca stays local.
func (s *State) SubmitTemplateFromLink() bool {
	raw := strings.TrimSpace(s.TemplateLinkDraft)
	if raw == "" {
		s.TemplateLinkErr = "Paste a template link or a bot config first."
		return false
	}
	// JSON bot config: {"name":"...","purpose":"...","mascot":"B1","templateId":"..."}
	if strings.HasPrefix(raw, "{") {
		var cfg struct {
			Name       string   `json:"name"`
			Purpose    string   `json:"purpose"`
			TemplateID string   `json:"templateId"`
			Mascot     string   `json:"mascot"`
			Avatar     string   `json:"avatar"`
			Skills     []string `json:"skills"`
		}
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			s.TemplateLinkErr = "That bot config is not valid JSON."
			return false
		}
		if cfg.TemplateID != "" {
			tpl := FindTemplate(s.Templates, cfg.TemplateID)
			if tpl == nil {
				s.TemplateLinkErr = "No built-in template named “" + cfg.TemplateID + "”."
				return false
			}
			// Apply the template base, preserving any fields the config overrides.
			s.ensureNewBotDraft()
			s.NewBot.Name = ""
			s.ApplyTemplate(*tpl)
			if cfg.Skills != nil {
				allowed := make(map[string]bool, len(tpl.Skills))
				for _, sk := range tpl.Skills {
					allowed[sk] = true
				}
				kept := make([]string, 0, len(cfg.Skills))
				for _, sk := range cfg.Skills {
					if allowed[sk] {
						kept = append(kept, sk)
					}
				}
				s.NewBot.Skills = kept
			}
		}
		if strings.TrimSpace(cfg.Name) != "" {
			s.NewBot.Name = strings.TrimSpace(cfg.Name)
		}
		if strings.TrimSpace(cfg.Purpose) != "" {
			s.NewBot.Purpose = strings.TrimSpace(cfg.Purpose)
		}
		mascot := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(cfg.Avatar), "mascot:"), "mascot:")
		if strings.TrimSpace(cfg.Mascot) != "" {
			mascot = strings.TrimSpace(cfg.Mascot)
		}
		if mascot != "" {
			if !IsMascotID(mascot) {
				s.TemplateLinkErr = "Unknown mascot “" + mascot + "”."
				return false
			}
			s.NewBot.Avatar = "mascot:" + mascot
			s.NewBot.AvatarBase64 = ""
			s.NewBotAvatar = nil
		}
		if cfg.TemplateID == "" {
			// A plain config is a proposal of its own, not the template selected earlier.
			s.ensureNewBotDraft()
			s.NewBot.Name = strings.TrimSpace(cfg.Name)
			s.NewBot.Purpose = strings.TrimSpace(cfg.Purpose)
			s.NewBot.TemplateID = ""
			s.NewBot.Watches, s.NewBot.Does, s.NewBot.Reports = "", "", ""
			s.NewBot.Skills = nil
		}
		if strings.TrimSpace(s.NewBot.Name) == "" && strings.TrimSpace(s.NewBot.Purpose) == "" && s.NewBot.TemplateID == "" {
			s.TemplateLinkErr = "A bot config needs a name, purpose or templateId."
			return false
		}
		s.ensureNewBotDraft()
		s.NewBotOpen = true
		s.TemplateOpen, s.TemplateInPlace = false, false
		s.TemplateFromLink, s.TemplateLinkErr = false, ""
		return true
	}
	// Orca cloud share links can't be opened offline: say so plainly instead of faking success.
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "bots/share/") || strings.Contains(lower, "://share/") || strings.Contains(lower, "orca://bots/share") {
		s.TemplateLinkErr = "Orca cloud share links can’t be opened offline. GOrca stays local: use Import to bring a bot over from Orca’s folder instead."
		return false
	}
	id := ""
	switch {
	case strings.HasPrefix(lower, "gorca://template/"):
		id = raw[len("gorca://template/"):]
	case strings.HasPrefix(lower, "orca://template/"):
		id = raw[len("orca://template/"):]
	case FindTemplate(s.Templates, raw) != nil:
		id = raw
	default:
		if u, err := url.Parse(raw); err == nil {
			if q := u.Query().Get("template"); q != "" {
				id = q
			} else {
				path := strings.Trim(u.Path, "/")
				parts := strings.Split(path, "/")
				for i := 0; i+1 < len(parts); i++ {
					if parts[i] == "template" || parts[i] == "templates" {
						id = parts[i+1]
						break
					}
				}
			}
		}
	}
	id = strings.Trim(strings.TrimSpace(id), "/")
	if id == "" {
		s.TemplateLinkErr = "That doesn’t look like a template link or bot config. Try gorca://template/pr-review."
		return false
	}
	tpl := FindTemplate(s.Templates, id)
	if tpl == nil {
		s.TemplateLinkErr = "No built-in template named “" + id + "”."
		return false
	}
	s.ensureNewBotDraft()
	s.NewBot.Name = ""
	s.ApplyTemplate(*tpl)
	s.TemplateFromLink, s.TemplateLinkErr = false, ""
	return true
}

// renderTemplatesModal is Orca's Bot templates dialog: header actions, search and category chips,
// grouped list and detail pane, or an in-place detail on narrow windows.
func renderTemplatesModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if !s.TemplateOpen {
		return
	}
	winW, _ := c.Size()
	narrow := winW < 940
	uikit.Modal(c, &s.TemplateOpen, p, uikit.ModalProps{
		Title:    "Bot templates",
		Width:    1040,
		Height:   660,
		NoFooter: true,
		Flush:    true,
		HeaderActions: func() {
			if uikit.Button(c.Key("templates-from-link"), "From a link", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Link2,
			}).Clicked() {
				if s.TemplateFromLink {
					s.CloseTemplateFromLink()
				} else {
					s.OpenTemplateFromLink()
				}
			}
			if uikit.Button(c.Key("templates-blank"), "Blank bot", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Plus,
			}).Clicked() {
				s.BlankBotFromTemplates()
			}
		},
		OnClose: func() {
			s.TemplateInPlace = false
			s.TemplateFromLink, s.TemplateLinkErr = false, ""
		},
	}, func() {
		if s.TemplateFromLink {
			renderTemplateFromLink(c, s, p)
			return
		}
		groups := FilterTemplateGroupsByCategory(s.Templates, s.TemplateQuery, s.TemplateCategory)
		shown := flattenTemplateGroups(groups)
		var selected *BotTemplate
		if len(shown) > 0 {
			selectedID := s.TemplateSelected
			if !templateInList(shown, selectedID) {
				selectedID = shown[0].ID
			}
			for i := range shown {
				if shown[i].ID == selectedID {
					tpl := shown[i]
					selected = &tpl
					break
				}
			}
		}
		if narrow && s.TemplateInPlace && selected != nil {
			renderTemplateInPlace(c, s, *selected, p)
			return
		}
		ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			renderTemplateListPane(c, s, p, groups, shown, selected, narrow)
			if !narrow && selected != nil {
				theme.VDivider(c, p.BorderSubtle)
				ui.Column(c).Width(380).FillHeight().Shrink(0).MinWidth(0).Children(func() {
					renderTemplateDetail(c, s, *selected, p)
				})
			}
		})
	})
}

func renderTemplateListPane(c *ui.Context, s *State, p theme.Palette, groups []BotTemplateGroup, shown []BotTemplate, selected *BotTemplate, narrow bool) {
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(0, 14, 10, 14).Gap(8).Children(func() {
			ui.Box(c).FillWidth().PaddingTop(12).Children(func() {
				inp := uikit.Input(c.Key("template-search"), &s.TemplateQuery, p, uikit.InputProps{
					Label:       "Search templates",
					Placeholder: "Search templates",
					Prefix:      icons.Search,
					Clearable:   true,
					Size:        theme.SizeSM,
				})
				if inp.Changed() {
					s.Suggested = nil
				}
			})
			// Horizontal category chips.
			ui.ScrollHorizontal(c).FillWidth().Shrink(0).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					allActive := s.TemplateCategory == ""
					allProps := uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.LayoutGrid, Active: allActive}
					if allActive {
						allProps.Variant = uikit.BtnFilled
					}
					if uikit.Button(c.Key("tpl-cat-all"), "All", p, allProps).Clicked() {
						s.TemplateCategory = ""
						s.TemplateInPlace = false
					}
					for _, cat := range templateCategories {
						cat := cat
						active := s.TemplateCategory == cat.Key
						props := uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: templateCategoryIcon(cat.Key), Active: active}
						if active {
							props.Variant = uikit.BtnFilled
						}
						if uikit.Button(c.Key("tpl-cat-"+cat.Key), cat.Label, p, props).Clicked() {
							s.TemplateCategory = cat.Key
							s.TemplateInPlace = false
						}
					}
				})
			})
		})
		if s.TemplatesErr != "" {
			ui.Row(c).FillWidth().Padding(0, 14).Children(func() {
				ui.Text(c, s.TemplatesErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
			})
		}
		if len(s.Templates) == 0 {
			ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Padding(24).Gap(8).Children(func() {
				ui.Text(c, "No templates loaded.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			})
			return
		}
		if len(shown) == 0 {
			renderTemplatesEmpty(c, s, p)
			return
		}
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(0, 14, 18, 14).Gap(2).Children(func() {
				for _, g := range groups {
					ui.Row(c).FillWidth().Padding(8, 6, 4, 6).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, templateCategoryIcon(g.Category)).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
						ui.Text(c, g.Label).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted).SingleLine()
					})
					for _, tpl := range g.Templates {
						tpl := tpl
						current := selected != nil && selected.ID == tpl.ID
						renderTemplateRow(c, s, tpl, current, narrow, p)
					}
				}
			})
		})
	})
}

func renderTemplateRow(c *ui.Context, s *State, tpl BotTemplate, current, narrow bool, p theme.Palette) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(4).Radius(theme.RadiusMD).Children(func() {
		main := ui.ButtonBase(c.Key("tpl-row-"+tpl.ID)).Grow(1).MinWidth(0).Padding(7, 8).Radius(theme.RadiusMD).
			Label(tpl.Name).Cursor(ui.CursorPointer)
		if current {
			main.Background(p.BgActive)
		} else if main.Hovered() || main.Focused() {
			main.Background(p.FillTertiary)
		}
		main.Children(func() {
			ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
				if !renderMascotTile(c, tpl.Mascot, 32, 8, p) {
					ui.Row(c).Size(32, 32).Radius(8).Background(p.FillTertiary).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(c, icons.Bot).Size(16, 16).TextColor(p.TextMuted)
					})
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tpl.Name).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).
							SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						if tpl.NeedsSetup != "" {
							uikit.Tag(c, "Needs setup", p, uikit.TagProps{Tone: uikit.ToneNeutral, Outlined: true})
						}
					})
					if tpl.Line != "" {
						ui.Text(c, tpl.Line).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
					}
				})
			})
		})
		if main.Clicked() || main.DoubleClicked() {
			s.TemplateSelected = tpl.ID
			if narrow {
				s.TemplateInPlace = true
			}
		}
		if main.DoubleClicked() {
			s.ApplyTemplate(tpl)
			return
		}
		// The Use pill is on the selected row (and on hover/focus in the desktop UI).
		if current || main.Hovered() || main.Focused() {
			use := uikit.Button(c.Key("tpl-use-"+tpl.ID), "Use", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Label: "Use " + tpl.Name,
			})
			if use.Clicked() {
				s.TemplateSelected = tpl.ID
				s.ApplyTemplate(tpl)
			}
		}
	})
}

func renderTemplatesEmpty(c *ui.Context, s *State, p theme.Palette) {
	query := strings.TrimSpace(s.TemplateQuery)
	ui.Column(c).FillWidth().Grow(1).AlignItems(ui.Center).Justify(ui.Center).Padding(30, 24).Gap(8).Children(func() {
		ui.Text(c, "No templates match “"+query+"”").FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
		ui.Text(c, "Start a blank bot and tell it what it’s for in its first chat.").FontSize(theme.FontSM).TextColor(p.TextMuted)
		ui.Row(c).Gap(8).Children(func() {
			if uikit.Button(c.Key("templates-blank-query"), "Blank bot for “"+query+"”", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() {
				s.BlankBotFromTemplates()
				s.NewBot.Purpose = query
			}
			if uikit.Button(c.Key("templates-clear-search"), "Clear search", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				s.TemplateQuery = ""
			}
		})
	})
}

func renderTemplateInPlace(c *ui.Context, s *State, tpl BotTemplate, p theme.Palette) {
	ui.Column(c).FillHeight().MinWidth(0).Children(func() {
		ui.Row(c).FillWidth().Shrink(0).Padding(10, 14, 0, 14).Children(func() {
			if uikit.Button(c.Key("tpl-back-list"), "All templates", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.ChevronLeft}).Clicked() {
				s.TemplateInPlace = false
			}
		})
		renderTemplateDetail(c, s, tpl, p)
	})
}

func renderTemplateDetail(c *ui.Context, s *State, tpl BotTemplate, p theme.Palette) {
	ui.Column(c).FillHeight().MinWidth(0).Children(func() {
		ui.Column(c).FillWidth().Shrink(0).Padding(16, 18, 14, 18).Gap(12).Children(func() {
			ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
				if !renderMascotTile(c, tpl.Mascot, 56, 12, p) {
					ui.Row(c).Size(56, 56).Radius(12).Background(p.FillTertiary).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(c, icons.Bot).Size(26, 26).TextColor(p.TextMuted)
					})
				}
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tpl.Name).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).
							SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						if tpl.NeedsSetup != "" {
							uikit.Tag(c, "Needs setup", p, uikit.TagProps{Tone: uikit.ToneNeutral, Outlined: true})
						}
					})
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Text(c, templateCategoryLabel(tpl.Category)+" · by Orca").FontSize(theme.FontXS).TextColor(p.TextMuted)
						ui.Icon(c, icons.BadgeCheck).Size(13, 13).TextColor(p.TextSecondary).Shrink(0).
							Tooltip("Official Orca template")
					})
				})
			})
			if tpl.Line != "" {
				ui.Text(c, tpl.Line).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
			}
			if uikit.Button(c.Key("tpl-use-template-"+tpl.ID), "Use template…", p, uikit.ButtonProps{
				Variant: uikit.BtnPrimary, Size: theme.SizeMD, Block: true,
			}).Clicked() {
				s.TemplateSelected = tpl.ID
				s.ApplyTemplate(tpl)
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(14, 18, 20, 18).Gap(16).Children(func() {
				// Example card: "<name> in its chat".
				if len(tpl.Example) > 0 && (tpl.Example[0] != "" || (len(tpl.Example) > 1 && tpl.Example[1] != "")) {
					ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).Gap(6).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							if tpl.Mascot != "" {
								renderMascotTile(c, tpl.Mascot, 16, 4, p)
							}
							ui.Text(c, tpl.Name+" in its chat").FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
						})
						for _, line := range tpl.Example {
							if strings.TrimSpace(line) == "" {
								continue
							}
							ui.Text(c, line).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
						}
					})
				}
				if tpl.FirstChat != "" {
					ui.Column(c).FillWidth().Gap(4).Children(func() {
						ui.Text(c, "What it does first").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
						ui.Text(c, tpl.FirstChat).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
					})
				}
				if tpl.NeedsSetup != "" {
					ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
						Background(p.FillTertiary).Border(1, p.BorderSubtle).Gap(4).Children(func() {
						ui.Text(c, "Needs setup").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
						ui.Text(c, tpl.NeedsSetup).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
					})
				}
				renderTemplateComesWith(c, tpl, p)
			})
		})
	})
}

func renderTemplateComesWith(c *ui.Context, tpl BotTemplate, p theme.Palette) {
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Comes with").FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextMuted)
			ui.Icon(c, icons.Info).Size(13, 13).TextColor(p.TextMuted).Shrink(0).
				Tooltip("Schedules start turned off. Automations and connectors are set up in its first chat, once you pick the repo or channel.")
		})
		if len(tpl.Skills) == 0 && len(tpl.Schedules) == 0 && len(tpl.Events) == 0 && len(tpl.Connectors) == 0 {
			ui.Text(c, "No extra skills or connectors.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			for _, sk := range tpl.Skills {
				renderTemplatePartRow(c, icons.BookOpen, sk, templateSkillLines[sk], "", "", p)
			}
			for _, sc := range tpl.Schedules {
				renderTemplatePartRow(c, icons.Clock, sc.When, sc.What, "Off", "", p)
			}
			for _, ev := range tpl.Events {
				trigger, action := splitTemplateEvent(ev.Name)
				renderTemplatePartRow(c, icons.Zap, trigger, action, "First chat", "", p)
			}
			for _, kind := range tpl.Connectors {
				renderTemplatePartRow(c, icons.Plug, connectorName(kind), "", "Not connected", "", p)
			}
		})
	})
}

func renderTemplatePartRow(c *ui.Context, icon *ui.SVG, title, line, state, _ string, p theme.Palette) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Padding(8, 0).Children(func() {
		ui.Icon(c, icon).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
			if line != "" {
				ui.Text(c, line).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
		})
		if state != "" {
			ui.Text(c, state).FontSize(theme.FontXS).TextColor(p.TextMuted).Shrink(0)
		}
	})
}

func renderTemplateFromLink(c *ui.Context, s *State, p theme.Palette) {
	ui.Column(c).FillHeight().FillWidth().Padding(18, 22).Gap(12).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c.Key("tpl-link-back"), "Back to templates", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.ChevronLeft}).Clicked() {
				s.CloseTemplateFromLink()
			}
			ui.Text(c, "From a link").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		})
		ui.Column(c).FillWidth().MaxWidth(620).Gap(10).Children(func() {
			ui.Text(c, "Paste a built-in template link (gorca://template/pr-review) or a bot config JSON (name, purpose, mascot, templateId). Everything opens locally; nothing is fetched.").
				FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			ui.Text(c, "Orca cloud share links (orca://bots/share/…) can’t be opened offline. Use Import to bring a bot over from Orca’s folder on this computer.").
				FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			uikit.Input(c.Key("tpl-link-input"), &s.TemplateLinkDraft, p, uikit.InputProps{
				Label:       "Template link or bot config",
				Placeholder: "gorca://template/pr-review",
				Clearable:   true,
			})
			if s.TemplateLinkErr != "" {
				ui.Text(c, s.TemplateLinkErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
			}
			ui.Row(c).Gap(8).Children(func() {
				if uikit.Button(c.Key("tpl-link-open"), "Open template", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() {
					s.SubmitTemplateFromLink()
				}
				if uikit.Button(c.Key("tpl-link-cancel"), "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
					s.CloseTemplateFromLink()
				}
			})
		})
	})
}
