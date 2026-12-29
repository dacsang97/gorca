package orcadserver

// Bot tools (P13): a bot's own MCP servers, beside (or instead of) the ones its owner's agent has.
//   - Only the owner adds a tool at a URL, signs one in or removes one. A command's tool added or
//     changed from anywhere but the Orca app (the owner's terminal, or the bot proposing it from
//     its chat) waits as pending and never runs until the owner approves it in the app.
//   - The bot's own chat may list its tools, seeing only each one's program or host.
//   - The list lives in bots.db (bot_tools); a tool's credentials live in a private file of
//     orcad's, outside the bot's home, and no RPC answer, launch argument or file the agent can
//     reach ever carries them.
//   - A remote (http) tool reaches the agent through orcad's loopback front
//     (bots_tools_front.go): the agent gets a local address, the front adds the bot's sign-in.
//   - A command's tool runs under orcad, not the agent: the agent's config names `orca
//     __bot-tool-pipe <front address>`, which pipes to the tool orcad starts with its env (kept
//     with the credentials), so no env value is ever in the agent's config or environment.
//   - They are given at launch (claude --mcp-config, a private file; codex -c mcp_servers.*). A
//     chat whose tools changed starts its agent again at its next turn (botToolsHash).
//   - hostMcpServers (owner only, off by default, as in Orca): whether the owner's own MCP servers
//     reach the bot too. Off, a claude bot runs with --strict-mcp-config. codex always loads its
//     own config's servers (it has no strict mode), so for a codex bot they always reach it.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	botToolsMax       = 20
	botToolSourceMax  = 2048
	botToolSecretsDir = "bot-tool-secrets"
)

var botToolNameText = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

type botTool struct {
	BotID       string   `json:"-"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"` // http | stdio
	URL         string   `json:"url,omitempty"`
	Command     []string `json:"command,omitempty"`
	NeedsSignIn bool     `json:"-"`
	Pending     bool     `json:"pending,omitempty"`
	Version     int      `json:"version"`
	AddedAt     int64    `json:"addedAt"`
}

func (t botTool) remote() bool { return t.Kind == "http" }

// detail is what Orca shows beside a tool's name: where it is, never what signs it in.
func (t botTool) detail() string {
	if t.remote() {
		u, err := url.Parse(t.URL)
		if err != nil {
			return t.URL
		}
		return u.Host + u.Path
	}
	return strings.Join(t.Command, " ")
}

// ---------- parsing a source ----------

// parseBotToolSource reads `orca bot tools add <url|command>`: an http(s) URL is a remote server,
// anything else the command that starts a local one.
func parseBotToolSource(source, name string) (botTool, error) {
	source = strings.TrimSpace(source)
	if source == "" || len(source) > botToolSourceMax || strings.ContainsAny(source, "\n\r\x00") {
		return botTool{}, botErr("invalid_argument", "Give the tool's URL or the command that starts it, on one line")
	}
	var t botTool
	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		u, err := url.Parse(source)
		if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
			return botTool{}, botErr("invalid_argument", "That URL can't be read")
		}
		if u.Scheme == "http" && !loopbackHost(u.Hostname()) {
			return botTool{}, botErr("invalid_argument", "A remote tool's URL must be https (http only on this computer)")
		}
		t = botTool{Kind: "http", URL: u.String()}
		if name == "" {
			name = toolNameFromHost(u.Hostname(), u.Path)
		}
	} else {
		argv, ok := splitCommandWords(source)
		if !ok || len(argv) == 0 {
			return botTool{}, botErr("invalid_argument", "That command can't be read: quote it as one argument, with plain words and quotes only")
		}
		t = botTool{Kind: "stdio", Command: argv}
		if name == "" {
			name = toolNameFromCommand(argv)
		}
	}
	name = strings.ToLower(strings.TrimSpace(name))
	if !botToolNameText.MatchString(name) || name == "orca" {
		return botTool{}, botErr("invalid_argument", "Name the tool with --name: lowercase letters, digits, - and _, at most 40")
	}
	t.Name = name
	return t, nil
}

func loopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

var toolNameJunk = regexp.MustCompile(`[^a-z0-9_-]+`)

func cleanToolName(v string) string {
	v = strings.Trim(toolNameJunk.ReplaceAllString(strings.ToLower(v), "-"), "-_")
	if len(v) > 40 {
		v = strings.Trim(v[:40], "-_")
	}
	return v
}

// toolNameFromHost: mcp.notion.com is notion; api.githubcopilot.com is githubcopilot. A local
// address (an IP or localhost) is named by its path's first part.
func toolNameFromHost(host, path string) string {
	if loopbackHost(host) || net.ParseIP(host) != nil {
		for _, part := range strings.Split(path, "/") {
			if n := cleanToolName(part); n != "" {
				return n
			}
		}
		return "local"
	}
	parts := strings.Split(strings.ToLower(host), ".")
	for len(parts) > 2 {
		parts = parts[1:]
	}
	return cleanToolName(parts[0])
}

// toolRunners start a package by name: the tool is named after the package.
var toolRunners = map[string]bool{"npx": true, "uvx": true, "bunx": true, "pipx": true, "dlx": true, "run": true}

