package orcadserver

// The bot tools front (P13): a loopback HTTP server of orcad's.
//   - /mcp/<key> forwards a bot's MCP requests to its remote tool, adding the bot's sign-in. The
//     key (random, per bot and tool) is all the agent holds. The front's port and its keys are
//     kept across restarts (bots_tools_front_address.go): an agent in the middle of a turn holds
//     an address it was given once.
//   - /callback ends a sign-in begun with `orca bot tools connect`: MCP OAuth (protected-resource
//     and authorization-server metadata, dynamic client registration, PKCE). A sign-in finished
//     on another computer is pasted back with --finish.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	botToolPipesMax     = 4
	botToolPipeProtocol = "orca-stdio"
	botToolBodyMax      = 8 << 20
	botToolMetaMax      = 1 << 20
	botToolFlowTTL      = 15 * time.Minute
	botToolRefreshSkew  = time.Minute
)

type botToolsState struct {
	mu         sync.Mutex
	secretsMu  sync.Mutex
	saved      string // file that keeps the front's port and keys; "" keeps none
	updating   bool   // gorcad is being replaced: no new call starts
	calls      int    // requests being forwarded to a remote tool
	front      string // http://127.0.0.1:<port>, once listening
	srv        *http.Server
	serving    sync.WaitGroup
	keys       map[string]botToolKey // key -> tool
	keyOf      map[string]string     // botID\x00name -> key
	flows      map[string]*botToolFlow
	client     *http.Client
	refreshing map[string]*sync.Mutex // botID\x00name -> one refresh at a time for that tool
	pipes      map[*exec.Cmd]bool     // commands' tools running for an agent, ended with the front
	pipeCount  map[string]int         // botID\x00name -> pipes running
}

type botToolKey struct{ botID, name string }

type botToolFlow struct {
	id, botID, name, state, verifier, redirect string
	clientID, clientSecret, tokenEndpoint      string
	resource                                   string
	started                                    time.Time
	status                                     string // waiting | done | failed
	err                                        string
}

func (s *runtimeServer) botToolsState() *botToolsState {
	s.botToolsOnce.Do(func() {
		saved := ""
		if s.root != "" {
			saved = filepath.Join(s.root, botToolFrontFile)
		}
		s.botToolsSt = &botToolsState{
			saved: saved,
			keys:  map[string]botToolKey{}, keyOf: map[string]string{}, flows: map[string]*botToolFlow{}, refreshing: map[string]*sync.Mutex{}, pipes: map[*exec.Cmd]bool{}, pipeCount: map[string]int{},
			client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		}
	})
	return s.botToolsSt
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (st *botToolsState) keyFor(botID, name string) string {
	st.mu.Lock()
	defer st.mu.Unlock()
	id := botID + "\x00" + name
	if k := st.keyOf[id]; k != "" {
		return k
	}
	k := randomHex(24)
	st.keyOf[id], st.keys[k] = k, botToolKey{botID, name}
	st.saveFrontLocked()
	return k
}

func (st *botToolsState) cancelFlows(botID, name string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for id, f := range st.flows {
		if f.botID == botID && (name == "" || f.name == name) {
			delete(st.flows, id)
		}
	}
	if name == "" {
		for k, t := range st.keys {
			if t.botID == botID {
				delete(st.keys, k)
				delete(st.keyOf, t.botID+"\x00"+t.name)
			}
		}
		st.saveFrontLocked()
	}
}

// ensureFront starts the loopback front once and returns its base address.
func (st *botToolsState) ensureFront(s *runtimeServer) (string, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.front != "" {
		return st.front, nil
	}
	ln, err := st.listenFrontLocked()
	if err != nil {
		return "", err
	}
	st.front = "http://" + ln.Addr().String()
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp/", func(w http.ResponseWriter, r *http.Request) { s.serveBotToolFront(w, r) })
	mux.HandleFunc("/stdio/", func(w http.ResponseWriter, r *http.Request) { s.serveBotToolPipe(w, r) })
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) { s.serveBotToolCallback(w, r) })
	host := ln.Addr().String()
	st.srv = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Only this address: a page that renamed itself to 127.0.0.1 (DNS rebinding) is refused.
			if r.Host != host {
				http.Error(w, "wrong host", http.StatusMisdirectedRequest)
				return
			}
			mux.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	st.saveFrontLocked()
	st.serving.Go(func() { _ = st.srv.Serve(ln) })
	return st.front, nil
}

