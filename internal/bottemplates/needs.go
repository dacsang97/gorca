package bottemplates

// Event is something a template can react to once its connector is set up. It is only offered:
// nothing is created from it until the owner writes the automation.
type Event struct{ Name, Source, Event string }

// Needs is what a template asks of the connectors GOrca has (GitHub, Discord and webhooks): which
// it uses, the events it can react to, and, when it needs more than creating the bot, what.
type Needs struct {
	Connectors []string
	Events     []Event
	Setup      string
}

// Sources are the connectors the template uses or reacts to, once each, in the order it names them.
func (n Needs) Sources() []string {
	var out []string
	add := func(s string) {
		for _, have := range out {
			if have == s {
				return
			}
		}
		out = append(out, s)
	}
	for _, c := range n.Connectors {
		add(c)
	}
	for _, e := range n.Events {
		add(e.Source)
	}
	return out
}

// Needs is the template's connectors and setup; a template with none answers the zero value.
func (t Template) Needs() Needs { return needs[t.ID] }

var needs = map[string]Needs{
	"pr-review":          {Connectors: []string{"github"}, Events: []Event{{Name: "When you’re asked to review a pull request: review it and post here", Source: "github", Event: "review_requested"}}},
	"bug-investigation":  {Connectors: []string{"github"}},
	"dependency-updates": {Connectors: []string{"github"}},
	"workspace-cleanup":  {Connectors: []string{"github"}},
	"security-check":     {Connectors: []string{"github"}, Events: []Event{{Name: "When a pull request merges: check it", Source: "github", Event: "pr_merged"}}},
	"release":            {Connectors: []string{"github"}},
	"release-notes":      {Connectors: []string{"github"}},
	"ci-failures":        {Connectors: []string{"github"}, Events: []Event{{Name: "When a check fails: say whether it’s flaky or real", Source: "github", Event: "ci_failed"}}, Setup: "GitHub can’t filter failures by branch yet, so the bot looks at every failure in the repo and skips the ones that don’t matter. Each one costs a turn."},
	"deploy-watch":       {Connectors: []string{"github"}, Events: []Event{{Name: "When your deploy tool calls: summarize the deploy", Source: "webhook", Event: "call"}}, Setup: "No deploy-tool connector: you add the automation’s address to your deploy tool by hand."},
	"issue-triage":       {Connectors: []string{"github"}, Events: []Event{{Name: "When an issue is opened: propose labels and duplicates", Source: "github", Event: "issue_opened"}}},
	"briefing":           {Connectors: []string{"github"}},
	"docs-upkeep":        {Connectors: []string{"github"}},
	"oncall-handoff":     {Setup: "No paging-tool connector: it reads alerts only where they’re posted in Discord."},
	"standup":            {Connectors: []string{"github"}},
}