// toolNameFromCommand: `npx -y @notionhq/notion-mcp-server` is notion-mcp-server; `my-server
// serve` is my-server.
func toolNameFromCommand(argv []string) string {
	pick, start := argv[0], -1
	for i := 0; i < len(argv) && i < 2; i++ {
		if toolRunners[strings.TrimSuffix(filepath.Base(argv[i]), ".cmd")] {
			start = i
		}
	}
	if start >= 0 {
		pick = ""
		for _, w := range argv[start+1:] {
			if !strings.HasPrefix(w, "-") {
				pick = w
				break
			}
		}
	}
	w := filepath.Base(pick)
	if k := strings.LastIndex(w, "@"); k > 0 {
		w = w[:k] // a version
	}
	w = strings.TrimSuffix(strings.TrimSuffix(w, ".exe"), ".cmd")
	return cleanToolName(w)
}

// splitCommandWords splits a command line: plain words, '...' and "..." (no expansions).
func splitCommandWords(s string) ([]string, bool) {
	var out []string
	var cur strings.Builder
	has := false
	var quote rune
	for _, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, has = r, true
		case r == ' ' || r == '\t':
			if has {
				out = append(out, cur.String())
				cur.Reset()
				has = false
			}
		case strings.ContainsRune("`$\\|;&<>(){}", r):
			return nil, false
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if has {
		out = append(out, cur.String())
	}
	return out, true
}

// ---------- storage ----------

func (s *runtimeServer) botTools(ctx context.Context, botID string) ([]botTool, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT name, kind, COALESCE(url, ''), COALESCE(command, ''), needs_sign_in, pending, version, added_at FROM bot_tools WHERE bot_id = ? ORDER BY name`, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []botTool{}
	for rows.Next() {
		var t botTool
		var cmd string
		var needs, pending int
		if err := rows.Scan(&t.Name, &t.Kind, &t.URL, &cmd, &needs, &pending, &t.Version, &t.AddedAt); err != nil {
			return nil, err
		}
		t.BotID, t.NeedsSignIn, t.Pending = botID, needs == 1, pending == 1
		if cmd != "" {
			_ = json.Unmarshal([]byte(cmd), &t.Command)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *runtimeServer) botTool(ctx context.Context, botID, name string) (botTool, error) {
	tools, err := s.botTools(ctx, botID)
	if err != nil {
		return botTool{}, err
	}
	for _, t := range tools {
		if t.Name == name {
			return t, nil
		}
	}
	return botTool{}, botErr("not_found", fmt.Sprintf("This bot has no tool named %q", name))
}

func commandJSON(argv []string) any {
	if len(argv) == 0 {
		return nil
	}
	b, _ := json.Marshal(argv)
	return string(b)
}

// botToolSecret is what signs a remote tool in, or a command's tool's env. It never leaves orcad.
type botToolSecret struct {
	ClientID      string            `json:"clientId,omitempty"`
	ClientSecret  string            `json:"clientSecret,omitempty"`
	TokenEndpoint string            `json:"tokenEndpoint,omitempty"`
	Resource      string            `json:"resource,omitempty"`
	AccessToken   string            `json:"accessToken,omitempty"`
	RefreshToken  string            `json:"refreshToken,omitempty"`
	ExpiresAt     int64             `json:"expiresAt,omitempty"`
	SignedInAt    int64             `json:"signedInAt,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
}

// botToolSecretsPath: one private file per bot, under orcad's root and the active profile.
func (s *runtimeServer) botToolSecretsPath(botID string) string {
	store := s.catalog.currentStore()
	if s.root == "" || store == nil || store.ActiveProfileID() == "" {
		return ""
	}
	return filepath.Join(s.root, botToolSecretsDir, safeFileID(store.ActiveProfileID()), safeFileID(botID)+".json")
}

func (s *runtimeServer) botToolSecrets(botID string) map[string]botToolSecret {
	st := s.botToolsState()
	st.secretsMu.Lock()
	defer st.secretsMu.Unlock()
	return s.readToolSecretsLocked(botID)
}

func (s *runtimeServer) readToolSecretsLocked(botID string) map[string]botToolSecret {
	out := map[string]botToolSecret{}
	if p := s.botToolSecretsPath(botID); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &out)
		}
	}
	return out
}

// editToolSecrets changes a bot's credentials file under the secrets lock (nil removes the tool's).
func (s *runtimeServer) editToolSecrets(botID, name string, fn func(cur botToolSecret, ok bool) *botToolSecret) error {
	p := s.botToolSecretsPath(botID)
	if p == "" {
		return errors.New("no profile folder for bot tool credentials")
	}
	st := s.botToolsState()
	st.secretsMu.Lock()
	defer st.secretsMu.Unlock()
	all := s.readToolSecretsLocked(botID)
	cur, ok := all[name]
	if next := fn(cur, ok); next != nil {
		all[name] = *next
	} else {
		delete(all, name)
	}
	if len(all) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := orcad.EnsurePrivateDir(filepath.Dir(p)); err != nil {
		return err
	}
	b, _ := json.Marshal(all)
	return orcad.WritePrivateFileAtomic(p, b)
}

