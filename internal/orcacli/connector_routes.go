package orcacli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Both routing and runtime preparation must recognize the same connector commands.
func connectorFamily(key string) string {
	family, _, ok := strings.Cut(key, " ")
	if !ok {
		return ""
	}
	switch family {
	case "linear", "jira", "slack":
		return family
	case "google", "drive", "docs", "sheets", "gmail", "calendar", "contacts":
		return "google"
	case "bot":
		switch key {
		case "bot post", "bot composio events", "bot composio setup",
			"bot google-setup show", "bot google-setup start", "bot google-setup step", "bot google-setup need-user",
			"bot google-setup set", "bot google-setup answer", "bot google-setup done", "bot google-setup fail":
			return "bot"
		}
	}
	return ""
}

// connectorRoute maps connector-facing Orca CLI commands to their real RPC methods. Commands
// that need more than a route/field translation are completed by prepareConnectorParams.
func connectorRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	switch connectorFamily(key) {
	case "linear":
		return linearConnectorRoute(key, p)
	case "jira":
		return jiraConnectorRoute(key, p)
	case "slack":
		return slackConnectorRoute(key, parsed, p)
	case "google":
		return googleConnectorRoute(key, parsed, p)
	case "bot":
		return botConnectorRoute(key, parsed, p)
	default:
		return "", false
	}
}

func linearConnectorRoute(key string, p map[string]any) (string, bool) {
	switch key {
	case "linear connect":
		clear(p)
		return "linear.connect", true
	case "linear save-issue":
		copyConnectorParams(p, "id", "current", "workspace", "team", "title", "description", "body", "state", "assignee", "priority", "estimate", "dueDate", "label", "project", "parentId", "writeId")
		return "linear.saveIssue", true
	case "linear list-issues":
		copyConnectorParams(p, "team", "cycle", "label", "limit", "query", "state", "cursor", "orderBy", "project", "release", "assignee", "delegate", "parentId", "priority", "createdAt", "updatedAt", "includeArchived")
		moveConnectorParam(p, "id", "input")
		moveConnectorParam(p, "workspace", "workspaceId")
		if _, ok := p["includeArchived"]; !ok {
			p["includeArchived"] = false
		}
		return "linear.mcpListIssues", true
	case "linear relation add", "linear relation remove", "linear relation rm":
		copyConnectorParams(p, "id", "current", "workspace", "related", "type")
		return "linear.issueRelationWrite", true
	case "linear issue":
		copyConnectorParams(p, "id", "current", "workspace", "comments", "children", "attachments", "relations", "activity", "full", "depth")
		return "linear.issueContext", true
	case "linear search":
		copyConnectorParams(p, "query", "limit", "workspace")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentSearchIssues", true
	case "linear team list":
		copyConnectorParams(p, "workspace")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentTeamList", true
	case "linear team members":
		copyConnectorParams(p, "team", "workspace")
		moveConnectorParam(p, "team", "teamInput")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentTeamMembers", true
	case "linear team states":
		copyConnectorParams(p, "team", "workspace")
		moveConnectorParam(p, "team", "teamInput")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentTeamStates", true
	case "linear team labels":
		copyConnectorParams(p, "team", "workspace")
		moveConnectorParam(p, "team", "teamInput")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentTeamLabels", true
	case "linear project list":
		copyConnectorParams(p, "query", "limit", "workspace")
		moveConnectorParam(p, "workspace", "workspaceId")
		return "linear.agentProjectList", true
	case "linear list":
		copyConnectorParams(p, "filter", "team", "limit", "workspace")
		moveConnectorParam(p, "team", "teamInput")
		moveConnectorParam(p, "workspace", "workspaceId")
		if _, ok := p["filter"]; !ok {
			p["filter"] = "assigned"
		}
		return "linear.agentIssueList", true
	case "linear status set":
		copyConnectorParams(p, "id", "current", "workspace", "to")
		return "linear.issueSetState", true
	case "linear assignee set", "linear assignee clear", "linear priority set", "linear priority clear",
		"linear estimate set", "linear estimate clear", "linear due-date set", "linear due-date clear",
		"linear label add", "linear label remove", "linear label set":
		copyConnectorParams(p, "id", "current", "workspace", "to", "toId", "me", "priority", "estimate", "dueDate", "label")
		return "linear.issueUpdateTask", true
	case "linear comment add":
		copyConnectorParams(p, "id", "current", "workspace", "body", "replyTo", "writeId")
		return "linear.issueAddComment", true
	case "linear comment edit":
		copyConnectorParams(p, "id", "workspace", "body")
		moveConnectorParam(p, "id", "commentId")
		return "linear.commentEdit", true
	case "linear comment delete", "linear comment rm":
		copyConnectorParams(p, "id", "workspace")
		moveConnectorParam(p, "id", "commentId")
		return "linear.commentDelete", true
	case "linear attach":
		copyConnectorParams(p, "id", "current", "workspace", "title", "url", "writeId")
		return "linear.issueAttachLink", true
	case "linear create":
		copyConnectorParams(p, "title", "body", "team", "project", "state", "assignee", "priority", "estimate", "dueDate", "label", "parent", "parentCurrent", "workspace", "writeId")
		return "linear.issueCreate", true
	case "linear view list", "linear view show", "linear view issues", "linear view projects":
		copyConnectorParams(p, "id", "model", "limit", "workspace")
		return linearViewRoute(key), true
	default:
		return "", false
	}
}

func linearViewRoute(key string) string {
	switch key {
	case "linear view list":
		return "linear.listCustomViews"
	case "linear view show":
		return "linear.getCustomView"
	case "linear view issues":
		return "linear.listCustomViewIssues"
	case "linear view projects":
		return "linear.listCustomViewProjects"
	default:
		return ""
	}
}

func jiraConnectorRoute(key string, p map[string]any) (string, bool) {
	switch key {
	case "jira connection":
		clear(p)
		return "jira.status", true
	case "jira issue":
		copyConnectorParams(p, "key", "site")
		return "jira.getIssue", true
	case "jira list":
		copyConnectorParams(p, "filter", "limit", "site")
		return "jira.listIssues", true
	case "jira search":
		copyConnectorParams(p, "jql", "limit", "site")
		return "jira.searchIssues", true
	case "jira project list":
		copyConnectorParams(p, "site")
		return "jira.listProjects", true
	case "jira project types":
		copyConnectorParams(p, "project", "site")
		moveConnectorParam(p, "project", "projectIdOrKey")
		return "jira.listIssueTypes", true
	case "jira project fields":
		copyConnectorParams(p, "project", "type", "site")
		moveConnectorParam(p, "project", "projectIdOrKey")
		moveConnectorParam(p, "type", "issueTypeId")
		return "jira.listCreateFields", true
	case "jira comment list":
		copyConnectorParams(p, "key", "site")
		return "jira.issueComments", true
	case "jira comment add":
		copyConnectorParams(p, "key", "body", "site")
		return "jira.addIssueComment", true
	case "jira status list":
		copyConnectorParams(p, "key", "site")
		return "jira.listTransitions", true
	case "jira assignee list":
		copyConnectorParams(p, "key", "query", "site")
		return "jira.listAssignableUsers", true
	case "jira priority list":
		copyConnectorParams(p, "site")
		return "jira.listPriorities", true
	case "jira create":
		copyConnectorParams(p, "project", "type", "title", "body", "fieldsJson", "userField")
		return "jira.createIssue", true
	case "jira status set":
		copyConnectorParams(p, "key", "to", "toId", "site")
		return "jira.updateIssue", true
	case "jira assignee set", "jira assignee clear", "jira priority set", "jira priority clear",
		"jira label add", "jira label rm", "jira label set":
		copyConnectorParams(p, "key", "toId", "label", "site")
		return "jira.updateIssue", true
	default:
		return "", false
	}
}

func slackConnectorRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	switch key {
	case "slack attach":
		clear(p)
		return "connector.act", true
	case "slack find", "slack check", "slack read", "slack post", "slack react", "slack edit",
		"slack delete", "slack pin", "slack canvas", "slack list", "slack scheduled":
	default:
		return "", false
	}
	verb := strings.TrimPrefix(key, "slack ")
	args := map[string]any{}
	ref := p["ref"]
	if verb == "find" {
		query, hasQuery := p["query"]
		if hasQuery {
			ref = query
			copyFromTo(args, p, "workspace")
		} else {
			ref = p["workspace"]
		}
		if search, present := p["search"]; present {
			searchArgs := map[string]any{"text": search}
			if !hasQuery {
				copyFromTo(searchArgs, p, "limit")
			}
			args["search"] = searchArgs
		}
	}
	switch verb {
	case "check":
		if parsed.BoolFlag("join") {
			args["join"] = true
		}
	case "read":
		copyFromTo(args, p, "limit", "before", "download")
		if _, has := args["download"]; has {
			args["stream"] = true
		}
	case "post":
		copyFromTo(args, p, "text", "textFile", "at", "cardFile")
	case "react":
		copyFromTo(args, p, "emoji")
		if parsed.BoolFlag("remove") {
			args["remove"] = true
		}
	case "edit":
		copyFromTo(args, p, "text", "textFile")
	case "pin":
		if parsed.BoolFlag("remove") {
			args["remove"] = true
		}
	case "canvas":
		copyFromTo(args, p, "title", "text", "textFile")
	case "list":
		copyFromTo(args, p, "title", "item")
	case "scheduled":
		copyFromTo(args, p, "cancel")
	}
	params := map[string]any{"verb": verb, "args": args}
	if ref != nil {
		params["ref"] = ref
	}
	connectorReplace(p, params)
	return "connector.act", true
}

func googleConnectorRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	methods := map[string]string{
		"google status": "google.status", "google disconnect": "google.disconnect", "google bot": "google.bot.set",
		"google client import": "google.client.import", "google client export": "google.client.export",
		"google connect": "google.signIn.start", "google default": "google.default.set",
		"drive search": "google.drive.search", "drive list": "google.drive.list", "drive read": "google.drive.read",
		"drive upload": "google.drive.upload", "drive mkdir": "google.drive.mkdir", "drive move": "google.drive.move",
		"drive share": "google.drive.share", "docs read": "google.docs.read", "docs create": "google.docs.create",
		"docs append": "google.docs.append", "docs replace": "google.docs.replace", "docs comment": "google.docs.comment",
		"sheets create": "google.sheets.create", "sheets read": "google.sheets.read", "sheets write": "google.sheets.write",
		"sheets append": "google.sheets.append", "sheets upsert": "google.sheets.upsert",
		"gmail search": "google.gmail.search", "gmail read": "google.gmail.read", "gmail draft": "google.gmail.draft",
		"gmail send": "google.gmail.send", "gmail archive": "google.gmail.modify", "gmail label": "google.gmail.modify",
		"gmail mark-read": "google.gmail.modify", "calendar list": "google.calendar.list", "calendar get": "google.calendar.get",
		"calendar create": "google.calendar.create", "calendar update": "google.calendar.update",
		"calendar delete": "google.calendar.delete", "calendar respond": "google.calendar.respond",
		"calendar suggest-time": "google.calendar.suggestTime", "contacts find": "google.contacts.find",
	}
	method, ok := methods[key]
	if !ok {
		return "", false
	}
	if key == "google default" && !hasParam(p, "account") {
		method = "google.status"
	}
	if key == "calendar list" && parsed.BoolFlag("calendars") {
		method = "google.calendar.calendars"
	}
	if key == "drive read" && parsed.HasFlag("download") {
		method = "google.drive.download"
	}
	if key == "gmail read" && parsed.HasFlag("download") {
		method = "google.gmail.attachment"
	}
	switch key {
	case "google status":
		copyConnectorParams(p, "check")
	case "google disconnect":
		copyConnectorParams(p, "account", "revoke")
	case "google default":
		if method == "google.default.set" {
			copyConnectorParams(p, "account")
		} else {
			clear(p)
		}
	case "google bot":
		copyConnectorParams(p, "bot", "on", "off", "accounts")
	case "google client import":
		copyConnectorParams(p, "file")
	case "google client export":
		copyConnectorParams(p, "out")
	case "google connect":
		copyConnectorParams(p, "account", "services")
	case "drive search":
		copyConnectorParams(p, "query", "in", "limit", "page")
		moveConnectorParam(p, "page", "pageToken")
	case "drive list":
		copyConnectorParams(p, "folder", "limit", "page")
		moveConnectorParam(p, "page", "pageToken")
	case "drive read":
		if method == "google.drive.download" {
			if download, has := p["download"]; has && download != true {
				connectorReplace(p, map[string]any{"ref": download})
			} else {
				copyConnectorParams(p, "ref", "out")
			}
		} else {
			copyConnectorParams(p, "ref", "offset")
		}
	case "drive upload":
		copyConnectorParams(p, "path", "folder", "convert")
	case "drive mkdir":
		copyConnectorParams(p, "name", "in")
	case "drive move":
		copyConnectorParams(p, "ref", "folder")
	case "drive share":
		copyConnectorParams(p, "ref", "with", "role", "noNotify")
	case "docs read":
		copyConnectorParams(p, "ref", "offset")
	case "docs create":
		copyConnectorParams(p, "title", "body", "folder")
	case "docs append":
		copyConnectorParams(p, "ref", "body")
	case "docs replace":
		copyConnectorParams(p, "ref", "old", "new", "pairsFile", "suggest", "all", "matchCase")
	case "docs comment":
		copyConnectorParams(p, "ref", "body", "on")
	case "sheets create":
		copyConnectorParams(p, "title")
	case "sheets read":
		copyConnectorParams(p, "ref", "tab", "range")
	case "sheets write":
		copyConnectorParams(p, "ref", "tab", "range", "values", "valuesFile", "formulas")
	case "sheets append":
		copyConnectorParams(p, "ref", "tab", "values", "valuesFile", "formulas")
	case "sheets upsert":
		copyConnectorParams(p, "ref", "tab", "key", "values", "valuesFile", "formulas")
	case "gmail search":
		copyConnectorParams(p, "query", "limit", "page")
		moveConnectorParam(p, "page", "pageToken")
	case "gmail read":
		if method == "google.gmail.attachment" {
			if download, has := p["download"]; has && download != true {
				connectorReplace(p, map[string]any{"ref": download, "out": p["out"]})
			} else {
				copyConnectorParams(p, "ref", "out")
			}
		} else {
			copyConnectorParams(p, "ref", "offset")
		}
	case "gmail draft":
		copyConnectorParams(p, "to", "cc", "bcc", "subject", "draft", "forward", "replyTo", "replyAll", "body", "attach")
	case "gmail send":
		copyConnectorParams(p, "ref")
	case "gmail archive", "gmail mark-read", "gmail label":
		copyConnectorParams(p, "ref", "add", "remove")
	case "calendar list":
		if method == "google.calendar.calendars" {
			clear(p)
		} else {
			copyConnectorParams(p, "calendar", "from", "to", "page")
			moveConnectorParam(p, "page", "pageToken")
		}
	case "calendar get":
		copyConnectorParams(p, "ref", "calendar")
	case "calendar create":
		copyConnectorParams(p, "calendar", "title", "start", "end", "duration", "tz", "body", "with", "allDay", "meet", "noNotify", "where", "repeat")
	case "calendar update":
		copyConnectorParams(p, "ref", "calendar", "title", "start", "end", "duration", "tz", "body", "with", "without", "meet", "noNotify", "where", "series")
	case "calendar delete":
		copyConnectorParams(p, "ref", "calendar", "series", "noNotify")
	case "calendar respond":
		copyConnectorParams(p, "ref", "calendar", "answer", "series")
	case "calendar suggest-time":
		copyConnectorParams(p, "with", "duration", "hours", "from", "to")
	case "contacts find":
		copyConnectorParams(p, "query")
	}
	if account, present := parsed.StringFlag("account"); present && method != "google.status" {
		p["account"] = account
	}
	return method, true
}

func botConnectorRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	switch key {
	case "bot google-setup show":
		clear(p)
		return "bots.googleSetup.read", true
	case "bot composio events":
		copyConnectorParams(p, "config", "hook", "trigger")
		return "bots.composio.events", true
	case "bot composio setup":
		copyConnectorParams(p, "app", "name")
		return "bots.composio.setup", true
	case "bot google-setup start":
		change := map[string]any{"action": "start"}
		copyTo(change, p, "mode", "browserPageId:page")
		if parsed.BoolFlag("new-app") {
			change["newApp"] = true
		}
		connectorReplace(p, map[string]any{"change": change})
	case "bot google-setup step":
		connectorReplace(p, map[string]any{"change": commandMap("action", "step", "step", p["step"], "status", p["status"], "note", p["note"])})
	case "bot google-setup need-user":
		connectorReplace(p, map[string]any{"change": commandMap("action", "need-user", "step", p["step"], "note", p["note"])})
	case "bot google-setup set":
		change := map[string]any{"action": "set"}
		copyTo(change, p, "account", "accounts", "kind", "projectId:project", "services", "browserPageId:page")
		connectorReplace(p, map[string]any{"change": change})
	case "bot google-setup answer":
		connectorReplace(p, map[string]any{"change": commandMap("action", "answer", "card", p["card"], "values", p["values"])})
	case "bot google-setup done":
		connectorReplace(p, map[string]any{"change": map[string]any{"action": "done"}})
	case "bot google-setup fail":
		connectorReplace(p, map[string]any{"change": commandMap("action", "fail", "error", p["error"])})
	case "bot post":
		copyConnectorParams(p, "bot", "text", "textFile", "to")
		return "connector.postOwner", true
	default:
		return "", false
	}
	return "bots.googleSetup.write", true
}

func connectorReplace(p, next map[string]any) {
	clear(p)
	for key, value := range next {
		if value != nil {
			p[key] = value
		}
	}
}

func copyConnectorParams(p map[string]any, keys ...string) {
	for key, value := range p {
		if value == nil || !slices.Contains(keys, key) {
			delete(p, key)
		}
	}
}

func copyFromTo(dst, src map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := src[key]; ok {
			dst[key] = value
		}
	}
}

// copyTo copies source keys to target keys. A pair may be written as "target:source".
func copyTo(dst, src map[string]any, keys ...string) {
	for _, pair := range keys {
		target, source, hasTarget := strings.Cut(pair, ":")
		if !hasTarget {
			target, source = pair, pair
		}
		if value, ok := src[source]; ok {
			dst[target] = value
		}
	}
}

func moveConnectorParam(p map[string]any, from, to string) {
	if value, ok := p[from]; ok {
		p[to] = value
		delete(p, from)
	}
}

func hasParam(p map[string]any, key string) bool {
	value, ok := p[key]
	if !ok || value == nil {
		return false
	}
	if text, ok := value.(string); ok {
		return text != ""
	}
	return true
}

func commandMap(pairs ...any) map[string]any {
	values := make(map[string]any, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		key, ok := pairs[i].(string)
		if !ok || pairs[i+1] == nil {
			continue
		}
		values[key] = pairs[i+1]
	}
	return values
}

// prepareConnectorParams finishes connector requests that need local files, caller identity, or a
// lookup RPC. It is called after inlineFileFlags and before the mapped RPC is sent.
func prepareConnectorParams(ctx context.Context, tr *cliTransport, key string, p map[string]any, cwd string) *CLIError {
	switch connectorFamily(key) {
	case "linear":
		return prepareLinearConnectorParams(ctx, tr, key, p, cwd)
	case "jira":
		return prepareJiraConnectorParams(ctx, tr, key, p)
	case "slack":
		return prepareSlackConnectorParams(key, p, cwd)
	case "google":
		return prepareGoogleConnectorParams(key, p, cwd, tr)
	case "bot":
		return prepareBotConnectorParams(ctx, tr, key, p)
	default:
		return nil
	}
}

