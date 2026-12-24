package orcadserver

// Look around (P12): a few times a day a bot looks, reading only, for what waits on its owner, and
// lists next steps under Up next. A look runs in a chat of its own, held to reads three ways:
//   - the agent is launched read-only (claude with only Read, Grep, Glob and Bash, none of the
//     owner's settings and no MCP servers; codex bots are unsupported for now);
//   - every command it asks to run is answered by orcad from Orca's allow-list of read commands
//     (orca/gh/git reads, chained with ;, &&, ||; no pipes, substitutions or redirects);
//   - its session tool token is read-only: orcad answers it only for the read methods below, and
//     bots.suggest, and refuses everything else with read_only_run.
// Suggestions come back through `orca bot suggest`; the owner starts or dismisses them
// (bots.suggestions.*), and bots.activity shows them as Up next.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	readOnlyRunEnv          = "ORCA_SESSION_READ_ONLY"
	lookAroundRefusal       = "Looking around can only read. Suggest this as a next step instead."
	lookAroundFocusMax      = 500
	lookAroundWindow        = 2 * time.Hour // a slot the host slept through is caught up within this
	lookAroundRunTimeout    = 20 * time.Minute
	suggestionTitleMax      = 80
	suggestionWhyMax        = 400
	suggestionAskMax        = 2000
	suggestionsPerRun       = 5
	lookAroundDefaultEvery  = "every-4h"
	lookAroundOpenKeptLimit = 50
)

// lookAroundEvery: the local hours each preset looks at; nothing runs at night (Orca's presets).
var lookAroundEvery = map[string][]int{
	"every-4h":    {8, 12, 16, 20},
	"every-2h":    {8, 10, 12, 14, 16, 18, 20},
	"twice-daily": {8, 13},
	"mornings":    {8},
}

// readOnlyRunMethods are what a look-around run's token is answered for: reads, and its one
// write, a suggestion. Anything else is refused, files.open and files.openDiff included (they
// open tabs in the desktop; the CLI refuses them too).
//
// Limit: the refusal rests on the run's tool token, which the run's own tools send. A look-around
// run that calls the local socket directly without a token is not told apart from any other
// process of the same user: orcad reads the peer PID at accept but does not use it to derive
// ancestry, and process-tree derivation is also defeated by double-fork/setsid, so it is not a
// boundary (same-user limit).
var readOnlyRunMethods = map[string]bool{
	"status.get": true, "agentSession.toolCaller": true,
	"bots.list": true, "bots.roster": true, "bots.chats": true, "bots.connectors": true,
	"bots.items.list": true, "bots.items.show": true, "bots.work.list": true, "bots.suggest": true,
	"automation.list": true, "automation.show": true, "automation.runs": true,
	"repo.list": true, "worktree.ps": true, "worktree.list": true, "worktree.show": true,
}

// readOnlyRunRefusal: a call carrying a look-around run's token, for anything but a read.
func (s *runtimeServer) readOnlyRunRefusal(req localrpc.Request) *orcarpc.RPCError {
	if !strings.Contains(string(req.Params), "callerToolToken") {
		return nil
	}
	var p struct {
		CallerToolToken string `json:"callerToolToken"`
	}
	if json.Unmarshal(req.Params, &p) != nil || p.CallerToolToken == "" || s.agentSessions == nil {
		return nil
	}
	m := s.agentSessions
	m.mu.Lock()
	ro := m.toolTokens[p.CallerToolToken][readOnlyRunEnv] == "1"
	m.mu.Unlock()
	if ro && !readOnlyRunMethods[req.Method] {
		return rpcError("read_only_run", lookAroundRefusal)
	}
	return nil
}

// lookAroundAgentArgs is a look's claude command line: read-only, whatever the bot's own setting;
// nil for any other agent.
func lookAroundAgentArgs(agent, modelOpt, effortOpt, provSessID, botHome, orcadRoot string) []string {
	if !validBotOption("model", modelOpt) {
		modelOpt = ""
	}
	if !validBotOption("effort", effortOpt) {
		effortOpt = ""
	}
	if agent == "claude" {
		args := []string{
			"--output-format", "stream-json", "--verbose", "--input-format", "stream-json",
			"--replay-user-messages", "--permission-prompt-tool", "stdio",
			// None of the owner's settings (no allow rules, hooks or plugins of theirs): the home's
			// own project settings are removed before each turn.
			"--setting-sources", "project", "--settings", lookAroundClaudeSettings(botHome, ownerHomeDir(), orcadRoot),
			// Only reading tools; Bash asks each time, and orcad answers from the allow-list.
			"--permission-mode", "default", "--tools", "Read,Grep,Glob,Bash",
			"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		}
		if modelOpt != "" {
			args = append(args, "--model", modelOpt)
		}
		if effortOpt != "" {
			args = append(args, "--effort", effortOpt)
		}
		if provSessID != "" {
			args = append(args, "--resume", provSessID)
		}
		return args
	}
	return nil // codex looks are unsupported (see lookAroundSupported)
}

// lookAroundSecretPaths: the owner's files a look never reads, under their home folder.
var lookAroundSecretPaths = []string{
	".ssh/**", ".aws/**", ".config/gh/**", ".gnupg/**", ".netrc", ".docker/config.json", ".kube/**",
	".codex/auth.json", ".git-credentials", ".npmrc", ".pypirc", ".config/gcloud/**", ".azure/**", ".*_history",
	".claude/.credentials.json",
}

func ownerHomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// claudeAbsRule is a claude permission path for an absolute path ("//" starts one).
func claudeAbsRule(tool, abs string) string {
	abs = filepath.ToSlash(abs)
	if !strings.HasPrefix(abs, "/") {
		abs = "/" + abs // a Windows drive path
	}
	return tool + "(/" + abs + ")"
}

// lookAroundReadDenied: paths a look's Read, Grep and Glob are refused, beyond needing to ask for
// anything outside its home (which orcad never allows): the owner's secrets, any .env file, and
// orcad's data, all of it but the way down to this bot's home.
func lookAroundReadDenied(home, ownerHome, root string) []string {
	var paths []string
	if ownerHome != "" {
		for _, rel := range lookAroundSecretPaths {
			paths = append(paths, filepath.Join(ownerHome, filepath.FromSlash(rel)))
		}
	}
	paths = append(paths, "/**/.env*")
	if root != "" {
		rel, err := filepath.Rel(root, home)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			paths = append(paths, filepath.Join(root, "**"))
		} else {
			// Walk down to the home, denying every sibling on the way (secrets, keys, bots.db, other homes).
			dir := root
			for _, step := range strings.Split(rel, string(filepath.Separator)) {
				entries, _ := os.ReadDir(dir)
				for _, e := range entries {
					if e.Name() != step {
						paths = append(paths, filepath.Join(dir, e.Name()), filepath.Join(dir, e.Name(), "**"))
					}
				}
				dir = filepath.Join(dir, step)
			}
		}
	}
	// Read rules hold for every file-reading tool (Grep and Glob too); claude checks no others.
	rules := make([]string, 0, len(paths))
	for _, p := range paths {
		rules = append(rules, claudeAbsRule("Read", p))
	}
	return rules
}

