package automations

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Status and result stay a single click away. Longer catalogs get their own
// searchable page so a large fleet cannot push the choices off the screen.
func (v *view) filtersPopover(showsRuns func() bool) {
	s, p := v.s, v.p
	page := ui.NewSignal("")
	size := ui.Current().Size()
	ui.DynamicOn(page.Get, func(section string) {
		ui.ScrollView().Style(style.Width(style.Fill), style.MaxHeight(func() float32 {
			return min(468, max(168, size.Get().Height-160))
		})).Children(func() {
			if section != "" {
				v.filterPicker(section, func() { page.Set("") })
				return
			}
			heading := func(title string) {
				ui.Text(title).Style(v.column, style.Padding(6, 8, 3, 8))
			}
			heading("Status")
			for _, opt := range []struct{ val, label string }{{"", "All statuses"}, {"attention", "Needs attention"}, {"enabled", "Enabled"}, {"paused", "Paused"}} {
				v.filterOption("flt-st-"+opt.val, opt.label, "", func() bool { return s.FilterEnabled == opt.val }, func() { s.FilterEnabled = opt.val })
			}
			theme.HDivider(p.Split)
			ui.Show(showsRuns, func() { heading("Result") }, func() { heading("Last run") })
			outcome := func(val string) {
				v.filterOption("flt-out-"+val, outcomeFilterLabel(val), "", func() bool {
					return s.FilterOutcome == val || val == "" && s.FilterOutcome == "never" && showsRuns()
				}, func() { s.FilterOutcome = val })
			}
			for _, val := range []string{"", "active", "completed", "failed", "cancelled", "skipped"} {
				outcome(val)
			}
			ui.Show(rx.Not(showsRuns), func() { outcome("never") })
			theme.HDivider(p.Split)
			link := func(title string, icon *ui.SVG) {
				v.filterLink(title, icon, func() { page.Set(title) })
			}
			ui.Show(v.showHost, func() { link("Hosts", icons.Server) })
			link("Agents", icons.Terminal)
			ui.Show(v.has(func() bool {
				if s.FilterBotID != "" {
					return true
				}
				for _, m := range v.machines.Get() {
					if len(m.Bots) != 0 {
						return true
					}
				}
				return slices.ContainsFunc(s.Rows, func(r HostAutomationRow) bool { return r.Automation.Bot != nil })
			}), func() { link("Bots", icons.Bot) })
		})
	})
	ui.Show(v.filtering(), func() {
		theme.HDivider(p.Split)
		uikit.Button("Clear all filters", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Block: true}).
			Key("flt-clear-pop").OnClick(func() {
			v.change(s.ClearFilters)
			s.FilterMenuOpen.Set(false)
		})
	})
}

func (v *view) filterRow() style.Attr {
	tint := style.Background(v.p.BgMenuHover)
	return style.Of(style.Width(style.Fill), style.Height(28), style.PaddingX(8), style.Gap(8), style.Radius(theme.RadiusXS),
		style.Align(style.Center), style.Cursor(style.CursorPointer), style.Hover(tint), style.Focused(tint))
}

func (v *view) filterLink(title string, icon *ui.SVG, click func()) {
	glyph := style.Of(style.Width(13), style.Height(13), style.TextColor(v.p.TextMuted), style.NoShrink(true))
	ui.ButtonBase().Label(title).OnClick(click).Style(v.filterRow()).Children(func() {
		ui.Icon(icon).Style(glyph)
		ui.Text(title).Style(v.value, style.Grow(1))
		if title != "Back" {
			ui.Icon(icons.ChevronRight).Style(glyph)
		}
	})
}

func (v *view) filterOption(key, label, agent string, is func() bool, pick func()) {
	p := v.p
	checked := v.has(is)
	ui.ButtonBase().Key(key).Label(label).Checked(checked).OnClick(func() { v.change(pick) }).Style(v.filterRow()).Children(func() {
		if agent != "" {
			icons.RenderAgentWithOpacity(agent, 14, p.TextSecondary, 1)
		}
		ui.Text(label).Style(v.value, style.FontSize(theme.FontSM), style.Grow(1), style.MinWidth(0), ellipsis,
			style.When(checked, style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary)))
		ui.Show(checked, func() {
			ui.Icon(icons.Check).Style(style.Width(13), style.Height(13), style.TextColor(p.Accent), style.NoShrink(true))
		})
	})
}

type filterChoice struct{ machine, id, label string }

func (v *view) hostFilterLabel(machineID string) string {
	name := lookupMachineName(v.machines.Get(), machineID)
	if name == machineID {
		v.s.Rev.Track()
		for i := range v.s.Rows {
			r := &v.s.Rows[i]
			if r.MachineID == machineID && r.MachineName != "" {
				return r.MachineName
			}
		}
	}
	return name
}

