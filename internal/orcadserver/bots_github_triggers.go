package orcadserver

// GitHub event rules for bot automations (P7): Orca's `--on "github.<event> in=... subject=..."`
// grammar and trigger shape, checked for what a local gh poller can hear. A rule must say where to
// listen (a pull request or issue with subject=, a repository with in=, a workflow run with run=),
// except mentions and review requests, which come from the owner's notifications.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// githubEventKinds is Orca's list (AUTOMATION_EVENT_KINDS.github).
var githubEventKinds = []string{
	"issue_opened", "pr_opened", "pr_pushed", "pr_merged", "comment", "review_comment", "review",
	"mentioned", "review_requested", "assigned", "ci_failed", "ci_passed", "ci_finished",
	"pr_conflicted", "pr_closed", "pr_ready", "labeled", "issue_closed", "deploy_finished",
	"security_alert", "workflow_finished",
}

// What GitHub itself reports about a pull request or a run: nobody asked, so who did it is not
// checked (Orca: "What GitHub itself reports starts a rule whoever caused it").
var githubStateEvents = map[string]bool{
	"ci_failed": true, "ci_passed": true, "ci_finished": true, "pr_conflicted": true,
	"pr_merged": true, "pr_closed": true, "workflow_finished": true,
}

// Heard on one pull request (subject=) by its GraphQL poll.
var githubPREvents = map[string]bool{
	"ci_failed": true, "ci_passed": true, "ci_finished": true, "pr_conflicted": true, "pr_pushed": true,
	"pr_ready": true, "review": true, "review_comment": true,
}

// Heard on a repository (in=) by its REST lists, or on one issue or pull request (subject=).
var githubRepoEvents = map[string]bool{
	"issue_opened": true, "pr_opened": true, "issue_closed": true, "labeled": true, "assigned": true,
}

// Heard either way: on one pull request or issue (subject=), or anywhere in a repository (in=).
var githubEitherEvents = map[string]bool{"pr_merged": true, "pr_closed": true, "comment": true}

// From the owner's notifications: anywhere, or narrowed with in=.
var githubNotificationEvents = map[string]bool{"mentioned": true, "review_requested": true}

const maxGithubTriggers = 20

type githubTrigger struct {
	ID           string            `json:"id"`
	Source       string            `json:"source"`
	Event        string            `json:"event"`
	In           []string          `json:"in,omitempty"`
	TextContains string            `json:"textContains,omitempty"`
	Label        string            `json:"label,omitempty"`
	Run          string            `json:"run,omitempty"`
	Subject      string            `json:"subject,omitempty"`
	From         []string          `json:"from,omitempty"`
	ExceptFrom   []string          `json:"exceptFrom,omitempty"`
	FromOwner    bool              `json:"fromOwner,omitempty"`
	Names        map[string]string `json:"names,omitempty"`
}