// dropBotTools forgets every tool of a deleted bot, and its credentials.
func (s *runtimeServer) dropBotTools(ctx context.Context, botID string) {
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM bot_tools WHERE bot_id = ?`, botID)
		return err
	})
	if p := s.botToolSecretsPath(botID); p != "" {
		_ = os.Remove(p)
	}
}

// ---------- who asks ----------

type botToolParams struct {
	BotID           string          `json:"botId"`
	Bot             string          `json:"bot"`
	Name            string          `json:"name"`
	Source          string          `json:"source"`
	Version         int             `json:"version"`
	Config          json.RawMessage `json:"config"`
	Approve         bool            `json:"approve"`
	On              *bool           `json:"on"`
	Enabled         *bool           `json:"enabled"`
	Address         string          `json:"address"`
	CallerToolToken string          `json:"callerToolToken"`
}

// Who asks a tools call: the owner in the Orca app (a paired principal), the owner's terminal, or
// the bot's own chat.
const (
	toolCallerApp   = "app"
	toolCallerLocal = "local"
	toolCallerBot   = "bot"
)

// toolsBotFor is the bot a tools call is about, and who asks. botMay lets the bot's own chat (never
// a look) ask; another bot's chat never does.
func (s *runtimeServer) toolsBotFor(ctx context.Context, raw json.RawMessage, p botToolParams, botMay bool) (botRecord, string, error) {
	if strings.TrimSpace(p.CallerToolToken) != "" {
		if !botMay {
			return nil, "", botErr("forbidden", s.botCLIText("Only your owner does this, in Orca or with `orca bot tools` from their terminal"))
		}
		id, sid := s.botOfCallerToken(p.CallerToolToken)
		if id == "" {
			return nil, "", botErr("forbidden", "This chat's tool token is not a bot chat's")
		}
		if s.isLookAroundChat(sid) {
			return nil, "", botErr("read_only_run", lookAroundRefusal)
		}
		if want := firstNonempty(p.BotID, p.Bot); want != "" {
			if b, _ := s.resolveAutomationBot(ctx, want); b == nil || botString(b, "id") != id {
				return nil, "", botErr("forbidden", "A bot sees only its own tools")
			}
		}
		b, bErr := s.resolveAutomationBot(ctx, id)
		if bErr != nil {
			return nil, "", botErr(bErr.Code, bErr.Message)
		}
		return b, toolCallerBot, nil
	}
	who, err := s.itemOwnerCall(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	sel := firstNonempty(p.BotID, p.Bot)
	if sel == "" {
		return nil, "", botErr("invalid_argument", "Name the bot with --bot, or run this from the bot's chat")
	}
	b, bErr := s.resolveAutomationBot(ctx, sel)
	if bErr != nil {
		return nil, "", botErr(bErr.Code, bErr.Message)
	}
	if who == "app" {
		return b, toolCallerApp, nil
	}
	return b, toolCallerLocal, nil
}

func (s *runtimeServer) isLookAroundChat(sid string) bool {
	m := s.agentSessions
	if m == nil || sid == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.sessions[sid]
	return rec != nil && rec.Bot != nil && rec.Bot.LookAround
}

// ---------- RPC ----------

func botHostMcpServers(b botRecord) bool {
	on, _ := b["hostMcpServers"].(bool)
	return on
}

const (
	botToolPendingNote = "It waits for your owner to approve it in the Orca app; until then it never runs. It runs in an empty folder of Orca's, not the bot's home: a folder it needs goes in its arguments as a full path."
	botToolArgsNote    = "Put keys in the tool's env in Orca (kept private), never in its arguments: arguments are shown to its owner and run as written."
	botToolFetchNote   = "Orca calls the tool's address, and the https sign-in addresses its own metadata names, to sign it in and to reach it."
	codexHostMcpNote   = "codex loads its owner's own MCP servers for every chat; a codex bot always gets them."
	ompNoMcpNote       = "omp bots run with omp's own file and shell tools only (no MCP servers, owner's or the bot's own); that keeps what they may do under the bot's permission mode."
)

// toolView is a tool as an answer shows it: never its credentials or env values. The bot's own
// chat sees only its program or host.
func (s *runtimeServer) toolView(t botTool, secrets map[string]botToolSecret, who string) map[string]any {
	detail := t.detail()
	if who == toolCallerBot {
		detail = t.shortDetail()
	}
	v := map[string]any{"name": t.Name, "detail": detail, "remote": t.remote(), "kind": t.Kind, "version": t.Version, "addedAt": t.AddedAt}
	if t.Pending {
		v["pending"] = true
	}
	sec := secrets[t.Name]
	if t.remote() {
		signedIn := sec.AccessToken != ""
		v["signIn"] = t.NeedsSignIn || signedIn
		v["signedIn"] = signedIn
	} else if who != toolCallerBot && len(sec.Env) > 0 {
		names := make([]string, 0, len(sec.Env))
		for k := range sec.Env {
			names = append(names, k)
		}
		sort.Strings(names)
		v["env"] = names
	}
	return v
}

// shortDetail: a command's program, or a URL's host; never its arguments or query.
func (t botTool) shortDetail() string {
	if t.remote() {
		if u, err := url.Parse(t.URL); err == nil {
			return u.Host
		}
		return ""
	}
	if len(t.Command) == 0 {
		return ""
	}
	return filepath.Base(t.Command[0])
}

func (s *runtimeServer) botsToolsList(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, who, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	botID, agent := botString(b, "id"), botString(b, "agent")
	tools, err := s.botTools(ctx, botID)
	if err != nil {
		return nil, err
	}
	secrets := s.botToolSecrets(botID)
	own := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		own = append(own, s.toolView(t, secrets, who))
	}
	host := (botHostMcpServers(b) && agent != "omp") || agent == "codex"
	inherited := []map[string]any{}
	if host {
		for _, n := range ownerMcpServerNames(agent) {
			inherited = append(inherited, map[string]any{"name": n})
		}
	}
	out := map[string]any{"own": own, "inherited": inherited, "agent": agent, "hostMcpServers": host, "problems": s.toolProblems(tools, secrets)}
	if agent == "codex" {
		out["hostMcpNote"] = codexHostMcpNote
	}
	if agent == "omp" {
		out["hostMcpNote"] = ompNoMcpNote
	}
	return out, nil
}

var codexMCPServerHeader = regexp.MustCompile(`(?m)^\[mcp_servers\."?([A-Za-z0-9_-]+)"?\]`)

// ownerMcpServerNames: the names (only) of the MCP servers the owner's own agent config holds.
var ownerMcpServerNames = func(agent string) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	var names []string
	switch agent {
	case "claude":
		var doc struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if data, err := readBoundedFile(filepath.Join(home, ".claude.json"), 16<<20); err == nil && json.Unmarshal(data, &doc) == nil {
			for n := range doc.MCPServers {
				names = append(names, n)
			}
		}
	case "codex":
		if data, err := readBoundedFile(filepath.Join(home, ".codex", "config.toml"), 1<<20); err == nil {
			seen := map[string]bool{}
			for _, m := range codexMCPServerHeader.FindAllSubmatch(data, -1) {
				name := string(m[1])
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
		}
	}
	sort.Strings(names)
	return names
}

// toolConfig is Orca's tool config ({url} or {command, args}), with a command's env.
type toolConfig struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Command string            `json:"command"`
	Args    []string          `json:"args"`
	Env     map[string]string `json:"env"`
}

var toolEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// botToolFromConfig reads a tool config; env is returned apart (it goes to the private file).
func botToolFromConfig(raw json.RawMessage, name string) (botTool, map[string]string, error) {
	var c toolConfig
	if json.Unmarshal(raw, &c) != nil {
		return botTool{}, nil, botErr("invalid_argument", "A tool's config is {url} or {command, args, env}")
	}
	name = firstNonempty(name, c.Name)
	if c.URL != "" {
		if len(c.Env) > 0 {
			return botTool{}, nil, botErr("invalid_argument", "Only a command's tool has env")
		}
		t, err := parseBotToolSource(c.URL, name)
		return t, nil, err
	}
	if c.Command == "" {
		return botTool{}, nil, botErr("invalid_argument", "A tool's config is {url} or {command, args, env}")
	}
	argv := append([]string{c.Command}, c.Args...)
	t, err := parseBotToolSource("x", firstNonempty(name, toolNameFromCommand(argv)))
	if err != nil {
		return botTool{}, nil, err
	}
	for _, w := range argv {
		if strings.ContainsAny(w, "\n\r\x00") || len(w) > botToolSourceMax {
			return botTool{}, nil, botErr("invalid_argument", "A tool's command is plain words")
		}
	}
	if len(c.Env) > 32 {
		return botTool{}, nil, botErr("invalid_argument", "A tool has at most 32 env values")
	}
	for k, v := range c.Env {
		if !toolEnvName.MatchString(k) || strings.ContainsAny(v, "\x00") || len(v) > 8192 {
			return botTool{}, nil, botErr("invalid_argument", "An env name is letters, digits and _; a value is at most 8192 characters")
		}
	}
	t.Command = argv
	return t, c.Env, nil
}

// toolCommandRefusal: a command's program is a bare name (found on orcad's PATH) or an absolute
// path; never a relative path, which would depend on where it runs. Where it really is (links
// followed) must be outside the bot's home and outside the folders anyone can write to.
func toolCommandRefusal(prog, home string) string {
	_, why := resolveToolProgram(prog, home)
	return why
}

// resolveToolProgram is the program a command's tool runs, links followed, or why it may not run.
func resolveToolProgram(prog, home string) (string, string) {
	if !filepath.IsAbs(prog) && (strings.ContainsAny(prog, `/\`) || prog == "." || prog == "..") {
		return "", "A tool's program is a bare name or an absolute path"
	}
	found := prog
	if !filepath.IsAbs(prog) {
		p, err := exec.LookPath(prog)
		if err != nil {
			return prog, "" // not here (yet): problems says so; it is checked again when it runs
		}
		if found, err = filepath.Abs(p); err != nil {
			return "", "A tool's program could not be found"
		}
	}
	real := found
	if r, err := filepath.EvalSymlinks(found); err == nil {
		real = r
	}
	under := func(dir string) bool {
		if dir == "" {
			return false
		}
		dirs := []string{dir}
		if r, err := filepath.EvalSymlinks(dir); err == nil && r != dir {
			dirs = append(dirs, r) // /tmp is /private/tmp on macOS: either way
		}
		for _, d := range dirs {
			for _, p := range []string{found, real} {
				if rel, err := filepath.Rel(d, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return true
				}
			}
		}
		return false
	}
	if under(home) {
		return "", "A tool's program can't be in the bot's home"
	}
	for _, d := range worldWritableDirs() {
		if under(d) {
			return "", "A tool's program can't be in a folder anyone can write to (" + d + ")"
		}
	}
	return real, ""
}

// worldWritableDirs: temp folders any program on this computer may put files in.
func worldWritableDirs() []string {
	dirs := []string{os.TempDir()}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/tmp", "/private/tmp", "/var/tmp", "/private/var/tmp", "/dev/shm")
	}
	if v := os.Getenv("TMPDIR"); v != "" {
		dirs = append(dirs, v)
	}
	return dirs
}

// toolPending: a command's tool from anywhere but the Orca app waits for the owner there.
func toolPending(t botTool, who string) bool {
	return !t.remote() && who != toolCallerApp
}

func (s *runtimeServer) botsToolsAdd(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, who, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	var t botTool
	var env map[string]string
	if len(p.Config) > 0 && string(p.Config) != "null" {
		t, env, err = botToolFromConfig(p.Config, p.Name)
	} else {
		t, err = parseBotToolSource(p.Source, p.Name)
	}
	if err != nil {
		return nil, err
	}
	if who == toolCallerBot && (t.remote() || len(env) > 0) {
		return nil, botErr("forbidden", "Only your owner adds a tool at a URL or with env; you may propose a command's tool, which they approve in Orca")
	}
	botID := botString(b, "id")
	if !t.remote() {
		_, home, _, _ := s.botHomeOf(ctx, botID)
		if why := toolCommandRefusal(t.Command[0], home); why != "" {
			return nil, botErr("invalid_argument", why)
		}
		if err := s.confirmCommandTool(ctx, who, b, t, env); err != nil {
			return nil, err
		}
	}
	t.BotID, t.Version, t.AddedAt, t.Pending = botID, 1, time.Now().UnixMilli(), toolPending(t, who)
	if t.remote() {
		t.NeedsSignIn = probeNeedsSignIn(ctx, t.URL)
	}
	if err := s.insertBotTool(ctx, t); err != nil {
		return nil, err
	}
	if len(env) > 0 {
		if err := s.editToolSecrets(botID, t.Name, func(cur botToolSecret, _ bool) *botToolSecret { cur.Env = env; return &cur }); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"tool": s.toolView(t, s.botToolSecrets(botID), who)}
	var notes []string
	if t.Pending {
		notes = append(notes, botToolPendingNote)
	}
	if t.remote() {
		notes = append(notes, botToolFetchNote)
	} else {
		notes = append(notes, botToolArgsNote)
	}
	out["note"] = strings.Join(notes, " ")
	return out, nil
}

// insertBotTool saves a new tool of t.BotID.
func (s *runtimeServer) insertBotTool(ctx context.Context, t botTool) error {
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		var n int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_tools WHERE bot_id = ?`, t.BotID).Scan(&n)
		if n >= botToolsMax {
			return botErr("limit_reached", fmt.Sprintf("A bot has at most %d tools of its own", botToolsMax))
		}
		var taken int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_tools WHERE bot_id = ? AND name = ?`, t.BotID, t.Name).Scan(&taken)
		if taken > 0 {
			return botErr("already_exists", fmt.Sprintf("This bot already has a tool named %q; name this one with --name", t.Name))
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO bot_tools(bot_id, name, kind, url, command, needs_sign_in, pending, version, added_at) VALUES(?, ?, ?, ?, ?, ?, ?, 1, ?)`,
			t.BotID, t.Name, t.Kind, nullIfEmpty(t.URL), commandJSON(t.Command), boolInt(t.NeedsSignIn), boolInt(t.Pending), t.AddedAt)
		return err
	})
}