func (st *botToolsState) close() {
	st.mu.Lock()
	srv := st.srv
	var running []*exec.Cmd
	for c := range st.pipes {
		running = append(running, c)
	}
	st.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
		// Close can run before Serve registers the listener. Wait for it to release the port.
		st.serving.Wait()
	}
	for _, c := range running {
		if c.Process != nil {
			_ = c.Process.Kill()
		}
	}
}

// botToolRunDir is a fresh empty private folder of orcad's for one run of a bot's command tool.
func (s *runtimeServer) botToolRunDir(botID string) (string, error) {
	store := s.catalog.currentStore()
	if s.root == "" || store == nil {
		return "", errors.New("no orcad folder")
	}
	base := filepath.Join(s.root, "bot-tool-run", safeFileID(store.ActiveProfileID()), safeFileID(botID))
	if err := orcad.EnsurePrivateDir(base); err != nil {
		return "", err
	}
	return os.MkdirTemp(base, "run-")
}

// cleanBotToolRuns removes run folders a crash left behind (orcad starting: none is in use).
func (s *runtimeServer) cleanBotToolRuns() {
	if s.root == "" {
		return
	}
	profiles, _ := os.ReadDir(filepath.Join(s.root, "bot-tool-run"))
	for _, p := range profiles {
		bots, _ := os.ReadDir(filepath.Join(s.root, "bot-tool-run", p.Name()))
		for _, b := range bots {
			runs, _ := os.ReadDir(filepath.Join(s.root, "bot-tool-run", p.Name(), b.Name()))
			for _, r := range runs {
				if strings.HasPrefix(r.Name(), "run-") {
					_ = os.RemoveAll(filepath.Join(s.root, "bot-tool-run", p.Name(), b.Name(), r.Name()))
				}
			}
		}
	}
}

// toolBaseEnv: what a command's tool gets of orcad's environment (no ORCA_* or anything else).
func toolBaseEnv() []string {
	keep := []string{"PATH", "HOME", "USER", "LOGNAME", "LANG", "LC_ALL", "TMPDIR", "SHELL"}
	if runtime.GOOS == "windows" {
		keep = append(keep, "SystemRoot", "SystemDrive", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "PATHEXT", "ComSpec", "USERNAME", "ProgramFiles", "ProgramData")
	}
	var env []string
	for _, k := range keep {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// serveBotToolPipe runs a command's tool for the agent that holds its key: orcad starts it, in the
// bot's home, with its env from the private file, and the connection becomes its stdin and stdout.
func (s *runtimeServer) serveBotToolPipe(w http.ResponseWriter, r *http.Request) {
	st := s.botToolsState()
	key := strings.TrimPrefix(r.URL.Path, "/stdio/")
	st.mu.Lock()
	tk, ok := st.keys[key]
	st.mu.Unlock()
	if !ok || !strings.EqualFold(r.Header.Get("Upgrade"), botToolPipeProtocol) {
		http.NotFound(w, r)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	t, err := s.botTool(ctx, tk.botID, tk.name)
	if err != nil || t.remote() || t.Pending || len(t.Command) == 0 {
		http.NotFound(w, r)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "no pipe", http.StatusInternalServerError)
		return
	}
	_, home, _, _ := s.botHomeOf(ctx, tk.botID)
	prog, why := resolveToolProgram(t.Command[0], home)
	if why != "" || !filepath.IsAbs(prog) {
		http.NotFound(w, r)
		return
	}
	// At most a few at once per tool: an agent that opens pipes in a loop gets no more.
	id := tk.botID + "\x00" + tk.name
	st.mu.Lock()
	if st.updating {
		st.mu.Unlock()
		refuseToolDuringUpdate(w)
		return
	}
	if st.pipeCount[id] >= botToolPipesMax {
		st.mu.Unlock()
		http.Error(w, "too many", http.StatusTooManyRequests)
		return
	}
	st.pipeCount[id]++
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		st.pipeCount[id]--
		st.mu.Unlock()
	}()
	// It runs in an empty folder of orcad's own (never the bot's home, whose package.json or
	// .npmrc would change what it runs), with only a few of orcad's variables and its own env.
	dir, err := s.botToolRunDir(tk.botID)
	if err != nil {
		http.Error(w, "no pipe", http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(dir)
	cmd := exec.Command(prog, t.Command[1:]...)
	cmd.Args[0] = t.Command[0]
	cmd.Dir = dir
	cmd.Env = toolBaseEnv()
	for k, v := range s.botToolSecrets(tk.botID)[t.Name].Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		http.Error(w, "no pipe", http.StatusInternalServerError)
		return
	}
	conn, buf, err := hj.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: "+botToolPipeProtocol+"\r\nConnection: Upgrade\r\n\r\n"); err != nil {
		return
	}
	cmd.Stdout = conn
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return
	}
	st.mu.Lock()
	st.pipes[cmd] = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.pipes, cmd)
		st.mu.Unlock()
	}()
	exited := make(chan struct{})
	go func() {
		// The agent's side ends: the tool's stdin closes, and it gets a moment to finish.
		_, _ = io.Copy(stdin, buf)
		_ = stdin.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
		}
	}()
	_ = cmd.Wait()
	close(exited)
}

