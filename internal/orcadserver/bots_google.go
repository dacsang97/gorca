package orcadserver

// Google connector (local-first): the owner creates their own Google Cloud OAuth app (setup run
// guided in chat), and Orca runs the OAuth flow locally and stores tokens encrypted in botsecret.
// Bots call Google APIs directly as the owner's account; Google is off per bot until turned on.
// New mail and upcoming calendar events are polled about once a minute and fed to automations.
// Bots are told to draft mail rather than send it unless explicitly asked (not enforced).

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var googleOAuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
var googleTokenURL = "https://oauth2.googleapis.com/token"
var googleAPIBase = "https://www.googleapis.com/"
var googleUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"

var googlePollEvery = time.Minute

var googleScopes = map[string]string{
	"gmail":    "https://www.googleapis.com/auth/gmail.modify",
	"calendar": "https://www.googleapis.com/auth/calendar",
	"drive":    "https://www.googleapis.com/auth/drive",
	"docs":     "https://www.googleapis.com/auth/documents",
	"sheets":   "https://www.googleapis.com/auth/spreadsheets",
}

type googleClient struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	ProjectID    string `json:"projectId,omitempty"`
}

type googleAccount struct {
	Email        string   `json:"email"`
	AccessToken  string   `json:"accessToken"`
	RefreshToken string   `json:"refreshToken"`
	ExpiresAt    int64    `json:"expiresAt,omitempty"`
	Services     []string `json:"services,omitempty"`
}

type googleAccountsFile struct {
	Default  string          `json:"default,omitempty"`
	Accounts []googleAccount `json:"accounts,omitempty"`
}

type googleSignInFlow struct {
	ID        string   `json:"id"`
	Account   string   `json:"account,omitempty"`
	Services  []string `json:"services,omitempty"`
	State     string   `json:"state"`
	Redirect  string   `json:"redirectUri"`
	AuthURL   string   `json:"authorizeUrl"`
	Phase     string   `json:"phase"`
	Revision  int      `json:"revision"`
	Error     string   `json:"error,omitempty"`
	StartedAt int64    `json:"startedAt"`
}

const (
	googleClientSecretName   = "google:client"
	googleAccountsSecretName = "google:accounts"
)

func (s *runtimeServer) googleClientConfig() (googleClient, bool) {
	var c googleClient
	ok, _ := s.loadConnectorSecret(googleClientSecretName, &c)
	return c, ok && c.ClientID != "" && c.ClientSecret != ""
}

func (s *runtimeServer) googleAccounts() googleAccountsFile {
	var f googleAccountsFile
	_, _ = s.loadConnectorSecret(googleAccountsSecretName, &f)
	return f
}

func (s *runtimeServer) googleAccountFor(email string) (googleAccount, bool, googleAccountsFile) {
	f := s.googleAccounts()
	if email == "" {
		email = f.Default
	}
	for _, a := range f.Accounts {
		if email == "" || strings.EqualFold(a.Email, email) {
			return a, true, f
		}
	}
	if len(f.Accounts) > 0 && email == "" {
		return f.Accounts[0], true, f
	}
	return googleAccount{}, false, f
}

// googleToken returns a valid access token for email, refreshing when near expiry.
func (s *runtimeServer) googleToken(ctx context.Context, email string) (string, googleAccount, error) {
	acc, ok, f := s.googleAccountFor(email)
	if !ok || acc.RefreshToken == "" {
		return "", acc, botErr("google_not_signed_in", "Google is not signed in on this computer")
	}
	if acc.AccessToken != "" && acc.ExpiresAt == 0 || (acc.AccessToken != "" && time.Now().Add(time.Minute).UnixMilli() < acc.ExpiresAt) {
		return acc.AccessToken, acc, nil
	}
	client, ok := s.googleClientConfig()
	if !ok {
		return "", acc, botErr("google_no_app", "Google has no OAuth app configured on this computer")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {acc.RefreshToken},
		"client_id":     {client.ClientID},
		"client_secret": {client.ClientSecret},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return "", acc, botErr("google_unavailable", "Google could not be reached for a token")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &tok) != nil || tok.AccessToken == "" {
		return "", acc, botErr("google_signed_out", "Google refused the saved sign-in; sign in again")
	}
	acc.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		acc.RefreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		acc.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UnixMilli()
	}
	for i := range f.Accounts {
		if strings.EqualFold(f.Accounts[i].Email, acc.Email) {
			f.Accounts[i] = acc
		}
	}
	_ = s.saveConnectorSecret(googleAccountsSecretName, f)
	return acc.AccessToken, acc, nil
}

// googleAPI performs an authenticated Google API call.
func (s *runtimeServer) googleAPI(ctx context.Context, email, method, path string, body any, out any) (int, error) {
	tok, _, err := s.googleToken(ctx, email)
	if err != nil {
		return 0, err
	}
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, googleAPIBase+strings.TrimPrefix(path, "/"), r)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		return 0, botErr("google_unavailable", "Google could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, botErr("google_refused", fmt.Sprintf("Google answered %d: %s", resp.StatusCode, redactConnectorText(strings.TrimSpace(string(data)))))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, nil
		}
	}
	return resp.StatusCode, nil
}

// ---------- setup run ----------