func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// botsToolsUpdate changes a tool's config, or (approve, from the Orca app only) lets a pending
// command's tool run.
func (s *runtimeServer) botsToolsUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, who, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	cur, err := s.botTool(ctx, botID, p.Name)
	if err != nil {
		return nil, err
	}
	if p.Version != 0 && p.Version != cur.Version {
		return nil, botErr("conflict", "This tool changed since you read it; read it again")
	}
	if p.Approve {
		if who != toolCallerApp {
			return nil, botErr("forbidden", "Your owner approves a tool in the Orca app")
		}
		if !cur.remote() {
			if err := s.confirmCommandTool(ctx, who, b, cur, s.botToolSecrets(botID)[cur.Name].Env); err != nil {
				return nil, err
			}
		}
		if err := s.setToolRow(ctx, botID, cur, cur, false); err != nil {
			return nil, err
		}
		t, _ := s.botTool(ctx, botID, cur.Name)
		return map[string]any{"tool": s.toolView(t, s.botToolSecrets(botID), who)}, nil
	}
	next, env, err := botToolFromConfig(p.Config, cur.Name)
	if err != nil {
		return nil, err
	}
	if next.Name != cur.Name {
		return nil, botErr("invalid_argument", "A tool keeps its name; remove it and add it again to rename it")
	}
	if who == toolCallerBot && (cur.remote() || next.remote() || env != nil) {
		return nil, botErr("forbidden", "Only your owner changes a tool at a URL or a tool's env; you may propose a change to a command's tool")
	}
	if next.remote() {
		next.NeedsSignIn = probeNeedsSignIn(ctx, next.URL)
	} else {
		_, home, _, _ := s.botHomeOf(ctx, botID)
		if why := toolCommandRefusal(next.Command[0], home); why != "" {
			return nil, botErr("invalid_argument", why)
		}
		envNow := env
		if envNow == nil {
			envNow = s.botToolSecrets(botID)[cur.Name].Env
		}
		if err := s.confirmCommandTool(ctx, who, b, next, envNow); err != nil {
			return nil, err
		}
	}
	if err := s.setToolRow(ctx, botID, cur, next, toolPending(next, who)); err != nil {
		return nil, err
	}
	if next.URL != cur.URL || next.remote() != cur.remote() {
		// A sign-in belongs to the server it was made for; env to the command it was set for.
		_ = s.editToolSecrets(botID, cur.Name, func(botToolSecret, bool) *botToolSecret { return nil })
	}
	if env != nil {
		_ = s.editToolSecrets(botID, cur.Name, func(c botToolSecret, _ bool) *botToolSecret { c.Env = env; return &c })
	}
	t, _ := s.botTool(ctx, botID, cur.Name)
	out := map[string]any{"tool": s.toolView(t, s.botToolSecrets(botID), who)}
	if t.Pending {
		out["note"] = botToolPendingNote
	}
	return out, nil
}

