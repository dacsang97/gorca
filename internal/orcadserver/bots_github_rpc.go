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
	if v := rawString(f["resultsTo"]); v != "" {
		target["resultsTo"] = v
	}
	create := map[string]any{
		"name": firstNonempty(rawString(f["name"]), "PR "+pr), "prompt": prompt, "on": on,
		"once": map[string]any{"by": by}, "bot": target, "watchPr": pr,
	}
	if rawString(f["runsIn"]) == "" {
		create["runsInDefault"] = true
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
	source := strings.ToLower(strings.TrimSpace(p.Source))
	login, why := svc.s.githubLogin(ctx)
	var botRec botRecord
	if sel := strings.TrimSpace(p.Bot); sel != "" {
		if b, _ := svc.s.resolveAutomationBot(ctx, sel); b != nil {
			botRec = b
		}
	}
	enabled := map[string]bool{"slack": false, "linear": false, "gmail": false, "calendar": false, "telegram": false, "discord": false}
	if botRec != nil {
		for _, rawEntry := range svc.s.botConnectorEntries(ctx, botRec, login) {
			m, _ := rawEntry.(map[string]any)
			kind := mapString(m, "kind")
			on, _ := m["on"].(bool)
			state := mapString(m, "state")
			if !on || state == "off" || state == "not_connected" || state == "created" {
				continue
			}
			switch kind {
			case connGoogle:
				enabled["gmail"], enabled["calendar"] = true, true
			case connSlack, connLinear, connTelegram, connDiscord:
				enabled[kind] = true
			}
		}
	} else {
		for k := range enabled {
			enabled[k] = true
		}
	}
	var out strings.Builder
	writeGithub := func() {
		switch {
		case login == "":
			fmt.Fprintf(&out, "github: none of these start a run here: %s.\n", why)
		default:
			fmt.Fprintf(&out, "github (polled with gh on this computer, signed in as @%s; a minute or more late: about 1 minute on one pull request, 2 on a repository):\n", login)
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
					fmt.Fprintf(&out, "  github.%s  when %s\n", e, w)
				}
			}
			out.WriteString("  in=<owner/repo,...>  only in these repositories\n")
			out.WriteString("  subject=<owner/repo#n>  only this pull request or issue\n")
			out.WriteString("  contains=\"<text>\"  only when the text contains this (any case)\n")
			out.WriteString("  from=<@login,...>  only these people; from=me on github.pr_opened: pull requests your owner opens\n")
			out.WriteString("  except=<@login,...>  never these people\n")
			out.WriteString("  Who: GitHub's own reports (CI, conflicts, merges, closes, runs) always count. Someone's comment, review or issue starts a run only if they are on your Who can ask list or have write access to the repository; your owner's own actions don't (you act as them through gh), except on a pull request you watch. Anyone else's does nothing (in tell-owner mode, Orca leaves your owner a note; you are not woken). On a pull request you watch, your owner's own review or comment does wake you, unless it carries your marker or came while that watch's run was under way.\n")
			out.WriteString("  To follow one pull request's next step, use `orca automations watch-pr <owner/repo#n> --bot <you> --prompt '...'` instead of writing these rules by hand.\n")
		}
	}
	writeConnector := func(src string) {
		kinds := connectorEventKinds[src]
		display := connectorDisplayName(src)
		switch src {
		case "gmail":
			display = "Gmail"
		case "calendar":
			display = "Calendar"
		}
		fmt.Fprintf(&out, "%s (local connector on this computer):\n", display)
		for _, k := range kinds {
			fmt.Fprintf(&out, "  %s.%s\n", src, k)
		}
		switch src {
		case "slack":
			out.WriteString("  in=<channel-id>  only in these channels\n  contains=\"<text>\"  only when the message contains this\n")
		case "linear":
			out.WriteString("  in=<team|project>  only issues in these teams or projects\n  contains=\"<text>\"  only when the issue text contains this\n  label=<label>  only issues carrying this label\n  project=<name>  only issues in this project\n")
		default:
			out.WriteString("  contains=\"<text>\"  only when the event text contains this\n")
		}
	}
	writeWebhook := func() {
		out.WriteString("webhook (local listener on this computer, loopback by default):\n")
		out.WriteString("  webhook.call  each time your owner's tool or script calls the hook's URL (X-Orca-Key on loopback or X-Orca-Signature HMAC elsewhere)\n")
		out.WriteString("  where=\"<field path = value>\"  only calls whose JSON body matches\n")
		out.WriteString("  contains=\"<text>\"  only calls whose body contains this\n")
		out.WriteString("  pick=<path>,...  fields quoted into the run; subject=<text>  a subject line from the call\n")
	}
	sources := []string{"slack", "linear", "gmail", "calendar", "telegram", "discord"}
	if source == "" {
		out.WriteString("What can start an automation here:\n")
		out.WriteString("  --trigger <hourly|daily|weekdays|weekly|cron|rrule>  a schedule (--time HH:MM, --day 0-6 for weekly, --timezone <IANA>); from your chat, at most every 15 minutes\n")
		out.WriteString("  --once --by <ISO time>  a reminder or deadline: runs once at that time (usually within about a minute), then is removed\n")
		out.WriteString("  --once  with no --by: runs once on its first event, or after 7 days, then is removed\n")
		writeGithub()
		var missing []string
		for _, src := range sources {
			if enabled[src] {
				writeConnector(src)
			} else {
				missing = append(missing, src)
			}
		}
		writeWebhook()
		if botRec != nil && len(missing) > 0 {
			fmt.Fprintf(&out, "No connector on this bot yet: %s (add one on the Connectors tab, then run trigger-options again).\n", strings.Join(missing, ", "))
		}
		out.WriteString("Where it runs: --runs-in new (a new chat each run), chat (the Home Chat) or chat:<id>. Results: --results-to chat (the bot's Chat) or none.")
	} else {
		switch {
		case source == "github":
			writeGithub()
		case source == "webhook" || source == "webhooks":
			writeWebhook()
		case source == "google":
			for _, src := range []string{"gmail", "calendar"} {
				if enabled[src] {
					writeConnector(src)
				} else {
					fmt.Fprintf(&out, "%s: none of these start automations here: this bot has no Google connector on.\n", src)
				}
			}
		case knownConnectorSource(source):
			if enabled[source] {
				writeConnector(source)
			} else {
				fmt.Fprintf(&out, "%s: none of these start automations in GOrca yet: this bot has no %s connector.\n", source, source)
			}
		default:
			fmt.Fprintf(&out, "%s: none of these start automations in GOrca yet: it has no %s connector.\n", source, source)
		}
	}
	return map[string]any{"content": strings.TrimRight(out.String(), "\n"), "github": map[string]any{"signedIn": login != "", "login": login}}, nil
}

