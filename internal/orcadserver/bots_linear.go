package orcadserver

// Linear connector (local-first): the owner pastes a Linear personal API key; the key is kept in
// the encrypted botsecret store (never in bots.db, never logged or returned). Issues are polled
// through Linear's GraphQL API on this computer, so mentions (`@Orca <handle>`), the label
// `bot:<handle>`, assignments, new issues and moved issues reach the bot's automations.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

var linearAPIURL = "https://api.linear.app/graphql"

var linearPollEvery = 30 * time.Second

type linearAccount struct {
	APIKey      string         `json:"apiKey"`
	Workspace   string         `json:"workspaceId"`
	Name        string         `json:"name"`
	URLKey      string         `json:"urlKey"`
	UserID      string         `json:"userId"`
	UserName    string         `json:"userName"`
	DefaultBots map[string]any `json:"defaultBots,omitempty"` // workspaceId -> botId or nil
}

func linearSecretName() string { return "linear:account" }

func (s *runtimeServer) linearAccount() (linearAccount, bool) {
	var a linearAccount
	ok, _ := s.loadConnectorSecret(linearSecretName(), &a)
	return a, ok && strings.TrimSpace(a.APIKey) != ""
}

func (s *runtimeServer) linearSaveAccount(a linearAccount) error {
	return s.saveConnectorSecret(linearSecretName(), a)
}

func (s *runtimeServer) linearGQL(ctx context.Context, apiKey, query string, vars map[string]any, out any) error {
	body, _ := json.Marshal(map[string]any{"query": query, "variables": vars})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linearAPIURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", apiKey)
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("Linear could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Linear refused the request (%d)", resp.StatusCode)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("Linear answered with something unreadable")
	}
	if len(env.Errors) > 0 {
		return fmt.Errorf("Linear: %s", redactConnectorText(env.Errors[0].Message))
	}
	if out != nil && len(env.Data) > 0 {
		return json.Unmarshal(env.Data, out)
	}
	return nil
}

// linearConnect links the Linear workspace of the given API key to a bot.
func (s *runtimeServer) linearConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID  string `json:"botId"`
		APIKey string `json:"apiKey"`
	}
	_ = json.Unmarshal(raw, &p)
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	key := strings.TrimSpace(p.APIKey)
	if key == "" {
		return nil, botErr("invalid_argument", "Paste a Linear API key")
	}
	var me struct {
		Viewer struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"viewer"`
		Organization struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			URLKey string `json:"urlKey"`
		} `json:"organization"`
	}
	if err := s.linearGQL(ctx, key, `{ viewer { id name } organization { id name urlKey } }`, nil, &me); err != nil {
		return nil, botErr("linear_unauthorized", "Linear refused that API key")
	}
	a, _ := s.linearAccount()
	a.APIKey, a.Workspace, a.Name, a.URLKey, a.UserID, a.UserName = key, me.Organization.ID, me.Organization.Name, me.Organization.URLKey, me.Viewer.ID, me.Viewer.Name
	if a.DefaultBots == nil {
		a.DefaultBots = map[string]any{}
	}
	if err := s.linearSaveAccount(a); err != nil {
		return nil, err
	}
	link := map[string]any{
		"workspaceId": a.Workspace, "workspaceName": a.Name, "urlKey": a.URLKey,
		"userId": a.UserID, "userName": a.UserName,
	}
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		ws := botLinearLinks(b)
		replaced := false
		for i, w := range ws {
			if mapString(w, "workspaceId") == a.Workspace {
				ws[i] = link
				replaced = true
			}
		}
		if !replaced {
			ws = append(ws, link)
		}
		b["linear"] = ws[0]
		b["linearWorkspaces"] = toAnySlice(ws)
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true, "value": map[string]any{"workspaceId": a.Workspace, "name": a.Name, "urlKey": a.URLKey}}, nil
}

func toAnySlice(list []map[string]any) []any {
	out := make([]any, len(list))
	for i, m := range list {
		out[i] = m
	}
	return out
}

func (s *runtimeServer) linearState(ctx context.Context, raw json.RawMessage) (any, error) {
	a, ok := s.linearAccount()
	if !ok {
		return map[string]any{
			"connected":  false,
			"installUrl": "https://linear.app/settings/api",
			"workspaces": []any{},
		}, nil
	}
	// Read the live viewer; fall back to what was saved if Linear is unreachable.
	var me struct {
		Viewer struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"viewer"`
		Organization struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			URLKey string `json:"urlKey"`
		} `json:"organization"`
	}
	if err := s.linearGQL(ctx, a.APIKey, `{ viewer { id name } organization { id name urlKey } }`, nil, &me); err == nil {
		a.UserID, a.UserName = me.Viewer.ID, me.Viewer.Name
		a.Workspace, a.Name, a.URLKey = me.Organization.ID, me.Organization.Name, me.Organization.URLKey
		_ = s.linearSaveAccount(a)
	}
	ws := map[string]any{
		"workspaceId": a.Workspace, "name": a.Name, "urlKey": a.URLKey,
		"installed": true, "userId": a.UserID, "userName": a.UserName,
		"defaultBotId": a.DefaultBots[a.Workspace],
	}
	return map[string]any{
		"connected":  true,
		"installUrl": "https://linear.app/" + firstNonempty(a.URLKey, "settings") + "/settings/administration",
		"workspaces": []any{ws},
	}, nil
}

