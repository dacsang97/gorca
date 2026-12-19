package bots

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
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
	"github": "GitHub",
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

var templateLinkID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// templateLink identifies local catalog references or Orca's share links without fetching a URL.
// A bare identifier is a catalog lookup, never an attempt to resolve a cloud share id.
func templateLink(raw string) (id string, cloudShare bool) {
	if templateLinkID.MatchString(raw) {
		return raw, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Port() != "" {
		return "", false
	}
	scheme, host := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	webOrca := false
	if scheme == "https" {
		switch host {
		case "app.orca.dev", "app.onorca.dev", "share.orca.dev", "share.onorca.dev":
			webOrca = true
		}
	}
	sharePath := ""
	switch {
	case scheme == "orca" && host == "bots":
		sharePath = strings.TrimPrefix(path, "share/")
		if sharePath == path {
			sharePath = ""
		}
	case webOrca && strings.HasPrefix(path, "bots/share/"):
		sharePath = strings.TrimPrefix(path, "bots/share/")
	}
	if templateLinkID.MatchString(sharePath) {
		return "", true
	}
	if (scheme == "gorca" || scheme == "orca") && host == "template" && templateLinkID.MatchString(path) {
		return path, false
	}
	if webOrca {
		if prefix, value, ok := strings.Cut(path, "/"); ok && (prefix == "template" || prefix == "templates") && templateLinkID.MatchString(value) {
			return value, false
		}
		if q := u.Query().Get("template"); templateLinkID.MatchString(q) {
			return q, false
		}
	}
	return "", false
}

// SubmitTemplateFromLink opens a local creation draft. The review form, not this panel, creates it.
func (s *State) SubmitTemplateFromLink() bool {
	raw := strings.TrimSpace(s.TemplateLinkDraft)
	switch {
	case raw == "":
		s.TemplateLinkErr = "Paste a template link, built-in template ID, or bot JSON first."
		return false
	case strings.HasPrefix(raw, "{"):
		return s.submitTemplateJSON(raw)
	}
	id, cloud := templateLink(raw)
	if cloud {
		s.TemplateLinkErr = "GOrca does not download Orca cloud shares. Open this link in Orca, or import a bot already saved on this computer."
		return false
	}
	if id == "" {
		s.TemplateLinkErr = "That isn’t a supported template reference. Try gorca://template/pr-review."
		return false
	}
	tpl := FindTemplate(s.Templates, id)
	if tpl == nil {
		s.TemplateLinkErr = "No built-in template named “" + id + "”."
		return false
	}
	s.ensureNewBotDraft()
	s.NewBot.Name = ""
	s.TemplateSelected = tpl.ID
	s.ApplyTemplate(*tpl)
	return true
}

func (s *State) submitTemplateJSON(raw string) bool {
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
	name, purpose := strings.TrimSpace(cfg.Name), strings.TrimSpace(cfg.Purpose)
	id := strings.TrimSpace(cfg.TemplateID)
	tpl := FindTemplate(s.Templates, id)
	if id != "" && tpl == nil {
		s.TemplateLinkErr = "No built-in template named “" + id + "”."
		return false
	}
	if tpl == nil && name == "" && purpose == "" {
		s.TemplateLinkErr = "A bot config needs a name, purpose or templateId."
		return false
	}
	mascot := strings.TrimSpace(cfg.Mascot)
	if mascot == "" {
		mascot = strings.TrimPrefix(strings.TrimSpace(cfg.Avatar), "mascot:")
	}
	if mascot != "" && !IsMascotID(mascot) {
		s.TemplateLinkErr = "Unknown mascot “" + mascot + "”."
		return false
	}

	// Validate before changing the draft or dismissing the link panel. Keep the chosen computer and
	// agent, but don't inherit the picture or template files from a different proposal.
	s.ensureNewBotDraft()
	d := s.NewBot
	s.NewBot = NewBotDraft{HostID: d.HostID, Agent: d.Agent, PermissionMode: d.PermissionMode, Avatar: "mascot:" + PickableMascotIDs[0]}
	s.NewBotAvatar = nil
	if tpl != nil {
		s.TemplateSelected = tpl.ID
		s.ApplyTemplate(*tpl)
		if cfg.Skills != nil {
			s.NewBot.Skills = s.NewBot.Skills[:0]
			for _, sk := range tpl.Skills {
				if slices.Contains(cfg.Skills, sk) {
					s.NewBot.Skills = append(s.NewBot.Skills, sk)
				}
			}
		}
	} else {
		s.finishTemplateDraft()
	}
	if name != "" {
		s.NewBot.Name = name
	}
	if purpose != "" {
		s.NewBot.Purpose = purpose
	}
	if mascot != "" {
		s.NewBot.Avatar = "mascot:" + mascot
	}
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
	if !narrow {
		s.TemplateInPlace = false
	}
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
			if !s.newBotReturnsToTemplates {
				s.TemplateInPlace = false
			}
			s.CloseTemplateFromLink()
		},
	}, func() {
		if s.TemplateFromLink {
			renderTemplateFromLink(c, s, p, cb.OnImport)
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
				}).AutoFocus()
				if inp.Changed() {
					s.Suggested = nil
				}
				if selected != nil {
					at := slices.IndexFunc(shown, func(tpl BotTemplate) bool { return tpl.ID == selected.ID })
					move := func(delta int) {
						s.TemplateSelected = shown[min(max(at+delta, 0), len(shown)-1)].ID
						s.templateRevealSelection = true
					}
					inp.OnShortcut(0, ui.KeyUp, func() { move(-1) })
					inp.OnShortcut(0, ui.KeyDown, func() { move(1) })
					if inp.Submitted() && !inp.Changed() {
						s.TemplateSelected = selected.ID
						s.ApplyTemplate(*selected)
					}
				}
			})
			// Category chips wrap onto more rows when the dialog is narrow, so no label is clipped.
			{
				ui.Row(c).FillWidth().Shrink(0).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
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
			}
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
			Label(tpl.Name).Selected(current).Cursor(ui.CursorPointer)
		if current {
			main.Background(p.BgActive)
			if s.templateRevealSelection {
				main.ScrollIntoView()
				s.templateRevealSelection = false
			}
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
				Tooltip("Schedules start turned off. The first chat suggests event automations and connectors; nothing is connected automatically.")
		})
		if len(tpl.Skills) == 0 && len(tpl.Schedules) == 0 && len(tpl.Events) == 0 && len(tpl.Connectors) == 0 {
			ui.Text(c, "No extra skills or connectors.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			return
		}
		ui.Column(c).FillWidth().Children(func() {
			for _, sk := range tpl.Skills {
				renderTemplatePartRow(c, icons.BookOpen, false, sk, templateSkillLines[sk], "", p)
			}
			for _, sc := range tpl.Schedules {
				renderTemplatePartRow(c, icons.Clock, false, sc.When, sc.What, "Off", p)
			}
			for _, ev := range tpl.Events {
				trigger, action := splitTemplateEvent(ev.Name)
				renderTemplatePartRow(c, icons.Zap, false, trigger, action, "First chat", p)
			}
			for _, kind := range tpl.Connectors {
				renderTemplateConnector(c, kind, p)
			}
		})
	})
}

