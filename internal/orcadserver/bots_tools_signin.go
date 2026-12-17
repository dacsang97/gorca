package orcadserver

// bots.tools.signIn.*: the host runs a bot tool's OAuth sign-in for another device. The device
// opens authorizationUrl itself and pastes back the query its browser returned to redirectUri;
// the token is exchanged and stored sealed in the bot's private tool secret file.

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"
)

type toolSignInAttempt struct {
	FlowID           string `json:"flowId"`
	Revision         int    `json:"revision"`
	ExpiresAt        int64  `json:"expiresAt"`
	State            string `json:"state"` // waiting | finishing | done | failed
	AuthorizationURL string `json:"authorizationUrl,omitempty"`
	RedirectURI      string `json:"redirectUri,omitempty"`
	Code             string `json:"code,omitempty"`
	Error            string `json:"error,omitempty"`
}

var toolSignInMu sync.Mutex
var toolSignInAttempts = map[string]*toolSignInAttempt{}

func toolSignInView(a *toolSignInAttempt) map[string]any {
	out := map[string]any{"flowId": a.FlowID, "revision": a.Revision, "expiresAt": a.ExpiresAt, "state": a.State}
	if a.State == "waiting" {
		out["authorizationUrl"] = a.AuthorizationURL
		out["redirectUri"] = a.RedirectURI
	}
	if a.State == "failed" {
		out["code"] = firstNonempty(a.Code, "refused")
	}
	return out
}

func (s *runtimeServer) botsToolsSignInStart(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	if strings.TrimSpace(p.BotID) == "" && strings.TrimSpace(p.Bot) != "" {
		b, err := s.resolveAutomationBot(ctx, p.Bot)
		if err != nil {
			return nil, botErr(err.Code, err.Message)
		}
		p.BotID = botString(b, "id")
		raw = mustJSON(map[string]any{"botId": p.BotID, "name": p.Name, "callerToolToken": p.CallerToolToken})
	}
	res, err := s.botsToolsConnect(ctx, raw)
	if err != nil {
		return nil, err
	}
	m, _ := res.(map[string]any)
	flowID, _ := m["flowId"].(string)
	authURL, _ := m["authorizationUrl"].(string)
	front, _ := s.botToolsState().ensureFront(s)
	redirect := front + "/callback"
	if front == "" {
		redirect = "http://127.0.0.1/callback"
	}
	a := &toolSignInAttempt{
		FlowID: flowID, Revision: 1, ExpiresAt: time.Now().Add(15 * time.Minute).UnixMilli(),
		State: "waiting", AuthorizationURL: authURL, RedirectURI: redirect,
	}
	toolSignInMu.Lock()
	toolSignInAttempts[flowID] = a
	toolSignInMu.Unlock()
	return toolSignInView(a), nil
}

func (s *runtimeServer) syncToolSignIn(flowID string) *toolSignInAttempt {
	st := s.botToolsState()
	st.mu.Lock()
	f := st.flows[flowID]
	var status, errText string
	if f != nil {
		status, errText = f.status, f.err
	}
	st.mu.Unlock()
	toolSignInMu.Lock()
	defer toolSignInMu.Unlock()
	a := toolSignInAttempts[flowID]
	if a == nil {
		a = &toolSignInAttempt{FlowID: flowID, State: "failed", Code: "expired", ExpiresAt: time.Now().UnixMilli()}
		toolSignInAttempts[flowID] = a
		return a
	}
	next := a.State
	switch status {
	case "waiting":
		next = "waiting"
	case "exchanging":
		next = "finishing"
	case "done":
		next = "done"
	case "failed":
		next = "failed"
		if strings.Contains(strings.ToLower(errText), "denied") {
			a.Code = "denied"
		} else {
			a.Code = "refused"
		}
	}
	if next != a.State {
		a.State = next
		a.Revision++
	}
	if time.Now().UnixMilli() > a.ExpiresAt && a.State == "waiting" {
		a.State, a.Code, a.Revision = "failed", "expired", a.Revision+1
	}
	return a
}

func (s *runtimeServer) botsToolsSignInWait(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID        string `json:"flowId"`
		AfterRevision int    `json:"afterRevision"`
	}
	_ = json.Unmarshal(raw, &p)
	a := s.syncToolSignIn(p.FlowID)
	return toolSignInView(a), nil
}

func (s *runtimeServer) botsToolsSignInFinish(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID string `json:"flowId"`
		Query  string `json:"query"`
	}
	_ = json.Unmarshal(raw, &p)
	q, err := url.ParseQuery(strings.TrimPrefix(strings.TrimSpace(p.Query), "?"))
	if err != nil {
		return toolSignInView(&toolSignInAttempt{FlowID: p.FlowID, State: "failed", Code: "refused"}), nil
	}
	st := s.botToolsState()
	st.mu.Lock()
	f := st.flows[p.FlowID]
	state := ""
	if f != nil {
		state = f.state
		if p.Query != "" && q.Get("state") == "" {
			q.Set("state", f.state)
		}
	}
	st.mu.Unlock()
	if f == nil {
		return toolSignInView(&toolSignInAttempt{FlowID: p.FlowID, State: "failed", Code: "expired"}), nil
	}
	if _, ferr := s.finishBotToolFlow(ctx, state, q.Get("code"), q.Get("error"), nil); ferr != nil {
		return toolSignInView(s.syncToolSignIn(p.FlowID)), nil
	}
	return toolSignInView(s.syncToolSignIn(p.FlowID)), nil
}

func (s *runtimeServer) botsToolsSignInCancel(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		FlowID string `json:"flowId"`
	}
	_ = json.Unmarshal(raw, &p)
	st := s.botToolsState()
	st.mu.Lock()
	delete(st.flows, p.FlowID)
	st.mu.Unlock()
	toolSignInMu.Lock()
	if a := toolSignInAttempts[p.FlowID]; a != nil {
		a.State, a.Code, a.Revision = "failed", "cancelled", a.Revision+1
	}
	toolSignInMu.Unlock()
	return map[string]any{"ok": true}, nil
}