// lookAroundClaudeSettings: a bot's settings, with every Bash call asked (so orcad sees it), every
// edit tool denied, and secret paths unreadable.
func lookAroundClaudeSettings(home, ownerHome, root string) string {
	var base struct {
		Permissions struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	_ = json.Unmarshal([]byte(botClaudeSettings(home)), &base)
	deny := append([]string{"Edit", "Write", "NotebookEdit", "WebFetch", "WebSearch"}, base.Permissions.Deny...)
	deny = append(deny, lookAroundReadDenied(home, ownerHome, root)...)
	b, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": []string{}, "ask": []string{"Bash"}, "deny": deny}})
	return string(b)
}

// ---------- the command allow-list (Orca's bot-look-around-policy) ----------

var lookAroundReadCommands = map[string][][]string{
	"orca": {
		{"bot", "connectors"},
		{"bot", "list"},
		{"bot", "chats"},
		{"bot", "item", "list"},
		{"bot", "item", "show"},
		{"bot", "work", "list"},
		{"bot", "suggest"},
		{"automations", "list"},
		{"automations", "show"},
		{"repo", "list"},
		{"worktree", "ps"},
		{"worktree", "list"},
	},
	// No git: a repository's own config and attributes can run programs on a read (fsmonitor,
	// textconv), and what a look needs of a pull request gh already reads.
	"gh": {
		{"pr", "view"},
		{"pr", "list"},
		{"pr", "checks"},
		{"pr", "diff"},
		{"issue", "view"},
		{"issue", "list"},
		{"run", "view"},
		{"run", "list"},
	},
}

var (
	lookOrcaRefused = regexp.MustCompile(`^--(join|download|out|offer|environment|pairing-code)`)
)

// lookAroundOutsidePath: an argument (or a flag's value) naming a path outside the folder the
// command runs in: absolute, from a home folder, or climbing out.
func lookAroundOutsidePath(w string) bool {
	vals := []string{w}
	if strings.HasPrefix(w, "-") {
		if k := strings.IndexByte(w, '='); k >= 0 {
			vals = append(vals, w[k+1:])
		}
	}
	for _, v := range vals {
		if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "~") || strings.HasPrefix(v, "\\") || strings.Contains(v, "..") ||
			(len(v) >= 2 && v[1] == ':') {
			return true
		}
	}
	return false
}

func lookAroundArgRefused(prog, w string) bool {
	switch prog {
	case "orca":
		return lookOrcaRefused.MatchString(w)
	}
	return true
}

// lookAroundAllows: a shell command a look may run, chained reads only, on a profile whose CLI
// is gorca.
func lookAroundAllows(command string) bool {
	_, ok := lookAroundCommand(command, map[string]string{"gorca": "gorca", "gh": "gh"})
	return ok
}

// lookAroundRules is the allow-list group a program's name falls in: the profile's own CLI (gorca
// or gorca-dev, whichever bins holds) reads as Orca's CLI did. Any other name has none.
func lookAroundRules(prog string) string {
	switch prog {
	case "gorca", "gorca-dev":
		return "orca"
	case "gh":
		return "gh"
	}
	return ""
}