// setToolRow writes a tool's next config if it is still at cur's version.
func (s *runtimeServer) setToolRow(ctx context.Context, botID string, cur, next botTool, pending bool) error {
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE bot_tools SET kind = ?, url = ?, command = ?, needs_sign_in = ?, pending = ?, version = version + 1 WHERE bot_id = ? AND name = ? AND version = ?`,
			next.Kind, nullIfEmpty(next.URL), commandJSON(next.Command), boolInt(next.NeedsSignIn), boolInt(pending), botID, cur.Name, cur.Version)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return botErr("conflict", "This tool changed since you read it; read it again")
		}
		return nil
	})
}

func (s *runtimeServer) botsToolsRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	if _, err := s.botTool(ctx, botID, p.Name); err != nil {
		return nil, err
	}
	if err := s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM bot_tools WHERE bot_id = ? AND name = ?`, botID, p.Name)
		return err
	}); err != nil {
		return nil, err
	}
	_ = s.editToolSecrets(botID, p.Name, func(botToolSecret, bool) *botToolSecret { return nil })
	s.botToolsState().cancelFlows(botID, p.Name)
	return map[string]any{"removed": p.Name}, nil
}

func (s *runtimeServer) botsToolsDetails(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, who, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	t, err := s.botTool(ctx, botString(b, "id"), p.Name)
	if err != nil {
		return nil, err
	}
	v := s.toolView(t, s.botToolSecrets(botString(b, "id")), who)
	if who != toolCallerBot {
		if t.remote() {
			v["url"] = t.URL
		} else {
			v["command"] = t.Command[0]
			v["args"] = append([]string{}, t.Command[1:]...)
		}
	}
	return map[string]any{"tool": v}, nil
}