func prepareLinearConnectorParams(ctx context.Context, tr *cliTransport, key string, p map[string]any, cwd string) *CLIError {
	if key == "linear connect" {
		if !hasParam(p, "apiKey") {
			return newCLIError("invalid_argument", "`linear connect` reads its API key from stdin; this CLI route needs stdin support before it can call `linear.connect`.", nil)
		}
		return nil
	}
	workspace, _ := p["workspace"].(string)
	delete(p, "workspace")
	if workspace != "" {
		if workspace == "all" && isLinearWriteCommand(key) {
			return newCLIError("linear_invalid_workspace", "--workspace all is not valid for Linear writes", nil)
		}
		p["workspaceId"] = workspace
	}
	if strings.HasPrefix(key, "linear view ") {
		return prepareLinearViewParams(ctx, tr, key, p)
	}
	if isLinearWriteCommand(key) || key == "linear issue" {
		input, _ := p["id"].(string)
		current := p["current"] == true
		if input != "" && current {
			return newCLIError("invalid_argument", "Pass either <id> or --current, not both", nil)
		}
		if key != "linear issue" && input == "" && !current {
			return newCLIError("linear_issue_required", "Pass a Linear issue id or --current", nil)
		}
		delete(p, "id")
		p["input"] = optionalValue(input)
		if current || key == "linear issue" && input == "" {
			p["current"] = true
		} else {
			delete(p, "current")
		}
		p["context"] = linearContext(tr, cwd)
	}
	if key == "linear issue" {
		full := p["full"] == true
		delete(p, "full")
		include := map[string]any{}
		for _, field := range []string{"comments", "children", "attachments", "relations", "activity"} {
			include[field] = full || p[field] == true
			delete(p, field)
		}
		p["include"] = include
		if _, ok := p["depth"]; !ok || include["children"] != true {
			p["depth"] = 0
		} else {
			p["depth"] = connectorIntParam(p["depth"], 0)
		}
	}
	if key == "linear list-issues" {
		if value, ok := p["priority"]; ok {
			p["priority"] = connectorIntParam(value, -1)
		}
	}
	if key == "linear list-issues" || key == "linear list" || key == "linear search" || key == "linear project list" {
		if value, ok := p["limit"]; ok {
			p["limit"] = connectorIntParam(value, 0)
		}
	}
	if strings.HasPrefix(key, "linear team ") {
		moveConnectorParam(p, "team", "teamInput")
	}
	if key == "linear relation add" || key == "linear relation remove" || key == "linear relation rm" {
		relationships := map[string]string{"blocks": "blocks", "blocked-by": "blockedBy", "related": "relatedTo", "duplicate-of": "duplicateOf"}
		relation, _ := p["type"].(string)
		mapped := relationships[relation]
		if mapped == "" {
			return newCLIError("invalid_argument", "--type must be blocks, blocked-by, related, or duplicate-of", nil)
		}
		p["relatedInput"] = p["related"]
		p["relationship"] = mapped
		p["operation"] = "add"
		if strings.HasSuffix(key, "remove") || strings.HasSuffix(key, "rm") {
			p["operation"] = "remove"
		}
		delete(p, "related")
		delete(p, "type")
	}
	if strings.HasPrefix(key, "linear assignee ") {
		p["operation"] = "assignee"
		if key == "linear assignee clear" {
			p["assigneeId"] = nil
		} else if p["me"] == true {
			p["assigneeMe"] = true
		} else if value, ok := p["toId"]; ok {
			p["assigneeId"] = value
		}
		delete(p, "toId")
		delete(p, "me")
	}
	if strings.HasPrefix(key, "linear priority ") {
		p["operation"] = "priority"
		if key == "linear priority clear" {
			p["priority"] = 0
		} else {
			value, ok := p["to"].(string)
			if !ok {
				return newCLIError("invalid_argument", "Missing --to", nil)
			}
			priority, valid := linearPriority(value)
			if !valid {
				return newCLIError("invalid_argument", "--to must be none, low, medium, high, or urgent", nil)
			}
			p["priority"] = priority
		}
		delete(p, "to")
	}
	if strings.HasPrefix(key, "linear estimate ") {
		p["operation"] = "estimate"
		if key == "linear estimate clear" {
			p["estimate"] = nil
		} else if value, ok := p["to"]; ok {
			n := connectorIntParam(value, -1)
			if n < 0 {
				return newCLIError("invalid_argument", "--to must be a non-negative integer", nil)
			}
			p["estimate"] = n
		}
		delete(p, "to")
	}
	if strings.HasPrefix(key, "linear due-date ") {
		p["operation"] = "dueDate"
		if key == "linear due-date clear" {
			p["dueDate"] = nil
		} else if value, ok := p["to"]; ok {
			p["dueDate"] = value
		}
		delete(p, "to")
	}
	if strings.HasPrefix(key, "linear label ") {
		p["operation"] = "labels"
		mode := map[string]string{"linear label add": "add", "linear label remove": "remove", "linear label set": "set"}[key]
		p["labelMode"] = mode
		p["labels"] = stringSlice(p["label"])
		delete(p, "label")
	}
	if key == "linear comment edit" || key == "linear comment delete" || key == "linear comment rm" {
		moveConnectorParam(p, "id", "commentId")
	}
	if key == "linear comment add" && tr != nil && !tr.isRemote {
		if session := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_ID")); session != "" {
			p["callerSessionId"] = session
		}
	}
	if key == "linear save-issue" {
		if body, hasBody := p["body"]; hasBody {
			if _, alsoDescription := p["description"]; alsoDescription {
				return newCLIError("invalid_argument", "Use either --description or --body, not both", nil)
			}
			p["description"] = body
			delete(p, "body")
		}
	} else if key == "linear create" {
		moveConnectorParam(p, "team", "teamInput")
		moveConnectorParam(p, "project", "projectInput")
		moveConnectorParam(p, "parent", "parentInput")
	}
	if key == "linear save-issue" || key == "linear create" {
		if value, ok := p["priority"]; ok {
			priority, valid := linearPriority(fmt.Sprint(value))
			if !valid {
				return newCLIError("invalid_argument", "--priority must be none, low, medium, high, or urgent", nil)
			}
			p["priority"] = priority
		}
	}
	if key == "linear save-issue" {
		if value, ok := p["estimate"]; ok {
			if value == "null" {
				p["estimate"] = nil
			} else {
				n := connectorIntParam(value, -1)
				if n < 0 {
					return newCLIError("invalid_argument", "--estimate must be a non-negative integer or null", nil)
				}
				p["estimate"] = n
			}
		}
		if value, ok := p["dueDate"]; ok && value == "null" {
			p["dueDate"] = nil
		}
		delete(p, "team")
		delete(p, "parentId")
	} else if key == "linear create" {
		if value, ok := p["estimate"]; ok {
			n := connectorIntParam(value, -1)
			if n < 0 {
				return newCLIError("invalid_argument", "--estimate must be a non-negative integer", nil)
			}
			p["estimate"] = n
		}
		p["labels"] = stringSlice(p["label"])
		delete(p, "label")
	}
	if key == "linear attach" {
		if raw, ok := p["url"].(string); ok {
			parsedURL, err := url.Parse(raw)
			if err != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") || parsedURL.Host == "" {
				return newCLIError("linear_invalid_url", "--url must be an absolute http(s) URL", nil)
			}
		}
	}
	return nil
}

func isLinearWriteCommand(key string) bool {
	return key == "linear save-issue" || key == "linear status set" || strings.HasPrefix(key, "linear assignee ") ||
		strings.HasPrefix(key, "linear priority ") || strings.HasPrefix(key, "linear estimate ") ||
		strings.HasPrefix(key, "linear due-date ") || strings.HasPrefix(key, "linear label ") ||
		strings.HasPrefix(key, "linear comment ") || strings.HasPrefix(key, "linear relation ") ||
		key == "linear attach" || key == "linear create"
}

func linearContext(tr *cliTransport, cwd string) map[string]any {
	remote := tr != nil && tr.isRemote
	context := map[string]any{"remote": remote}
	if !remote && cwd != "" {
		context["cwd"] = cwd
	}
	if worktree := strings.TrimSpace(os.Getenv("ORCA_WORKTREE_ID")); worktree != "" {
		context["worktreeId"] = worktree
	}
	if terminal := strings.TrimSpace(os.Getenv("ORCA_TERMINAL_HANDLE")); terminal != "" {
		context["terminalHandle"] = terminal
	}
	return context
}

func linearPriority(value string) (int, bool) {
	switch strings.ToLower(value) {
	case "none":
		return 0, true
	case "urgent":
		return 1, true
	case "high":
		return 2, true
	case "medium":
		return 3, true
	case "low":
		return 4, true
	default:
		return 0, false
	}
}

func prepareLinearViewParams(ctx context.Context, tr *cliTransport, key string, p map[string]any) *CLIError {
	workspace, _ := p["workspaceId"].(string)
	model, _ := p["model"].(string)
	if key == "linear view list" {
		if model == "" || model == "all" {
			return newCLIError("invalid_argument", "`linear view list` defaults to both issue and project views; select --model issue or --model project for the single RPC route.", nil)
		}
		if model != "issue" && model != "project" {
			return newCLIError("invalid_argument", "--model must be issue, project, or all", nil)
		}
		limit := connectorIntParam(p["limit"], 50)
		if limit < 1 {
			return newCLIError("invalid_argument", "--limit must be a positive integer", nil)
		}
		connectorReplace(p, map[string]any{"model": model, "limit": min(limit, 50)})
		if workspace != "" {
			p["workspaceId"] = workspace
		}
		return nil
	}
	rawInput, _ := p["id"].(string)
	if strings.TrimSpace(rawInput) == "" {
		return newCLIError("invalid_argument", "Pass a Linear custom view UUID, slug, or URL.", nil)
	}
	viewID := rawInput
	if parsed, err := url.Parse(rawInput); err == nil && parsed.IsAbs() {
		parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
		if len(parts) >= 3 && parts[len(parts)-2] == "view" {
			viewID = parts[len(parts)-1]
		} else {
			return newCLIError("invalid_argument", "Expected a Linear custom view URL.", nil)
		}
	}
	if workspace == "" {
		var status struct {
			SelectedWorkspaceID string `json:"selectedWorkspaceId"`
			ActiveWorkspaceID   string `json:"activeWorkspaceId"`
			Workspaces          []struct {
				ID string `json:"id"`
			} `json:"workspaces"`
		}
		if err := connectorCall(ctx, tr, "linear.status", map[string]any{}, &status); err != nil {
			return err
		}
		workspace = status.SelectedWorkspaceID
		if workspace == "" || workspace == "all" {
			workspace = status.ActiveWorkspaceID
		}
		if workspace == "" && len(status.Workspaces) == 1 {
			workspace = status.Workspaces[0].ID
		}
		if workspace == "" {
			return newCLIError("linear_invalid_workspace", "Could not pick a Linear workspace; pass --workspace <id>.", nil)
		}
	}
	if model == "" {
		model = "issue"
	}
	if model != "issue" && model != "project" {
		return newCLIError("invalid_argument", "--model must be issue or project", nil)
	}
	if key == "linear view show" && p["model"] == nil {
		for _, candidate := range []string{"issue", "project"} {
			var result json.RawMessage
			if err := connectorCall(ctx, tr, "linear.getCustomView", map[string]any{"viewId": viewID, "model": candidate, "workspaceId": workspace}, &result); err != nil {
				return err
			}
			if string(result) != "null" && len(result) > 0 {
				model = candidate
				break
			}
		}
	}
	if key == "linear view issues" || key == "linear view projects" {
		if !isLinearUUID(viewID) {
			var view struct {
				ID string `json:"id"`
			}
			if err := connectorCall(ctx, tr, "linear.getCustomView", map[string]any{"viewId": strings.ToLower(viewID), "model": model, "workspaceId": workspace}, &view); err != nil {
				return err
			}
			if view.ID == "" {
				return newCLIError("linear_not_found", "Linear custom view not found: "+rawInput, nil)
			}
			viewID = view.ID
		}
	}
	if key == "linear view show" {
		connectorReplace(p, map[string]any{"viewId": viewID, "model": model, "workspaceId": workspace})
		return nil
	}
	limit := connectorIntParam(p["limit"], 100)
	if limit < 1 {
		return newCLIError("invalid_argument", "--limit must be a positive integer", nil)
	}
	connectorReplace(p, map[string]any{"viewId": viewID, "limit": limit, "workspaceId": workspace})
	return nil
}

func isLinearUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, c := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func optionalValue(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func connectorIntParam(value any, fallback int) int {
	switch number := value.(type) {
	case int:
		return number
	case int64:
		return int(number)
	case float64:
		return int(number)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(number))
		if err == nil {
			return parsed
		}
	}
	return fallback
}

func stringSlice(value any) []string {
	switch values := value.(type) {
	case []string:
		return append([]string(nil), values...)
	case []any:
		result := make([]string, 0, len(values))
		for _, item := range values {
			if text, ok := item.(string); ok {
				result = append(result, text)
			}
		}
		return result
	case string:
		if values != "" {
			return []string{values}
		}
	}
	return nil
}

func connectorCall(ctx context.Context, tr *cliTransport, method string, params any, dst any) *CLIError {
	if tr == nil || tr.callFn == nil {
		return newCLIError("runtime_unavailable", "The CLI runtime is not connected.", nil)
	}
	raw, _, callErr := tr.callFn(ctx, method, params)
	if callErr != nil {
		return callErr
	}
	if dst != nil && json.Unmarshal(raw, dst) != nil {
		return newCLIError("invalid_runtime_response", "The runtime returned an invalid response for "+method+".", nil)
	}
	return nil
}

type jiraConnectorSite struct {
	ID      string `json:"id"`
	SiteURL string `json:"siteUrl"`
}

type jiraConnectorStatus struct {
	Sites           []jiraConnectorSite `json:"sites"`
	SelectedSiteID  string              `json:"selectedSiteId"`
	CredentialError string              `json:"credentialError"`
}

type jiraConnectorTarget struct {
	Key    string
	SiteID string
}

var jiraIssueKeyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-\d+$`)

func prepareJiraConnectorParams(ctx context.Context, tr *cliTransport, key string, p map[string]any) *CLIError {
	if key == "jira connection" {
		return nil
	}
	var status struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := connectorCall(ctx, tr, "status.get", map[string]any{}, &status); err != nil {
		return err
	}
	if !containsString(status.Capabilities, "jira.agent-access.v1") {
		return newCLIError("incompatible_runtime", "Update Orca on the execution host to use verified Jira commands.", nil)
	}
	var result jiraConnectorStatus
	if err := connectorCall(ctx, tr, "jira.status", map[string]any{}, &result); err != nil {
		return err
	}
	if result.CredentialError != "" {
		return newCLIError("jira_credentials_unavailable", result.CredentialError, nil)
	}
	input, _ := p["key"].(string)
	target, err := chooseJiraConnectorTarget(input, stringValue(p["site"]), result)
	if err != nil {
		return err
	}
	delete(p, "site")
	p["siteId"] = target.SiteID
	p["strict"] = true
	if target.Key != "" {
		p["key"] = target.Key
	}
	if key == "jira create" {
		projectInput, _ := p["project"].(string)
		issueTypeID, _ := p["type"].(string)
		title, _ := p["title"].(string)
		if strings.TrimSpace(projectInput) == "" || strings.TrimSpace(issueTypeID) == "" || strings.TrimSpace(title) == "" {
			return newCLIError("invalid_argument", "Project, issue type and title cannot be blank.", nil)
		}
		var projects []struct {
			ID  string `json:"id"`
			Key string `json:"key"`
		}
		if err := connectorCall(ctx, tr, "jira.listProjects", map[string]any{"siteId": target.SiteID, "strict": true}, &projects); err != nil {
			return err
		}
		var matches []string
		for _, project := range projects {
			if project.ID == projectInput || strings.EqualFold(project.Key, projectInput) {
				matches = append(matches, project.ID)
			}
		}
		if len(matches) != 1 {
			return newCLIError("invalid_argument", "Project did not match exactly one project on this Jira site. Use `"+InvokedCLICommandName()+" jira project list`.", nil)
		}
		params := map[string]any{
			"siteId": target.SiteID, "projectId": matches[0], "issueTypeId": issueTypeID,
			"title": title, "userFieldKeys": stringSlice(p["userField"]),
		}
		if body, ok := p["body"]; ok {
			params["description"] = body
		}
		if encoded, ok := p["fieldsJson"].(string); ok {
			var fields map[string]any
			if err := json.Unmarshal([]byte(encoded), &fields); err != nil || fields == nil {
				return newCLIError("invalid_argument", "--fields-json must be a JSON object.", nil)
			}
			for _, standard := range []string{"project", "issuetype", "summary", "description"} {
				if _, exists := fields[standard]; exists {
					return newCLIError("invalid_argument", "Use the project, type, title and body flags for standard fields.", nil)
				}
			}
			params["customFields"] = fields
		}
		connectorReplace(p, params)
		return nil
	}
	if key == "jira status set" {
		wanted, _ := p["to"].(string)
		explicit, _ := p["toId"].(string)
		if (strings.TrimSpace(wanted) == "") == (strings.TrimSpace(explicit) == "") {
			return newCLIError("invalid_argument", "Pass exactly one of --to <name> or --to-id <transitionId>.", nil)
		}
		var transitions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			To   struct {
				Name string `json:"name"`
			} `json:"to"`
		}
		if err := connectorCall(ctx, tr, "jira.listTransitions", map[string]any{"key": target.Key, "siteId": target.SiteID, "strict": true}, &transitions); err != nil {
			return err
		}
		var matches []string
		for _, transition := range transitions {
			if explicit != "" && transition.ID == explicit || wanted != "" && (strings.EqualFold(transition.Name, wanted) || strings.EqualFold(transition.To.Name, wanted)) {
				matches = append(matches, transition.ID)
			}
		}
		if len(matches) != 1 {
			return newCLIError("invalid_argument", "Expected one available Jira transition; choose --to-id from `jira status list`.", nil)
		}
		connectorReplace(p, map[string]any{"key": target.Key, "siteId": target.SiteID, "updates": map[string]any{"transitionId": matches[0]}})
		return nil
	}
	if strings.HasPrefix(key, "jira assignee ") || strings.HasPrefix(key, "jira priority ") || strings.HasPrefix(key, "jira label ") {
		updates := map[string]any{}
		switch key {
		case "jira assignee clear":
			updates["assigneeAccountId"] = nil
		case "jira assignee set":
			if strings.TrimSpace(stringValue(p["toId"])) == "" {
				return newCLIError("invalid_argument", "--to-id cannot be blank.", nil)
			}
			updates["assigneeAccountId"] = p["toId"]
		case "jira priority clear":
			updates["priorityId"] = nil
		case "jira priority set":
			if strings.TrimSpace(stringValue(p["toId"])) == "" {
				return newCLIError("invalid_argument", "--to-id cannot be blank.", nil)
			}
			updates["priorityId"] = p["toId"]
		case "jira label set", "jira label add", "jira label rm":
			labels := stringSlice(p["label"])
			for _, label := range labels {
				if strings.TrimSpace(label) == "" || strings.ContainsAny(label, " \t\r\n") {
					return newCLIError("invalid_argument", "--label is required and each label must be nonempty without whitespace.", nil)
				}
			}
			if len(labels) == 0 {
				return newCLIError("invalid_argument", "--label is required and each label must be nonempty without whitespace.", nil)
			}
			if key == "jira label set" {
				updates["labels"] = labels
			} else {
				op := "add"
				if key == "jira label rm" {
					op = "remove"
				}
				updates["labelOperations"] = map[string]any{op: labels}
			}
		}
		connectorReplace(p, map[string]any{"key": target.Key, "siteId": target.SiteID, "updates": updates})
		return nil
	}
	if key == "jira comment add" {
		body, _ := p["body"].(string)
		if strings.TrimSpace(body) == "" {
			return newCLIError("invalid_argument", "Comment body cannot be blank.", nil)
		}
		connectorReplace(p, map[string]any{"key": target.Key, "siteId": target.SiteID, "body": body})
		return nil
	}
	if key == "jira issue" || key == "jira comment list" || key == "jira status list" {
		p["key"] = target.Key
	}
	return nil
}

func chooseJiraConnectorTarget(input, explicit string, status jiraConnectorStatus) (jiraConnectorTarget, *CLIError) {
	if explicit == "all" {
		return jiraConnectorTarget{}, newCLIError("invalid_argument", "Choose one Jira site ID; --site all is unsupported.", nil)
	}
	key := strings.TrimSpace(input)
	urlIdentity := ""
	if key != "" {
		if issueKey, identity, ok := parseJiraConnectorIssue(key); ok {
			key, urlIdentity = issueKey, identity
		} else if !jiraIssueKeyPattern.MatchString(key) {
			return jiraConnectorTarget{}, newCLIError("invalid_argument", "Expected a Jira issue key or browse URL.", nil)
		}
	}
	var candidates []jiraConnectorSite
	for _, site := range status.Sites {
		if explicit != "" && site.ID != explicit {
			continue
		}
		if urlIdentity != "" && jiraConnectorSiteIdentity(site.SiteURL) != urlIdentity {
			continue
		}
		candidates = append(candidates, site)
	}
	if explicit == "" && urlIdentity == "" && status.SelectedSiteID != "" && status.SelectedSiteID != "all" {
		for _, site := range candidates {
			if site.ID == status.SelectedSiteID {
				return jiraConnectorTarget{Key: strings.ToUpper(key), SiteID: site.ID}, nil
			}
		}
	}
	if len(candidates) != 1 {
		if len(candidates) == 0 {
			return jiraConnectorTarget{}, newCLIError("invalid_argument", "No matching connected Jira site. Check `"+InvokedCLICommandName()+" jira connection` and Orca Jira settings.", nil)
		}
		return jiraConnectorTarget{}, newCLIError("invalid_argument", "Multiple Jira sites match. Select one with --site using `"+InvokedCLICommandName()+" jira connection`.", nil)
	}
	return jiraConnectorTarget{Key: strings.ToUpper(key), SiteID: candidates[0].ID}, nil
}

func parseJiraConnectorIssue(input string) (string, string, bool) {
	u, err := url.Parse(strings.TrimSpace(input))
	if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return "", "", false
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	var issueKey string
	for _, marker := range []string{"/browse/", "/servicedesk/customer/portal/"} {
		if index := strings.LastIndex(strings.ToLower(path), marker); index >= 0 {
			issueKey = path[index+len(marker):]
			if marker == "/servicedesk/customer/portal/" {
				if slash := strings.IndexByte(issueKey, '/'); slash >= 0 {
					issueKey = issueKey[slash+1:]
				}
			}
			break
		}
	}
	if issueKey == "" {
		segments := strings.Split(strings.Trim(path, "/"), "/")
		for i := 0; i+1 < len(segments); i++ {
			if (segments[i] == "issues" || strings.HasPrefix(segments[i], "issue")) && jiraIssueKeyPattern.MatchString(segments[i+1]) {
				issueKey = segments[i+1]
			}
		}
		if issueKey == "" {
			issueKey = u.Query().Get("selectedIssue")
		}
	}
	if !jiraIssueKeyPattern.MatchString(issueKey) {
		return "", "", false
	}
	origin := strings.ToLower(u.Scheme + "://" + u.Host)
	sitePath := strings.TrimRight(u.Path, "/")
	if strings.EqualFold(sitePath, "/jira") && (strings.HasSuffix(strings.ToLower(u.Hostname()), ".atlassian.net") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".jira.com")) {
		sitePath = ""
	}
	if sitePath == "/" {
		sitePath = ""
	}
	return strings.ToUpper(issueKey), origin + sitePath, true
}

func jiraConnectorSiteIdentity(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	path := strings.TrimRight(u.Path, "/")
	if strings.EqualFold(path, "/jira") && (strings.HasSuffix(strings.ToLower(u.Hostname()), ".atlassian.net") || strings.HasSuffix(strings.ToLower(u.Hostname()), ".jira.com")) {
		path = ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host + path)
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func prepareSlackConnectorParams(key string, p map[string]any, cwd string) *CLIError {
	verb, _ := p["verb"].(string)
	if verb == "" {
		return nil
	}
	if key == "slack attach" {
		return newCLIError("invalid_argument", "`slack attach` needs two connector.act calls and a file upload; this route helper cannot complete that local upload flow.", nil)
	}
	if session := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_ID")); session != "" {
		p["sessionId"] = session
	} else {
		return newCLIError("not_a_bot_session", "`"+InvokedCLICommandName()+" slack` requires the injected bot chat session.", nil)
	}
	if verb == "read" {
		args := mapValue(p["args"])
		if _, has := args["download"]; has {
			return newCLIError("invalid_argument", "`slack read --download` needs a local streaming download handler after the RPC.", nil)
		}
	}
	args := mapValue(p["args"])
	if verb == "post" && hasParam(args, "cardFile") {
		return newCLIError("invalid_argument", "`slack post --card-file` requires the Slack card file parser and stdin handling.", nil)
	}
	if textFile, ok := args["textFile"].(string); ok {
		if _, both := args["text"]; both {
			return newCLIError("invalid_argument", "Use either --text or --text-file, not both.", nil)
		}
		text, err := readConnectorTextFile(cwd, textFile)
		if err != nil {
			return err
		}
		args["text"] = text
		delete(args, "textFile")
	}
	if _, present := args["at"]; present {
		at := stringValue(args["at"])
		postAt, err := slackPostAt(at, time.Now())
		if err != nil {
			return err
		}
		args["postAt"] = postAt
		delete(args, "at")
	}
	if verb == "post" || verb == "edit" || verb == "canvas" {
		text := stringValue(args["text"])
		if strings.TrimSpace(text) == "" {
			return newCLIError("invalid_argument", "Message text cannot be empty.", nil)
		}
	}
	if verb == "post" {
		if _, has := args["at"]; !has {
			id, err := connectorUUID()
			if err != nil {
				return newCLIError("runtime_error", "Could not create a Slack post ID.", nil)
			}
			args["postId"] = id
		}
	}
	if verb == "find" {
		search := mapValue(args["search"])
		if len(search) > 0 {
			searchText := stringValue(search["text"])
			if searchText == "" {
				return newCLIError("invalid_argument", "Slack search text cannot be empty.", nil)
			}
			if limit, ok := search["limit"]; ok {
				search["limit"] = connectorIntParam(limit, 0)
			}
			args["search"] = search
		}
	}
	if verb == "list" {
		items := stringSlice(args["item"])
		if len(items) == 0 || len(items) > 50 {
			return newCLIError("invalid_argument", "A Slack list needs 1 to 50 --item values.", nil)
		}
		args["items"] = items
		delete(args, "item")
	}
	if verb == "read" {
		if limit, ok := args["limit"]; ok {
			args["limit"] = connectorIntParam(limit, 0)
		}
	}
	if ref := stringValue(p["ref"]); ref != "" && isNonSlackReference(ref) {
		return newCLIError("invalid_argument", "`"+InvokedCLICommandName()+" slack` accepts Slack refs. Use the matching Linear or GitHub command for that reference.", nil)
	}
	p["args"] = args
	return nil
}

func isNonSlackReference(ref string) bool {
	if jiraIssueKeyPattern.MatchString(ref) || strings.HasPrefix(ref, "linear:") || strings.HasPrefix(ref, "github:") {
		return true
	}
	return strings.Contains(ref, "github.com/") || strings.Contains(ref, "linear.app/") || strings.Contains(ref, "/issues/")
}

func slackPostAt(value string, now time.Time) (int64, *CLIError) {
	value = strings.TrimSpace(value)
	if match := regexp.MustCompile(`^\+(\d+)([mhd])$`).FindStringSubmatch(value); len(match) == 3 {
		n, err := strconv.Atoi(match[1])
		if err != nil {
			return 0, newCLIError("invalid_argument", "Invalid --at duration.", nil)
		}
		seconds := int64(n) * map[string]int64{"m": 60, "h": 3600, "d": 86400}[match[2]]
		postAt := now.Unix() + seconds
		if postAt < now.Unix()+60 || postAt > now.Unix()+120*86400 {
			return 0, newCLIError("invalid_argument", "--at must be at least a minute and no more than 120 days ahead.", nil)
		}
		return postAt, nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", "2006-01-02T15:04:05.999999999Z07:00"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			postAt := parsed.Unix()
			if postAt < now.Unix()+60 || postAt > now.Unix()+120*86400 {
				return 0, newCLIError("invalid_argument", "--at must be at least a minute and no more than 120 days ahead.", nil)
			}
			return postAt, nil
		}
	}
	return 0, newCLIError("invalid_argument", "--at takes a relative duration (+30m, +2h, +3d) or a zoned timestamp.", nil)
}

func prepareGoogleConnectorParams(key string, p map[string]any, cwd string, tr *cliTransport) *CLIError {
	if tr != nil && tr.isRemote {
		return newCLIError("invalid_argument", "Google account commands must run on the computer that owns the Google account.", nil)
	}
	if key == "google connect" {
		return newCLIError("invalid_argument", "`google connect` is an interactive sign-in flow; it needs start/wait/cancel/paste handling.", nil)
	}
	if key == "google client export" {
		return newCLIError("invalid_argument", "`google client export` needs a local output-file write after the RPC.", nil)
	}
	if key == "drive read" && hasParam(p, "download") || key == "gmail read" && hasParam(p, "download") {
		return newCLIError("invalid_argument", "This download route needs a local save handler after the RPC.", nil)
	}
	caller := googleCallerParams()
	for name, value := range caller {
		p[name] = value
	}
	if key == "google client import" {
		path := stringValue(p["file"])
		if path == "" {
			return newCLIError("invalid_argument", "Missing --file.", nil)
		}
		content, err := readConnectorTextFile(cwd, path)
		if err != nil {
			return err
		}
		p["file"] = content
	}
	if key == "google bot" {
		selector := stringValue(p["bot"])
		if selector == "" {
			return newCLIError("invalid_argument", "Missing --bot.", nil)
		}
		id, err := resolveBotID(context.Background(), tr, selector)
		if err != nil {
			return err
		}
		on, off := p["on"] == true, p["off"] == true
		accounts, hasAccounts := p["accounts"]
		if boolCount(on, off, hasAccounts) != 1 {
			return newCLIError("invalid_argument", "Pass one of --on, --off or --accounts.", nil)
		}
		params := map[string]any{"botId": id, "on": !off}
		if hasAccounts {
			parsed, valid := parseGoogleAccounts(stringValue(accounts))
			if !valid {
				return newCLIError("invalid_argument", "--accounts takes Google account emails, comma-separated.", nil)
			}
			params["accounts"] = parsed
		} else if on {
			params["allAccounts"] = true
		}
		for name, value := range caller {
			params[name] = value
		}
		connectorReplace(p, params)
	}
	if key == "drive upload" {
		path := stringValue(p["path"])
		filePath := connectorPath(cwd, path)
		data, err := os.ReadFile(filePath)
		if err != nil {
			return newCLIError("invalid_argument", "Could not read --path: "+err.Error(), nil)
		}
		if len(data) > 589000 {
			return newCLIError("invalid_argument", "Drive upload is too large for one request.", nil)
		}
		params := map[string]any{"name": filepath.Base(filePath), "data": base64.StdEncoding.EncodeToString(data)}
		copyTo(params, p, "folder", "convert")
		if params["convert"] == true {
			// The RPC flag is also called convert.
		} else {
			delete(params, "convert")
		}
		for name, value := range caller {
			params[name] = value
		}
		connectorReplace(p, params)
	}
	if strings.HasPrefix(key, "docs ") {
		if body, ok := p["body"]; ok {
			if key == "docs comment" {
				p["text"] = body
			} else {
				p["markdown"] = body
			}
			delete(p, "body")
		}
	}
	if key == "docs replace" {
		if file := stringValue(p["pairsFile"]); file != "" {
			if hasParam(p, "old") || hasParam(p, "new") {
				return newCLIError("invalid_argument", "Give either the old and new text or --pairs-file, not both.", nil)
			}
			data, err := readConnectorFile(cwd, file)
			if err != nil {
				return err
			}
			var pairs []any
			if json.Unmarshal(data, &pairs) != nil {
				return newCLIError("invalid_argument", "--pairs-file must be a JSON list of old/new pairs.", nil)
			}
			p["pairs"] = pairs
			delete(p, "pairsFile")
		} else {
			oldText, oldOk := p["old"]
			newText, newOk := p["new"]
			if !oldOk || !newOk {
				return newCLIError("invalid_argument", "Give the exact old and new text or --pairs-file.", nil)
			}
			p["pairs"] = []any{map[string]any{"old": oldText, "new": newText}}
			delete(p, "old")
			delete(p, "new")
		}
		delete(p, "matchCase")
		if p["matchCase"] == true {
			p["matchCase"] = true
		}
	}
	if strings.HasPrefix(key, "sheets ") && key != "sheets create" && key != "sheets read" {
		if file := stringValue(p["valuesFile"]); file != "" {
			if hasParam(p, "values") {
				return newCLIError("invalid_argument", "Use either --values or --values-file, not both.", nil)
			}
			data, err := readConnectorFile(cwd, file)
			if err != nil {
				return err
			}
			var parsedValues any
			if json.Unmarshal(data, &parsedValues) != nil {
				return newCLIError("invalid_argument", "--values must be JSON.", nil)
			}
			p["values"] = parsedValues
			delete(p, "valuesFile")
		} else if raw, ok := p["values"].(string); ok {
			var values any
			if json.Unmarshal([]byte(raw), &values) != nil {
				return newCLIError("invalid_argument", "--values must be JSON.", nil)
			}
			p["values"] = values
		}
	}
	if key == "drive share" {
		p["with"] = splitList(stringValue(p["with"]))
		if _, ok := p["role"]; !ok {
			p["role"] = "reader"
		}
		if p["noNotify"] == true {
			p["notify"] = false
		}
		delete(p, "noNotify")
	}
	if key == "gmail draft" {
		for _, field := range []string{"to", "cc", "bcc"} {
			addresses, err := parseAddressList(p[field])
			if err != nil {
				return newCLIError("invalid_argument", "Invalid --"+field+" address list.", nil)
			}
			p[field] = addresses
		}
		attachments := []any{}
		for _, path := range stringSlice(p["attach"]) {
			filePath := connectorPath(cwd, path)
			data, err := os.ReadFile(filePath)
			if err != nil {
				return newCLIError("invalid_argument", "Could not read --attach: "+err.Error(), nil)
			}
			attachments = append(attachments, map[string]any{"name": filepath.Base(filePath), "data": base64.StdEncoding.EncodeToString(data)})
		}
		p["attachments"] = attachments
		delete(p, "attach")
	}
	if strings.HasPrefix(key, "gmail ") && key != "gmail draft" && key != "gmail read" && key != "gmail search" && key != "gmail send" {
		refs := stringSlice(p["ref"])
		params := map[string]any{"refs": refs, "add": splitList(stringValue(p["add"])), "remove": splitList(stringValue(p["remove"]))}
		for name, value := range caller {
			params[name] = value
		}
		connectorReplace(p, params)
	}
	if strings.HasPrefix(key, "calendar ") {
		if p["calendar"] == "" {
			return newCLIError("invalid_argument", "--calendar must not be empty.", nil)
		}
		if key == "calendar create" || key == "calendar update" {
			addresses, err := parseAddressList(p["with"])
			if err != nil {
				return newCLIError("invalid_argument", "Invalid --with address list.", nil)
			}
			p["with"] = addresses
			without, err := parseAddressList(p["without"])
			if err != nil {
				return newCLIError("invalid_argument", "Invalid --without address list.", nil)
			}
			if key == "calendar update" {
				p["without"] = without
			}
			p["notify"] = p["noNotify"] != true
			delete(p, "noNotify")
		}
		if key == "calendar suggest-time" {
			addresses, err := parseAddressList(p["with"])
			if err != nil {
				return newCLIError("invalid_argument", "Invalid --with address list.", nil)
			}
			p["with"] = addresses
		}
		if key == "calendar respond" {
			p["answer"] = strings.ToLower(stringValue(p["answer"]))
		}
		if key == "calendar delete" && p["noNotify"] == true {
			p["notify"] = false
			delete(p, "noNotify")
		}
	}
	if key == "drive search" || key == "drive list" || key == "gmail search" {
		if value, ok := p["limit"]; ok {
			p["limit"] = connectorIntParam(value, 0)
		}
		moveConnectorParam(p, "page", "pageToken")
	}
	if key == "drive read" || key == "docs read" || key == "gmail read" {
		if value, ok := p["offset"]; ok {
			p["offset"] = connectorIntParam(value, 0)
		}
	}
	for name, value := range caller {
		if _, exists := p[name]; !exists {
			p[name] = value
		}
	}
	return nil
}

func googleCallerParams() map[string]any {
	values := map[string]any{}
	if token := strings.TrimSpace(os.Getenv("ORCA_BOT_TOOLS_TOKEN")); token != "" {
		values["botToken"] = token
	}
	if session := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_ID")); session != "" {
		values["callerSessionId"] = session
	}
	return values
}

func parseGoogleAccounts(value string) ([]string, bool) {
	if strings.TrimSpace(value) == "" {
		return nil, false
	}
	seen := map[string]bool{}
	var accounts []string
	for _, account := range strings.Split(value, ",") {
		account = strings.ToLower(strings.TrimSpace(account))
		if account == "" || !strings.Contains(account, "@") || strings.ContainsAny(account, " \t\r\n") {
			return nil, false
		}
		if !seen[account] {
			accounts = append(accounts, account)
			seen[account] = true
		}
	}
	return accounts, len(accounts) > 0
}

func boolCount(values ...bool) int {
	total := 0
	for _, value := range values {
		if value {
			total++
		}
	}
	return total
}

func parseAddressList(value any) ([]string, error) {
	text := stringValue(value)
	if strings.TrimSpace(text) == "" {
		return []string{}, nil
	}
	addresses, err := mail.ParseAddressList(text)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(addresses))
	for _, address := range addresses {
		result = append(result, address.String())
	}
	return result, nil
}

func splitList(value string) []string {
	var result []string
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' }) {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func connectorPath(cwd, path string) string {
	if filepath.IsAbs(path) || cwd == "" {
		return path
	}
	return filepath.Join(cwd, path)
}

func readConnectorFile(cwd, path string) ([]byte, *CLIError) {
	if path == "-" {
		return nil, newCLIError("invalid_argument", "This connector route requires stdin support for a `-` file path.", nil)
	}
	data, err := os.ReadFile(connectorPath(cwd, path))
	if err != nil {
		return nil, newCLIError("invalid_argument", fmt.Sprintf("Could not read %s: %v", path, err), nil)
	}
	return data, nil
}

func readConnectorTextFile(cwd, path string) (string, *CLIError) {
	data, err := readConnectorFile(cwd, path)
	if err != nil {
		return "", err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	return text, nil
}

func connectorUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	value := hex.EncodeToString(bytes[:])
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:], nil
}

func mapValue(value any) map[string]any {
	if result, ok := value.(map[string]any); ok {
		return result
	}
	return map[string]any{}
}

func resolveBotID(ctx context.Context, tr *cliTransport, selector string) (string, *CLIError) {
	if selector == "" {
		return "", newCLIError("invalid_argument", "Missing bot selector.", nil)
	}
	var result struct {
		Bots []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"bots"`
	}
	if err := connectorCall(ctx, tr, "bots.list", nil, &result); err != nil {
		return "", err
	}
	for _, bot := range result.Bots {
		if bot.ID == selector || strings.EqualFold(bot.Name, selector) {
			return bot.ID, nil
		}
	}
	return "", newCLIError("invalid_argument", "No bot named "+selector, nil)
}