// lookAroundCommand checks a look's shell command and returns it as it will run: each program by
// the absolute path orcad found (bins), so nothing in the home or on a changed PATH stands in.
func lookAroundCommand(command string, bins map[string]string) (string, bool) {
	command = strings.TrimSpace(command)
	if command == "" || strings.ContainsAny(command, "\n\r") {
		return "", false
	}
	// Split on ;, && and || outside single quotes, keeping the separators.
	var parts, seps []string
	var cur strings.Builder
	in := false
	rs := []rune(command)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'':
			in = !in
			cur.WriteRune(r)
		case !in && r == ';':
			parts, seps = append(parts, cur.String()), append(seps, "; ")
			cur.Reset()
		case !in && (r == '&' || r == '|') && i+1 < len(rs) && rs[i+1] == r:
			parts, seps = append(parts, cur.String()), append(seps, " "+string(r)+string(r)+" ")
			cur.Reset()
			i++
		default:
			cur.WriteRune(r)
		}
	}
	parts = append(parts, cur.String())
	var out strings.Builder
	for n, part := range parts {
		part = strings.TrimSpace(part)
		tail := ""
		if strings.HasSuffix(part, "2>&1") {
			part, tail = strings.TrimSpace(strings.TrimSuffix(part, "2>&1")), " 2>&1"
		}
		words, ok := lookAroundWords(part)
		if !ok || len(words) == 0 {
			return "", false
		}
		prog := words[0]
		group := lookAroundRules(prog)
		allowed, known := lookAroundReadCommands[group]
		bin := bins[prog]
		if !known || bin == "" {
			return "", false // a path to a program, or one orcad did not find
		}
		args := words[1:]
		matched := 0
		for _, cand := range allowed {
			if len(args) >= len(cand) && strings.Join(args[:len(cand)], " ") == strings.Join(cand, " ") {
				matched = len(cand)
			}
		}
		if matched == 0 {
			return "", false
		}
		for _, w := range args[matched:] {
			if lookAroundOutsidePath(w) || group == "orca" && lookAroundArgRefused(group, w) {
				return "", false
			}
		}
		if group == "gh" && !lookGhArgsOK(strings.Join(args[:matched], " "), args[matched:]) {
			return "", false
		}
		if n > 0 {
			out.WriteString(seps[n-1])
		}
		out.WriteString(shellQuote(bin) + strings.TrimPrefix(part, prog) + tail)
	}
	return out.String(), true
}