func (s *runtimeServer) linearMembers(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		Query       string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	a, ok := s.linearAccount()
	if !ok {
		return map[string]any{"members": []any{}, "complete": true}, nil
	}
	var out struct {
		Users struct {
			Nodes []struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				DisplayName string `json:"displayName"`
				Email       string `json:"email"`
				Guest       bool   `json:"guest"`
				AvatarURL   string `json:"avatarUrl"`
			} `json:"nodes"`
		} `json:"users"`
	}
	q := `query($filter: UserFilter) { users(filter: $filter, first: 100) { nodes { id name displayName email guest avatarUrl } } }`
	var vars map[string]any
	if strings.TrimSpace(p.Query) != "" {
		vars = map[string]any{"filter": map[string]any{"or": []any{
			map[string]any{"name": map[string]any{"containsIgnoreCase": p.Query}},
			map[string]any{"displayName": map[string]any{"containsIgnoreCase": p.Query}},
			map[string]any{"email": map[string]any{"containsIgnoreCase": p.Query}},
		}}}
	}
	if err := s.linearGQL(ctx, a.APIKey, q, vars, &out); err != nil {
		return nil, botErr("linear_unavailable", "Linear could not be read for its members")
	}
	members := make([]any, 0, len(out.Users.Nodes))
	needle := strings.ToLower(strings.TrimSpace(p.Query))
	for _, u := range out.Users.Nodes {
		name := firstNonempty(u.DisplayName, u.Name, u.Email)
		if needle != "" && !strings.Contains(strings.ToLower(name+" "+u.Email), needle) {
			continue
		}
		if u.Guest {
			name += " (guest)"
		}
		handle := ""
		if i := strings.IndexByte(u.Email, '@'); i > 0 {
			handle = strings.Split(u.Email[:i], "+")[0]
		}
		m := map[string]any{"id": u.ID, "name": name}
		if handle != "" {
			m["handle"] = handle
		}
		if u.AvatarURL != "" {
			m["avatarUrl"] = u.AvatarURL
		}
		members = append(members, m)
	}
	return map[string]any{"members": members, "complete": true}, nil
}