// toolProblems: what keeps each tool from working (approval, a sign-in, a command not found).
func (s *runtimeServer) toolProblems(tools []botTool, secrets map[string]botToolSecret) map[string]any {
	problems := map[string]any{}
	for _, t := range tools {
		switch {
		case t.Pending:
			problems[t.Name] = map[string]any{"kind": "pending", "detail": "waiting for your owner to approve it in the Orca app"}
		case t.remote() && t.NeedsSignIn && secrets[t.Name].AccessToken == "":
			problems[t.Name] = map[string]any{"kind": "sign-in"}
		case !t.remote():
			if _, err := exec.LookPath(t.Command[0]); err != nil {
				problems[t.Name] = map[string]any{"kind": "start", "detail": filepath.Base(t.Command[0]) + " was not found on this computer"}
			}
		}
	}
	return problems
}

func (s *runtimeServer) botsToolsProblems(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, true)
	if err != nil {
		return nil, err
	}
	botID := botString(b, "id")
	tools, err := s.botTools(ctx, botID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"problems": s.toolProblems(tools, s.botToolSecrets(botID))}, nil
}

func (s *runtimeServer) botsToolsContext(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	_, home, _, err := s.botHomeOf(ctx, botString(b, "id"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"folder": home, "platform": goosName(), "agent": botString(b, "agent")}, nil
}

// botsToolsSetHostMcpServers (owner only): whether the owner's own MCP servers reach the bot.
func (s *runtimeServer) botsToolsSetHostMcpServers(ctx context.Context, raw json.RawMessage) (any, error) {
	var p botToolParams
	_ = json.Unmarshal(raw, &p)
	b, _, err := s.toolsBotFor(ctx, raw, p, false)
	if err != nil {
		return nil, err
	}
	on := p.On
	if on == nil {
		on = p.Enabled
	}
	if on == nil {
		return nil, botErr("invalid_argument", "Say on or off")
	}
	botID := botString(b, "id")
	if err := s.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, botID)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		next := cloneBot(cur)
		next["hostMcpServers"] = *on
		next["updatedAt"] = nowMillis()
		d.Bots[i] = next
		return nil
	}); err != nil {
		return nil, err
	}
	out := map[string]any{"hostMcpServers": *on}
	if botString(b, "agent") == "codex" {
		out["note"] = codexHostMcpNote
	}
	if botString(b, "agent") == "omp" {
		out["note"] = ompNoMcpNote
	}
	return out, nil
}

