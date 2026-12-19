package orcadserver

import (
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"time"
)

// Template skill files ported from Orca's src/main/bots/bot-template-skills/*.ts
// (Copyright (c) 2026 Lovecast Inc., MIT License; see NOTICE). A new bot made from a template
// writes the skills the owner kept into skills/<name>/SKILL.md in its home; schedules start off.
//
//go:embed bot_template_skills/*.md
var templateSkillFS embed.FS

// botTemplateSkillText returns one template skill's SKILL.md text.
func botTemplateSkillText(skill string) ([]byte, bool) {
	if strings.Contains(skill, "/") || strings.Contains(skill, "..") {
		return nil, false
	}
	data, err := templateSkillFS.ReadFile(path.Join("bot_template_skills", skill+".md"))
	if err != nil {
		return nil, false
	}
	return data, true
}

// botTemplateKeptSkills filters a template's skills by the owner's kept list. A nil kept list
// means all of them; an empty slice means none.
func botTemplateKeptSkills(tpl BotTemplate, kept []string) []string {
	allowed := make(map[string]bool, len(tpl.Skills))
	for _, sk := range tpl.Skills {
		allowed[sk] = true
	}
	if kept == nil {
		return append([]string(nil), tpl.Skills...)
	}
	out := make([]string, 0, len(kept))
	seen := map[string]bool{}
	for _, sk := range kept {
		if allowed[sk] && !seen[sk] {
			seen[sk] = true
			out = append(out, sk)
		}
	}
	return out
}

const botTemplateSetupFile = "import/shared-setup.json"

type botTemplateSetup struct {
	Template        string          `json:"template"`
	FirstSteps      string          `json:"firstSteps"`
	Connectors      []string        `json:"connectors"`
	ToolsToSignIn   []string        `json:"toolsToSignIn"`
	SchedulesOff    []string        `json:"schedulesOff"`
	EventsSuggested []botSetupEvent `json:"eventsSuggested"`
	SharerNote      string          `json:"sharerNote,omitempty"`
}

type botSetupEvent struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Event  string `json:"event"`
	Prompt string `json:"prompt"`
}

func botTemplateArtifacts(tpl BotTemplate, bot botRecord) ([]byte, []Automation, error) {
	setup := botTemplateSetup{
		Template: tpl.Name, FirstSteps: tpl.FirstChat, SharerNote: tpl.NeedsSetup,
		Connectors: append([]string{}, tpl.Connectors...), ToolsToSignIn: []string{},
		SchedulesOff: make([]string, 0, len(tpl.Schedules)), EventsSuggested: make([]botSetupEvent, 0, len(tpl.Events)),
	}
	for _, event := range tpl.Events {
		setup.EventsSuggested = append(setup.EventsSuggested, botSetupEvent{event.Name, event.Source, event.Event, event.Prompt})
	}
	var schedules []Automation
	if len(tpl.Schedules) > 0 {
		schedules = make([]Automation, 0, len(tpl.Schedules))
		target, err := json.Marshal(automationBotTarget{BotID: botString(bot, "id"), RunsIn: "new", ResultsTo: "chat"})
		if err != nil {
			return nil, nil, err
		}
		now, tz := time.Now().UnixMilli(), LocalIANATimezone()
		for _, schedule := range tpl.Schedules {
			name, prompt := tpl.Name+": "+schedule.What, schedule.Prompt
			if rpcErr := checkBotAutomationText(&name, &prompt); rpcErr != nil {
				return nil, nil, fmt.Errorf("template %s schedule %s: %s", tpl.ID, schedule.ID, rpcErr.Message)
			}
			rrule, err := ValidateAutomationScheduleInput(schedule.RRule, now)
			if err != nil {
				return nil, nil, fmt.Errorf("template %s schedule %s: %w", tpl.ID, schedule.ID, err)
			}
			next, err := NextAutomationOccurrenceAfter(rrule, now, now, tz)
			if err != nil {
				return nil, nil, fmt.Errorf("template %s schedule %s: %w", tpl.ID, schedule.ID, err)
			}
			schedules = append(schedules, Automation{
				ID: newAutomationUUID(), Name: name, Prompt: prompt, AgentID: botString(bot, "agent"), Bot: target,
				ExecutionTargetType: "local", ExecutionTargetID: "local", SchedulerOwner: "remote_host_service",
				WorkspaceMode: "existing", Timezone: tz, RRule: rrule, DTStart: now, Enabled: false, NextRunAt: next,
				MissedRunPolicy: "run_once_within_grace", MissedRunGraceMinutes: DefaultAutomationMissedRunGraceMins,
				CreatedAt: now, UpdatedAt: now,
			})
			setup.SchedulesOff = append(setup.SchedulesOff, name)
		}
	}
	data, err := json.MarshalIndent(setup, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	return append(data, '\n'), schedules, nil
}

// botTemplateSoul is the SOUL.md a bot made from a template starts with, matching Orca's
// proposalSoul: its purpose, how it works, where it came from, and its read-only start.
func botTemplateSoul(name string, tpl BotTemplate, purpose string) string {
	if strings.TrimSpace(purpose) == "" {
		purpose = tpl.Line
	}
	purpose = capPurpose(strings.Join(strings.Fields(purpose), " "))
	how := make([]string, 0, 4)
	if w := strings.TrimSpace(tpl.Watches); w != "" {
		how = append(how, "- Watches: "+w)
	}
	if d := strings.TrimSpace(tpl.Does); d != "" {
		how = append(how, "- Does: "+d)
	}
	if r := strings.TrimSpace(tpl.Reports); r != "" {
		how = append(how, "- Reports: "+r)
	}
	how = append(how, "- Started from the "+tpl.Name+" template.")
	readOnly := "- Change anything (comments, labels, pull requests, posts anywhere but here) until my owner says I can. I start by reading and reporting only."
	return fmt.Sprintf("# %s\n\n%s\n\n## How I work\n\n%s\n\n## Never\n\n%s\n", name, purpose, strings.Join(how, "\n"), readOnly)
}