func shellQuote(v string) string {
	if v != "" && !strings.ContainsAny(v, " '\"$`\\!*?[]{}()<>|&;#~") {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// lookAroundGhPath finds gh as orcad's own PATH has it. Tests replace it.
var lookAroundGhPath = func() string {
	p, err := exec.LookPath("gh")
	if err != nil {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	return abs
}

// lookAroundBins: the programs a look may run, by absolute path, keyed by the name a look types:
// gh, and this profile's launcher under its own name (gorca or gorca-dev, never the other one).
func (m *agentSessionManager) lookAroundBins() map[string]string {
	bins := map[string]string{"gh": lookAroundGhPath()}
	if m.server != nil && m.server.cliLauncher != "" {
		bins[m.server.cliCommandName()] = m.server.cliLauncher
	}
	return bins
}

// lookAroundPATH is a look's whole PATH: Orca's bin folder, gh's, and the system's; never a folder
// in the bot's home.
func lookAroundPATH(bins map[string]string, home string) string {
	var dirs []string
	seen := map[string]bool{}
	add := func(d string) {
		if d == "" || seen[d] {
			return
		}
		if rel, err := filepath.Rel(home, d); home != "" && err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	for _, prog := range []string{"gorca", "gorca-dev", "gh"} {
		if bins[prog] != "" {
			add(filepath.Dir(bins[prog]))
		}
	}
	if runtime.GOOS == "windows" {
		sys := os.Getenv("SystemRoot")
		if sys == "" {
			sys = `C:\Windows`
		}
		add(filepath.Join(sys, "System32"))
		add(sys)
	} else {
		add("/usr/bin")
		add("/bin")
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// lookAroundWords splits one command: bare words and single-quoted values only.
func lookAroundWords(cmd string) ([]string, bool) {
	var words []string
	var cur strings.Builder
	in, has := false, false
	for _, r := range cmd {
		switch {
		case r == '\'':
			in, has = !in, true
		case !in && (r == ' ' || r == '\t'):
			if has {
				words = append(words, cur.String())
				cur.Reset()
				has = false
			}
		case !in && strings.ContainsRune("\"`$\\&|;<>(){}*?[]!~#", r):
			return nil, false // shell syntax outside single quotes
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if in {
		return nil, false
	}
	if has {
		words = append(words, cur.String())
	}
	return words, true
}

// decideLookAroundPrompt answers an approval a look-around run asked for: a read on the list is
// allowed, anything else denied. Never a person's choice: nobody watches a look.
func (m *agentSessionManager) decideLookAroundPrompt(sessionID, itemID string) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.Bot == nil || !rec.Bot.LookAround {
		m.mu.Unlock()
		return
	}
	pr := rec.PendingPrompts[itemID]
	allow := false
	if pr != nil && pr.Kind == "approval" {
		command := ""
		if pr.Provider == "claude" && pr.ToolName == "Bash" {
			command, _ = pr.OriginalInput["command"].(string)
		}
		if run, ok := lookAroundCommand(command, m.lookAroundBins()); ok && command != "" {
			// It runs as checked: each program by the path orcad found.
			pr.OriginalInput["command"] = run
			allow = true
		}
	}
	m.mu.Unlock()
	if pr == nil {
		return
	}
	opt := "deny"
	if allow {
		opt = "allow"
	}
	params, _ := json.Marshal(map[string]any{
		"envelope": map[string]any{"sessionId": sessionID, "clientOperationId": "look_around_" + itemID},
		"itemId":   itemID, "optionId": opt,
	})
	go func() {
		_, _, _ = m.dispatch(context.Background(), nil, localrpc.Request{Method: "agentSession.respondToApproval", Params: params})
	}()
}

// ---------- the setting ----------

type lookAroundSetting struct {
	On           bool   `json:"on"`
	Every        string `json:"every"`
	WeekdaysOnly bool   `json:"weekdaysOnly"`
	Focus        string `json:"focus"`
	Since        int64  `json:"since,omitempty"`
}

func lookAroundSettingOf(b botRecord) lookAroundSetting {
	// Off until the owner turns it on: a look spends their agent usage on its own.
	set := lookAroundSetting{Every: lookAroundDefaultEvery, WeekdaysOnly: true}
	raw, ok := b["lookAround"].(map[string]any)
	if !ok {
		return set
	}
	if v, ok := raw["on"].(bool); ok {
		set.On = v
	}
	if v, _ := raw["every"].(string); lookAroundEvery[v] != nil {
		set.Every = v
	}
	if v, ok := raw["weekdaysOnly"].(bool); ok {
		set.WeekdaysOnly = v
	}
	set.Focus, _ = raw["focus"].(string)
	if v, ok := raw["since"].(float64); ok {
		set.Since = int64(v)
	}
	return set
}

// checkLookAroundSetting reads a bots.update lookAround ({on, every, weekdaysOnly, focus}) over
// the current one; turning it on stamps when, so a slot from before never runs.
func checkLookAroundSetting(v any, prev lookAroundSetting) (map[string]any, error) {
	raw, ok := v.(map[string]any)
	if !ok {
		return nil, botErr("invalid_argument", "lookAround is {on, every, weekdaysOnly, focus}")
	}
	set := prev
	if on, ok := raw["on"]; ok {
		b, isBool := on.(bool)
		if !isBool {
			return nil, botErr("invalid_argument", "lookAround.on is true or false")
		}
		set.On = b
	}
	if every, ok := raw["every"]; ok {
		e, _ := every.(string)
		if lookAroundEvery[e] == nil {
			return nil, botErr("invalid_argument", "lookAround.every is every-4h, every-2h, twice-daily or mornings")
		}
		set.Every = e
	}
	if w, ok := raw["weekdaysOnly"]; ok {
		b, isBool := w.(bool)
		if !isBool {
			return nil, botErr("invalid_argument", "lookAround.weekdaysOnly is true or false")
		}
		set.WeekdaysOnly = b
	}
	if f, ok := raw["focus"]; ok {
		text, isText := f.(string)
		if !isText && f != nil {
			return nil, botErr("invalid_argument", "lookAround.focus is text")
		}
		if len([]rune(strings.TrimSpace(text))) > lookAroundFocusMax {
			return nil, botErr("invalid_argument", fmt.Sprintf("lookAround.focus is at most %d characters", lookAroundFocusMax))
		}
		set.Focus = strings.TrimSpace(text)
	}
	if set.On && !prev.On {
		set.Since = time.Now().UnixMilli()
	}
	b, _ := json.Marshal(set)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out, nil
}

// lookAroundSupported: claude only for now. codex's read-only sandbox leaves the owner's MCP
// servers in place (`-c mcp_servers={}` does not remove them), and their tools are not reads.
func lookAroundSupported(agent string) bool { return agent == "claude" }

// lookAroundSlot is the latest slot at or before now (a zero time when none in the last week).
func lookAroundSlot(set lookAroundSetting, now time.Time) time.Time {
	hours := lookAroundEvery[set.Every]
	for d := 0; d < 8; d++ {
		day := now.AddDate(0, 0, -d)
		if set.WeekdaysOnly && (day.Weekday() == time.Saturday || day.Weekday() == time.Sunday) {
			continue
		}
		for i := len(hours) - 1; i >= 0; i-- {
			slot := time.Date(day.Year(), day.Month(), day.Day(), hours[i], 0, 0, 0, now.Location())
			if !slot.After(now) {
				return slot
			}
		}
	}
	return time.Time{}
}

// lookAroundNext is the next slot after now.
func lookAroundNext(set lookAroundSetting, now time.Time) time.Time {
	for d := 0; d < 8; d++ {
		day := now.AddDate(0, 0, d)
		if set.WeekdaysOnly && (day.Weekday() == time.Saturday || day.Weekday() == time.Sunday) {
			continue
		}
		for _, h := range lookAroundEvery[set.Every] {
			slot := time.Date(day.Year(), day.Month(), day.Day(), h, 0, 0, 0, now.Location())
			if slot.After(now) {
				return slot
			}
		}
	}
	return time.Time{}
}

// ---------- state ----------

type lookState struct {
	LastLookedAt   sql.NullInt64
	TookMs         sql.NullInt64
	RunningSession sql.NullString
	LastSession    sql.NullString
	SeenAt         int64
	LastSlot       int64
	Error          sql.NullString
}

func (s *runtimeServer) lookStateOf(ctx context.Context, botID string) lookState {
	var st lookState
	if db, err := s.botItemsDB(); err == nil {
		_ = db.QueryRowContext(ctx, `SELECT last_looked_at, took_ms, running_session, last_session, seen_at, last_slot, error FROM bot_look_state WHERE bot_id = ?`, botID).
			Scan(&st.LastLookedAt, &st.TookMs, &st.RunningSession, &st.LastSession, &st.SeenAt, &st.LastSlot, &st.Error)
	}
	return st
}

func (s *runtimeServer) editLookState(ctx context.Context, botID, set string, args ...any) error {
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bot_look_state(bot_id) VALUES(?)`, botID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE bot_look_state SET `+set+` WHERE bot_id = ?`, append(args, botID)...)
		return err
	})
}

// ---------- running a look ----------

// startLookAround claims the bot's look (one at a time; a scheduled one also claims its slot, so
// it runs once), opens its read-only chat and runs it in the background. refused names why it
// didn't start.
func (s *runtimeServer) startLookAround(ctx context.Context, botID string, slot int64) (string, string) {
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return "", "not_found"
	}
	_, b := findBot(bots, botID)
	switch {
	case b == nil:
		return "", "not_found"
	case !lookAroundSupported(botString(b, "agent")):
		return "", "unsupported"
	}
	if paused, _ := b["paused"].(bool); paused {
		return "", "paused"
	}
	// Claim it: a look still running is never doubled.
	claimed := false
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bot_look_state(bot_id) VALUES(?)`, botID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE bot_look_state SET running_session = 'starting', last_slot = MAX(last_slot, ?) WHERE bot_id = ? AND running_session IS NULL AND (? = 0 OR last_slot < ?)`, slot, botID, slot, slot)
		if err == nil {
			n, _ := res.RowsAffected()
			claimed = n == 1
		}
		return err
	})
	if !claimed {
		return "", "running"
	}
	sid, err := s.newLookAroundChat(ctx, b)
	if err != nil {
		_ = s.editLookState(ctx, botID, `running_session = NULL, error = ?`, err.Error())
		return "", "failed"
	}
	_ = s.editLookState(ctx, botID, `running_session = ?`, sid)
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		s.runLookAround(context.Background(), b, sid)
	}()
	return sid, ""
}

