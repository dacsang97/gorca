package orcadserver

// The RPC side of GitHub events (P7): automation.watchPr (Orca's `automations watch-pr`, built
// here as the --once wait it stands for), automation.triggerOptions (what can start a bot's run on
// this host) and bots.connectors (gh, the account it acts as, and whether it is signed in).

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const watchPRDefault = 2 * time.Hour

// watchPREvents is what a watch hears: CI finishing, a conflict, merged or closed, a review or
// comment (Orca's WATCH_PR_EVENTS with ci_finished, which a local poller always has).
var watchPREvents = []string{"ci_finished", "pr_conflicted", "pr_merged", "pr_closed", "review", "review_comment", "comment"}

func (svc *AutomationService) handleWatchPR(ctx context.Context, principal *paired.Principal, raw json.RawMessage) (any, *orcarpc.RPCError) {
	s := svc.s
	var f map[string]json.RawMessage
	if json.Unmarshal(raw, &f) != nil {
		return nil, rpcError("invalid_argument", "Invalid automation.watchPr parameters")
	}
	pr := githubSubjectOf(rawString(f["pr"]))
	if pr == "" {
		return nil, rpcError("invalid_argument", "watch-pr takes one pull request: owner/repo#123 or its https://github.com/owner/repo/pull/123 link")
	}
	sel := rawString(f["bot"])
	if sel == "" {
		return nil, rpcError("invalid_argument", "watch-pr needs --bot <name>")
	}
	if login, why := s.githubLogin(ctx); login == "" {
		return nil, rpcError("github_unavailable", "Orca can't read GitHub: "+why+". Never promise to watch this pull request until it can.")
	}
	b, bErr := s.resolveAutomationBot(ctx, sel)
	if bErr != nil {
		return nil, bErr
	}
	if why := s.githubWatchPaused(ctx, botString(b, "id"), pr); why != "" {
		return nil, rpcError("watch_paused", fmt.Sprintf("Watching %s is paused %s; your owner resumes it by answering in one of your chats.", pr, prWatchPauseWords[why]))
	}
	now := time.Now()
	var by int64
	_ = json.Unmarshal(f["by"], &by)
	var forMs int64
	_ = json.Unmarshal(f["forMs"], &forMs)
	switch {
	case by > 0 && forMs > 0:
		return nil, rpcError("invalid_argument", "Use --by or --for, not both")
	case forMs > 0:
		by = now.UnixMilli() + forMs
	case by == 0:
		by = now.Add(watchPRDefault).UnixMilli()
	}
	prompt := rawString(f["prompt"])
	if prompt != "" {
		prompt += "\n\nIf Orca says the deadline came first, no event came in time: read " + pr + " fresh with gh (state, mergeable, checks) before acting."
	} else {
		prompt = "Pull request " + pr + ": whether an event or the deadline woke you, read it fresh with gh (state, mergeable, checks, unresolved review threads), then say what it needs next."
	}
	var on []string
	for _, e := range watchPREvents {
		on = append(on, "github."+e+" subject="+pr)
	}
	target := map[string]any{"botId": botString(b, "id"), "runsIn": "chat", "resultsTo": "chat"}
	if v := rawString(f["runsIn"]); v != "" {
		target["runsIn"] = v
	}
	if v := f["chat"]; rawJSONSet(v) {
		target["chat"] = v
	}
	if v := f["agentSetup"]; rawJSONSet(v) {
		target["agentSetup"] = v
	}
	if v := rawString(f["resultsTo"]); v != "" {
		target["resultsTo"] = v
	}
	create := map[string]any{
		"name": firstNonempty(rawString(f["name"]), "PR "+pr), "prompt": prompt, "on": on,
		"once": map[string]any{"by": by}, "bot": target, "watchPr": pr,
	}
	if rawString(f["runsIn"]) == "" {
		if target["resultsTo"] == "thread" {
			target["runsIn"] = "new"
		} else {
			create["runsInDefault"] = true
		}
	}
	for _, k := range []string{"callerToolToken", "callerInAgentSession", "callerTerminal", "callerTerminalToken", "item"} {
		if v, ok := f[k]; ok {
			create[k] = v
		}
	}
	fields := map[string]json.RawMessage{}
	for k, v := range create {
		b, _ := json.Marshal(v)
		fields[k] = b
	}
	out, err := svc.handleBotCreate(ctx, principal, fields)
	if err != nil {
		return nil, err
	}
	// The watch's limits start counting now (kept across later watches on the same pull request).
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bot_pr_watch(bot_id, pr, human_at, updated_at) VALUES(?, ?, ?, ?)`, botString(b, "id"), pr, now.UnixMilli(), now.UnixMilli())
		return e
	})
	return out, nil
}

// handleTriggerOptions is what can start a bot's automation here, as `trigger-options` prints it.
func (svc *AutomationService) handleTriggerOptions(ctx context.Context, raw json.RawMessage) (any, *orcarpc.RPCError) {
	var p struct {
		Bot    string `json:"bot"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal(raw, &p)
	login, why := svc.s.githubLogin(ctx)
	var b strings.Builder
	if p.Source == "" {
		b.WriteString("What can start an automation here:\n")
		b.WriteString("  --trigger <hourly|daily|weekdays|weekly|cron|rrule>  a schedule (--time HH:MM, --day 0-6 for weekly, --timezone <IANA>); from your chat, at most every 15 minutes\n")
		b.WriteString("  --once --by <ISO time>  a reminder or deadline: runs once at that time (usually within about a minute), then is removed\n")
		b.WriteString("  --once  with no --by: runs once on its first event, or after 7 days, then is removed\n")
	}
	const webhookHelp = "  webhook.call  Start a run when a signed request reaches the webhook URL. Use X-Orca-Signature, or X-Orca-Key when allowed on loopback.\n" +
		"  where=\"<field path = value>\"  Match a JSON field. Use contains= for text and pick= to select fields for the run.\n"
	const discordHelp = "  discord.mentioned  Start a run when someone on your Who can ask list mentions you, or replies to you, in a server you answer in. in=<server id,...> narrows it; contains=\"<text>\" matches text (any case).\n" +
		"  discord.dm  Start a run on a direct message from someone on your Who can ask list. With --results-to thread, the automation replies instead of the normal Discord chat.\n"
	switch {
	case p.Source == "webhook" || p.Source == "webhooks":
		b.WriteString(webhookHelp)
	case p.Source == "discord":
		b.WriteString(discordHelp)
	case p.Source != "" && p.Source != "github":
		fmt.Fprintf(&b, "%s: none of these start automations in GOrca yet: it has no %s connector.\n", p.Source, p.Source)
	case login == "":
		fmt.Fprintf(&b, "github: none of these start a run here: %s.\n", why)
	default:
		fmt.Fprintf(&b, "github (polled with gh on this computer, signed in as @%s; a minute or more late: about 1 minute on one pull request, 2 on a repository):\n", login)
		words := map[string]string{
			"issue_opened": "an issue is opened (in=)", "pr_opened": "a pull request is opened (in=)",
			"pr_pushed": "commits are pushed to the pull request (subject=)", "pr_merged": "a pull request is merged",
			"pr_closed": "a pull request is closed without merging", "comment": "someone comments on an issue or pull request",
			"review_comment": "someone comments in a review thread (subject=)", "review": "someone submits a review (subject=)",
			"mentioned": "your owner is @mentioned (anywhere they take part, or in=)", "review_requested": "your owner's review is requested",
			"assigned": "someone is assigned an issue or pull request (in=)", "ci_failed": "a check on the pull request's head fails (subject=)",
			"ci_passed": "every check on the head passes (subject=)", "ci_finished": "every check on the head finishes, result=passed or result=failed (subject=)",
			"pr_conflicted": "the pull request gets merge conflicts (subject=)", "pr_ready": "a draft is marked ready for review (subject=)",
			"labeled": "an issue or pull request gets a label (in=, label=)", "issue_closed": "an issue is closed (in=)",
			"workflow_finished": "a GitHub Actions run finishes (run=<run link>, or in=); its text ends with [conclusion=<result>]",
		}
		for _, e := range githubEventKinds {
			if w, ok := words[e]; ok {
				fmt.Fprintf(&b, "  github.%s  when %s\n", e, w)
			}
		}
		b.WriteString("  in=<owner/repo,...>  only in these repositories\n")
		b.WriteString("  subject=<owner/repo#n>  only this pull request or issue\n")
		b.WriteString("  contains=\"<text>\"  only when the text contains this (any case)\n")
		b.WriteString("  from=<@login,...>  only these people; from=me on github.pr_opened: pull requests your owner opens\n")
		b.WriteString("  except=<@login,...>  never these people\n")
		b.WriteString("  --results-to thread  Owner only: reply on the original issue, pull request or review thread as the signed-in GitHub account. No posts for workflows, deadlines or manual runs.\n")
		b.WriteString("  Who: GitHub's own reports (CI, conflicts, merges, closes, runs) always count. Someone's comment, review or issue starts a run only if they are on your Who can ask list or have write access to the repository; your owner's own actions don't (you act as them through gh), except on a pull request you watch. Anyone else's does nothing (in tell-owner mode, Orca leaves your owner a note; you are not woken). On a pull request you watch, your owner's own review or comment does wake you, unless it carries your marker or came while that watch's run was under way.\n")
		b.WriteString(svc.s.botCLIText("  To follow one pull request's next step, use `orca automations watch-pr <owner/repo#n> --bot <you> --prompt '...'` instead of writing these rules by hand.\n"))
	}
	if p.Source == "" {
		b.WriteString(webhookHelp)
		b.WriteString(discordHelp)
		b.WriteString("Where it runs: --runs-in new (a new chat each run), chat (the Home Chat) or chat:<id>. Results: --results-to chat (the bot's Chat) or none.")
	}
	return map[string]any{"content": strings.TrimRight(b.String(), "\n"), "github": map[string]any{"signedIn": login != "", "login": login}}, nil
}