// ---------- the front ----------

var hopHeaders = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

func (s *runtimeServer) serveBotToolFront(w http.ResponseWriter, r *http.Request) {
	st := s.botToolsState()
	key := strings.TrimPrefix(r.URL.Path, "/mcp/")
	st.mu.Lock()
	tk, ok := st.keys[key]
	st.mu.Unlock()
	if !ok || strings.Contains(key, "/") {
		http.NotFound(w, r)
		return
	}
	// A tool's GET is a stream it may keep open for good, and its client opens it again; only a
	// request in progress is a call.
	if r.Method == http.MethodPost {
		if !st.beginCall() {
			refuseToolDuringUpdate(w)
			return
		}
		defer st.endCall()
	}
	ctx := r.Context()
	t, err := s.botTool(ctx, tk.botID, tk.name)
	if err != nil || !t.remote() {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, botToolBodyMax+1))
	if err != nil || len(body) > botToolBodyMax {
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return
	}
	send := func(token string) (*http.Response, error) {
		up, err := url.Parse(t.URL)
		if err != nil {
			return nil, err
		}
		if r.URL.RawQuery != "" {
			up.RawQuery = r.URL.RawQuery
		}
		req, err := http.NewRequestWithContext(ctx, r.Method, up.String(), bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for k, vs := range r.Header {
			switch http.CanonicalHeaderKey(k) {
			case "Authorization", "Cookie", "Host", "Origin", "Referer", "Content-Length":
				continue
			}
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		for _, h := range hopHeaders {
			req.Header.Del(h)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		// No timeout here: an MCP response may stream for as long as the call runs.
		return http.DefaultTransport.RoundTrip(req)
	}
	token, _ := s.botToolAccessToken(ctx, tk.botID, t, "")
	resp, err := send(token)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && token != "" {
		if fresh, rErr := s.botToolAccessToken(ctx, tk.botID, t, token); rErr == nil && fresh != "" && fresh != token {
			resp.Body.Close()
			resp, err = send(fresh)
		}
	}
	if err != nil {
		http.Error(w, "the tool could not be reached", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		switch http.CanonicalHeaderKey(k) {
		case "Set-Cookie", "Www-Authenticate", "Content-Length":
			// The bot signs in only through its owner (`orca bot tools connect`), never by itself.
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	w.WriteHeader(resp.StatusCode)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := w.Write(buf[:n]); wErr != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rErr != nil {
			return
		}
	}
}

// botToolAccessToken is the tool's current access token. A token still good is read without a lock;
// one run out, or the one a tool just refused (stale), is refreshed once for that tool while
// other tools (and other bots) go on.
func (s *runtimeServer) botToolAccessToken(ctx context.Context, botID string, t botTool, stale string) (string, error) {
	st := s.botToolsState()
	needs := func(sec botToolSecret) bool {
		if stale != "" {
			return sec.AccessToken == stale
		}
		return sec.ExpiresAt != 0 && time.Now().Add(botToolRefreshSkew).UnixMilli() >= sec.ExpiresAt
	}
	sec := s.botToolSecrets(botID)[t.Name]
	if sec.AccessToken == "" || !needs(sec) || sec.RefreshToken == "" || sec.TokenEndpoint == "" {
		return sec.AccessToken, nil
	}
	id := botID + "\x00" + t.Name
	st.mu.Lock()
	mu := st.refreshing[id]
	if mu == nil {
		mu = &sync.Mutex{}
		st.refreshing[id] = mu
	}
	st.mu.Unlock()
	mu.Lock()
	defer mu.Unlock()
	// Whoever held the lock may have refreshed it already.
	sec = s.botToolSecrets(botID)[t.Name]
	if sec.AccessToken == "" || !needs(sec) || sec.RefreshToken == "" || sec.TokenEndpoint == "" {
		return sec.AccessToken, nil
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {sec.RefreshToken}, "client_id": {sec.ClientID}}
	if sec.Resource != "" {
		form.Set("resource", sec.Resource)
	}
	tok, err := st.postToken(ctx, sec.TokenEndpoint, form, sec.ClientSecret)
	if err != nil {
		return sec.AccessToken, err
	}
	err = s.editToolSecrets(botID, t.Name, func(cur botToolSecret, _ bool) *botToolSecret {
		cur.AccessToken = tok.AccessToken
		if tok.RefreshToken != "" {
			cur.RefreshToken = tok.RefreshToken
		}
		cur.ExpiresAt = tok.expiresAt()
		return &cur
	})
	return tok.AccessToken, err
}

// ---------- sign-in ----------

type oauthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

func (t oauthToken) expiresAt() int64 {
	if t.ExpiresIn <= 0 {
		return 0
	}
	return time.Now().Add(time.Duration(t.ExpiresIn) * time.Second).UnixMilli()
}

func (st *botToolsState) getJSON(ctx context.Context, u string, out any) (int, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := st.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, botToolMetaMax))
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, resp.Header, err
		}
	}
	return resp.StatusCode, resp.Header, nil
}