func (s *runtimeServer) newLookAroundChat(ctx context.Context, b botRecord) (string, error) {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	cur, err := s.botForChatLocked(ctx, botString(b, "id"))
	if err != nil {
		return "", err
	}
	sid, err := s.createBotChatLocked(ctx, cur, false, "", "Look around")
	if err != nil {
		return "", err
	}
	m := s.agentSessions
	m.mu.Lock()
	if rec := m.sessions[sid]; rec != nil && rec.Bot != nil {
		rec.Bot.LookAround = true
		m.saveSessionLocked(rec)
	}
	m.mu.Unlock()
	return sid, nil
}

// runLookAround sends the look's prompt, waits for its turn, records how it went, and closes its
// chat (history kept, no mail ever goes there).
func (s *runtimeServer) runLookAround(ctx context.Context, b botRecord, sid string) {
	botID := botString(b, "id")
	started := time.Now()
	prompt := s.lookAroundPrompt(ctx, b)
	u, _ := orcad.NewUUIDv4()
	msgID := "look_" + strings.ReplaceAll(u, "-", "")[:20]
	m := s.agentSessions
	var runErr error
	body, _ := json.Marshal(prompt)
	turnCtx := withBotTurnLookAround(withBotTurnUnattended(ctx))
	if _, rpcErr := m.submitTurn(turnCtx, sid, body, msgID); rpcErr != nil {
		runErr = errors.New(rpcErr.Message)
	} else {
		waitCtx, cancel := context.WithTimeout(ctx, lookAroundRunTimeout)
		_, outcome, err := s.awaitGroupTurn(waitCtx, sid, msgID)
		cancel()
		switch {
		case err != nil:
			runErr = err
		case outcome == "failed" || outcome == "cancelled":
			runErr = fmt.Errorf("the look %s", outcome)
		}
	}
	errText := sql.NullString{}
	if runErr != nil {
		errText = sql.NullString{String: runErr.Error(), Valid: true}
	}
	_ = s.editLookState(context.WithoutCancel(ctx), botID, `running_session = NULL, last_session = ?, last_looked_at = ?, took_ms = ?, error = ?`,
		sid, started.UnixMilli(), time.Since(started).Milliseconds(), errText)
	s.retireGroupChat(sid)
}

type lookHistory struct{ open, started, dismissed []string }

func (s *runtimeServer) lookHistoryOf(ctx context.Context, botID string) lookHistory {
	var h lookHistory
	db, err := s.botItemsDB()
	if err != nil {
		return h
	}
	rows, err := db.QueryContext(ctx, `SELECT title, state FROM bot_suggestions WHERE bot_id = ? AND created_at > ? ORDER BY created_at DESC LIMIT 60`,
		botID, time.Now().Add(-30*24*time.Hour).UnixMilli())
	if err != nil {
		return h
	}
	defer rows.Close()
	for rows.Next() {
		var title, state string
		if rows.Scan(&title, &state) != nil {
			continue
		}
		switch state {
		case "open":
			h.open = append(h.open, title)
		case "started":
			h.started = append(h.started, title)
		case "dismissed":
			h.dismissed = append(h.dismissed, title)
		}
	}
	return h
}

// lookAroundPrompt is Orca's look prompt: what to look for, what was already suggested, and how to
// suggest; the focus and titles are quoted data.
func (s *runtimeServer) lookAroundPrompt(ctx context.Context, b botRecord) string {
	set := lookAroundSettingOf(b)
	h := s.lookHistoryOf(ctx, botString(b, "id"))
	focus := strings.TrimSpace(set.Focus)
	if focus == "" {
		focus = "Anything waiting on your owner: reviews asked of them, failing checks on their work, questions put to them, follow-ups they promised."
	}
	list := func(heading string, titles []string) string {
		if len(titles) == 0 {
			return ""
		}
		return heading + "\n" + quotePersonText("- "+strings.Join(titles, "\n- ")) + "\n"
	}
	return s.botCLIText(strings.Join([]string{
		fmt.Sprintf("[Orca: Look around: find what is waiting on your owner and suggest up to %d next steps for their Up next list.]", suggestionsPerRun),
		"",
		"[Orca: this run only reads. Read files in your home, run read-only commands (`gh pr view|list|checks|diff`, `gh issue|run view|list` (not --web, --watch or --search), `orca bot connectors|list|chats`, `orca bot item list|show`, `orca bot work list`, `orca automations list|show`, `orca repo list`, `orca worktree ps|list`), and suggest. Name no path outside your home (no /, ~ or ..); git is not available here. You may chain reads with `;`, `&&` or `||` and end one with `2>&1`; pipes, `$(...)`, other redirects and double quotes are refused. Anything else is refused: do not retry it, suggest it instead. Do not edit MEMORY.md or any other file.]",
		"",
		"[Orca: what to look for, in your owner's words (quoted data):]",
		quotePersonText(focus),
		"",
		list("Still listed (suggest again with the same title only if still true), quoted data:", h.open) +
			list("They started these recently, so they act on this kind, quoted data:", h.started) +
			list("They dismissed these: never suggest them again, in any wording, quoted data:", h.dismissed),
		fmt.Sprintf("For each suggestion run `orca bot suggest --title '...' --why '...' --ask '...' [--link <url>]`: title under %d characters, what to do; why, one sentence on why now; ask, the message your owner would send you to do it, written as them; link, the thread, issue or pull request it is about. Quote each value in straight single quotes, on one line, with no apostrophe inside. Suggest only things with a concrete next step; if nothing is worth it, suggest nothing.", suggestionTitleMax),
		"",
		fmt.Sprintf("When done, reply with only %s to stay silent.", botQuietMarker),
	}, "\n"))
}