func renderTemplateConnector(c *ui.Context, kind string, p theme.Palette) {
	// A catalog suggestion is not a connection status for a particular bot or computer.
	icon, fullColor := templateConnectorIcon(kind)
	renderTemplatePartRow(c, icon, fullColor, connectorName(kind), "", "Set up after creation", p)
}

func renderTemplatePartRow(c *ui.Context, icon *ui.SVG, fullColor bool, title, line, state string, p theme.Palette) {
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Padding(8, 0).Children(func() {
		if fullColor {
			ui.Image(c, icon).Size(14, 14).Shrink(0)
		} else {
			ui.Icon(c, icon).Size(14, 14).TextColor(p.TextMuted).Shrink(0)
		}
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

func renderTemplateFromLink(c *ui.Context, s *State, p theme.Palette, importLocal func()) {
	ui.Column(c).FillHeight().FillWidth().Padding(18, 22).Gap(12).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			if uikit.Button(c.Key("tpl-link-back"), "Back to templates", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.ChevronLeft}).Clicked() {
				s.CloseTemplateFromLink()
			}
			ui.Text(c, "From a link").FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		})
		ui.Column(c).FillWidth().MaxWidth(620).Gap(10).Children(func() {
			ui.Text(c, "Enter a built-in template ID, a GOrca template link, or bot JSON (name, purpose, mascot, templateId). You’ll review the draft before creating it; nothing is fetched.").
				FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			ui.Text(c, "For Orca cloud share links (https://app.orca.dev/bots/share/…), open the link in Orca. GOrca can import bots already saved on this computer.").
				FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			input := uikit.Input(c.Key("tpl-link-input"), &s.TemplateLinkDraft, p, uikit.InputProps{
				Label:       "Template link or bot config",
				Placeholder: "gorca://template/pr-review",
				Clearable:   true,
			}).AutoFocus()
			if input.Changed() {
				s.TemplateLinkErr = ""
			}
			if s.TemplateLinkErr != "" {
				ui.Text(c, s.TemplateLinkErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
			}
			ui.Row(c).Gap(8).Children(func() {
				if uikit.Button(c.Key("tpl-link-open"), "Review draft", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() || input.Submitted() {
					s.SubmitTemplateFromLink()
				}
				if importLocal != nil && uikit.Button(c.Key("tpl-link-import-local"), "Import from this computer", p, uikit.ButtonProps{
					Variant: uikit.BtnGhost, Size: theme.SizeSM,
				}).Clicked() {
					s.NewBotOpen = false
					s.ResetNewBot()
					importLocal()
				}
			})
		})
	})
}