func (st *botToolsState) postToken(ctx context.Context, endpoint string, form url.Values, clientSecret string) (oauthToken, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return oauthToken{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if clientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(form.Get("client_id")), url.QueryEscape(clientSecret))
	}
	resp, err := st.client.Do(req)
	if err != nil {
		return oauthToken{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, botToolMetaMax))
	var tok oauthToken
	if resp.StatusCode != http.StatusOK || json.Unmarshal(data, &tok) != nil || tok.AccessToken == "" {
		return oauthToken{}, fmt.Errorf("the sign-in server refused the token request (%d)", resp.StatusCode)
	}
	return tok, nil
}

// probeNeedsSignIn: a tool that answers 401 signs in with OAuth.
func probeNeedsSignIn(ctx context.Context, toolURL string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body := `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"orca","version":"1"}}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, toolURL, strings.NewReader(body))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized
}

var resourceMetadataParam = regexp.MustCompile(`resource_metadata="([^"]+)"`)

// discoverOAuth finds the tool's authorization server: its 401's resource_metadata, else the
// well-known protected-resource document, else the tool's own origin.
func (st *botToolsState) discoverOAuth(ctx context.Context, toolURL string) (map[string]any, string, error) {
	u, err := url.Parse(toolURL)
	if err != nil {
		return nil, "", err
	}
	origin := u.Scheme + "://" + u.Host
	var prm struct {
		Resource             string   `json:"resource"`
		AuthorizationServers []string `json:"authorization_servers"`
	}
	metaURL := ""
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, toolURL, strings.NewReader(`{"jsonrpc":"2.0","id":0,"method":"ping"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if resp, err := st.client.Do(req); err == nil {
		if m := resourceMetadataParam.FindStringSubmatch(resp.Header.Get("WWW-Authenticate")); m != nil {
			metaURL = m[1]
		}
		resp.Body.Close()
	}
	candidates := []string{metaURL, origin + "/.well-known/oauth-protected-resource" + strings.TrimSuffix(u.Path, "/"), origin + "/.well-known/oauth-protected-resource"}
	for _, c := range candidates {
		if c == "" || !sameSchemeSafe(c) {
			continue
		}
		if code, _, err := st.getJSON(ctx, c, &prm); err == nil && code == http.StatusOK && len(prm.AuthorizationServers) > 0 {
			break
		}
	}
	issuer := origin
	if len(prm.AuthorizationServers) > 0 {
		issuer = strings.TrimSuffix(prm.AuthorizationServers[0], "/")
	}
	resource := toolURL
	if prm.Resource != "" {
		// The resource a tool names must be the tool itself: its origin, and its path or above.
		ru, err := url.Parse(prm.Resource)
		if err != nil || ru.Scheme != u.Scheme || ru.Host != u.Host || !strings.HasPrefix(u.Path+"/", strings.TrimSuffix(ru.Path, "/")+"/") {
			return nil, "", errors.New("the tool's metadata names another resource than the tool")
		}
		resource = prm.Resource
	}
	iu, err := url.Parse(issuer)
	if err != nil || !sameSchemeSafe(issuer) {
		return nil, "", errors.New("the tool names an authorization server that can't be used")
	}
	var meta map[string]any
	for _, c := range []string{
		iu.Scheme + "://" + iu.Host + "/.well-known/oauth-authorization-server" + strings.TrimSuffix(iu.Path, "/"),
		iu.Scheme + "://" + iu.Host + "/.well-known/openid-configuration" + strings.TrimSuffix(iu.Path, "/"),
		issuer + "/.well-known/openid-configuration",
	} {
		meta = nil
		if code, _, err := st.getJSON(ctx, c, &meta); err == nil && code == http.StatusOK && meta["authorization_endpoint"] != nil {
			return meta, resource, nil
		}
	}
	return nil, "", errors.New("this tool does not sign in with OAuth")
}

// sameSchemeSafe: OAuth endpoints are https, or http on this computer.
func sameSchemeSafe(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && loopbackHost(u.Hostname()))
}

func (s *runtimeServer) botsToolsConnect(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, who, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	t, err := s.botTool(ctx, botID, p.Name)
	if err != nil {
		return nil, err
	}
	if !t.remote() {
		return nil, botErr("invalid_argument", "Only a tool at a URL signs in; a command's tool gets what it needs from its own setup")
	}
	byBot := who == toolCallerBot
	st := s.botToolsState()
	front, err := st.ensureFront(s)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	meta, resource, err := st.discoverOAuth(dctx, t.URL)
	if err != nil {
		return nil, botErr("sign_in_unavailable", err.Error())
	}
	authEP, _ := meta["authorization_endpoint"].(string)
	tokenEP, _ := meta["token_endpoint"].(string)
	regEP, _ := meta["registration_endpoint"].(string)
	if !sameSchemeSafe(authEP) || !sameSchemeSafe(tokenEP) {
		return nil, botErr("sign_in_unavailable", "The tool's sign-in server has no usable endpoints")
	}
	redirect := front + "/callback"
	clientID, clientSecret := "", ""
	if regEP != "" && sameSchemeSafe(regEP) {
		regBody, _ := json.Marshal(map[string]any{
			"client_name": "Orca bot " + botString(b, "name"), "redirect_uris": []string{redirect},
			"grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"},
			"token_endpoint_auth_method": "none",
		})
		req, _ := http.NewRequestWithContext(dctx, http.MethodPost, regEP, bytes.NewReader(regBody))
		req.Header.Set("Content-Type", "application/json")
		if resp, err := st.client.Do(req); err == nil {
			var reg struct {
				ClientID     string `json:"client_id"`
				ClientSecret string `json:"client_secret"`
			}
			data, _ := io.ReadAll(io.LimitReader(resp.Body, botToolMetaMax))
			resp.Body.Close()
			if (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated) && json.Unmarshal(data, &reg) == nil {
				clientID, clientSecret = reg.ClientID, reg.ClientSecret
			}
		}
	}
	if clientID == "" {
		return nil, botErr("sign_in_unavailable", "The tool's sign-in server would not register Orca")
	}
	verifier := base64.RawURLEncoding.EncodeToString([]byte(randomHex(32)))
	sum := sha256.Sum256([]byte(verifier))
	f := &botToolFlow{
		id: "tsi_" + randomHex(8), botID: botID, name: t.Name, state: randomHex(16), verifier: verifier, redirect: redirect,
		clientID: clientID, clientSecret: clientSecret, tokenEndpoint: tokenEP, resource: resource, started: time.Now(), status: "waiting",
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect}, "state": {f.state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {resource},
	}
	if scopes, ok := meta["scopes_supported"].([]any); ok && len(scopes) > 0 {
		var ss []string
		for _, sc := range scopes {
			if v, ok := sc.(string); ok {
				ss = append(ss, v)
			}
		}
		q.Set("scope", strings.Join(ss, " "))
	}
	st.mu.Lock()
	for id, old := range st.flows {
		if (old.botID == botID && old.name == t.Name) || time.Since(old.started) > botToolFlowTTL {
			delete(st.flows, id)
		}
	}
	st.flows[f.id] = f
	st.mu.Unlock()
	sep := "?"
	if strings.Contains(authEP, "?") {
		sep = "&"
	}
	authURL := authEP + sep + q.Encode()
	if byBot {
		// As in Orca, a bot may start its tool's sign-in; its owner sees where the link came from.
		if home := botString(b, "chatSessionId"); home != "" {
			s.postOrcaNoteItem(home, fmt.Sprintf("%s started a sign-in for its tool %q at %s. The sign-in link came from the bot: open it only if you meant this tool to sign in.", botString(b, "name"), t.Name, t.shortDetail()))
		}
	}
	return map[string]any{"authorizationUrl": authURL, "flowId": f.id}, nil
}

// finishBotToolFlow ends the sign-in a state names, with the code the browser brought back.
func (s *runtimeServer) finishBotToolFlow(ctx context.Context, state, code, oauthErr string, want *botToolKey) (*botToolFlow, error) {
	st := s.botToolsState()
	st.mu.Lock()
	var f *botToolFlow
	for _, cand := range st.flows {
		if cand.state == state && state != "" {
			f = cand
		}
	}
	if f != nil && (time.Since(f.started) > botToolFlowTTL || f.status != "waiting") {
		f = nil
	}
	if f != nil && want != nil && (f.botID != want.botID || f.name != want.name) {
		f = nil
	}
	if f != nil {
		f.status = "exchanging" // a second answer (the callback and a paste at once) finds it taken
	}
	st.mu.Unlock()
	if f == nil {
		return nil, botErr("not_found", s.botCLIText("That address isn't from a sign-in still waiting; run `orca bot tools connect` again"))
	}
	fail := func(msg string) (*botToolFlow, error) {
		st.mu.Lock()
		f.status, f.err = "failed", msg
		st.mu.Unlock()
		return f, botErr("sign_in_failed", msg)
	}
	if oauthErr != "" || code == "" {
		return fail("The sign-in was not completed")
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {f.redirect}, "client_id": {f.clientID},
		"code_verifier": {f.verifier}, "resource": {f.resource},
	}
	tok, err := st.postToken(ctx, f.tokenEndpoint, form, f.clientSecret)
	if err != nil {
		return fail(err.Error())
	}
	if err := s.editToolSecrets(f.botID, f.name, func(botToolSecret, bool) *botToolSecret {
		return &botToolSecret{
			ClientID: f.clientID, ClientSecret: f.clientSecret, TokenEndpoint: f.tokenEndpoint, Resource: f.resource,
			AccessToken: tok.AccessToken, RefreshToken: tok.RefreshToken, ExpiresAt: tok.expiresAt(), SignedInAt: time.Now().UnixMilli(),
		}
	}); err != nil {
		return fail("Orca could not keep the sign-in")
	}
	st.mu.Lock()
	f.status = "done"
	st.mu.Unlock()
	return f, nil
}

func (s *runtimeServer) serveBotToolCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if _, err := s.finishBotToolFlow(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"), nil); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, s.botCLIText("Orca could not finish this sign-in. Run `orca bot tools connect` again.\n"))
		return
	}
	_, _ = io.WriteString(w, "Signed in. You can close this page.\n")
}

// botsToolsFinishSignIn: the address a browser on another computer landed on, pasted back.
func (s *runtimeServer) botsToolsFinishSignIn(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(p.Address))
	if err != nil || p.Address == "" {
		return nil, botErr("invalid_argument", "Paste the whole address the browser landed on")
	}
	q := u.Query()
	if _, err := s.finishBotToolFlow(ctx, q.Get("state"), q.Get("code"), q.Get("error"), &botToolKey{botString(b, "id"), p.Name}); err != nil {
		return nil, err
	}
	return map[string]any{"finished": p.Name}, nil
}

func (s *runtimeServer) botsToolsSignInStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	st := s.botToolsState()
	st.mu.Lock()
	var latest *botToolFlow
	for _, f := range st.flows {
		if f.botID == botID && f.name == p.Name && (latest == nil || f.started.After(latest.started)) {
			latest = f
		}
	}
	status, msg := "none", ""
	if latest != nil {
		status, msg = latest.status, latest.err
	}
	st.mu.Unlock()
	if status == "none" && s.botToolSecrets(botID)[p.Name].AccessToken != "" {
		status = "done"
	}
	out := map[string]any{"status": status}
	if msg != "" {
		out["error"] = msg
	}
	return out, nil
}

func goosName() string { return runtime.GOOS }
