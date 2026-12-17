package orcadserver

// Built-in bot templates, ported from Orca's src/shared/bots/bot-template-catalog/*.ts
// (Copyright (c) 2026 Lovecast Inc., MIT License; see NOTICE). Each template describes a bot a
// new bot dialog can start from: purpose line, abilities, connectors and schedules (turned off).
//
// GOrca-only RPCs:
//   - bots.templates.list    — the whole catalog grouped in category order (extension method).
//   - bots.templates.suggest — catalogued Orca method, implemented as a local ranked search over
//     this catalog (query words must all match; empty query returns the whole catalog).

import (
	"encoding/json"
	"sort"
	"strings"
)

// BotTemplateSchedule is one schedule a template suggests, made turned off.
type BotTemplateSchedule struct {
	ID     string `json:"id"`
	When   string `json:"when"`
	What   string `json:"what"`
	RRule  string `json:"rrule"`
	Prompt string `json:"prompt"`
}

// BotTemplateEvent is an event automation a template offers in its first chat.
type BotTemplateEvent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Event  string `json:"event"`
	Prompt string `json:"prompt"`
}

// BotTemplate is one entry of the built-in catalog, matching Orca's BotTemplate shape.
type BotTemplate struct {
	ID         string                `json:"id"`
	Category   string                `json:"category"`
	Name       string                `json:"name"`
	Line       string                `json:"line"`
	FirstChat  string                `json:"firstChat"`
	Mascot     string                `json:"mascot"`
	Watches    string                `json:"watches"`
	Does       string                `json:"does"`
	Reports    string                `json:"reports"`
	Connectors []string              `json:"connectors"`
	Schedules  []BotTemplateSchedule `json:"schedules"`
	Events     []BotTemplateEvent    `json:"events"`
	Skills     []string              `json:"skills"`
	NeedsSetup string                `json:"needsSetup,omitempty"`
	Example    [2]string             `json:"example"`
}

// botTemplateCategory is one category group in the catalog, in display order.
type botTemplateCategory struct {
	Category string `json:"category"`
	Label    string `json:"label"`
}

var botTemplateCategories = []botTemplateCategory{
	{Category: "coding", Label: "Coding"},
	{Category: "releases", Label: "Releases & CI"},
	{Category: "support", Label: "Support & triage"},
	{Category: "planning", Label: "Planning & docs"},
	{Category: "ops", Label: "Ops"},
	{Category: "personal", Label: "Personal assistant"},
}

// botTemplateCategoryLabels maps a category key to its product label.
var botTemplateCategoryLabels = func() map[string]string {
	m := make(map[string]string, len(botTemplateCategories))
	for _, c := range botTemplateCategories {
		m[c.Category] = c.Label
	}
	return m
}()