// ---------- launch ----------

// piBotToolsCfgFile and piBotToolsExtFile configure Pi 0.99+ session-scoped MCP servers for a bot chat
// via a private 0600 JSON file in relayDir so capability URLs never sit in the process environment.
const (
	piBotToolsCfgFile = "pi-bot-tools.json"
	piBotToolsExtFile = "orca-bot-tools.ts"
	piBotToolsExtSrc  = "import { readFileSync } from 'node:fs'\n" +
		"const KEPT = Symbol.for('orca.PI_BOT_TOOLS')\n" +
		"export default function (pi) {\n" +
		"  if (globalThis[KEPT] === undefined) {\n" +
		"    try {\n" +
		"      globalThis[KEPT] = readFileSync(new URL('./pi-bot-tools.json', import.meta.url), 'utf8')\n" +
		"    } catch {\n" +
		"      globalThis[KEPT] = ''\n" +
		"    }\n" +
		"  }\n" +
		"  const raw = globalThis[KEPT]\n" +
		"  if (!raw || typeof pi.registerMcpServer !== 'function') return\n" +
		"  for (const [name, config] of Object.entries(JSON.parse(raw))) {\n" +
		"    try {\n" +
		"      pi.registerMcpServer(name, config)\n" +
		"    } catch (error) {\n" +
		"      console.error(`Orca could not add the tool ${name}:`, error)\n" +
		"    }\n" +
		"  }\n" +
		"}\n"
)

type botToolLaunchSpec struct {
	Args       []string
	Env        map[string]string
	ACPServers []any
	Hash       string
}

// botToolsLaunch is what a bot chat's agent gets of its tools: extra launch args (a claude config
// file written in the chat's private relay folder) and a hash that changes whenever they do.
// Pending tools are left out. Every entry is a front address: a remote tool's, or a command's pipe.
func (s *runtimeServer) botToolsLaunch(ctx context.Context, botID, agent, relayDir string, write bool) ([]string, string, error) {
	spec, err := s.botToolsLaunchSpec(ctx, botID, agent, relayDir, write)
	return spec.Args, spec.Hash, err
}