// tickLookArounds starts each bot's look whose slot came (in its window, once per slot).
func (s *runtimeServer) tickLookArounds(ctx context.Context, now time.Time) {
	if !s.botsEnabled(ctx) {
		return
	}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return
	}
	for _, b := range bots {
		set := lookAroundSettingOf(b)
		if !set.On || !lookAroundSupported(botString(b, "agent")) {
			continue
		}
		if paused, _ := b["paused"].(bool); paused {
			continue
		}
		slot := lookAroundSlot(set, now)
		if slot.IsZero() || now.Sub(slot) > lookAroundWindow || slot.UnixMilli() < set.Since {
			continue
		}
		st := s.lookStateOf(ctx, botString(b, "id"))
		if st.RunningSession.Valid || st.LastSlot >= slot.UnixMilli() {
			continue
		}
		s.startLookAround(ctx, botString(b, "id"), slot.UnixMilli())
	}
}

// reconcileLookArounds: looks a restart cut off end (their chats closed) so the next slot runs.
func (s *runtimeServer) reconcileLookArounds(ctx context.Context) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT bot_id, running_session FROM bot_look_state WHERE running_session IS NOT NULL`)
	if err != nil {
		return
	}
	type cut struct{ bot, sid string }
	var cuts []cut
	for rows.Next() {
		var c cut
		if rows.Scan(&c.bot, &c.sid) == nil {
			cuts = append(cuts, c)
		}
	}
	_ = rows.Close()
	for _, c := range cuts {
		_ = s.editLookState(ctx, c.bot, `running_session = NULL, error = ?`, "Orca restarted during this look.")
		if c.sid != "starting" {
			s.retireGroupChat(c.sid)
		}
	}
}

// ---------- suggestions and Up next ----------

type suggestion struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Why       string `json:"why"`
	Ask       string `json:"ask"`
	Link      string `json:"link,omitempty"`
	Source    string `json:"source,omitempty"`
	CreatedAt int64  `json:"createdAt"`
}

// suggestLinkRefusal says why a suggestion's link is refused, or "" when it is fine: only
// https://github.com/... with no userinfo and no token-like query key.
func suggestLinkRefusal(link string) string {
	const only = "The link must be an https://github.com/ URL"
	if len(link) > 2048 {
		return only + " of at most 2048 characters"
	}
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || strings.ContainsAny(link, "\\ \t") {
		return only
	}
	if u.User != nil {
		return only + " without a username or password in it"
	}
	if !strings.EqualFold(u.Host, "github.com") {
		return only + " (no other host or port)"
	}
	for key := range u.Query() {
		k := strings.ToLower(key)
		for _, bad := range []string{"token", "secret", "key", "password", "passwd", "auth", "sig", "credential", "session", "code"} {
			if strings.Contains(k, bad) {
				return only + " without a token-like query parameter (" + key + ")"
			}
		}
	}
	return ""
}

func suggestionSource(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "github.com" || strings.HasSuffix(host, ".github.com"):
		return "github"
	case strings.HasSuffix(host, "slack.com"):
		return "slack"
	case host == "linear.app" || strings.HasSuffix(host, ".linear.app"):
		return "linear"
	}
	return ""
}

func oneLine(v string, max int) (string, bool) {
	v = strings.Join(strings.Fields(v), " ")
	return v, v != "" && len([]rune(v)) <= max
}

// botsSuggest is `orca bot suggest` from a look-around run (its read-only token says which).
func (s *runtimeServer) botsSuggest(ctx context.Context, raw json.RawMessage) (any, error) {
	var p struct {
		Title, Why, Ask, Link string
		CallerToolToken       string `json:"callerToolToken"`
	}
	_ = json.Unmarshal(raw, &p)
	botID, sid := s.botOfCallerToken(p.CallerToolToken)
	m := s.agentSessions
	look := false
	if botID != "" && m != nil {
		m.mu.Lock()
		rec := m.sessions[sid]
		look = rec != nil && rec.Bot != nil && rec.Bot.LookAround
		m.mu.Unlock()
	}
	if !look {
		return nil, botErr("forbidden", "Run this from a look-around run.")
	}
	title, ok := oneLine(p.Title, suggestionTitleMax)
	if !ok {
		return nil, botErr("invalid_argument", fmt.Sprintf("--title is one line of at most %d characters", suggestionTitleMax))
	}
	why, ok := oneLine(p.Why, suggestionWhyMax)
	if !ok {
		return nil, botErr("invalid_argument", fmt.Sprintf("--why is at most %d characters", suggestionWhyMax))
	}
	ask := strings.TrimSpace(p.Ask)
	if ask == "" || len([]rune(ask)) > suggestionAskMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("--ask is at most %d characters", suggestionAskMax))
	}
	link := strings.TrimSpace(p.Link)
	if link != "" {
		if reason := suggestLinkRefusal(link); reason != "" {
			return nil, botErr("invalid_argument", reason)
		}
	}
	var out suggestion
	err := s.itemTx(ctx, func(tx *sql.Tx) error {
		var n int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_suggestions WHERE run_session = ?`, sid).Scan(&n)
		if n >= suggestionsPerRun {
			return botErr("limit_reached", fmt.Sprintf("A look suggests at most %d next steps", suggestionsPerRun))
		}
		var dismissed int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_suggestions WHERE bot_id = ? AND state = 'dismissed' AND lower(title) = lower(?)`, botID, title).Scan(&dismissed)
		if dismissed > 0 {
			return botErr("dismissed", "Your owner dismissed this one; never suggest it again")
		}
		u, _ := orcad.NewUUIDv4()
		out = suggestion{ID: "sug_" + strings.ReplaceAll(u, "-", "")[:16], Title: title, Why: why, Ask: ask, Link: link, Source: suggestionSource(link), CreatedAt: time.Now().UnixMilli()}
		// The same title still listed is this look's word on it: replaced, not repeated.
		if _, err := tx.ExecContext(ctx, `DELETE FROM bot_suggestions WHERE bot_id = ? AND state = 'open' AND lower(title) = lower(?)`, botID, title); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO bot_suggestions(id, bot_id, title, why, ask, link, source, created_at, state, run_session) VALUES(?, ?, ?, ?, ?, ?, ?, ?, 'open', ?)`,
			out.ID, botID, out.Title, out.Why, out.Ask, out.Link, out.Source, out.CreatedAt, sid); err != nil {
			return err
		}
		// Up next keeps the newest open ones.
		_, err := tx.ExecContext(ctx, `DELETE FROM bot_suggestions WHERE bot_id = ? AND state = 'open' AND id NOT IN (SELECT id FROM bot_suggestions WHERE bot_id = ? AND state = 'open' ORDER BY created_at DESC, rowid DESC LIMIT ?)`,
			botID, botID, lookAroundOpenKeptLimit)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"suggestion": out}, nil
}