type googleSetupRun struct {
	ID        string                    `json:"id"`
	BotID     string                    `json:"botId"`
	State     string                    `json:"state"` // running, done, failed, cancelled
	Mode      string                    `json:"mode"`  // do-it-for-me, guide-here, guide-browser, unchosen
	Steps     map[string]map[string]any `json:"steps"`
	Answers   map[string]map[string]any `json:"answers"`
	Account   string                    `json:"account,omitempty"`
	Accounts  []string                  `json:"accounts,omitempty"`
	Kind      string                    `json:"kind,omitempty"`
	Services  []string                  `json:"services,omitempty"`
	ProjectID string                    `json:"projectId,omitempty"`
	NewApp    bool                      `json:"newApp,omitempty"`
	LastError string                    `json:"lastError,omitempty"`
	StartedAt int64                     `json:"startedAt"`
	UpdatedAt int64                     `json:"updatedAt"`
	Revision  int                       `json:"revision"`
}

func googleSetupSecretName(botID string) string { return "google:setup:" + safeFileID(botID) }

func (s *runtimeServer) googleSetupRun(botID string) *googleSetupRun {
	var run googleSetupRun
	if ok, _ := s.loadConnectorSecret(googleSetupSecretName(botID), &run); !ok || run.ID == "" {
		return nil
	}
	if run.Steps == nil {
		run.Steps = map[string]map[string]any{}
	}
	if run.Answers == nil {
		run.Answers = map[string]map[string]any{}
	}
	return &run
}

func (s *runtimeServer) saveGoogleSetupRun(run *googleSetupRun) error {
	run.UpdatedAt = time.Now().UnixMilli()
	run.Revision++
	return s.saveConnectorSecret(googleSetupSecretName(run.BotID), run)
}