// botsConnectors is `orca bot connectors` for a bot's chat: gh, whom it acts as, signed in or not.
func (s *runtimeServer) botsConnectors(ctx context.Context, raw json.RawMessage) (any, error) {
	b, _, err := s.botTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	var opts struct{ Refresh bool }
	if err := json.Unmarshal(raw, &opts); err != nil {
		return nil, botErr("invalid_argument", "Invalid connector request")
	}
	if opts.Refresh {
		if _, err := s.itemOwnerCall(ctx, raw); err != nil {
			return nil, err
		}
	}
	login, why := s.lookupGithubLogin(ctx, opts.Refresh)
	gh := map[string]any{"source": "github", "tool": "gh", "actsAs": "owner", "signedIn": login != "", "wakes": false}
	var text string
	if login != "" {
		gh["detail"] = "as @" + login + "; events are polled on this computer, a minute or more late"
		text = fmt.Sprintf("github: gh, signed in as @%s (your owner); GitHub events reach you through Orca's poller on this computer, a minute or more late.", login)
	} else {
		gh["gap"] = why
		text = "github: gh is not usable on this computer (" + why + "). Tell your owner; never promise to watch GitHub until it is."
	}
	id := botString(b, "id")
	entries := []any{}
	for _, rule := range s.githubRules(ctx) {
		if rule.botID == id {
			state := "not_connected"
			if login != "" {
				state = "on"
				gh["wakes"] = true
			}
			entries = append(entries, map[string]any{
				"kind": "github", "title": "GitHub", "instance": "github", "place": login,
				"on": login != "", "state": state, "detail": text,
			})
			break
		}
	}
	var p webhookParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, botErr("invalid_argument", "Invalid connector request")
	}
	hooks, err := s.visibleWebhookRows(ctx, raw, p, id)
	if err != nil {
		return nil, err
	}
	for _, row := range hooks {
		hook := s.webhookSummary(ctx, row)
		entries = append(entries, map[string]any{
			"kind": "webhooks", "title": "Webhook", "instance": row.HookID,
			"place": hook["automationName"], "state": hook["state"], "on": hook["state"] == "live",
			"detail": "Starts an automation with a signed request",
		})
	}
	text += fmt.Sprintf("\nwebhooks: %d configured for this bot.", len(hooks))
	discordService, discordEntries := s.discordConnectors(b)
	entries = append(entries, discordEntries...)
	text += "\ndiscord: " + discordSummary(discordService) + "."
	return map[string]any{
		"bot": botString(b, "name"), "services": []any{gh, discordService}, "connectors": entries,
		"available":  []map[string]string{{"kind": "github", "title": "GitHub"}, {"kind": "webhooks", "title": "Webhooks"}, {"kind": "discord", "title": "Discord"}},
		"workspaces": []any{}, "content": text,
	}, nil
}