func prepareBotConnectorParams(ctx context.Context, tr *cliTransport, key string, p map[string]any) *CLIError {
	if key == "bot post" && stringValue(p["to"]) != "owner" {
		return newCLIError("invalid_argument", "--to must be owner", nil)
	}
	callerSession := strings.TrimSpace(os.Getenv("ORCA_AGENT_SESSION_ID"))
	if callerSession == "" {
		return newCLIError("invalid_argument", "Run this command from a bot's chat.", nil)
	}
	p["callerSessionId"] = callerSession
	if key != "bot post" {
		if token := strings.TrimSpace(os.Getenv("ORCA_BOT_TOOLS_TOKEN")); token != "" {
			p["botToken"] = token
		}
		if strings.HasPrefix(key, "bot google-setup ") && key != "bot google-setup show" {
			change := mapValue(p["change"])
			if key == "bot google-setup set" {
				for _, field := range []string{"accounts", "services"} {
					if value := stringValue(change[field]); value != "" {
						change[field] = splitList(value)
					}
				}
			}
			if key == "bot google-setup answer" {
				if value := stringValue(change["values"]); value != "" {
					change["values"] = splitList(value)
				}
			}
			p["change"] = change
		}
		return nil
	}
	if selector := stringValue(p["bot"]); selector != "" {
		id, err := resolveBotID(ctx, tr, selector)
		if err != nil {
			return err
		}
		p["botId"] = id
		delete(p, "bot")
	}
	if hasParam(p, "textFile") {
		return newCLIError("invalid_argument", "`bot post --text-file` needs local text-file handling before the connector request.", nil)
	}
	text := stringValue(p["text"])
	if strings.TrimSpace(text) == "" {
		return newCLIError("invalid_argument", "Missing --text.", nil)
	}
	id, err := connectorUUID()
	if err != nil {
		return newCLIError("runtime_error", "Could not create a post ID.", nil)
	}
	p["postId"] = id
	p["text"] = text
	return nil
}