func (s *runtimeServer) googleSetupRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID string `json:"botId"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.BotID == "" {
		if b, _, err := s.botTarget(ctx, raw); err == nil {
			p.BotID = botString(b, "id")
		}
	}
	var blocker any
	if _, ok := s.googleClientConfig(); !ok {
		blocker = map[string]any{"kind": "no_app", "note": "No Google Cloud app is configured on this computer yet."}
	}
	return map[string]any{"run": s.googleSetupRun(p.BotID), "blocker": blocker}, nil
}

func (s *runtimeServer) googleSetupStart(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		From   string `json:"from"`
		NewApp bool   `json:"newApp"`
	}
	_ = json.Unmarshal(raw, &p)
	b, err := s.botByID(ctx, p.BotID)
	if err != nil || b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	now := time.Now().UnixMilli()
	run := &googleSetupRun{
		ID: "gs_" + randomAlnum(16), BotID: p.BotID, State: "running", Mode: "unchosen",
		Steps: map[string]map[string]any{}, Answers: map[string]map[string]any{},
		NewApp: p.NewApp, StartedAt: now, UpdatedAt: now, Revision: 1,
	}
	if err := s.saveGoogleSetupRun(run); err != nil {
		return nil, err
	}
	return map[string]any{"run": run}, nil
}

func (s *runtimeServer) googleSetupAnswer(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string   `json:"botId"`
		Card   string   `json:"card"`
		Values []string `json:"values"`
	}
	_ = json.Unmarshal(raw, &p)
	run := s.googleSetupRun(p.BotID)
	if run == nil {
		return nil, botErr("not_found", "No Google setup run for this bot")
	}
	run.Answers[p.Card] = map[string]any{"values": p.Values, "at": time.Now().UnixMilli()}
	switch p.Card {
	case "path":
		if len(p.Values) > 0 {
			run.Mode = p.Values[0]
		}
	case "account":
		if len(p.Values) > 0 {
			run.Account = p.Values[0]
		}
	case "kind":
		if len(p.Values) > 0 {
			run.Kind = p.Values[0]
		}
	case "services":
		run.Services = append([]string(nil), p.Values...)
	case "step":
		if len(p.Values) > 0 {
			run.Steps[p.Values[0]] = map[string]any{"status": "done", "by": "user", "at": time.Now().UnixMilli()}
		}
	}
	if err := s.saveGoogleSetupRun(run); err != nil {
		return nil, err
	}
	return map[string]any{"run": run}, nil
}

func (s *runtimeServer) googleSetupWrite(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID  string `json:"botId"`
		Change struct {
			Action   string   `json:"action"`
			Mode     string   `json:"mode"`
			Step     string   `json:"step"`
			Status   string   `json:"status"`
			Note     string   `json:"note"`
			Account  string   `json:"account"`
			Accounts []string `json:"accounts"`
			Kind     string   `json:"kind"`
			Project  string   `json:"projectId"`
			Services []string `json:"services"`
			Error    string   `json:"error"`
			NewApp   bool     `json:"newApp"`
		} `json:"change"`
	}
	_ = json.Unmarshal(raw, &p)
	botID := p.BotID
	if botID == "" {
		if b, _, err := s.botTarget(ctx, raw); err == nil {
			botID = botString(b, "id")
		}
	}
	run := s.googleSetupRun(botID)
	if run == nil || run.State != "running" {
		now := time.Now().UnixMilli()
		run = &googleSetupRun{ID: "gs_" + randomAlnum(16), BotID: botID, State: "running", Mode: "unchosen", Steps: map[string]map[string]any{}, Answers: map[string]map[string]any{}, StartedAt: now, Revision: 1}
	}
	ch := p.Change
	switch ch.Action {
	case "start":
		run.State = "running"
		if ch.Mode != "" {
			run.Mode = ch.Mode
		}
		if ch.NewApp {
			run.NewApp = true
		}
	case "step", "need-user":
		if ch.Step != "" {
			st := map[string]any{"status": firstNonempty(ch.Status, map[bool]string{true: "needs-user", false: "active"}[ch.Action == "need-user"]), "at": time.Now().UnixMilli()}
			if ch.Note != "" {
				st["note"] = ch.Note
			}
			run.Steps[ch.Step] = st
		}
	case "set":
		if ch.Account != "" {
			run.Account = ch.Account
		}
		if len(ch.Accounts) > 0 {
			run.Accounts = append([]string(nil), ch.Accounts...)
		}
		if ch.Kind != "" {
			run.Kind = ch.Kind
		}
		if ch.Project != "" {
			run.ProjectID = ch.Project
		}
		if len(ch.Services) > 0 {
			run.Services = append([]string(nil), ch.Services...)
		}
	case "answer":
		run.Answers[firstNonempty(ch.Step, "path")] = map[string]any{"values": ch.Accounts, "at": time.Now().UnixMilli()}
	case "done":
		run.State = "done"
	case "fail":
		run.State, run.LastError = "failed", redactConnectorText(ch.Error)
	case "cancel":
		run.State = "cancelled"
	default:
		return nil, botErr("invalid_argument", "Unknown Google setup action")
	}
	if err := s.saveGoogleSetupRun(run); err != nil {
		return nil, err
	}
	return map[string]any{"run": run}, nil
}

func (s *runtimeServer) googleSetupImportHostKey(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID string `json:"botId"`
		File  *struct {
			Name string `json:"name"`
			ID   string `json:"id"`
		} `json:"file"`
	}
	_ = json.Unmarshal(raw, &p)
	// Without an explicit file, adopt the host's already-saved client app if one exists.
	if p.File == nil {
		if c, ok := s.googleClientConfig(); ok {
			if run := s.googleSetupRun(p.BotID); run != nil {
				run.ProjectID = c.ProjectID
				if run.Steps == nil {
					run.Steps = map[string]map[string]any{}
				}
				run.Steps["client"] = map[string]any{"status": "done", "by": "user", "at": time.Now().UnixMilli()}
				_ = s.saveGoogleSetupRun(run)
				return map[string]any{"imported": true, "run": run, "candidates": []any{}}, nil
			}
			return map[string]any{"imported": true, "candidates": []any{}}, nil
		}
		return map[string]any{"imported": false, "candidates": []any{}}, nil
	}
	return map[string]any{"imported": false, "candidates": []any{map[string]any{"name": p.File.Name, "id": p.File.ID, "savedAt": time.Now().UnixMilli()}}}, nil
}

// ---------- client app + accounts ----------

type googleClientFileEntry struct {
	ClientID      string `json:"client_id"`
	ClientSecret  string `json:"client_secret"`
	ProjectID     string `json:"project_id"`
	ClientIDCamel string `json:"clientId"`
	SecretCamel   string `json:"clientSecret"`
}

func (e googleClientFileEntry) client() googleClient {
	return googleClient{ClientID: firstNonempty(e.ClientID, e.ClientIDCamel), ClientSecret: firstNonempty(e.ClientSecret, e.SecretCamel), ProjectID: e.ProjectID}
}

func parseGoogleClientFile(raw string) (googleClient, error) {
	var doc struct {
		Installed googleClientFileEntry `json:"installed"`
		Web       googleClientFileEntry `json:"web"`
	}
	if json.Unmarshal([]byte(raw), &doc) != nil {
		return googleClient{}, botErr("invalid_argument", "That is not a Google OAuth client JSON file")
	}
	c := doc.Installed.client()
	if c.ClientID == "" {
		c = doc.Web.client()
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return googleClient{}, botErr("invalid_argument", "The client file has no installed/web client id and secret")
	}
	return c, nil
}

func (s *runtimeServer) googleClientImport(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		File string `json:"file"`
	}
	_ = json.Unmarshal(raw, &p)
	c, err := parseGoogleClientFile(p.File)
	if err != nil {
		return nil, err
	}
	if err := s.saveConnectorSecret(googleClientSecretName, c); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "clientId": c.ClientID}, nil
}

func (s *runtimeServer) googleClientExport(ctx context.Context, raw json.RawMessage) (any, error) {
	c, ok := s.googleClientConfig()
	if !ok {
		return nil, botErr("google_no_app", "No Google client app is configured")
	}
	doc := map[string]any{"installed": map[string]any{"client_id": c.ClientID, "client_secret": c.ClientSecret, "project_id": c.ProjectID, "redirect_uris": []string{"http://127.0.0.1"}}}
	b, _ := json.MarshalIndent(doc, "", "  ")
	return map[string]any{"file": string(b)}, nil
}

func (s *runtimeServer) googleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	f := s.googleAccounts()
	accounts := []any{}
	services := []string{"gmail", "calendar", "drive", "docs", "sheets"}
	for _, a := range f.Accounts {
		status := "connected"
		svcs := []any{}
		for _, sname := range services {
			state := "ready"
			if len(a.Services) > 0 && !containsFold(a.Services, sname) {
				state = "off"
			}
			svcs = append(svcs, map[string]any{"service": sname, "state": state})
		}
		accounts = append(accounts, map[string]any{"email": a.Email, "status": status, "services": svcs})
	}
	_, hasClient := s.googleClientConfig()
	return map[string]any{"client": hasClient, "accounts": accounts, "defaultAccount": f.Default, "bots": []any{}}, nil
}

func (s *runtimeServer) googleDefaultSet(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Account string `json:"account"`
	}
	_ = json.Unmarshal(raw, &p)
	f := s.googleAccounts()
	found := false
	for _, a := range f.Accounts {
		if strings.EqualFold(a.Email, p.Account) {
			found = true
		}
	}
	if !found {
		return nil, botErr("not_found", "That Google account is not signed in")
	}
	f.Default = p.Account
	if err := s.saveConnectorSecret(googleAccountsSecretName, f); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) googleDisconnect(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Account string `json:"account"`
		Revoke  bool   `json:"revoke"`
	}
	_ = json.Unmarshal(raw, &p)
	f := s.googleAccounts()
	var keep []googleAccount
	for _, a := range f.Accounts {
		if p.Account == "" || strings.EqualFold(a.Email, p.Account) {
			if p.Revoke && a.RefreshToken != "" {
				form := url.Values{"token": {a.RefreshToken}}
				if req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL+"/revoke", strings.NewReader(form.Encode())); err == nil {
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					if resp, err := connectorHTTP.Do(req); err == nil {
						_ = resp.Body.Close()
					}
				}
			}
			continue
		}
		keep = append(keep, a)
	}
	f.Accounts = keep
	if p.Account == "" || strings.EqualFold(f.Default, p.Account) {
		f.Default = ""
		if len(keep) > 0 {
			f.Default = keep[0].Email
		}
	}
	if err := s.saveConnectorSecret(googleAccountsSecretName, f); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) googleBotSet(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		BotID    string   `json:"botId"`
		On       bool     `json:"on"`
		Accounts []string `json:"accounts"`
		All      bool     `json:"allAccounts"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.On {
		if _, ok := s.googleClientConfig(); !ok {
			return nil, botErr("google_no_app", "Configure a Google Cloud app first (bots.googleSetup.start)")
		}
	}
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		b["google"] = p.On
		if p.On {
			if len(p.Accounts) > 0 {
				b["googleAccounts"] = toAnySliceStrings(p.Accounts)
			} else if p.All {
				delete(b, "googleAccounts")
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	s.reconcileConnectors(ctx)
	return map[string]any{"ok": true}, nil
}

func toAnySliceStrings(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}

func (s *runtimeServer) googleBotConnected(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		BotID   string `json:"botId"`
		Account string `json:"account"`
	}
	_ = json.Unmarshal(raw, &p)
	if err := s.mutateBot(ctx, p.BotID, func(b botRecord) error {
		b["google"] = true
		return nil
	}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "account": p.Account}, nil
}