// botsConnectors is `orca bot connectors` for a bot's chat: gh, whom it acts as, signed in or not.
func (s *runtimeServer) botsConnectors(ctx context.Context, raw json.RawMessage) (any, error) {
	b, _, err := s.botTarget(ctx, raw)
	if err != nil {
		return nil, err
	}
	login, why := s.githubLogin(ctx)
	gh := map[string]any{"source": "github", "tool": "gh", "actsAs": "owner", "signedIn": login != "", "wakes": login != ""}
	var text string
	if login != "" {
		gh["detail"] = "as @" + login + "; events are polled on this computer, a minute or more late"
		text = fmt.Sprintf("github: gh, signed in as @%s (your owner); GitHub events reach you through Orca's poller on this computer, a minute or more late.", login)
	} else {
		gh["gap"] = why
		text = "github: gh is not usable on this computer (" + why + "). Tell your owner; never promise to watch GitHub until it is."
	}
	entries := s.botConnectorEntries(ctx, b, login)
	text += "\nConnectors: " + connectorSummaryLine(entries) + ". Add one on the bot's Connectors tab."
	available := []any{}
	for _, kind := range connectorServices {
		available = append(available, map[string]any{"kind": kind, "title": connectorDisplayName(kind)})
	}
	return map[string]any{"bot": botString(b, "name"), "services": []any{gh}, "connectors": entries, "available": available, "workspaces": []any{}, "content": text}, nil
}