// checkBotGithubSettings validates the owner-only GitHub settings on a bot: who may ask it
// (members) and what an outsider's event does (githubOutsiders).
func checkBotGithubSettings(key string, v any) error {
	switch key {
	case "githubOutsiders":
		if mode, _ := v.(string); v != nil && mode != githubOutsidersIgnore && mode != githubOutsidersTellOwner {
			return botErr("invalid_argument", "githubOutsiders is ignore or tell_owner")
		}
	case "members":
		list, ok := v.([]any)
		if v != nil && (!ok || len(list) > 100) {
			return botErr("invalid_argument", "members is a list of at most 100 people")
		}
		for _, raw := range list {
			m, _ := raw.(map[string]any)
			id, _ := m["id"].(string)
			if m == nil || strings.TrimSpace(id) == "" || len(id) > 200 {
				return botErr("invalid_argument", "Each member has an id")
			}
			src, _ := m["source"].(string)
			if src == "github" && !githubNumericID.MatchString(id) {
				return botErr("invalid_argument", "A GitHub member's id is their numeric GitHub user id")
			}
			if src == connDiscord && !discordSnowflake(strings.TrimPrefix(id, "&")) {
				return botErr("invalid_argument", "A Discord member's id is their user id, or & and a role id")
			}
		}
	}
	return nil
}