// ---------- OAuth sign-in flow ----------

type googleSignIn struct {
	FlowID    string   `json:"flowId"`
	Revision  int      `json:"revision"`
	Phase     string   `json:"phase"` // waiting, signedIn, failed, cancelled
	Authorize string   `json:"authorizeUrl,omitempty"`
	Redirect  string   `json:"redirectUri,omitempty"`
	State     string   `json:"state"`
	Email     string   `json:"email,omitempty"`
	Services  []string `json:"services,omitempty"`
	Error     string   `json:"error,omitempty"`
	CreatedAt int64    `json:"createdAt"`
}

func (s *runtimeServer) googleFlow(name string) *googleSignIn {
	var f googleSignIn
	if ok, _ := s.loadConnectorSecret("google:flow:"+name, &f); !ok || f.FlowID == "" {
		return nil
	}
	return &f
}

func (s *runtimeServer) saveGoogleFlow(f *googleSignIn) {
	_ = s.saveConnectorSecret("google:flow:"+f.FlowID, f)
}

func googleFlowStatus(f *googleSignIn) map[string]any {
	out := map[string]any{"flowId": f.FlowID, "revision": f.Revision, "phase": f.Phase}
	if f.Authorize != "" && f.Phase == "waiting" {
		prompt := map[string]any{"authorizeUrl": f.Authorize}
		if f.Redirect != "" {
			prompt["redirectUri"] = f.Redirect
		}
		out["prompt"] = prompt
	}
	if f.Error != "" {
		out["error"] = f.Error
	}
	return out
}

func (s *runtimeServer) googleSignInStart(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		Account    string   `json:"account"`
		Services   []string `json:"services"`
		Loopback   int      `json:"callerLoopbackPort"`
		CurrentApp bool     `json:"currentApp"`
	}
	_ = json.Unmarshal(raw, &p)
	client, ok := s.googleClientConfig()
	if !ok {
		return nil, botErr("google_no_app", "Configure a Google Cloud app first")
	}
	services := p.Services
	if len(services) == 0 {
		services = []string{"gmail", "calendar", "drive"}
	}
	scopes := []string{"openid", "email", "profile"}
	for _, sname := range services {
		if sc, ok := googleScopes[sname]; ok {
			scopes = append(scopes, sc)
		}
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", p.Loopback)
	if p.Loopback == 0 {
		redirect = "http://127.0.0.1:43827/callback"
	}
	state := randomHex(16)
	q := url.Values{
		"client_id": {client.ClientID}, "redirect_uri": {redirect}, "response_type": {"code"},
		"scope": {strings.Join(scopes, " ")}, "access_type": {"offline"}, "prompt": {"consent"}, "state": {state},
	}
	if p.Account != "" {
		q.Set("login_hint", p.Account)
	}
	f := &googleSignIn{
		FlowID: "gsf_" + randomHex(8), Revision: 1, Phase: "waiting",
		Authorize: googleOAuthURL + "?" + q.Encode(), Redirect: redirect, State: state,
		Email: p.Account, Services: services, CreatedAt: time.Now().UnixMilli(),
	}
	s.saveGoogleFlow(f)
	return googleFlowStatus(f), nil
}