// botConnectorEntries builds one bot's real connector list from its record and kept secrets.
func (s *runtimeServer) botConnectorEntries(ctx context.Context, b botRecord, ghLogin string) []any {
	id := botString(b, "id")
	bname := botString(b, "name")
	out := []any{}
	off := connectorOffSet(b)
	statusOf := func(kind, instance string) connectorStatus {
		return s.connectors().statusOf(connectorLoopKey(id, kind, instance))
	}
	entry := func(kind, instance, place, state, detail, how string) map[string]any {
		on := !off[kind]
		if kind == connGoogle {
			on, _ = b["google"].(bool)
			if on {
				state = "on"
			}
		}
		if !on && state != "not_connected" {
			state = "off"
		}
		e := map[string]any{"kind": kind, "title": connectorDisplayName(kind), "instance": instance, "place": place, "state": state, "on": on, "howToAsk": how}
		if detail != "" {
			e["detail"] = detail
		}
		return e
	}
	handle := botHandle(b)
	slackHow := "Mention @" + strings.ReplaceAll(strings.ToLower(bname), " ", "-") + " in a channel, or send it a direct message"
	for _, app := range botSlackLinks(b) {
		team := mapString(app, "teamId")
		var sec slackWorkspaceSecret
		_, _ = s.loadConnectorSecret(slackBotsSecretName(id, team), &sec)
		state := "created"
		if sec.Installed {
			state = "on"
		}
		st := statusOf(connSlack, team)
		detail := "Socket Mode"
		if st.PollState != "" {
			detail += " · " + st.PollState
		}
		e := entry(connSlack, team, firstNonempty(mapString(app, "teamName"), team), state, detail, slackHow)
		if st.LastError != "" {
			e["lastError"] = st.LastError
		}
		out = append(out, e)
	}
	for _, ws := range botLinearLinks(b) {
		wid := mapString(ws, "workspaceId")
		st := statusOf(connLinear, wid)
		e := entry(connLinear, wid, mapString(ws, "workspaceName"), "on", "Polling Linear every 30s", "Mention @Orca "+handle+" on an issue, or add the label bot:"+handle)
		if st.LastError != "" {
			e["lastError"] = st.LastError
		}
		out = append(out, e)
	}
	for _, tg := range botListOf(b, "telegramBots") {
		tid := mapString(tg, "telegramBotId")
		username := mapString(tg, "botUsername")
		st := statusOf(connTelegram, tid)
		state := "on"
		if st.PollState == "auth_error" || st.PollState == "failed" {
			state = "error"
		}
		detail := "Long polling"
		if st.PollState != "" {
			detail += " · " + st.PollState
		}
		e := entry(connTelegram, tid, "@"+strings.TrimPrefix(username, "@"), state, detail, "Send @"+strings.TrimPrefix(username, "@")+" a direct message, or add it to a group and mention it")
		if st.LastError != "" {
			e["lastError"] = st.LastError
		}
		out = append(out, e)
	}
	for _, dg := range botListOf(b, "discordServers") {
		gid := mapString(dg, "guildId")
		st := statusOf(connDiscord, gid)
		e := entry(connDiscord, gid, mapString(dg, "guildName"), "on", "Gateway websocket", "Mention @"+bname+" in a channel, or send it a direct message")
		if st.PollState != "" {
			e["detail"] = "Gateway websocket · " + st.PollState
		}
		if st.LastError != "" {
			e["lastError"] = st.LastError
		}
		out = append(out, e)
	}
	if b["github"] != nil {
		st := statusOf(connGitHub, "github")
		detail := "Events polled through gh"
		if ghLogin != "" {
			detail = "as @" + ghLogin + "; " + detail
		}
		e := entry(connGitHub, "github", firstNonempty(ghLogin, ""), "on", detail, "Mention @orca-bots "+handle+" on an issue or pull request")
		if st.LastError != "" {
			e["lastError"] = st.LastError
		}
		out = append(out, e)
	}
	if on, _ := b["google"].(bool); on {
		var accounts googleAccountsFile
		_, _ = s.loadConnectorSecret(googleAccountsSecretName, &accounts)
		place := ""
		if len(accounts.Accounts) > 0 {
			place = firstNonempty(accounts.Default, accounts.Accounts[0].Email)
		}
		e := entry(connGoogle, "google", place, "on", "Polling mail and calendar about once a minute", "Not a place to ask; it can start automations on new mail and upcoming events")
		out = append(out, e)
	}
	if on, _ := b["composioAdded"].(bool); on {
		out = append(out, entry(connComposio, "composio", "", map[bool]string{true: "on", false: "error"}[s.composioStateKey() == "ok"], "Composio key "+s.composioStateKey(), "Ask the bot in chat to use one of your connected apps"))
	}
	// Webhooks: each hook is a connector instance for the card.
	if db, err := s.botItemsDB(); err == nil {
		rows, err := db.QueryContext(ctx, `SELECT hook_id, automation_id FROM webhooks WHERE bot_id = ? ORDER BY created_at`, id)
		if err == nil {
			for rows.Next() {
				var hookID, autoID string
				if rows.Scan(&hookID, &autoID) == nil {
					out = append(out, entry(connWebhooks, hookID, hookID, "on", "Starts an automation when called; signing secret required", "Call the bot's webhook URL to start an automation"))
				}
			}
			_ = rows.Close()
		}
	}
	return out
}

func connectorSummaryLine(entries []any) string {
	if len(entries) == 0 {
		return "none yet"
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if m, ok := e.(map[string]any); ok {
			names = append(names, firstNonempty(mapString(m, "title"), mapString(m, "kind")))
		}
	}
	return strings.Join(names, ", ")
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
			if src, _ := m["source"].(string); src == "github" && !githubNumericID.MatchString(id) {
				return botErr("invalid_argument", "A GitHub member's id is their numeric GitHub user id")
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