var botTemplateCatalog = []BotTemplate{
	{
		ID:         "pr-review",
		Category:   "coding",
		Name:       "Pull request review",
		Line:       "Reviews pull requests you’re asked to review and lists risky changes.",
		FirstChat:  `Asks which repos to cover, then reviews the open pull requests waiting on your review and posts its findings here, with file and line. It doesn’t comment on GitHub until you say it can.`,
		Mascot:     "B1",
		Watches:    "Pull requests waiting on your review, in the repos you pick",
		Does:       "Reviews each one and lists risky changes and missing tests, with file and line.",
		Reports:    "Here, when a review is requested",
		Connectors: []string{"github"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "review-requested", Name: "When you’re asked to review a pull request: review it and post here",
			Source: "github", Event: "review_requested",
			Prompt: `A pull request is waiting on my owner’s review. Review it with the pr-review-checklist skill and post the findings here, with file and line. Don’t comment on GitHub unless my owner said I can.`,
		}},
		Skills: []string{"pr-review-checklist"},
		Example: [2]string{
			"#4121: the retry counter is never reset, so a second outage stops retries.",
			"No test covers the new timeout path.",
		},
	},
	{
		ID:         "bug-investigation",
		Category:   "coding",
		Name:       "Bug investigation",
		Line:       "Reproduces a reported bug and finds where it starts.",
		FirstChat:  `Give it a bug report or an issue link. It starts an agent in a new workspace that writes down how to reproduce it, then reports the cause. It writes a fix only after you agree.`,
		Mascot:     "H1",
		Watches:    "Bug reports you hand it, and Linear issues assigned to you",
		Does:       "Reproduces the bug in a new workspace, finds where it starts, and proposes a fix.",
		Reports:    "Here, when it has a repro and a cause",
		Connectors: []string{"github", "linear"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "linear-assigned", Name: "When a Linear issue is assigned to you: investigate it",
			Source: "linear", Event: "assigned",
			Prompt: `A Linear issue was assigned to my owner. If it is a bug, reproduce it with the bug-reproduction skill in a new workspace and report the steps and the cause here. Don’t start a fix until my owner agrees.`,
		}},
		Skills: []string{"bug-reproduction"},
		Example: [2]string{
			"Reproduced ORC-640 on Windows: paste drops the last line when it has no newline.",
			"Cause: the paste end marker goes out before the final chunk. Start a fix?",
		},
	},
	{
		ID:         "dependency-updates",
		Category:   "coding",
		Name:       "Dependency updates",
		Line:       "Checks for outdated and vulnerable packages and proposes upgrades.",
		FirstChat:  `Lists outdated and vulnerable packages in a repo you pick, most urgent first. After you agree, an agent opens one pull request per group.`,
		Mascot:     "M1",
		Watches:    "Packages in the repos you pick",
		Does:       "Lists advisories and outdated packages, most urgent first; upgrades one group per pull request once agreed.",
		Reports:    "Here, Mondays at 9 AM",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-check", When: "Mondays at 9 AM", What: "New advisories and major versions",
			RRule:  "0 9 * * 1",
			Prompt: `Check the repos my owner picked for new security advisories and new major versions since last week. List them here, most urgent first, grouped the way the dependency-upgrade skill says.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"dependency-upgrade"},
		Example: [2]string{
			"1 advisory: http-client 6.19 has a high-severity fix in 6.21.",
			"4 minor upgrades can go in one pull request.",
		},
	},
	{
		ID:         "unreviewed-work",
		Category:   "coding",
		Name:       "Unreviewed agent work",
		Line:       "A daily list of finished agent work nobody has looked at yet.",
		FirstChat:  `Lists workspaces whose agent finished with changes you haven’t reviewed or turned into a pull request. Orca already tells you when an agent is waiting on you; this covers what’s done.`,
		Mascot:     "K2",
		Watches:    "Your Orca workspaces",
		Does:       "Lists workspaces whose agent finished with changes nobody reviewed or opened a pull request for.",
		Reports:    "Here, weekdays at 9 AM",
		Connectors: []string{},
		Schedules: []BotTemplateSchedule{{
			ID: "daily-list", When: "Weekdays at 9 AM", What: "Finished work waiting for review",
			RRule:  "0 9 * * 1-5",
			Prompt: `List my owner’s workspaces whose agent finished with changes that have no pull request and no review yet, with the size of each diff and when it finished. Judge folder workspaces by activity only.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{},
		Example: [2]string{
			"mobile-pairing finished yesterday with a 340-line diff, no pull request.",
			"2 more finished this week.",
		},
	},
	{
		ID:         "workspace-cleanup",
		Category:   "coding",
		Name:       "Workspace cleanup",
		Line:       "Finds finished or abandoned workspaces and offers to remove them.",
		FirstChat:  `Lists workspaces whose pull request merged or that haven’t changed in two weeks, with any uncommitted changes. It removes only the ones you pick.`,
		Mascot:     "J1",
		Watches:    "Your Orca workspaces and their pull requests",
		Does:       "Lists workspaces that are done or abandoned, with uncommitted changes; removes only the ones you pick.",
		Reports:    "Here, Fridays at 4 PM",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-list", When: "Fridays at 4 PM", What: "Workspaces ready to remove",
			RRule:  "0 16 * * 5",
			Prompt: `List my owner’s workspaces that look done or abandoned, using the workspace-hygiene skill, with anything uncommitted or unpushed. Remove nothing until my owner picks.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"workspace-hygiene"},
		Example: [2]string{
			"6 workspaces are done: their pull requests merged this week.",
			"2 folders haven’t changed since Oct 20.",
		},
	},
	{
		ID:         "security-check",
		Category:   "coding",
		Name:       "Security check",
		Line:       "Looks at merged changes for leaked secrets and risky code.",
		FirstChat:  `Reviews last week’s merged pull requests in a repo you pick and lists anything that needs a second look, with file and line.`,
		Mascot:     "N1",
		Watches:    "Merged pull requests in the repos you pick",
		Does:       "Checks them for leaked secrets, injection, missing auth and unsafe defaults.",
		Reports:    "Here, Mondays at 9 AM and when a pull request merges",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-review", When: "Mondays at 9 AM", What: "The week’s merged changes",
			RRule:  "0 9 * * 1",
			Prompt: `Review last week’s merged pull requests in the repos my owner picked with the security-checklist skill. List anything that needs a second look, with file and line, or say nothing was found.`,
		}},
		Events: []BotTemplateEvent{{
			ID: "pr-merged", Name: "When a pull request merges: check it",
			Source: "github", Event: "pr_merged",
			Prompt: `A pull request merged. Check it with the security-checklist skill and post anything that needs a second look here, with file and line. Stay quiet if nothing does.`,
		}},
		Skills: []string{"security-checklist"},
		Example: [2]string{
			"#4133 logs the full request headers, including the auth token.",
			"Nothing else this week.",
		},
	},
	{
		ID:         "release",
		Category:   "releases",
		Name:       "Release readiness",
		Line:       "Tracks what’s blocking the next release.",
		FirstChat:  `Keeps a short readiness list: failing checks, pull requests waiting for review, open blockers.`,
		Mascot:     "D1",
		Watches:    "Pull requests, checks and workspaces",
		Does:       "Keeps a short readiness list: failing checks, pull requests waiting for review, open blockers.",
		Reports:    "Here, weekday mornings",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "readiness-list", When: "Weekdays at 9 AM", What: "Readiness list",
			RRule:  "0 9 * * 1-5",
			Prompt: `Update the release readiness list with the release-readiness skill: failing checks, pull requests waiting for review, open blockers. Lead with blocked or ready.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"release-readiness"},
		Example: [2]string{
			"1.5 is blocked by one failing check: typecheck on #4121.",
			"Two pull requests still need a review: #4108, #4130.",
		},
	},
	{
		ID:         "release-notes",
		Category:   "releases",
		Name:       "Release notes",
		Line:       "Drafts the next release’s notes from merged pull requests.",
		FirstChat:  `Finds the last release tag and drafts notes in three groups: new, fixed, changed. You edit them here.`,
		Mascot:     "E1",
		Watches:    "Pull requests merged since the last release",
		Does:       "Drafts release notes for users in three groups: new, fixed, changed.",
		Reports:    "Here, when you ask",
		Connectors: []string{"github"},
		Schedules:  []BotTemplateSchedule{},
		Events:     []BotTemplateEvent{},
		Skills:     []string{"release-notes-style"},
		Example: [2]string{
			"Draft for 1.5: 4 new, 9 fixed, 2 changed.",
			"Biggest change: bots can share skills.",
		},
	},
	{
		ID:         "ci-failures",
		Category:   "releases",
		Name:       "CI failures",
		Line:       "Explains failed checks and keeps a list of flaky ones.",
		FirstChat:  `Reads the last two weeks of check runs and lists the flaky ones, then explains each failing check on your open pull requests. It starts a fix only after you agree.`,
		Mascot:     "G1",
		Watches:    "Check runs in the repos you pick",
		Does:       "Tells flaky checks from real failures, explains each failure, and keeps a list of flaky checks.",
		Reports:    "Here, Mondays at 9 AM and when a check fails",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "flaky-list", When: "Mondays at 9 AM", What: "Flaky checks",
			RRule:  "0 9 * * 1",
			Prompt: `Read the last week of check runs in the repos my owner picked and update the list of flaky checks with the ci-failure-triage skill, worst first.`,
		}},
		Events: []BotTemplateEvent{{
			ID: "check-failed", Name: "When a check fails: say whether it’s flaky or real",
			Source: "github", Event: "ci_failed",
			Prompt: `A check failed. If it isn’t on a branch my owner cares about, stop without posting. Otherwise sort it with the ci-failure-triage skill and post whether it is real, flaky or infrastructure, with the cause.`,
		}},
		Skills:     []string{"ci-failure-triage"},
		NeedsSetup: "GitHub can’t filter failures by branch yet, so the bot looks at every failure in the repo and skips the ones that don’t matter. Each one costs a turn.",
		Example: [2]string{
			"#4130 typecheck: a renamed export, two call sites missed. Fix is one commit.",
			"Flakiest this week: terminal-resize test, 4 of 30 runs.",
		},
	},
	{
		ID:         "deploy-watch",
		Category:   "releases",
		Name:       "Deploy watch",
		Line:       "Posts what changed in each deploy and flags failed ones.",
		FirstChat:  `Gives you an automation address for your deploy tool to call, then summarizes each deploy from the pull requests it shipped.`,
		Mascot:     "I1",
		Watches:    "Calls from your deploy tool",
		Does:       "Summarizes each deploy from the pull requests it shipped, and flags failed ones.",
		Reports:    "Here, after each deploy",
		Connectors: []string{"github"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "deploy-called", Name: "When your deploy tool calls: summarize the deploy",
			Source: "webhook", Event: "call",
			Prompt: `The deploy tool called. Read what it sent, find the pull requests this deploy shipped, and post a short summary here. Lead with a failure if it failed.`,
		}},
		Skills:     []string{},
		NeedsSetup: "No deploy-tool connector: you add the automation’s address to your deploy tool by hand.",
		Example: [2]string{
			"Production deploy 14:02: 5 pull requests, including the relay retry fix.",
			"Staging deploy failed at migrate: column already exists.",
		},
	},
	{
		ID:         "support",
		Category:   "support",
		Name:       "Support triage",
		Line:       "Keeps a list of questions nobody has answered.",
		FirstChat:  `Lists unanswered questions in the Slack channels you pick, with links, and notes which already have an issue.`,
		Mascot:     "A1",
		Watches:    "Slack channels you pick",
		Does:       "Lists unanswered questions with links, and notes which already have a Linear issue.",
		Reports:    "Here, every 2 hours on weekdays",
		Connectors: []string{"slack", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "unanswered", When: "Weekdays, every 2 hours from 9 AM to 5 PM", What: "Unanswered questions",
			RRule:  "0 9-17/2 * * 1-5",
			Prompt: `List new questions nobody has answered in the Slack channels my owner picked, oldest first, with links. Note which already have an issue.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"issue-triage"},
		Example: [2]string{
			"3 new questions in #help since 11 AM. Oldest: SSH remote keeps disconnecting, 2 hours.",
			"“Can I export a bot?” already has SUP-212.",
		},
	},
	{
		ID:         "feedback",
		Category:   "support",
		Name:       "Feedback digest",
		Line:       "Turns feedback into a weekly list of themes.",
		FirstChat:  `Groups the last month of feedback in the channels you pick into themes, with counts and quotes.`,
		Mascot:     "F1",
		Watches:    "Slack feedback channels",
		Does:       "Groups feedback into themes with quotes and counts, and links existing Linear issues.",
		Reports:    "Here, Mondays at 9 AM",
		Connectors: []string{"slack", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-themes", When: "Mondays at 9 AM", What: "Themes of the week",
			RRule:  "0 9 * * 1",
			Prompt: `Group last week’s feedback in the channels my owner picked into themes with the feedback-themes skill, biggest first.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"feedback-themes"},
		Example: [2]string{
			"Top theme: pasting in the Windows terminal, 7 people, linked ORC-640.",
			"New this week: 3 people asked to export a bot.",
		},
	},
	{
		ID:         "bug-intake",
		Category:   "support",
		Name:       "Bug report intake",
		Line:       "Turns bug reports in Slack into tracked issues with repro steps.",
		FirstChat:  `Reads the channel you pick and drafts an issue for each new bug report. It files them only after you approve.`,
		Mascot:     "Q1",
		Watches:    "The Slack channel where bugs are reported",
		Does:       "Drafts a Linear issue with repro steps for each bug report; files it once approved.",
		Reports:    "Here, when a bug is reported",
		Connectors: []string{"slack", "linear"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "bug-posted", Name: "When someone posts in your bugs channel: draft an issue",
			Source: "slack", Event: "message",
			Prompt: `Someone posted in the bugs channel. If it reports a bug, draft an issue with the issue-triage skill: title, steps, expected and actual result, and any likely duplicate. Post the draft here; file it only after my owner approves.`,
		}},
		Skills: []string{"issue-triage"},
		Example: [2]string{
			"Drafted: “Terminal freezes after sleep on macOS 27”, steps from the thread.",
			"Possible duplicate of ORC-702.",
		},
	},
	{
		ID:         "issue-triage",
		Category:   "support",
		Name:       "GitHub issue triage",
		Line:       "Labels new issues, finds duplicates and asks for missing details.",
		FirstChat:  `Goes through the last week of new issues in a repo you pick and proposes labels and duplicates here.`,
		Mascot:     "R3",
		Watches:    "New issues in the repos you pick",
		Does:       "Proposes labels and duplicates, and lists missing details, for each new issue.",
		Reports:    "Here, when an issue is opened",
		Connectors: []string{"github"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "issue-opened", Name: "When an issue is opened: propose labels and duplicates",
			Source: "github", Event: "issue_opened",
			Prompt: `An issue was opened. Triage it with the issue-triage skill and post the proposed labels, likely duplicate and missing details here. Change nothing on GitHub unless my owner said I can.`,
		}},
		Skills: []string{"issue-triage"},
		Example: [2]string{
			"#2210: bug, windows, duplicate of #2188.",
			"#2214 has no version or steps. Ask for them?",
		},
	},
	{
		ID:         "briefing",
		Category:   "planning",
		Name:       "Project briefing",
		Line:       "A weekly brief on the projects you pick.",
		FirstChat:  `Writes what changed, what’s blocked and what needs a decision for the projects you pick.`,
		Mascot:     "G1",
		Watches:    "Linear projects and GitHub repos",
		Does:       "Writes what changed, what’s blocked and what needs a decision.",
		Reports:    "Here, Fridays at 3 PM",
		Connectors: []string{"github", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-brief", When: "Fridays at 3 PM", What: "The brief",
			RRule:  "0 15 * * 5",
			Prompt: `Write this week’s brief on the projects my owner picked with the status-brief skill: changed, blocked, needs a decision.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"status-brief"},
		Example: [2]string{
			"Mobile v2: 6 issues closed, 2 waiting on design.",
			"Needs a decision: ORC-902, push permission copy.",
		},
	},
	{
		ID:         "docs-upkeep",
		Category:   "planning",
		Name:       "Docs upkeep",
		Line:       "Flags docs that no longer match merged code.",
		FirstChat:  `Reads last week’s merged pull requests and lists docs pages that now say something wrong.`,
		Mascot:     "L2",
		Watches:    "Merged pull requests and the docs in the repos you pick",
		Does:       "Lists docs pages that no longer match what merged, with the line that is now wrong.",
		Reports:    "Here, Wednesdays at 10 AM",
		Connectors: []string{"github"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-docs", When: "Wednesdays at 10 AM", What: "Docs to update",
			RRule:  "0 10 * * 3",
			Prompt: `Read last week’s merged pull requests in the repos my owner picked and list docs pages that now say something wrong, with the page, the line and what changed.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{},
		Example: [2]string{
			"docs/remote.md still says SSH needs a restart; #4108 removed that.",
			"1 more page mentions the old setting name.",
		},
	},
	{
		ID:         "spec-drafts",
		Category:   "planning",
		Name:       "Spec drafting",
		Line:       "Turns a discussion into a short spec you can share.",
		FirstChat:  `Give it a Slack thread or a doc. It drafts a one-page spec and asks about anything left open.`,
		Mascot:     "T1",
		Watches:    "Slack threads and docs you hand it",
		Does:       "Drafts a one-page spec: problem, decision, scope, open questions.",
		Reports:    "Here, when you ask",
		Connectors: []string{"slack", "google"},
		Schedules:  []BotTemplateSchedule{},
		Events:     []BotTemplateEvent{},
		Skills:     []string{"spec-format"},
		Example: [2]string{
			"Draft: “Bot sharing v2”. 3 decisions, 2 open questions.",
			"Saved to your Drive as a doc.",
		},
	},
	{
		ID:         "backlog-cleanup",
		Category:   "planning",
		Name:       "Backlog cleanup",
		Line:       "Finds stale, duplicate and unowned issues.",
		FirstChat:  `Lists issues untouched for 60 days, likely duplicates and issues with no owner, for a team you pick.`,
		Mascot:     "P3",
		Watches:    "Linear issues for the team you pick",
		Does:       "Lists stale issues, likely duplicates and issues with no owner.",
		Reports:    "Here, on the 1st of each month",
		Connectors: []string{"linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "monthly-list", When: "1st of each month at 9 AM", What: "Cleanup list",
			RRule:  "0 9 1 * *",
			Prompt: `List the team’s Linear issues untouched for 60 days, likely duplicates (using the issue-triage skill) and issues with no owner. Change nothing until my owner says so.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"issue-triage"},
		Example: [2]string{
			"14 issues untouched since August.",
			"ORC-511 and ORC-688 look like the same bug.",
		},
	},
	{
		ID:         "incident-notes",
		Category:   "ops",
		Name:       "Incident notes",
		Line:       "Keeps a timeline in an incident channel and drafts the write-up.",
		FirstChat:  `Follows the incident channel you pick and its threads, keeps a timestamped timeline, and drafts a blameless write-up when it’s over.`,
		Mascot:     "H2",
		Watches:    "The incident channel you pick, and its threads",
		Does:       "Keeps a timestamped timeline, then drafts a blameless write-up.",
		Reports:    "Here, during and after an incident",
		Connectors: []string{"slack"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "incident-posted", Name: "When someone posts in an incident channel: add it to the timeline",
			Source: "slack", Event: "message",
			Prompt: `Someone posted in the incident channel. Add what matters to the timeline with the incident-timeline skill, and read the thread it starts too. Post only when the timeline changes.`,
		}},
		Skills: []string{"incident-timeline"},
		Example: [2]string{
			"14:02 alert fired; 14:09 rollback started; 14:21 errors back to normal.",
			"Write-up draft ready.",
		},
	},
	{
		ID:         "oncall-handoff",
		Category:   "ops",
		Name:       "On-call handoff",
		Line:       "A weekly summary of alerts, incidents and open follow-ups.",
		FirstChat:  `Reads your alert channel and incident issues from the past week and writes the handoff.`,
		Mascot:     "B1",
		Watches:    "Your alert channel and incident issues",
		Does:       "Summarizes the week’s alerts and incidents, and lists open follow-ups.",
		Reports:    "Here, Fridays at 4 PM",
		Connectors: []string{"slack", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "weekly-handoff", When: "Fridays at 4 PM", What: "Handoff",
			RRule:  "0 16 * * 5",
			Prompt: `Write the on-call handoff for the past week: alerts by count, incidents with a one-line summary each, and open follow-ups with owners.`,
		}},
		Events:     []BotTemplateEvent{},
		Skills:     []string{"incident-timeline"},
		NeedsSetup: "No paging-tool connector: it reads alerts only where they’re posted in Slack.",
		Example: [2]string{
			"12 alerts, 2 incidents. Disk alert on cell-3 fired 5 times.",
			"3 follow-ups still open.",
		},
	},
	{
		ID:         "followup",
		Category:   "personal",
		Name:       "Replies you owe",
		Line:       "Reminds you of replies you still owe.",
		FirstChat:  `Finds questions to you with no reply, and things you said you’d do, in Slack threads and issue comments.`,
		Mascot:     "E1",
		Watches:    "Slack threads and Linear comments",
		Does:       "Finds questions to you with no reply, and things you said you’d do.",
		Reports:    "Here, daily at 4 PM",
		Connectors: []string{"slack", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "daily-owed", When: "Daily at 4 PM", What: "What you still owe",
			RRule:  "0 16 * * *",
			Prompt: `Find questions to my owner with no reply, and things my owner said they’d do, in Slack threads and Linear comments. Oldest first, with links.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{},
		Example: [2]string{
			"You told a teammate “I’ll check tomorrow” in #design, 2 days ago.",
			"ORC-881 has a question for you from yesterday.",
		},
	},
	{
		ID:         "standup",
		Category:   "personal",
		Name:       "Daily standup notes",
		Line:       "What you and your agents did yesterday, and what’s next.",
		FirstChat:  `Writes yesterday’s notes from your workspaces, merged pull requests and moved issues. You copy them where your team reads them.`,
		Mascot:     "O1",
		Watches:    "Your workspaces, pull requests and issues",
		Does:       "Writes yesterday’s notes and today’s plan.",
		Reports:    "Here, weekdays at 9 AM",
		Connectors: []string{"github", "linear"},
		Schedules: []BotTemplateSchedule{{
			ID: "daily-notes", When: "Weekdays at 9 AM", What: "Standup notes",
			RRule:  "0 9 * * 1-5",
			Prompt: `Write my owner’s standup notes with the status-brief skill: what they and their agents did yesterday (workspaces, merged pull requests, moved issues) and what is next.`,
		}},
		Events: []BotTemplateEvent{},
		Skills: []string{"status-brief"},
		Example: [2]string{
			"Yesterday: merged #4121, relay retry. Agents finished 2 workspaces.",
			"Today: ORC-702, review #4130.",
		},
	},
	{
		ID:         "email-digest",
		Category:   "personal",
		Name:       "Email digest",
		Line:       "Twice a day, the emails that need a reply from you.",
		FirstChat:  `Reads today’s inbox and lists emails that need your reply, newest first. It never sends email.`,
		Mascot:     "I1",
		Watches:    "Your inbox",
		Does:       "Lists emails that need a reply from you, newest first. Never sends email.",
		Reports:    "Here, weekdays at 9 AM and 2 PM",
		Connectors: []string{"google"},
		Schedules: []BotTemplateSchedule{
			{
				ID: "morning", When: "Weekdays at 9 AM", What: "Emails that need you",
				RRule:  "0 9 * * 1-5",
				Prompt: `List emails since yesterday afternoon that need a reply from my owner, newest first, one line each. Skip newsletters and notifications. Never send email.`,
			},
			{
				ID: "afternoon", When: "Weekdays at 2 PM", What: "Emails that need you",
				RRule:  "0 14 * * 1-5",
				Prompt: `List emails since this morning that need a reply from my owner, newest first, one line each. Skip newsletters and notifications. Never send email.`,
			},
		},
		Events: []BotTemplateEvent{},
		Skills: []string{},
		Example: [2]string{
			"2 need a reply: the security review date, and an invoice question.",
			"14 newsletters skipped.",
		},
	},
	{
		ID:         "meeting-prep",
		Category:   "personal",
		Name:       "Meeting prep",
		Line:       "Before each meeting, the issues, pull requests and docs it’s about.",
		FirstChat:  `Looks at today’s calendar and writes a short prep note for each meeting.`,
		Mascot:     "S2",
		Watches:    "Your calendar",
		Does:       "Before each meeting, lists the issues, pull requests and docs it is about.",
		Reports:    "Here, before each meeting",
		Connectors: []string{"google", "github", "linear"},
		Schedules:  []BotTemplateSchedule{},
		Events: []BotTemplateEvent{{
			ID: "meeting-soon", Name: "15 minutes before a meeting: prep note",
			Source: "calendar", Event: "starting_soon",
			Prompt: `A meeting starts in 15 minutes. Write a short prep note: who is in it, and the issues, pull requests and docs it is about, with links.`,
		}},
		Skills: []string{},
		Example: [2]string{
			"Mobile sync at 11: ORC-902 needs a decision; #4130 is waiting on you.",
			"Doc: “Push permission copy”.",
		},
	},
}

// botTemplates returns a copy of the catalog in category order (the catalog is already ordered).
func botTemplates() []BotTemplate {
	out := make([]BotTemplate, len(botTemplateCatalog))
	copy(out, botTemplateCatalog)
	return out
}

// botTemplateByID finds one template by id; nil when not in this host's catalog.
func botTemplateByID(id string) *BotTemplate {
	for i := range botTemplateCatalog {
		if botTemplateCatalog[i].ID == id {
			t := botTemplateCatalog[i]
			return &t
		}
	}
	return nil
}

type botTemplateGroup struct {
	Category  string        `json:"category"`
	Label     string        `json:"label"`
	Templates []BotTemplate `json:"templates"`
}

// botTemplateGroups is the catalog in its category order, grouped for the gallery.
func botTemplateGroups() []botTemplateGroup {
	groups := make([]botTemplateGroup, 0, len(botTemplateCategories))
	for _, c := range botTemplateCategories {
		g := botTemplateGroup{Category: c.Category, Label: c.Label, Templates: []BotTemplate{}}
		for _, t := range botTemplateCatalog {
			if t.Category == c.Category {
				g.Templates = append(g.Templates, t)
			}
		}
		groups = append(groups, g)
	}
	return groups
}

// botsTemplatesList answers bots.templates.list: the catalog, both grouped and flat.
func (s *runtimeServer) botsTemplatesList() any {
	return map[string]any{
		"groups":    botTemplateGroups(),
		"templates": botTemplates(),
	}
}

// botsTemplatesSuggest answers bots.templates.suggest: a local ranked search over the catalog.
// Parameters are optional: {"query": "words"} (or null / {}). An empty query returns the whole
// catalog in category order; every query word must appear in the template's searchable text.
func (s *runtimeServer) botsTemplatesSuggest(raw json.RawMessage) (any, error) {
	var p struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, botErr("invalid_argument", "The template query is {query?}")
		}
	}
	query := strings.ToLower(strings.TrimSpace(p.Query))
	if query == "" {
		return map[string]any{"templates": botTemplates()}, nil
	}
	words := strings.Fields(query)
	type ranked struct {
		t     BotTemplate
		score int
		order int
	}
	var hits []ranked
	for i, t := range botTemplateCatalog {
		hay := strings.ToLower(strings.Join([]string{
			t.Name, t.Line, t.Category, botTemplateCategoryLabels[t.Category],
			strings.Join(t.Connectors, " "), strings.Join(t.Skills, " "),
			t.Does, t.Watches, t.FirstChat,
		}, " "))
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		name := strings.ToLower(t.Name)
		score := 0
		if name == query {
			score += 100
		}
		if strings.Contains(name, query) {
			score += 50
		}
		for _, w := range words {
			if strings.Contains(name, w) {
				score += 20
			}
			if strings.Contains(strings.ToLower(t.Line), w) {
				score += 10
			}
			if strings.Contains(strings.ToLower(t.Does), w) || strings.Contains(strings.ToLower(t.Watches), w) {
				score += 5
			}
			if strings.Contains(strings.ToLower(t.Category), w) ||
				strings.Contains(strings.ToLower(botTemplateCategoryLabels[t.Category]), w) ||
				strings.Contains(strings.ToLower(strings.Join(t.Connectors, " ")), w) ||
				strings.Contains(strings.ToLower(strings.Join(t.Skills, " ")), w) {
				score += 3
			}
		}
		// Every word in the name is a stronger match than one scattered across prose.
		hits = append(hits, ranked{t: t, score: score, order: i})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].order < hits[j].order
	})
	if p.Limit > 0 && len(hits) > p.Limit {
		hits = hits[:p.Limit]
	}
	out := make([]BotTemplate, len(hits))
	for i, h := range hits {
		out[i] = h.t
	}
	return map[string]any{"templates": out}, nil
}