var (
	ghRepoText    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	ghSubjectText = regexp.MustCompile(`^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#([0-9]+)$`)
	ghPRLink      = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/(?:pull|issues)/([0-9]+)/?(?:[#?].*)?$`)
	ghRepoLink    = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
	ghRunLink     = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/actions/runs/([0-9]+)/?(?:[#?].*)?$`)
	ghLoginText   = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	// Within a quoted value only \", \\ and \! escape the next character.
	onToken        = regexp.MustCompile(`([a-z-]+)="((?:[^"\\]|\\.)*)"|(\S+)`)
	onQuotedStart  = regexp.MustCompile(`^[a-z-]+="`)
	onQuotedEscape = regexp.MustCompile(`\\(["\\!])`)
)

// githubRepoOf is "owner/name" from that or a repository link; "" when it is neither.
func githubRepoOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := ghRepoLink.FindStringSubmatch(raw); m != nil {
		raw = m[1]
	}
	if !ghRepoText.MatchString(raw) || strings.Contains(raw, "..") {
		return ""
	}
	return raw
}

// githubSubjectOf is "owner/name#n" from that or a pull request or issue link.
func githubSubjectOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := ghPRLink.FindStringSubmatch(raw); m != nil {
		raw = m[1] + "#" + m[2]
	}
	m := ghSubjectText.FindStringSubmatch(raw)
	if m == nil || strings.Contains(m[1], "..") {
		return ""
	}
	if n, err := strconv.Atoi(m[2]); err != nil || n <= 0 {
		return ""
	}
	return raw
}

func splitSubject(subject string) (repo string, number int) {
	m := ghSubjectText.FindStringSubmatch(subject)
	if m == nil {
		return "", 0
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n
}

func onInvalid(msg string) *orcarpc.RPCError { return rpcError("invalid_argument", msg) }

// parseGithubOnSpec reads one --on value in Orca's grammar.
func parseGithubOnSpec(spec string) (githubTrigger, *orcarpc.RPCError) {
	var t githubTrigger
	locs := onToken.FindAllStringSubmatchIndex(spec, -1)
	if len(locs) == 0 {
		return t, onInvalid("--on needs an event such as github.pr_merged")
	}
	type entry struct{ key, value, written string }
	var head string
	var entries []entry
	for i, loc := range locs {
		if loc[0] > 0 && !strings.ContainsAny(spec[loc[0]-1:loc[0]], " \t\n") {
			return t, onInvalid(fmt.Sprintf("--on %q needs whitespace between filters.", spec))
		}
		if loc[6] >= 0 {
			word := spec[loc[6]:loc[7]]
			if onQuotedStart.MatchString(word) {
				return t, onInvalid(fmt.Sprintf("--on %q needs a closing double quote for its filter value.", spec))
			}
			if i == 0 {
				head = word
				continue
			}
			k, v, ok := strings.Cut(word, "=")
			if !ok {
				return t, onInvalid(fmt.Sprintf("Unknown filter %q in --on %q. Filters are written key=value.", word, spec))
			}
			entries = append(entries, entry{k, v, word})
			continue
		}
		if i == 0 {
			return t, onInvalid(fmt.Sprintf("--on needs an event such as github.pr_merged, not %q.", spec))
		}
		v := onQuotedEscape.ReplaceAllString(spec[loc[4]:loc[5]], "$1")
		entries = append(entries, entry{spec[loc[2]:loc[3]], v, spec[loc[2]:loc[3]]})
	}
	source, event, _ := strings.Cut(head, ".")
	if source != "github" {
		if source == "slack" || source == "linear" || source == "gmail" || source == "calendar" {
			return t, onInvalid(fmt.Sprintf("%s events need a connector GOrca does not have; only github.* events start automations here.", source))
		}
		return t, onInvalid(fmt.Sprintf("Unknown event %q. Run `orca automations trigger-options` for the events each source has.", head))
	}
	t.Source, t.Event = "github", event
	filters := map[string]string{}
	for _, e := range entries {
		switch e.key {
		case "in", "contains", "subject", "from", "except", "label", "run":
		case "project", "on":
			return t, onInvalid(fmt.Sprintf("--on %q: %s= is not for GitHub events.", spec, e.key))
		default:
			return t, onInvalid(fmt.Sprintf("Unknown filter %q in --on %q. Use in=, contains=, subject=, from=, except=, label= or run=.", e.written, spec))
		}
		if _, dup := filters[e.key]; dup || e.value == "" {
			return t, onInvalid(fmt.Sprintf("--on %q needs one value for %s=.", spec, e.key))
		}
		filters[e.key] = e.value
	}
	if v, ok := filters["in"]; ok {
		t.In = strings.Split(v, ",")
	}
	t.TextContains = filters["contains"]
	t.Label = strings.TrimSpace(filters["label"])
	t.Run = strings.TrimSpace(filters["run"])
	t.Subject = strings.TrimSpace(filters["subject"])
	if v, ok := filters["from"]; ok {
		t.From = strings.Split(v, ",")
	}
	if v, ok := filters["except"]; ok {
		t.ExceptFrom = strings.Split(v, ",")
	}
	return t, nil
}

func normalizeLogins(list []string, what string, allowMe bool) (logins []string, me bool, err *orcarpc.RPCError) {
	seen := map[string]bool{}
	for _, raw := range list {
		v := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(raw), "@"))
		if v == "me" && allowMe {
			me = true
			continue
		}
		if !ghLoginText.MatchString(v) {
			return nil, false, onInvalid(fmt.Sprintf("%s= takes GitHub logins (@name), comma-separated; %q is not one", what, raw))
		}
		if !seen[v] {
			seen[v] = true
			logins = append(logins, v)
		}
	}
	sort.Strings(logins)
	return logins, me, nil
}

// checkGithubTrigger normalizes a rule and checks a local poller can hear it; it sets its id.
func checkGithubTrigger(t *githubTrigger) *orcarpc.RPCError {
	if t.Source != "github" {
		return onInvalid("Only github.*, discord.* and webhook.call events start automations in GOrca; Slack, Linear and Google need connectors it does not have.")
	}
	known := false
	for _, k := range githubEventKinds {
		known = known || k == t.Event
	}
	if !known {
		return onInvalid(fmt.Sprintf("Unknown event \"github.%s\". Run `orca automations trigger-options` for GitHub's events.", t.Event))
	}
	if t.Event == "deploy_finished" || t.Event == "security_alert" {
		return onInvalid(fmt.Sprintf("github.%s is not heard by GOrca's local poller yet.", t.Event))
	}
	var in []string
	for _, r := range t.In {
		repo := githubRepoOf(r)
		if repo == "" {
			return onInvalid(fmt.Sprintf("in= takes repositories as owner/name, comma-separated; %q is not one", r))
		}
		in = append(in, repo)
	}
	sort.Strings(in)
	t.In = slicesCompact(in)
	if t.Subject != "" {
		if t.Subject = githubSubjectOf(t.Subject); t.Subject == "" {
			return onInvalid("subject= takes one pull request or issue: owner/repo#123 or its link")
		}
	}
	if t.Run != "" {
		if m := ghRunLink.FindStringSubmatch(t.Run); m != nil {
			t.In, t.Run = []string{m[1]}, m[2]
		}
		if _, err := strconv.ParseInt(t.Run, 10, 64); err != nil {
			return onInvalid("run= takes a GitHub Actions run link (https://github.com/<owner>/<repo>/actions/runs/<id>)")
		}
		if t.Event != "workflow_finished" {
			return onInvalid("run= is for github.workflow_finished only")
		}
		if len(t.In) != 1 {
			return onInvalid("run= needs the run's repository: pass its link, or one in=")
		}
	}
	if t.Label != "" && t.Event != "labeled" {
		return onInvalid("label= is for github.labeled only")
	}
	from, me, err := normalizeLogins(t.From, "from", true)
	if err != nil {
		return err
	}
	if me && t.Event != "pr_opened" {
		return onInvalid("from=me is for github.pr_opened only: your own other GitHub actions never start a rule (the bot works as you on GitHub)")
	}
	t.From, t.FromOwner = from, t.FromOwner || me
	if t.FromOwner && t.Event != "pr_opened" {
		return onInvalid("fromOwner is for github.pr_opened only")
	}
	if t.ExceptFrom, _, err = normalizeLogins(t.ExceptFrom, "except", false); err != nil {
		return err
	}
	if len(t.From) > 0 && githubStateEvents[t.Event] {
		return onInvalid(fmt.Sprintf("github.%s is GitHub's own report, so it takes no from=", t.Event))
	}
	switch {
	case githubPREvents[t.Event]:
		if t.Subject == "" {
			return onInvalid(fmt.Sprintf("github.%s follows one pull request: add subject=owner/repo#n", t.Event))
		}
	case githubRepoEvents[t.Event], githubEitherEvents[t.Event]:
		if t.Subject == "" && len(t.In) == 0 {
			return onInvalid(fmt.Sprintf("github.%s needs where to listen: in=owner/repo, or subject=owner/repo#n (GOrca polls each repository with gh)", t.Event))
		}
	case t.Event == "workflow_finished":
		if len(t.In) == 0 {
			return onInvalid("github.workflow_finished needs run=<run link>, or in=owner/repo for any run there")
		}
	}
	if t.Subject != "" && len(t.In) > 0 {
		repo, _ := splitSubject(t.Subject)
		if len(t.In) != 1 || t.In[0] != repo {
			return onInvalid("subject= names its repository already; drop in= or make it the same repository")
		}
		t.In = nil
	}
	parts := []any{t.Source, t.Event, nonNil(t.In), t.TextContains, t.Subject, nonNil(t.From), t.FromOwner, nonNil(t.ExceptFrom), t.Label, t.Run}
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	t.ID = "on-" + hex.EncodeToString(sum[:])[:16]
	return nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func slicesCompact(v []string) []string {
	out := v[:0]
	for i, s := range v {
		if i == 0 || s != v[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// parseAutomationOn reads an automation's rules: Orca's trigger objects (Orca's clients), or --on
// spec strings (GOrca's CLI). GitHub rules are checked, normalized and given their ids; at most
// one webhook rule (its hook is made when the automation is saved).
func parseAutomationOn(raw json.RawMessage) (onRules, *orcarpc.RPCError) {
	var out onRules
	if !rawJSONEventsSet(raw) {
		return out, nil
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		var one string
		if json.Unmarshal(raw, &one) != nil {
			return out, onInvalid("on is a list of event rules")
		}
		items = []json.RawMessage{raw}
	}
	if len(items) > maxGithubTriggers {
		return out, onInvalid(fmt.Sprintf("An automation takes at most %d --on rules", maxGithubTriggers))
	}
	seen := map[string]bool{}
	for _, it := range items {
		var spec string
		isSpec := json.Unmarshal(it, &spec) == nil
		var head struct {
			Source string `json:"source"`
		}
		if !isSpec && json.Unmarshal(it, &head) != nil {
			return out, onInvalid("Malformed event rule")
		}
		if (isSpec && strings.HasPrefix(strings.TrimSpace(spec), "webhook.")) || (!isSpec && head.Source == "webhook") {
			if out.webhook != nil {
				return out, onInvalid("An automation takes one webhook.call rule")
			}
			var w webhookTrigger
			if isSpec {
				if strings.Fields(spec)[0] != "webhook.call" {
					return out, onInvalid("A webhook rule is webhook.call")
				}
				var err *orcarpc.RPCError
				if w, err = parseWebhookOnSpec(spec); err != nil {
					return out, err
				}
			} else if json.Unmarshal(it, &w) != nil {
				return out, onInvalid("Malformed webhook rule")
			}
			if err := checkWebhookTrigger(&w); err != nil {
				return out, err
			}
			out.webhook = &w
			continue
		}
		if (isSpec && strings.HasPrefix(strings.TrimSpace(spec), "discord.")) || (!isSpec && head.Source == connDiscord) {
			var d discordTrigger
			if isSpec {
				var err *orcarpc.RPCError
				if d, err = parseDiscordOnSpec(spec); err != nil {
					return out, err
				}
			} else if json.Unmarshal(it, &d) != nil {
				return out, onInvalid("Malformed Discord rule")
			}
			if err := checkDiscordTrigger(&d); err != nil {
				return out, err
			}
			if !seen[d.ID] {
				seen[d.ID] = true
				out.discord = append(out.discord, d)
			}
			continue
		}
		var t githubTrigger
		if isSpec {
			var err *orcarpc.RPCError
			if t, err = parseGithubOnSpec(spec); err != nil {
				return out, err
			}
		} else if json.Unmarshal(it, &t) != nil {
			return out, onInvalid("Malformed event rule")
		}
		if err := checkGithubTrigger(&t); err != nil {
			return out, err
		}
		if !seen[t.ID] {
			seen[t.ID] = true
			out.github = append(out.github, t)
		}
	}
	return out, nil
}

// ValidateAutomationOn gives the native editor the daemon's event grammar.
func ValidateAutomationOn(raw json.RawMessage) string {
	if _, err := parseAutomationOn(raw); err != nil {
		return err.Message
	}
	return ""
}

func (a Automation) githubTriggers() []githubTrigger {
	if !rawJSONEventsSet(a.On) {
		return nil
	}
	var items []githubTrigger
	_ = json.Unmarshal(a.On, &items)
	var out []githubTrigger
	for _, t := range items {
		if t.Source == "github" {
			out = append(out, t)
		}
	}
	return out
}