func (s *runtimeServer) linearSetDefaultBot(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		WorkspaceID string  `json:"workspaceId"`
		BotID       *string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	a, ok := s.linearAccount()
	if !ok {
		return nil, botErr("not_connected", "Linear is not connected")
	}
	if a.DefaultBots == nil {
		a.DefaultBots = map[string]any{}
	}
	if p.BotID == nil || *p.BotID == "" {
		a.DefaultBots[p.WorkspaceID] = nil
	} else {
		b, err := s.botByID(ctx, *p.BotID)
		if err != nil || b == nil {
			return nil, botErr("not_found", "Bot not found")
		}
		a.DefaultBots[p.WorkspaceID] = *p.BotID
	}
	if err := s.linearSaveAccount(a); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) linearUnlink(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		WorkspaceID string `json:"workspaceId"`
		BotID       string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	if p.BotID != "" {
		if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
			ws := botLinearLinks(b)
			var keep []map[string]any
			for _, w := range ws {
				if p.WorkspaceID == "" || mapString(w, "workspaceId") == p.WorkspaceID {
					continue
				}
				keep = append(keep, w)
			}
			if len(keep) == 0 {
				b["linear"] = nil
				b["linearWorkspaces"] = []any{}
			} else {
				b["linear"] = keep[0]
				b["linearWorkspaces"] = toAnySlice(keep)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	} else {
		// Unlink the account for every bot, as the connector panel's Unlink does.
		bots, _ := s.readBots(ctx)
		for _, b := range bots {
			id := botString(b, "id")
			if len(botLinearLinks(b)) == 0 {
				continue
			}
			_ = s.mutateBot(ctx, id, func(rec botRecord) error {
				rec["linear"] = nil
				rec["linearWorkspaces"] = []any{}
				return nil
			})
		}
		_ = s.deleteConnectorSecret(linearSecretName())
	}
	// Once no bot links the workspace, the account key has nothing to serve.
	if p.BotID != "" {
		bots, _ := s.readBots(ctx)
		still := false
		for _, b := range bots {
			if len(botLinearLinks(b)) > 0 {
				still = true
			}
		}
		if !still {
			_ = s.deleteConnectorSecret(linearSecretName())
		}
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

// runLinearLoop polls Linear for the bot's linked workspace.
func (s *runtimeServer) runLinearLoop(ctx context.Context, key string, d connectorDesired) {
	m := s.connectors()
	m.setStatus(key, connectorStatus{Kind: connLinear, Instance: d.Instance, State: "on", PollState: "connected", UpdatedAt: time.Now().UnixMilli()})
	s.pollLinearOnce(ctx, d.BotID, d.Instance)
	ticker := time.NewTicker(linearPollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.setStatus(key, connectorStatus{Kind: connLinear, Instance: d.Instance, State: "off", UpdatedAt: time.Now().UnixMilli()})
			return
		case <-ticker.C:
			s.pollLinearOnce(ctx, d.BotID, d.Instance)
		}
	}
}

func (s *runtimeServer) linearCursor(ctx context.Context, botID, workspaceID string) int64 {
	db, err := s.botItemsDB()
	if err != nil {
		return 0
	}
	var raw string
	if db.QueryRowContext(ctx, `SELECT value FROM connector_state WHERE bot_id = ? AND connector = 'linear' AND key = ?`, botID, "cursor:"+workspaceID).Scan(&raw) != nil {
		return 0
	}
	var at int64
	_ = json.Unmarshal([]byte(raw), &at)
	return at
}

func (s *runtimeServer) saveLinearCursor(ctx context.Context, botID, workspaceID string, at int64) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	b, _ := json.Marshal(at)
	_, _ = db.ExecContext(ctx, `INSERT INTO connector_state(bot_id, connector, key, value, updated_at) VALUES(?, 'linear', ?, ?, ?)
		ON CONFLICT(bot_id, connector, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		botID, "cursor:"+workspaceID, string(b), time.Now().UnixMilli())
}

func (s *runtimeServer) pollLinearOnce(ctx context.Context, botID, workspaceID string) {
	a, ok := s.linearAccount()
	if !ok || a.Workspace != workspaceID {
		return
	}
	b, err := s.byBotIDRaw(ctx, botID)
	if err != nil || b == nil {
		return
	}
	handle := botHandle(b)
	since := s.linearCursor(ctx, botID, workspaceID)
	var out struct {
		Issues struct {
			Nodes []struct {
				ID          string `json:"id"`
				Identifier  string `json:"identifier"`
				Title       string `json:"title"`
				Description string `json:"description"`
				URL         string `json:"url"`
				UpdatedAt   string `json:"updatedAt"`
				State       struct {
					Name string `json:"name"`
				} `json:"state"`
				Assignee struct {
					ID string `json:"id"`
				} `json:"assignee"`
				Labels struct {
					Nodes []struct {
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"labels"`
				Project struct {
					Name string `json:"name"`
				} `json:"project"`
				Team struct {
					Key string `json:"key"`
				} `json:"team"`
			} `json:"nodes"`
		} `json:"issues"`
	}
	q := `query($since: DateTimeOrDuration) { issues(filter: { updatedAt: { gt: $since } }, first: 100, orderBy: updatedAt) { nodes { id identifier title description url updatedAt state { name } assignee { id } labels { nodes { name } } project { name } team { key } } } }`
	var vars map[string]any
	if since > 0 {
		vars = map[string]any{"since": time.UnixMilli(since).UTC().Format(time.RFC3339)}
	}
	if err := s.linearGQL(ctx, a.APIKey, q, vars, &out); err != nil {
		m := s.connectors()
		m.setStatus(connectorLoopKey(botID, connLinear, workspaceID), connectorStatus{Kind: connLinear, Instance: workspaceID, State: "on", PollState: "reconnecting", LastError: err.Error(), UpdatedAt: time.Now().UnixMilli()})
		return
	}
	newest := since
	for _, iss := range out.Issues.Nodes {
		at, _ := time.Parse(time.RFC3339, iss.UpdatedAt)
		atMs := at.UnixMilli()
		if atMs > newest {
			newest = atMs
		}
		if atMs <= since && since > 0 {
			continue
		}
		place := firstNonempty(iss.Project.Name, iss.Team.Key, "Linear")
		text := iss.Title + "\n" + iss.Description
		mentioned := strings.Contains(strings.ToLower(text), "@orca "+handle) || strings.Contains(strings.ToLower(text), "@"+handle)
		labelHit := false
		for _, l := range iss.Labels.Nodes {
			if strings.EqualFold(l.Name, "bot:"+handle) {
				labelHit = true
				text += "\nlabel: " + l.Name
			}
		}
		emit := func(event string) {
			s.emitConnectorEvent(ctx, connectorEvent{
				BotID: botID, Source: "linear", Event: event, Key: fmt.Sprintf("li:%s:%d:%s", iss.ID, atMs, event),
				Place: place, Person: iss.Assignee.ID, PersonID: iss.Assignee.ID, Title: iss.Title, Text: text,
				URL: iss.URL, At: atMs, Payload: map[string]any{"issueId": iss.ID, "identifier": iss.Identifier, "state": iss.State.Name, "handle": handle},
			})
		}
		// A mention or the bot label asks the bot directly; the event still reaches rules.
		if mentioned || labelHit {
			_, _ = s.acceptConnectorAsk(ctx, connectorAsk{
				BotID: botID, Connector: connLinear, PersonID: iss.Assignee.ID, PersonName: iss.Assignee.ID,
				BotName: botString(b, "name"), Place: iss.Identifier, ThreadKey: "issue:" + iss.ID, Text: text,
				Reply: func(context.Context, string) error { return nil }, // Linear replies use the owner's API key
			}, func(ctx context.Context, ask connectorAsk) error {
				// Mention/label asks become a run turn in the issue's chat; replies are posted via
				// Linear's comment API when an access token with write scope is present.
				return s.deliverConnectorAsk(ctx, ask)
			})
			emit("mentioned")
		}
		if iss.Assignee.ID == a.UserID {
			emit("assigned")
		}
		if since == 0 {
			emit("created")
		} else {
			emit("moved")
		}
	}
	if newest > since {
		s.saveLinearCursor(ctx, botID, workspaceID, newest)
	}
	m := s.connectors()
	m.setStatus(connectorLoopKey(botID, connLinear, workspaceID), connectorStatus{Kind: connLinear, Instance: workspaceID, State: "on", PollState: "connected", LastPollAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli()})
}

// botHandle is a bot's short name used in "How to ask" lines and mention patterns.
func botHandle(b botRecord) string {
	name := strings.ToLower(strings.TrimSpace(botString(b, "name")))
	var out strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			out.WriteRune(r)
		} else if out.Len() > 0 {
			break
		}
	}
	if out.Len() == 0 {
		return "bot"
	}
	return out.String()
}