var githubNumericID = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// resolveGithubMembers turns each GitHub member given by login into GitHub's numeric user id (what
// events are matched by), with the login as its name; a bot account ([bot], or type Bot) is refused.
func (s *runtimeServer) resolveGithubMembers(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	var list []map[string]any
	if json.Unmarshal(raw, &list) != nil {
		return raw, nil // checked as is later
	}
	for _, m := range list {
		if src, _ := m["source"].(string); src != "github" {
			continue
		}
		id, _ := m["id"].(string)
		id = strings.TrimPrefix(strings.TrimSpace(id), "@")
		login := id
		if githubNumericID.MatchString(id) {
			login = ""
		} else if !ghLoginText.MatchString(strings.TrimSuffix(strings.ToLower(id), "[bot]")) {
			return nil, botErr("invalid_argument", fmt.Sprintf("%q is not a GitHub login", id))
		}
		if strings.HasSuffix(strings.ToLower(id), "[bot]") {
			return nil, botErr("invalid_argument", id+" is a bot account; Who can ask lists people")
		}
		path := "users/" + login
		if login == "" {
			path = "user/" + id
		}
		r, err := s.ghCall(ctx, ghRequest{Path: path})
		var u struct {
			Login string `json:"login"`
			ID    int64  `json:"id"`
			Type  string `json:"type"`
		}
		if err != nil || !ghJSON(r, &u) || u.ID <= 0 {
			return nil, botErr("github_unavailable", fmt.Sprintf("Orca couldn't look up GitHub user %s through gh", id))
		}
		if strings.EqualFold(u.Type, "Bot") || strings.HasSuffix(strings.ToLower(u.Login), "[bot]") {
			return nil, botErr("invalid_argument", u.Login+" is a bot account; Who can ask lists people")
		}
		m["id"] = strconv.FormatInt(u.ID, 10)
		m["name"] = u.Login
	}
	return json.Marshal(list)
}

// memberConnectors are the connectors a person can be added from; people already on a bot's list
// from a connector GOrca does not have stay on it until removed.
var memberConnectors = map[string]bool{connDiscord: true, "github": true}

// checkNewMemberSources refuses a person added from a connector GOrca does not have. A member the
// bot already lists is kept as is, whatever its source.
func checkNewMemberSources(cur botRecord, v any) error {
	list, _ := v.([]any)
	have := map[string]bool{}
	old, _ := cur["members"].([]any)
	for _, raw := range old {
		if m, ok := raw.(map[string]any); ok {
			have[mapStringOf(m, "source")+"\x00"+mapStringOf(m, "id")] = true
		}
	}
	for _, raw := range list {
		m, _ := raw.(map[string]any)
		src := strings.ToLower(strings.TrimSpace(mapStringOf(m, "source")))
		if have[mapStringOf(m, "source")+"\x00"+mapStringOf(m, "id")] || memberConnectors[src] {
			continue
		}
		return botErr("invalid_argument", "People can be added from Discord or GitHub")
	}
	return nil
}