func (s *runtimeServer) botToolsLaunchSpec(ctx context.Context, botID, agent, relayDir string, write bool) (botToolLaunchSpec, error) {
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return botToolLaunchSpec{}, err
	}
	_, b := findBot(bots, botID)
	if b == nil {
		return botToolLaunchSpec{}, botErr("not_found", "Bot not found")
	}
	tools, err := s.botTools(ctx, botID)
	if err != nil {
		return botToolLaunchSpec{}, err
	}
	host := botHostMcpServers(b)
	servers := map[string]any{}
	st := s.botToolsState()
	var front string
	for _, t := range tools {
		if t.Pending {
			continue
		}
		if front == "" {
			if front, err = st.ensureFront(s); err != nil {
				return botToolLaunchSpec{}, err
			}
		}
		key := st.keyFor(botID, t.Name)
		if t.remote() {
			servers[t.Name] = map[string]any{"type": "http", "url": front + "/mcp/" + key}
		} else {
			servers[t.Name] = map[string]any{"type": "stdio", "command": s.botToolPipeCommand(), "args": []string{"__bot-tool-pipe", front + "/stdio/" + key}}
		}
	}
	cfg, _ := json.Marshal(map[string]any{"mcpServers": servers})
	// The hash covers every command and env too, so a change restarts the chat's agent.
	sig := agent + "\x00" + strconv.FormatBool(host) + "\x00" + string(cfg)
	secrets := s.botToolSecrets(botID)
	for _, t := range tools {
		if !t.Pending && !t.remote() {
			envJSON, _ := json.Marshal(secrets[t.Name].Env)
			sig += "\x00" + t.Name + "\x00" + strings.Join(t.Command, "\x01") + "\x00" + string(envJSON)
		}
	}
	sum := sha256.Sum256([]byte(sig))
	out := botToolLaunchSpec{Hash: hex.EncodeToString(sum[:8])}
	names := make([]string, 0, len(servers))
	for n := range servers {
		names = append(names, n)
	}
	sort.Strings(names)
	switch agent {
	case "claude":
		if len(servers) > 0 {
			path := filepath.Join(relayDir, "bot-tools.json")
			if write {
				if err := orcad.WritePrivateFileAtomic(path, cfg); err != nil {
					return botToolLaunchSpec{}, err
				}
			}
			out.Args = append(out.Args, "--mcp-config", path)
		}
		if !host {
			out.Args = append(out.Args, "--strict-mcp-config")
		}
	case "codex":
		// codex has no config file of its own to point at; its -c values hold only front addresses
		// and orca's own path, never a sign-in or env value.
		for _, n := range names {
			sv := servers[n].(map[string]any)
			if u, ok := sv["url"].(string); ok {
				out.Args = append(out.Args, "-c", "mcp_servers."+n+".url="+tomlString(u))
				continue
			}
			out.Args = append(out.Args, "-c", "mcp_servers."+n+".command="+tomlString(sv["command"].(string)))
			var quoted []string
			for _, a := range sv["args"].([]string) {
				quoted = append(quoted, tomlString(a))
			}
			out.Args = append(out.Args, "-c", "mcp_servers."+n+".args=["+strings.Join(quoted, ",")+"]")
		}
	case "antigravity":
		// ACP sessions receive mcpServers over stdin (session/new, session/load, session/resume).
		// Scope names per bot so concurrent sessions on a shared `agy acp` process never collide.
		for _, n := range names {
			sv := servers[n].(map[string]any)
			nameHash := sha256.Sum256([]byte("bot:" + botID + "\x00" + n))
			scoped := n
			if len(scoped) > 55 {
				scoped = scoped[:55]
			}
			scoped += "_" + hex.EncodeToString(nameHash[:4])
			if u, ok := sv["url"].(string); ok {
				out.ACPServers = append(out.ACPServers, map[string]any{
					"type":    "http",
					"name":    scoped,
					"url":     u,
					"headers": []any{},
				})
				continue
			}
			cmd := sv["command"].(string)
			if !filepath.IsAbs(cmd) {
				if resolved, lErr := exec.LookPath(cmd); lErr == nil {
					cmd = resolved
				}
			}
			out.ACPServers = append(out.ACPServers, map[string]any{
				"name":    scoped,
				"command": cmd,
				"args":    sv["args"].([]string),
				"env":     []any{},
			})
		}
	case "pi":
		// Pi 0.99+ registers session-scoped MCP servers through an extension loaded via -e, reading
		// from a 0600 JSON file inside relayDir so capability URLs never enter process.env.
		if len(servers) > 0 {
			extPath := filepath.Join(relayDir, piBotToolsExtFile)
			cfgPath := filepath.Join(relayDir, piBotToolsCfgFile)
			piCfg := make(map[string]any, len(servers))
			for _, n := range names {
				sv := servers[n].(map[string]any)
				if u, ok := sv["url"].(string); ok {
					piCfg[n] = map[string]any{"url": u}
				} else {
					piCfg[n] = map[string]any{"command": sv["command"], "args": sv["args"]}
				}
			}
			piBytes, _ := json.Marshal(piCfg)
			if write {
				if err := orcad.WritePrivateFileAtomic(cfgPath, piBytes); err != nil {
					return botToolLaunchSpec{}, err
				}
				if err := orcad.WritePrivateFileAtomic(extPath, []byte(piBotToolsExtSrc)); err != nil {
					return botToolLaunchSpec{}, err
				}
			}
			out.Args = append(out.Args, "-e", extPath)
		}
	}
	return out, nil
}

// botToolPipeCommand is the orca the agent runs to reach a command's tool.
func (s *runtimeServer) botToolPipeCommand() string {
	if s.cliLauncher != "" {
		return s.cliLauncher
	}
	return "orca"
}

// tomlString is a TOML basic string (JSON's escapes are TOML's).
func tomlString(v string) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// readBoundedFile reads a regular file (no link, no FIFO), refusing one over max bytes.
func readBoundedFile(path string, max int64) ([]byte, error) {
	f, err := openRegularNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("file too large")
	}
	return data, nil
}

// confirmCommandTool: a command's tool that would run at once (added, changed or approved in the
// Orca app) is confirmed by the owner there; from the desktop, in orcad's own dialog with the
// command as typed and its env names. From anywhere else it stays pending, so nothing is asked.
func (s *runtimeServer) confirmCommandTool(ctx context.Context, who string, b botRecord, t botTool, env map[string]string) error {
	if who != toolCallerApp || t.remote() {
		return nil
	}
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	sort.Strings(names)
	detail := "Let " + botString(b, "name") + " run this tool (" + t.Name + "):\n\n" + shellJoin(t.Command)
	if len(names) > 0 {
		detail += "\n\nwith env: " + strings.Join(names, ", ")
	}
	return s.confirmOwnerAction(ctx, rpcPrincipalOf(ctx), "GOrca: run a tool", "run tool "+t.Name+": "+filepath.Base(t.Command[0]), detail)
}