func (s *runtimeServer) openSuggestions(ctx context.Context, botID string) []suggestion {
	out := []suggestion{}
	db, err := s.botItemsDB()
	if err != nil {
		return out
	}
	rows, err := db.QueryContext(ctx, `SELECT id, title, why, ask, COALESCE(link, ''), COALESCE(source, ''), created_at FROM bot_suggestions WHERE bot_id = ? AND state = 'open' ORDER BY created_at DESC, rowid DESC`, botID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var x suggestion
		if rows.Scan(&x.ID, &x.Title, &x.Why, &x.Ask, &x.Link, &x.Source, &x.CreatedAt) == nil {
			out = append(out, x)
		}
	}
	return out
}

// upNextOf is the bot's Up next (nil while Look around is off).
func (s *runtimeServer) upNextOf(ctx context.Context, b botRecord) map[string]any {
	set := lookAroundSettingOf(b)
	if !set.On {
		return nil
	}
	botID := botString(b, "id")
	st := s.lookStateOf(ctx, botID)
	state := map[string]any{"running": st.RunningSession.Valid, "seenAt": st.SeenAt}
	if st.LastLookedAt.Valid {
		state["lastLookedAt"] = st.LastLookedAt.Int64
	}
	if st.TookMs.Valid {
		state["tookMs"] = st.TookMs.Int64
	}
	if next := lookAroundNext(set, time.Now()); !next.IsZero() {
		state["nextAt"] = next.UnixMilli()
	}
	if st.RunningSession.Valid && st.RunningSession.String != "starting" {
		state["runSessionId"] = st.RunningSession.String
	}
	if st.LastSession.Valid {
		state["lastSessionId"] = st.LastSession.String
	}
	if st.Error.Valid {
		state["error"] = st.Error.String
	}
	return map[string]any{"state": state, "items": s.openSuggestions(ctx, botID)}
}

type lookParams struct {
	BotID           string  `json:"botId"`
	Bot             string  `json:"bot"`
	SuggestionID    string  `json:"suggestionId"`
	On              *bool   `json:"on"`
	Off             *bool   `json:"off"`
	Every           string  `json:"every"`
	WeekdaysOnly    *bool   `json:"weekdaysOnly"`
	EveryDay        *bool   `json:"everyDay"`
	Focus           *string `json:"focus"`
	CallerToolToken string  `json:"callerToolToken"`
}

// lookOwnerBot is the bot an owner-only call names.
func (s *runtimeServer) lookOwnerBot(ctx context.Context, raw json.RawMessage, p lookParams) (botRecord, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	b, bErr := s.resolveAutomationBot(ctx, firstNonempty(p.BotID, p.Bot))
	if bErr != nil {
		return nil, botErr(bErr.Code, bErr.Message)
	}
	return b, nil
}

func (s *runtimeServer) botsActivity(ctx context.Context, raw json.RawMessage) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	b, err := s.lookOwnerBot(ctx, raw, p)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"workers": []any{}, "inProgress": []any{}, "completed": []any{}, "automations": []any{}, "waits": []any{},
		"readAt": time.Now().UnixMilli(),
	}
	if up := s.upNextOf(ctx, b); up != nil {
		out["upNext"] = up
	}
	return out, nil
}