func (v *view) botFilterLabel(machineID, botID string) string {
	name := filterBotName(v.machines.Get(), machineID, botID)
	if v.showHost.Get() {
		name += " · " + v.hostFilterLabel(machineID)
	}
	return name
}

func (v *view) filterChoices(section string) []filterChoice {
	var choices []filterChoice
	seen := make(map[[2]string]bool)
	add := func(machine, id, name string) {
		key := [2]string{machine, id}
		if id != "" && !seen[key] {
			seen[key] = true
			choices = append(choices, filterChoice{machine, id, name})
		}
	}
	switch section {
	case "Hosts":
		add("", "__local__", "This computer")
		for _, m := range v.machines.Get() {
			add("", machineFilterID(m.ID), firstNonEmptyStr(m.Name, m.ID))
		}
	case "Agents":
		for _, slug := range agentSlugs {
			add("", slug, AgentDisplayName(slug))
		}
	case "Bots":
		for _, m := range v.machines.Get() {
			suffix := ""
			if v.showHost.Get() {
				suffix = " · " + v.hostFilterLabel(m.ID)
			}
			for _, bot := range m.Bots {
				add(m.ID, bot.ID, firstNonEmptyStr(bot.Name, bot.ID)+suffix)
			}
		}
	}
	// A remote row can be available before its host's full catalog.
	for i := range v.s.Rows {
		r := &v.s.Rows[i]
		switch section {
		case "Hosts":
			add("", machineFilterID(r.MachineID), r.MachineName)
		case "Agents":
			id := agentFilterID(r.Automation.AgentID)
			add("", id, AgentDisplayName(id))
		case "Bots":
			if bot := r.Automation.Bot; bot != nil && !seen[[2]string{r.MachineID, bot.BotID}] {
				add(r.MachineID, bot.BotID, v.botFilterLabel(r.MachineID, bot.BotID))
			}
		}
	}
	return choices
}

func (v *view) filterPicker(section string, back func()) {
	s := v.s
	v.filterLink("Back", icons.ArrowLeft, back)
	query := ui.NewSignal("")
	label := "Search " + strings.ToLower(section)
	uikit.Input(query, v.p, uikit.InputProps{Size: theme.SizeSM, Label: label, Placeholder: label + "…", Prefix: icons.Search, Clearable: true})
	switch section {
	case "Hosts":
		v.filterOption("flt-host-all", "All hosts", "", func() bool { return len(s.machineFilters()) == 0 }, func() { s.FilterMachine, s.FilterMachines = "", nil })
	case "Agents":
		v.filterOption("flt-ag-all", "All agents", "", func() bool { return len(s.agentFilters()) == 0 }, func() { s.FilterAgent, s.FilterAgents = "", nil })
	case "Bots":
		v.filterOption("flt-bot-all", "All bots", "", func() bool { return s.FilterBotID == "" }, func() { s.FilterBotID, s.FilterBotMachineID = "", "" })
	}
	theme.HDivider(v.p.Split)
	all := rx.DeriveDeep(func() []filterChoice { return v.filterChoices(section) }, &s.Rev)
	shown := rx.DeriveDeep(func() []filterChoice {
		terms := strings.Fields(searchText(query.Get()))
		if len(terms) == 0 {
			return all.Get()
		}
		var result []filterChoice
		for _, c := range all.Get() {
			if containsAllTerms(searchText(c.id, c.label), terms) {
				result = append(result, c)
			}
		}
		return result
	})
	ui.For(shown.Get, func(c filterChoice) filterChoice { return c }, func(c filterChoice) {
		switch section {
		case "Hosts":
			v.filterOption("flt-host-"+c.id, c.label, "", func() bool { return slices.Contains(s.machineFilters(), c.id) }, func() { s.toggleMachine(c.id) })
		case "Agents":
			v.filterOption("flt-ag-"+c.id, c.label, c.id, func() bool { return hasAgent(s.agentFilters(), c.id) }, func() { s.toggleAgent(c.id) })
		case "Bots":
			v.filterOption("flt-bot-"+RowKey(c.machine, c.id), c.label, "", func() bool {
				return s.FilterBotMachineID == c.machine && s.FilterBotID == c.id
			}, func() { s.FilterBotMachineID, s.FilterBotID = c.machine, c.id })
		}
	})
	ui.Show(func() bool { return len(shown.Get()) == 0 }, func() {
		ui.Text("No matching "+strings.ToLower(section)).Style(v.note, style.Padding(8))
	})
}
