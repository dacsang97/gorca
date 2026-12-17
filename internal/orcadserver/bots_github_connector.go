package orcadserver

// GitHub connector RPCs on top of the existing gh poller: state/users/setDefaultBot/unlink,
// default bot per linked GitHub user, and mention routing (@orca-bots <handle> or @<bot name>).

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

func (s *runtimeServer) githubDefaultBot(ctx context.Context, userID string) string {
	db, err := s.botItemsDB()
	if err != nil {
		return ""
	}
	var raw string
	if db.QueryRowContext(ctx, `SELECT value FROM connector_state WHERE bot_id = '' AND connector = 'github' AND key = ?`, "default:"+userID).Scan(&raw) != nil {
		return ""
	}
	var id string
	_ = json.Unmarshal([]byte(raw), &id)
	return id
}

func (s *runtimeServer) githubSetDefault(ctx context.Context, userID, botID string) error {
	db, err := s.botItemsDB()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(botID)
	_, err = db.ExecContext(ctx, `INSERT INTO connector_state(bot_id, connector, key, value, updated_at) VALUES('', 'github', ?, ?, ?)
		ON CONFLICT(bot_id, connector, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		"default:"+userID, string(b), time.Now().UnixMilli())
	return err
}

func (s *runtimeServer) githubStateRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	login, why := s.githubLogin(ctx)
	installURL := "https://github.com/apps/orca-bots/installations/new"
	if login == "" {
		return map[string]any{
			"connected": false, "installUrl": installURL, "account": nil, "accounts": []any{},
			"installations": []any{}, "defaultBotId": nil, "gh": "signed-out", "detail": redactConnectorText(why),
		}, nil
	}
	r, err := s.ghCall(ctx, ghRequest{Path: "user"})
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	userID := ""
	if err == nil && ghJSON(r, &u) && u.ID > 0 {
		userID = fmt.Sprint(u.ID)
		login = ghLogin(u.Login)
	}
	installations := []any{}
	if ir, ierr := s.ghCall(ctx, ghRequest{Path: "user/installations?per_page=100"}); ierr == nil {
		var page struct {
			Installations []struct {
				ID      int64 `json:"id"`
				Account struct {
					Login string `json:"login"`
				} `json:"account"`
			} `json:"installations"`
		}
		if ghJSON(ir, &page) {
			for _, inst := range page.Installations {
				installations = append(installations, map[string]any{
					"installationId": fmt.Sprint(inst.ID), "accountLogin": inst.Account.Login, "repositories": nil,
				})
			}
		}
	}
	accounts := []any{}
	account := any(nil)
	if userID != "" && login != "" {
		a := map[string]any{"userId": userID, "login": login, "installations": []any{}, "defaultBotId": nullableString(s.githubDefaultBot(ctx, userID))}
		accounts = append(accounts, a)
		account = map[string]any{"userId": userID, "login": login}
	}
	return map[string]any{
		"connected":     true,
		"installUrl":    installURL,
		"account":       account,
		"accounts":      accounts,
		"installations": installations,
		"defaultBotId":  nullableString(s.githubDefaultBot(ctx, userID)),
		"gh":            "signed-in",
	}, nil
}

func (s *runtimeServer) githubUsersRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Query string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	q := strings.TrimSpace(strings.TrimPrefix(p.Query, "@"))
	if q == "" {
		return map[string]any{"members": []any{}, "users": []any{}, "complete": true}, nil
	}
	r, err := s.ghCall(ctx, ghRequest{Path: "users/" + q})
	var u struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
		Type  string `json:"type"`
	}
	if err != nil || !ghJSON(r, &u) || u.ID <= 0 {
		return map[string]any{"members": []any{}, "users": []any{}, "complete": true}, nil
	}
	if strings.EqualFold(u.Type, "Bot") || strings.HasSuffix(strings.ToLower(u.Login), "[bot]") {
		return map[string]any{"members": []any{}, "users": []any{}, "complete": true}, nil
	}
	m := map[string]any{"id": fmt.Sprint(u.ID), "name": u.Login}
	return map[string]any{"members": []any{m}, "users": []any{m}, "complete": true}, nil
}

func (s *runtimeServer) githubSetDefaultBotRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  *string `json:"botId"`
		UserID string  `json:"userId"`
	}
	_ = json.Unmarshal(raw, &p)
	login, _ := s.githubLogin(ctx)
	uid := p.UserID
	if uid == "" && login != "" {
		r, err := s.ghCall(ctx, ghRequest{Path: "user"})
		var u struct {
			ID int64 `json:"id"`
		}
		if err == nil && ghJSON(r, &u) {
			uid = fmt.Sprint(u.ID)
		}
	}
	botID := ""
	if p.BotID != nil {
		botID = *p.BotID
	}
	if botID != "" {
		if b, _ := s.botByID(ctx, botID); b == nil {
			return nil, botErr("not_found", "Bot not found")
		}
	}
	if err := s.githubSetDefault(ctx, uid, botID); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) githubUnlinkRPC(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		UserID string `json:"userId"`
	}
	_ = json.Unmarshal(raw, &p)
	bots, _ := s.readBots(ctx)
	for _, b := range bots {
		id := botString(b, "id")
		if p.BotID != "" && id != p.BotID {
			continue
		}
		if b["github"] == nil && len(botMembersOfSource(b, "github")) == 0 {
			continue
		}
		_ = s.mutateBot(ctx, id, func(rec botRecord) error {
			rec["github"] = nil
			var keep []any
			if members, ok := rec["members"].([]any); ok {
				for _, rm := range members {
					if m, _ := rm.(map[string]any); m != nil && mapString(m, "source") == "github" {
						continue
					}
					keep = append(keep, rm)
				}
			}
			if keep != nil {
				rec["members"] = keep
			}
			return nil
		})
	}
	if p.UserID != "" {
		_ = s.githubSetDefault(ctx, p.UserID, "")
	}
	return map[string]any{"ok": true}, nil
}

func botMembersOfSource(b botRecord, source string) []map[string]any {
	var out []map[string]any
	if members, ok := b["members"].([]any); ok {
		for _, rm := range members {
			if m, _ := rm.(map[string]any); m != nil && mapString(m, "source") == source {
				out = append(out, m)
			}
		}
	}
	return out
}

// routeGithubMention turns a GitHub notification mention into a direct ask for the bot it names.
// `@orca-bots <handle>` picks the bot by handle; `@<bot name>` picks by name. The ask goes through
// the frozen inbound gate and its answer is posted back as an issue/PR comment ending with the
// bot's own marker, so its own comment never wakes it again.
func (s *runtimeServer) routeGithubMention(ctx context.Context, ev ghEvent) {
	if ev.Kind != "mentioned" || ev.Text == "" {
		return
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return
	}
	repo, num := splitSubject(ev.Subject)
	lower := strings.ToLower(ev.Text)
	for _, b := range bots {
		if paused, _ := b["paused"].(bool); paused || b["github"] == nil {
			continue
		}
		if off := connectorOffSet(b); off[connGitHub] {
			continue
		}
		handle := botHandle(b)
		name := strings.ToLower(botString(b, "name"))
		hit := strings.Contains(lower, "@orca-bots "+handle) || strings.Contains(lower, "@"+handle) ||
			strings.Contains(lower, "@"+name)
		if !hit {
			continue
		}
		botID := botString(b, "id")
		botName := botString(b, "name")
		marker := botMarkerPrefix + botID + " -->"
		body := ev.Text
		s.acceptConnectorAsk(ctx, connectorAsk{
			BotID: botID, Connector: connGitHub, PersonID: ev.ActorID, PersonName: ev.Actor,
			BotName: botName, Place: firstNonempty(ev.Subject, ev.Repo), ThreadKey: "gh:" + ev.Subject, Text: body,
			Reply: func(rctx context.Context, reply string) error {
				if repo == "" || num == 0 {
					return nil
				}
				_, err := s.ghCall(rctx, ghRequest{
					Method: "POST", Path: fmt.Sprintf("repos/%s/issues/%d/comments", repo, num),
					Fields: map[string]string{"body": strings.TrimRight(reply, "\n") + "\n\n" + marker},
				})
				return err
			},
		}, func(rctx context.Context, ask connectorAsk) error {
			return s.deliverConnectorAsk(rctx, ask)
		})
	}
}