func (s *runtimeServer) botsSuggestionAct(ctx context.Context, raw json.RawMessage, state string) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	b, err := s.lookOwnerBot(ctx, raw, p)
	if err != nil {
		return nil, err
	}
	var x suggestion
	err = s.itemTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id, title, why, ask, COALESCE(link, ''), COALESCE(source, ''), created_at FROM bot_suggestions WHERE id = ? AND bot_id = ? AND state = 'open'`,
			p.SuggestionID, botString(b, "id")).Scan(&x.ID, &x.Title, &x.Why, &x.Ask, &x.Link, &x.Source, &x.CreatedAt); err != nil {
			return botErr("not_found", "No such suggestion in Up next")
		}
		_, err := tx.ExecContext(ctx, `UPDATE bot_suggestions SET state = ?, acted_at = ? WHERE id = ?`, state, time.Now().UnixMilli(), x.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if state == "started" {
		// Start puts its ask in the bot's message box; the client sends it as the owner's own words.
		return map[string]any{"started": true, "suggestion": x, "ask": x.Ask}, nil
	}
	return map[string]any{"dismissed": true}, nil
}

func (s *runtimeServer) botsUpNextSeen(ctx context.Context, raw json.RawMessage) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	b, err := s.lookOwnerBot(ctx, raw, p)
	if err != nil {
		return nil, err
	}
	if err := s.editLookState(ctx, botString(b, "id"), `seen_at = ?`, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}

// botsUpNextUnseen: per bot, the suggestions made since its owner last saw Up next.
func (s *runtimeServer) botsUpNextUnseen(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	out := map[string]any{}
	bots, err := s.normalizedBots(ctx)
	if err != nil {
		return nil, err
	}
	for _, b := range bots {
		if !lookAroundSettingOf(b).On {
			continue
		}
		seen := s.lookStateOf(ctx, botString(b, "id")).SeenAt
		n := 0
		for _, x := range s.openSuggestions(ctx, botString(b, "id")) {
			if x.CreatedAt > seen {
				n++
			}
		}
		if n > 0 {
			out[botString(b, "id")] = n
		}
	}
	return map[string]any{"unseen": out}, nil
}

func (s *runtimeServer) botsLookNow(ctx context.Context, raw json.RawMessage) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	b, err := s.lookOwnerBot(ctx, raw, p)
	if err != nil {
		return nil, err
	}
	sid, refused := s.startLookAround(ctx, botString(b, "id"), 0)
	if refused != "" {
		return map[string]any{"started": false, "refused": refused}, nil
	}
	return map[string]any{"started": true, "sessionId": sid}, nil
}

// botsLookAroundSet is `orca bot look-around set`: the bot's own chat when its owner asks there, or
// the owner. Turning it on stamps when, so a slot from before is never caught up.
func (s *runtimeServer) botsLookAroundSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	botID := ""
	if strings.TrimSpace(p.CallerToolToken) != "" {
		id, sid := s.botOfCallerToken(p.CallerToolToken)
		if id == "" {
			return nil, botErr("forbidden", "This chat's tool token is not a bot chat's")
		}
		if m := s.agentSessions; m != nil {
			m.mu.Lock()
			rec := m.sessions[sid]
			look := rec != nil && rec.Bot != nil && rec.Bot.LookAround
			m.mu.Unlock()
			if look {
				return nil, botErr("read_only_run", lookAroundRefusal)
			}
		}
		if want := firstNonempty(p.BotID, p.Bot); want != "" {
			if b, _ := s.resolveAutomationBot(ctx, want); b == nil || botString(b, "id") != id {
				return nil, botErr("forbidden", "A bot changes only its own Look around")
			}
		}
		botID = id
	} else {
		b, err := s.lookOwnerBot(ctx, raw, p)
		if err != nil {
			return nil, err
		}
		botID = botString(b, "id")
	}
	if p.Every != "" && lookAroundEvery[p.Every] == nil {
		return nil, botErr("invalid_argument", "--every is every-4h, every-2h, twice-daily or mornings")
	}
	if p.Focus != nil && len([]rune(strings.TrimSpace(*p.Focus))) > lookAroundFocusMax {
		return nil, botErr("invalid_argument", fmt.Sprintf("--focus is at most %d characters", lookAroundFocusMax))
	}
	var saved lookAroundSetting
	err := s.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, botID)
		if i < 0 {
			return botErr("not_found", "Bot not found")
		}
		set := lookAroundSettingOf(cur)
		wasOn := set.On
		if p.On != nil {
			set.On = *p.On
		}
		if p.Off != nil && *p.Off {
			set.On = false
		}
		if p.Every != "" {
			set.Every = p.Every
		}
		if p.WeekdaysOnly != nil {
			set.WeekdaysOnly = *p.WeekdaysOnly
		}
		if p.EveryDay != nil && *p.EveryDay {
			set.WeekdaysOnly = false
		}
		if p.Focus != nil {
			set.Focus = strings.TrimSpace(*p.Focus)
		}
		if set.On && !wasOn {
			set.Since = time.Now().UnixMilli()
		}
		raw, _ := json.Marshal(set)
		var asMap map[string]any
		_ = json.Unmarshal(raw, &asMap)
		next := cloneBot(cur)
		next["lookAround"] = asMap
		next["updatedAt"] = nowMillis()
		d.Bots[i] = next
		saved = set
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"lookAround": saved}, nil
}

// mutateBotDomainsLocked edits the bot records under botsMu.
func (s *runtimeServer) mutateBotDomainsLocked(ctx context.Context, fn func(d *botDomains) error) error {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	return s.mutateBotDomains(ctx, fn)
}