func (s *runtimeServer) googleSignInWait(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID        string `json:"flowId"`
		AfterRevision int    `json:"afterRevision"`
	}
	_ = json.Unmarshal(raw, &p)
	f := s.googleFlow(p.FlowID)
	if f == nil {
		return nil, botErr("not_found", "No such Google sign-in")
	}
	return googleFlowStatus(f), nil
}

func (s *runtimeServer) googleSignInCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID string `json:"flowId"`
	}
	_ = json.Unmarshal(raw, &p)
	if f := s.googleFlow(p.FlowID); f != nil {
		f.Phase = "cancelled"
		f.Revision++
		s.saveGoogleFlow(f)
	}
	return map[string]any{"ok": true}, nil
}

func (s *runtimeServer) googleFinishSignIn(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID  string `json:"flowId"`
		Address string `json:"address"`
	}
	_ = json.Unmarshal(raw, &p)
	f := s.googleFlow(p.FlowID)
	if f == nil {
		return nil, botErr("not_found", "No such Google sign-in")
	}
	if f.Phase != "waiting" {
		return googleFlowStatus(f), nil
	}
	u, err := url.Parse(strings.TrimSpace(p.Address))
	if err != nil {
		f.Phase, f.Error, f.Revision = "failed", "That address could not be read", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	q := u.Query()
	if q.Get("state") != f.State {
		f.Phase, f.Error, f.Revision = "failed", "The sign-in response did not match this flow", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	code := q.Get("code")
	if code == "" {
		f.Phase, f.Error, f.Revision = "failed", "Google did not return a code", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	client, ok := s.googleClientConfig()
	if !ok {
		f.Phase, f.Error, f.Revision = "failed", "Google app is missing", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	form := url.Values{
		"code": {code}, "client_id": {client.ClientID}, "client_secret": {client.ClientSecret},
		"redirect_uri": {f.Redirect}, "grant_type": {"authorization_code"},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := connectorHTTP.Do(req)
	if err != nil {
		f.Phase, f.Error, f.Revision = "failed", "Google could not be reached", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &tok) != nil || tok.AccessToken == "" {
		f.Phase, f.Error, f.Revision = "failed", "Google refused the sign-in code", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	email := f.Email
	if ireq, _ := http.NewRequestWithContext(ctx, http.MethodGet, googleUserInfoURL, nil); ireq != nil {
		ireq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
		if iresp, ierr := connectorHTTP.Do(ireq); ierr == nil {
			var info struct {
				Email string `json:"email"`
			}
			id, _ := io.ReadAll(io.LimitReader(iresp.Body, 1<<20))
			iresp.Body.Close()
			if json.Unmarshal(id, &info) == nil && info.Email != "" {
				email = info.Email
			}
		}
	}
	if email == "" {
		f.Phase, f.Error, f.Revision = "failed", "Google did not say which account signed in", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	af := s.googleAccounts()
	acc := googleAccount{Email: email, AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, Services: f.Services}
	if tok.ExpiresIn > 0 {
		acc.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).UnixMilli()
	}
	replaced := false
	for i := range af.Accounts {
		if strings.EqualFold(af.Accounts[i].Email, email) {
			if acc.RefreshToken == "" {
				acc.RefreshToken = af.Accounts[i].RefreshToken
			}
			af.Accounts[i], replaced = acc, true
		}
	}
	if !replaced {
		af.Accounts = append(af.Accounts, acc)
	}
	if af.Default == "" {
		af.Default = email
	}
	if err := s.saveConnectorSecret(googleAccountsSecretName, af); err != nil {
		f.Phase, f.Error, f.Revision = "failed", "The sign-in could not be saved", f.Revision+1
		s.saveGoogleFlow(f)
		return googleFlowStatus(f), nil
	}
	f.Phase, f.Email, f.Revision = "signedIn", email, f.Revision+1
	s.saveGoogleFlow(f)
	return googleFlowStatus(f), nil
}

// ---------- Google tools ----------

func (s *runtimeServer) googleGmailSearch(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Query string `json:"query"`
		Max   int    `json:"maxResults"`
	}
	_ = json.Unmarshal(raw, &p)
	q := url.Values{"q": {p.Query}, "maxResults": {fmt.Sprint(max(1, min(p.Max, 50)))}}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "gmail/v1/users/me/messages?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return map[string]any{"messages": out["messages"], "resultSizeEstimate": out["resultSizeEstimate"]}, nil
}

func (s *runtimeServer) googleGmailRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.ID == "" {
		return nil, botErr("invalid_argument", "Missing message id")
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "gmail/v1/users/me/messages/"+url.PathEscape(p.ID)+"?format=full", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleGmailDraft(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(raw, &p)
	body := withAttributionLine(ctx, p.Body)
	msg := "To: " + p.To + "\r\nSubject: " + p.Subject + "\r\n\r\n" + body
	enc := base64.RawURLEncoding.EncodeToString([]byte(msg))
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "gmail/v1/users/me/drafts", map[string]any{"message": map[string]any{"raw": enc}}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleGmailSend(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		To      string `json:"to"`
		Subject string `json:"subject"`
		Body    string `json:"body"`
	}
	_ = json.Unmarshal(raw, &p)
	body := withAttributionLine(ctx, p.Body)
	msg := "To: " + p.To + "\r\nSubject: " + p.Subject + "\r\n\r\n" + body
	enc := base64.RawURLEncoding.EncodeToString([]byte(msg))
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "gmail/v1/users/me/messages/send", map[string]any{"raw": enc}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleGmailModify(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string   `json:"id"`
		Add    []string `json:"addLabelIds"`
		Remove []string `json:"removeLabelIds"`
	}
	_ = json.Unmarshal(raw, &p)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "gmail/v1/users/me/messages/"+url.PathEscape(p.ID)+"/modify", map[string]any{"addLabelIds": p.Add, "removeLabelIds": p.Remove}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarCalendars(ctx context.Context, raw json.RawMessage) (any, error) {
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "calendar/v3/users/me/calendarList", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarList(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CalendarID string `json:"calendarId"`
		TimeMin    string `json:"timeMin"`
		TimeMax    string `json:"timeMax"`
	}
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(p.CalendarID, "primary")
	q := url.Values{"singleEvents": {"true"}, "orderBy": {"startTime"}}
	if p.TimeMin != "" {
		q.Set("timeMin", p.TimeMin)
	}
	if p.TimeMax != "" {
		q.Set("timeMax", p.TimeMax)
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(mapString(p, "calendarId"), "primary")
	delete(p, "calendarId")
	if desc, _ := p["description"].(string); desc != "" {
		p["description"] = withAttributionLine(ctx, desc)
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events", p, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDriveList(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Query string `json:"query"`
		Page  int    `json:"pageSize"`
	}
	_ = json.Unmarshal(raw, &p)
	q := url.Values{"pageSize": {fmt.Sprint(max(1, min(p.Page, 100)))}, "fields": {"files(id,name,mimeType,webViewLink,modifiedTime)"}}
	if p.Query != "" {
		q.Set("q", p.Query)
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "drive/v3/files?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDriveRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	if p.ID == "" {
		return nil, botErr("invalid_argument", "Missing file id")
	}
	tok, _, err := s.googleToken(ctx, "")
	if err != nil {
		return nil, err
	}
	hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, googleAPIBase+"drive/v3/files/"+url.PathEscape(p.ID)+"?alt=media", nil)
	hreq.Header.Set("Authorization", "Bearer "+tok)
	resp, err := connectorHTTP.Do(hreq)
	if err != nil {
		return nil, botErr("google_unavailable", "Google Drive could not be reached")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, botErr("google_refused", fmt.Sprintf("Google Drive answered %d", resp.StatusCode))
	}
	return map[string]any{"content": string(data)}, nil
}

func (s *runtimeServer) googleDocsRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		DocumentID string `json:"documentId"`
		ID         string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.DocumentID, p.ID)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "docs/v1/documents/"+url.PathEscape(id), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDocsCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(raw, &p)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "docs/v1/documents", map[string]any{"title": p.Title}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDocsComment(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		DocumentID string `json:"documentId"`
		ID         string `json:"id"`
		Content    string `json:"content"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.DocumentID, p.ID)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "drive/v3/files/"+url.PathEscape(id)+"/comments", map[string]any{"content": withAttributionLine(ctx, p.Content)}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleSheetsRead(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		SpreadsheetID string `json:"spreadsheetId"`
		ID            string `json:"id"`
		Range         string `json:"range"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.SpreadsheetID, p.ID)
	rng := firstNonempty(p.Range, "A1:Z100")
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "sheets/v4/spreadsheets/"+url.PathEscape(id)+"/values/"+url.PathEscape(rng), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleSheetsWrite(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		SpreadsheetID string `json:"spreadsheetId"`
		ID            string `json:"id"`
		Range         string `json:"range"`
		Values        any    `json:"values"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.SpreadsheetID, p.ID)
	rng := firstNonempty(p.Range, "A1")
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPut, "sheets/v4/spreadsheets/"+url.PathEscape(id)+"/values/"+url.PathEscape(rng)+"?valueInputOption=USER_ENTERED", map[string]any{"range": rng, "majorDimension": "ROWS", "values": p.Values}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleSheetsAppend(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		SpreadsheetID string `json:"spreadsheetId"`
		ID            string `json:"id"`
		Range         string `json:"range"`
		Values        any    `json:"values"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.SpreadsheetID, p.ID)
	rng := firstNonempty(p.Range, "A1")
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "sheets/v4/spreadsheets/"+url.PathEscape(id)+"/values/"+url.PathEscape(rng)+":append?valueInputOption=USER_ENTERED", map[string]any{"values": p.Values}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ---------- polling loop ----------

func (s *runtimeServer) runGoogleLoop(ctx context.Context, key string, d connectorDesired) {
	m := s.connectors()
	m.setStatus(key, connectorStatus{Kind: connGoogle, Instance: "google", State: "on", PollState: "connected", UpdatedAt: time.Now().UnixMilli()})
	s.pollGoogleOnce(ctx, d.BotID)
	ticker := time.NewTicker(googlePollEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.setStatus(key, connectorStatus{Kind: connGoogle, Instance: "google", State: "off", UpdatedAt: time.Now().UnixMilli()})
			return
		case <-ticker.C:
			s.pollGoogleOnce(ctx, d.BotID)
		}
	}
}

func (s *runtimeServer) googlePollCursor(botID, key string) []string {
	db, err := s.botItemsDB()
	if err != nil {
		return nil
	}
	var raw string
	if db.QueryRowContext(context.Background(), `SELECT value FROM connector_state WHERE bot_id = ? AND connector = 'google' AND key = ?`, botID, key).Scan(&raw) != nil {
		return nil
	}
	var list []string
	_ = json.Unmarshal([]byte(raw), &list)
	return list
}

func (s *runtimeServer) saveGooglePollCursor(botID, key string, list []string) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	if len(list) > 50 {
		list = list[len(list)-50:]
	}
	b, _ := json.Marshal(list)
	_, _ = db.ExecContext(context.Background(), `INSERT INTO connector_state(bot_id, connector, key, value, updated_at) VALUES(?, 'google', ?, ?, ?)
		ON CONFLICT(bot_id, connector, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		botID, key, string(b), time.Now().UnixMilli())
}

func (s *runtimeServer) pollGoogleOnce(ctx context.Context, botID string) {
	b, err := s.byBotIDRaw(ctx, botID)
	if err != nil || b == nil {
		return
	}
	email := ""
	if list, ok := b["googleAccounts"].([]any); ok && len(list) > 0 {
		email, _ = list[0].(string)
	}
	acc, ok, _ := s.googleAccountFor(email)
	if !ok {
		return
	}
	// New mail: unread messages from the last day, remembered by id.
	seen := s.googlePollCursor(botID, "gmail:"+acc.Email)
	seenSet := map[string]bool{}
	for _, id := range seen {
		seenSet[id] = true
	}
	var msgs struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	q := url.Values{"q": {"is:unread newer_than:1d"}, "maxResults": {"10"}}
	if _, err := s.googleAPI(ctx, acc.Email, http.MethodGet, "gmail/v1/users/me/messages?"+q.Encode(), nil, &msgs); err == nil {
		for _, m := range msgs.Messages {
			if seenSet[m.ID] {
				continue
			}
			seen = append(seen, m.ID)
			var full struct {
				Snippet string `json:"snippet"`
				Payload struct {
					Headers []struct {
						Name  string `json:"name"`
						Value string `json:"value"`
					} `json:"headers"`
				} `json:"payload"`
			}
			subject, from := "", ""
			if _, rerr := s.googleAPI(ctx, acc.Email, http.MethodGet, "gmail/v1/users/me/messages/"+m.ID+"?format=metadata", nil, &full); rerr == nil {
				for _, h := range full.Payload.Headers {
					switch strings.ToLower(h.Name) {
					case "subject":
						subject = h.Value
					case "from":
						from = h.Value
					}
				}
			}
			s.emitConnectorEvent(ctx, connectorEvent{
				BotID: botID, Source: "gmail", Event: "new_mail", Key: "mail:" + m.ID,
				Place: "Gmail", Person: from, Title: subject, Text: full.Snippet, At: time.Now().UnixMilli(),
			})
		}
		s.saveGooglePollCursor(botID, "gmail:"+acc.Email, seen)
	}
	// Calendar events starting in the next 15 minutes, remembered by id+start.
	seenCal := s.googlePollCursor(botID, "cal:"+acc.Email)
	seenCalSet := map[string]bool{}
	for _, id := range seenCal {
		seenCalSet[id] = true
	}
	now := time.Now()
	qcal := url.Values{
		"timeMin": {now.UTC().Format(time.RFC3339)}, "timeMax": {now.Add(15 * time.Minute).UTC().Format(time.RFC3339)},
		"singleEvents": {"true"}, "orderBy": {"startTime"},
	}
	var events struct {
		Items []struct {
			ID       string         `json:"id"`
			Summary  string         `json:"summary"`
			HTMLURL  string         `json:"htmlLink"`
			Start    map[string]any `json:"start"`
			Location string         `json:"location"`
		} `json:"items"`
	}
	if _, err := s.googleAPI(ctx, acc.Email, http.MethodGet, "calendar/v3/calendars/primary/events?"+qcal.Encode(), nil, &events); err == nil {
		for _, ev := range events.Items {
			key := ev.ID + ":" + fmt.Sprint(ev.Start["dateTime"])
			if seenCalSet[key] {
				continue
			}
			seenCal = append(seenCal, key)
			s.emitConnectorEvent(ctx, connectorEvent{
				BotID: botID, Source: "calendar", Event: "event_soon", Key: "cal:" + key,
				Place: firstNonempty(ev.Location, "Calendar"), Title: ev.Summary, Text: firstNonempty(ev.Summary, ev.ID),
				URL: ev.HTMLURL, At: time.Now().UnixMilli(),
			})
		}
		s.saveGooglePollCursor(botID, "cal:"+acc.Email, seenCal)
	}
}

// ---------- remaining Google tool calls ----------

func (s *runtimeServer) googleGmailAttachment(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		MessageID    string `json:"messageId"`
		AttachmentID string `json:"attachmentId"`
		ID           string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	aid := firstNonempty(p.AttachmentID, p.ID)
	if p.MessageID == "" || aid == "" {
		return nil, botErr("invalid_argument", "Missing messageId or attachmentId")
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "gmail/v1/users/me/messages/"+url.PathEscape(p.MessageID)+"/attachments/"+url.PathEscape(aid), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarGet(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CalendarID string `json:"calendarId"`
		EventID    string `json:"eventId"`
		ID         string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(p.CalendarID, "primary")
	eid := firstNonempty(p.EventID, p.ID)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(eid), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(mapString(p, "calendarId"), "primary")
	eid := firstNonempty(mapString(p, "eventId"), mapString(p, "id"))
	delete(p, "calendarId")
	delete(p, "eventId")
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPatch, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(eid), p, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CalendarID string `json:"calendarId"`
		EventID    string `json:"eventId"`
		ID         string `json:"id"`
	}
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(p.CalendarID, "primary")
	eid := firstNonempty(p.EventID, p.ID)
	if _, err := s.googleAPI(ctx, "", http.MethodDelete, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(eid), nil, nil); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

func (s *runtimeServer) googleCalendarRespond(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		CalendarID string `json:"calendarId"`
		EventID    string `json:"eventId"`
		ID         string `json:"id"`
		Response   string `json:"responseStatus"`
	}
	_ = json.Unmarshal(raw, &p)
	cal := firstNonempty(p.CalendarID, "primary")
	eid := firstNonempty(p.EventID, p.ID)
	var ev map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(eid), nil, &ev); err != nil {
		return nil, err
	}
	attendees, _ := ev["attendees"].([]any)
	for _, ra := range attendees {
		if a, _ := ra.(map[string]any); a != nil {
			if self, _ := a["self"].(bool); self {
				a["responseStatus"] = firstNonempty(p.Response, "accepted")
			}
		}
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPatch, "calendar/v3/calendars/"+url.PathEscape(cal)+"/events/"+url.PathEscape(eid), map[string]any{"attendees": attendees}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleCalendarSuggestTime(ctx context.Context, raw json.RawMessage) (any, error) {
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	body := map[string]any{}
	for _, k := range []string{"timeMin", "timeMax", "items", "timeZone"} {
		if v, ok := p[k]; ok {
			body[k] = v
		}
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "calendar/v3/freeBusy", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDriveUpload(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Name     string `json:"name"`
		MimeType string `json:"mimeType"`
		Parent   string `json:"parentId"`
		Content  string `json:"content"`
		Base64   bool   `json:"base64"`
	}
	_ = json.Unmarshal(raw, &p)
	meta := map[string]any{"name": firstNonempty(p.Name, "Untitled"), "description": withAttributionLine(ctx, mapStringDeferred(p.Content, ""))}
	if p.MimeType != "" {
		meta["mimeType"] = p.MimeType
	}
	if p.Parent != "" {
		meta["parents"] = []string{p.Parent}
	}
	meta["description"] = withAttributionLine(ctx, "")
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "drive/v3/files?fields=id,name,mimeType,webViewLink", meta, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func mapStringDeferred(a, b string) string { return a + b }

func (s *runtimeServer) googleDriveMkdir(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Name   string `json:"name"`
		Parent string `json:"parentId"`
	}
	_ = json.Unmarshal(raw, &p)
	body := map[string]any{"name": firstNonempty(p.Name, "New folder"), "mimeType": "application/vnd.google-apps.folder"}
	if p.Parent != "" {
		body["parents"] = []string{p.Parent}
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "drive/v3/files?fields=id,name,webViewLink", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDriveMove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		ID     string `json:"id"`
		FileID string `json:"fileId"`
		To     string `json:"to"`
		Parent string `json:"parentId"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.ID, p.FileID)
	to := firstNonempty(p.To, p.Parent)
	var cur map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodGet, "drive/v3/files/"+url.PathEscape(id)+"?fields=parents", nil, &cur); err != nil {
		return nil, err
	}
	var oldParents []string
	if arr, ok := cur["parents"].([]any); ok {
		for _, v := range arr {
			if s0, ok := v.(string); ok {
				oldParents = append(oldParents, s0)
			}
		}
	}
	q := url.Values{"addParents": {to}, "removeParents": {strings.Join(oldParents, ",")}, "fields": {"id,name,parents"}}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPatch, "drive/v3/files/"+url.PathEscape(id)+"?"+q.Encode(), map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDriveShare(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FileID  string `json:"fileId"`
		ID      string `json:"id"`
		Email   string `json:"email"`
		Role    string `json:"role"`
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.FileID, p.ID)
	body := map[string]any{"role": firstNonempty(p.Role, "reader"), "type": firstNonempty(p.Type, map[bool]string{true: "user", false: "anyone"}[p.Email != ""])}
	if p.Email != "" {
		body["emailAddress"] = p.Email
	}
	if p.Message != "" {
		body["emailMessage"] = withAttributionLine(ctx, p.Message)
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "drive/v3/files/"+url.PathEscape(id)+"/permissions?sendNotificationEmail=true", body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleDocsEdit(ctx context.Context, raw json.RawMessage, appendMode bool) (any, error) {
	var p struct {
		DocumentID string `json:"documentId"`
		ID         string `json:"id"`
		Text       string `json:"text"`
		Find       string `json:"find"`
		Replace    string `json:"replace"`
		ReplaceAll bool   `json:"replaceAll"`
	}
	_ = json.Unmarshal(raw, &p)
	id := firstNonempty(p.DocumentID, p.ID)
	text := withAttributionLine(ctx, p.Text)
	var requests []any
	if appendMode {
		requests = append(requests, map[string]any{"insertText": map[string]any{"endOfSegmentLocation": map[string]any{"segmentId": ""}, "text": text}})
	} else {
		replace := firstNonempty(p.Replace, p.Text)
		requests = append(requests, map[string]any{"replaceAllText": map[string]any{"containsText": map[string]any{"text": p.Find, "matchCase": true}, "replaceText": replace}})
	}
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "docs/v1/documents/"+url.PathEscape(id)+":batchUpdate", map[string]any{"requests": requests}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *runtimeServer) googleSheetsCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(raw, &p)
	var out map[string]any
	if _, err := s.googleAPI(ctx, "", http.MethodPost, "sheets/v4/spreadsheets", map[string]any{"properties": map[string]any{"title": firstNonempty(p.Title, "Untitled")}}, &out); err != nil {
		return nil, err
	}
	return out, nil
}
