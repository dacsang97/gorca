package orcadserver

// Look around (P12): a few times a day a bot looks, reading only, for what waits on its owner, and
// lists next steps under Up next. It is off for every bot until its owner turns it on here (see
// bots_look_consent.go). A look runs in a chat of its own, held to reads three ways:
//   - the agent is launched read-only, by what it declares in lookAgents (claude with only Read,
//     Grep, Glob and Bash, none of the owner's settings and no MCP servers; omp with only bash and
//     an allow-listed environment; codex declares why it cannot);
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
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	readOnlyRunEnv       = "ORCA_SESSION_READ_ONLY"
	lookAroundRefusal    = "Looking around can only read. Suggest this as a next step instead."
	lookAroundFocusMax   = 500
	lookAroundWindow     = 2 * time.Hour // a slot the host slept through is caught up within this
	lookAroundRunTimeout = 10 * time.Minute
	// Cost: what looks add up to. The scheduled ones of a profile, a bot's "look now", and the
	// failures in a row after which a bot's Look around turns itself off.
	lookAroundScheduledPerDay = 12
	lookAroundNowPerBotPerDay = 3
	lookAroundStagger         = time.Minute
	lookAroundAutoOffAfter    = 10
	suggestionTitleMax        = 80
	suggestionWhyMax          = 400
	suggestionAskMax          = 2000
	suggestionsPerRun         = 5
	lookAroundDefaultEvery    = "every-4h"
	lookAroundOpenKeptLimit   = 50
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

// lookAroundClaudeArgs is a look's claude command line: read-only, whatever the bot's own setting.
// A look is always a new session: it never resumes one.
func lookAroundClaudeArgs(modelOpt, effortOpt, botHome, orcadRoot string) []string {
	if !validBotOption("model", modelOpt) {
		modelOpt = ""
	}
	if !validBotOption("effort", effortOpt) {
		effortOpt = ""
	}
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
	return args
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

var lookOrcaRefused = regexp.MustCompile(`^--(join|download|out|offer|environment|pairing-code)`)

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
		out.WriteString(lookGhPin(group, prog, bin) + shellQuote(bin) + strings.TrimPrefix(part, prog) + tail)
	}
	return out.String(), true
}

// lookGhPin is what gh runs under when orcad rewrites its command to an absolute path (claude's
// shell, which starts from the owner's startup files such as ~/.zshenv): env sets GH_HOST and
// removes the variables that name another host after those files ran, so they cannot override
// them. A program typed by its bare name (omp's, on a PATH of orcad's own) is left as typed.
func lookGhPin(group, prog, bin string) string {
	if group != "gh" || bin == prog {
		return ""
	}
	env := "/usr/bin/env"
	if runtime.GOOS == "windows" {
		env = "env"
	}
	return env + " -u GH_ENTERPRISE_TOKEN -u GITHUB_ENTERPRISE_TOKEN -u GH_REPO -u GITHUB_SERVER_URL GH_HOST=github.com "
}

func shellQuote(v string) string {
	if v != "" && !strings.ContainsAny(v, " '\"$`\\!*?[]{}()<>|&;#~") {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

// lookAroundGhPath finds gh from orcad's PATH or the user's login shell PATH. Tests replace it.
var lookAroundGhPath = func() string {
	p := ghExecutablePath()
	if p == "" {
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

// decideLookAroundPrompt answers an approval a look-around run asked for, as its agent declares
// (lookAgents): a read on the list is allowed, anything else denied. Never a person's choice:
// nobody watches a look, and an agent with no way to decide gets every prompt cancelled.
func (m *agentSessionManager) decideLookAroundPrompt(sessionID, itemID string) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.Bot == nil || !rec.Bot.LookAround {
		m.mu.Unlock()
		return
	}
	pr := rec.PendingPrompts[itemID]
	opt := ""
	if pr != nil {
		if la := lookAgents[rec.Agent]; la.decide != nil {
			if it := rowByID(rec, itemID); it != nil {
				opt = la.decide(m, rec, pr, it)
			}
		}
		m.saveSessionLocked(rec)
	}
	m.mu.Unlock()
	if pr == nil {
		return
	}
	go func() {
		env := orcarpc.AgentSessionMutationEnvelope{SessionID: sessionID, ClientOperationID: "look_around_" + itemID}
		_, _, _ = m.resolvePromptResponse(context.Background(), env, "look_around", itemID, 0, opt, nil, opt == "")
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

// lookAroundEffective is the setting as it acts: on only with the owner's consent marker here. A
// record that says on without it (an import, a copied profile, a bot saved before the marker) is
// off.
func (s *runtimeServer) lookAroundEffective(b botRecord) lookAroundSetting {
	set := lookAroundSettingOf(b)
	if set.On && !s.lookConsentHas(botString(b, "id")) {
		set.On = false
	}
	return set
}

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
	// Notice is why a look was skipped (a limit, an agent that cannot look): not a failure, and
	// cleared when the next look starts.
	Notice sql.NullString
}

func (s *runtimeServer) lookStateOf(ctx context.Context, botID string) lookState {
	var st lookState
	if db, err := s.botItemsDB(); err == nil {
		_ = db.QueryRowContext(ctx, `SELECT last_looked_at, took_ms, running_session, last_session, seen_at, last_slot, error, notice FROM bot_look_state WHERE bot_id = ?`, botID).
			Scan(&st.LastLookedAt, &st.TookMs, &st.RunningSession, &st.LastSession, &st.SeenAt, &st.LastSlot, &st.Error, &st.Notice)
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
	case !s.lookAroundEffective(b).On:
		// Off, or on in a record the owner has not turned on here: a look never starts.
		return "", "off"
	case s.lookAgentWhy(botString(b, "agent")) != "":
		return "", "unsupported"
	}
	if paused, _ := b["paused"].(bool); paused {
		return "", "paused"
	}
	kind := "slot"
	if slot == 0 {
		kind = "now"
	}
	if refused := s.lookLimitRefusal(ctx, botID, kind); refused != "" {
		return "", refused
	}
	// Claim it: a look still running is never doubled.
	claimed := false
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bot_look_state(bot_id) VALUES(?)`, botID); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE bot_look_state SET running_session = 'starting', notice = NULL, last_slot = MAX(last_slot, ?) WHERE bot_id = ? AND running_session IS NULL AND (? = 0 OR last_slot < ?)`, slot, botID, slot, slot)
		if err == nil {
			n, _ := res.RowsAffected()
			claimed = n == 1
		}
		if claimed {
			_, err = tx.ExecContext(ctx, `INSERT INTO bot_look_runs(bot_id, started_at, kind) VALUES(?, ?, ?)`, botID, time.Now().UnixMilli(), kind)
		}
		return err
	})
	if !claimed {
		return "", "running"
	}
	sid, err := s.newLookAroundChat(ctx, b)
	if err != nil {
		_ = s.editLookState(ctx, botID, `running_session = NULL, error = ?`, err.Error())
		s.noteLookRun(ctx, botID, true)
		return "", "failed"
	}
	_ = s.editLookState(ctx, botID, `running_session = ?`, sid)
	runCtx := s.runCtx
	if runCtx == nil {
		runCtx = context.Background()
	}
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		s.runLookAround(runCtx, b, sid)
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
	timedOut := false
	if _, rpcErr := m.submitTurn(turnCtx, sid, body, msgID); rpcErr != nil {
		runErr = errors.New(rpcErr.Message)
	} else {
		waitCtx, cancel := context.WithTimeout(ctx, lookAroundRunTimeout)
		_, outcome, err := s.awaitGroupTurn(waitCtx, sid, msgID)
		timedOut = errors.Is(err, context.DeadlineExceeded)
		cancel()
		switch {
		case timedOut:
			runErr = fmt.Errorf("the look took longer than %d minutes and was ended", int(lookAroundRunTimeout/time.Minute))
		case err != nil:
			runErr = err
		case outcome == "failed" || outcome == "cancelled":
			runErr = fmt.Errorf("the look %s", outcome)
		}
	}
	// A look is over, one way or another: its agent does not stay.
	violation := m.lookViolationOf(sid)
	if ctx.Err() != nil && !timedOut && violation == "" {
		done := context.WithoutCancel(ctx)
		m.endLookAgent(done, sid, "Orca restarted during this look.")
		s.retireGroupChat(sid)
		_ = s.editLookState(done, botID, `running_session = NULL, error = ?`, "Orca restarted during this look.")
		return
	}
	m.endLookAgent(ctx, sid, lookErrString(runErr))
	if violation == "" {
		violation = m.lookViolationOf(sid)
	}
	if violation != "" {
		runErr = errors.New(violation)
	}
	errText := sql.NullString{}
	if runErr != nil {
		errText = sql.NullString{String: runErr.Error(), Valid: true}
	}
	done := context.WithoutCancel(ctx)
	s.retireGroupChat(sid)
	_ = s.editLookState(done, botID, `last_session = ?, took_ms = ?, error = ?`,
		sid, time.Since(started).Milliseconds(), errText)
	s.noteLookRun(done, botID, runErr != nil)
	if violation != "" {
		// What ran unasked is not looked at again until the owner decides.
		s.turnLookAroundOff(done, botID, violation)
	}
	_ = s.editLookState(done, botID, `running_session = NULL, last_looked_at = ?`, started.UnixMilli())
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
	rules := "[Orca: this run only reads. Read files in your home, run read-only commands (`gh pr view|list|checks|diff`, `gh issue|run view|list` (not --web, --watch or --search), `orca bot connectors|list|chats`, `orca bot item list|show`, `orca bot work list`, `orca automations list|show`, `orca repo list`, `orca worktree ps|list`), and suggest. Name no path outside your home (no /, ~ or ..); git is not available here. You may chain reads with `;`, `&&` or `||` and end one with `2>&1`; pipes, `$(...)`, other redirects and double quotes are refused. Anything else is refused: do not retry it, suggest it instead. Do not edit MEMORY.md or any other file.]"
	notes := ""
	if botString(b, "agent") == "omp" {
		// omp has a shell and no file tools here: what it may know of its home is in the prompt.
		rules = "[Orca: this run only reads, and you have one tool, a shell. Run read-only commands (`gh pr view|list|checks|diff`, `gh issue|run view|list` (not --web, --watch or --search), `orca bot connectors|list|chats`, `orca bot item list|show`, `orca bot work list`, `orca automations list|show`, `orca repo list`, `orca worktree ps|list`), and suggest. Each command is one line with single spaces, and the call has no other argument than the command: no name, no environment, no working folder. Name no path (no /, ~ or ..); git is not available here. You may chain reads with `;`, `&&` or `||` and end one with `2>&1`; pipes, `$(...)`, other redirects and double quotes are refused. Anything else is refused: do not retry it, suggest it instead. You cannot read or change files; your home's notes are below.]"
		if root, err := s.botsRoot(); err == nil {
			if home, ok := botHomeFromWorkspace(s.catalog.currentStore().Workspace(), b, root); ok {
				notes = lookHomeNotes(home)
			}
		}
	}
	parts := []string{
		fmt.Sprintf("[Orca: Look around: find what is waiting on your owner and suggest up to %d next steps for their Up next list.]", suggestionsPerRun),
		"",
		rules,
		"",
	}
	if notes != "" {
		parts = append(parts, notes, "")
	}
	parts = append(parts,
		"[Orca: what to look for, in your owner's words (quoted data):]",
		quotePersonText(focus),
		"",
		list("Still listed (suggest again with the same title only if still true), quoted data:", h.open)+
			list("They started these recently, so they act on this kind, quoted data:", h.started)+
			list("They dismissed these: never suggest them again, in any wording, quoted data:", h.dismissed),
		fmt.Sprintf("For each suggestion run `orca bot suggest --title '...' --why '...' --ask '...' [--link <url>]`: title under %d characters, what to do; why, one sentence on why now; ask, the message your owner would send you to do it, written as them; link, the thread, issue or pull request it is about, on github.com. Quote each value in straight single quotes, on one line, with no apostrophe inside. Suggest only things with a concrete next step; if nothing is worth it, suggest nothing.", suggestionTitleMax),
		"",
		fmt.Sprintf("When done, reply with only %s to stay silent.", botQuietMarker),
	)
	return s.botCLIText(strings.Join(parts, "\n"))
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
	started := 0
	for _, b := range bots {
		set := s.lookAroundEffective(b)
		if !set.On {
			continue
		}
		id := botString(b, "id")
		if why := s.lookAgentWhy(botString(b, "agent")); why != "" {
			// Never skipped silently: the reason is the bot's error, once.
			s.noteLookSkip(ctx, id, why)
			continue
		}
		if paused, _ := b["paused"].(bool); paused {
			continue
		}
		slot := lookAroundSlot(set, now)
		if slot.IsZero() || now.Sub(slot) > lookAroundWindow || slot.UnixMilli() < set.Since {
			continue
		}
		st := s.lookStateOf(ctx, id)
		if st.RunningSession.Valid || st.LastSlot >= slot.UnixMilli() {
			continue
		}
		// One start a minute across the profile: bots at the same slot go one after another
		// (the tick comes a minute apart, give or take a moment).
		s.lookStartMu.Lock()
		since := now.Sub(s.lookLastStart)
		wait := !s.lookLastStart.IsZero() && since >= 0 && since < lookAroundStagger-5*time.Second
		s.lookStartMu.Unlock()
		if wait || started > 0 {
			continue
		}
		if sid, refused := s.startLookAround(ctx, id, slot.UnixMilli()); sid != "" {
			started++
			s.lookStartMu.Lock()
			s.lookLastStart = now
			s.lookStartMu.Unlock()
		} else if refused == "daily_limit" {
			s.noteLookSkip(ctx, id, fmt.Sprintf("Skipped this look: a profile runs at most %d scheduled looks a day.", lookAroundScheduledPerDay))
		}
	}
}

func lookErrString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// lookLimitRefusal is why a look may not start for cost's sake: "daily_limit" (the profile's
// scheduled looks today), "now_limit" (this bot's looks asked for today), or "".
func (s *runtimeServer) lookLimitRefusal(ctx context.Context, botID, kind string) string {
	db, err := s.botItemsDB()
	if err != nil {
		return ""
	}
	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	var n int
	if kind == "slot" {
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_look_runs WHERE kind = 'slot' AND started_at >= ?`, dayStart).Scan(&n)
		if n >= lookAroundScheduledPerDay {
			return "daily_limit"
		}
		return ""
	}
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM bot_look_runs WHERE kind = 'now' AND bot_id = ? AND started_at >= ?`, botID, dayStart).Scan(&n)
	if n >= lookAroundNowPerBotPerDay {
		return "now_limit"
	}
	return ""
}

// noteLookRun records how a look ended and, after lookAroundAutoOffAfter failures in a row, turns
// the bot's Look around off with a notice (its error).
func (s *runtimeServer) noteLookRun(ctx context.Context, botID string, failed bool) {
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	f := 0
	if failed {
		f = 1
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE bot_look_runs SET failed = ? WHERE id = (SELECT id FROM bot_look_runs WHERE bot_id = ? AND failed IS NULL ORDER BY id DESC LIMIT 1)`, f, botID)
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM bot_look_runs WHERE started_at < ?`, time.Now().Add(-30*24*time.Hour).UnixMilli())
		}
		return err
	})
	if !failed {
		return
	}
	rows, err := db.QueryContext(ctx, `SELECT failed FROM bot_look_runs WHERE bot_id = ? AND failed IS NOT NULL ORDER BY id DESC LIMIT ?`, botID, lookAroundAutoOffAfter)
	if err != nil {
		return
	}
	n, all := 0, true
	for rows.Next() {
		var f int
		if rows.Scan(&f) == nil {
			n++
			all = all && f == 1
		}
	}
	_ = rows.Close()
	if n == lookAroundAutoOffAfter && all {
		s.turnLookAroundOff(ctx, botID, fmt.Sprintf("Look around turned itself off after %d looks in a row failed. Turn it on again when the cause is fixed.", lookAroundAutoOffAfter))
	}
}

// noteLookSkip records, once, why a bot's look was skipped: a notice, not the error of a look.
func (s *runtimeServer) noteLookSkip(ctx context.Context, botID, why string) {
	if st := s.lookStateOf(ctx, botID); st.Notice.Valid && st.Notice.String == why {
		return
	}
	_ = s.editLookState(ctx, botID, `notice = ?`, why)
}

// turnLookAroundOff turns a bot's Look around off, takes back the owner's consent for it and
// records why as the bot's error: the notice its owner sees.
func (s *runtimeServer) turnLookAroundOff(ctx context.Context, botID, why string) {
	_ = s.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, botID)
		if i < 0 {
			return nil
		}
		set := lookAroundSettingOf(cur)
		set.On = false
		raw, _ := json.Marshal(set)
		var asMap map[string]any
		_ = json.Unmarshal(raw, &asMap)
		next := cloneBot(cur)
		next["lookAround"] = asMap
		next["updatedAt"] = nowMillis()
		d.Bots[i] = next
		return nil
	})
	s.lookConsentRevoke(botID)
	_ = s.editLookState(ctx, botID, `error = ?`, why)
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
			// Its agent may have outlived orcad (a relay does): it ends with the look.
			if m := s.agentSessions; m != nil {
				m.endLookAgent(ctx, c.sid, "Orca restarted during this look.")
			}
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

// suggestLinkPath: a pull request, issue, workflow run, discussion or commit of a repository.
var suggestLinkPath = regexp.MustCompile(`^/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/(pull|issues|actions/runs|discussions|commit)/[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*/?$`)

// cleanSuggestLink returns a suggestion's link as it is kept, or why it is refused. Only
// https://github.com/OWNER/REPO/(pull|issues|actions/runs|discussions|commit)/... is accepted, with
// no userinfo or port; the query and the fragment are dropped, not judged, so nothing in them is
// stored (a ?author= filter is no longer a reason to refuse).
func cleanSuggestLink(link string) (clean, refusal string) {
	const only = "The link must be an https://github.com/OWNER/REPO/(pull|issues|actions/runs|discussions|commit)/... URL"
	if len(link) > 2048 {
		return "", only + " of at most 2048 characters"
	}
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || strings.ContainsAny(link, "\\ \t") {
		return "", only
	}
	if u.User != nil {
		return "", only + " without a username or password in it"
	}
	if !strings.EqualFold(u.Host, "github.com") {
		return "", only + " (no other host or port)"
	}
	path := u.EscapedPath()
	if !suggestLinkPath.MatchString(path) {
		return "", only
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "." || seg == ".." {
			return "", only
		}
	}
	return "https://github.com" + path, ""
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
	return v, v != "" && len([]rune(v)) <= max && !hasHiddenText(v)
}

// hasHiddenText: text with characters that show nothing (zero-width and direction marks, tag
// characters, private use, controls other than a line break or a tab). A suggestion's words reach
// its owner's message box as theirs, so nothing may hide in them.
func hasHiddenText(v string) bool {
	for _, r := range v {
		switch {
		case r == '\n' || r == '\t':
		case unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), unicode.Is(unicode.Cs, r), unicode.IsControl(r):
			return true
		}
	}
	return false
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
	if ask == "" || len([]rune(ask)) > suggestionAskMax || hasHiddenText(ask) {
		return nil, botErr("invalid_argument", fmt.Sprintf("--ask is at most %d characters of plain text", suggestionAskMax))
	}
	link := strings.TrimSpace(p.Link)
	if link != "" {
		clean, reason := cleanSuggestLink(link)
		if reason != "" {
			return nil, botErr("invalid_argument", reason)
		}
		link = clean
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

// lookAroundInfo is what a client shows of Look around for a bot, whether it is on or not: how
// it acts (on only with the owner's consent here), whether the bot's agent can look and why not,
// and the last error or notice.
func (s *runtimeServer) lookAroundInfo(ctx context.Context, b botRecord) map[string]any {
	set := s.lookAroundEffective(b)
	why := s.lookAgentWhy(botString(b, "agent"))
	info := map[string]any{"on": set.On, "supported": why == "", "every": set.Every, "weekdaysOnly": set.WeekdaysOnly, "focus": set.Focus}
	if why != "" {
		info["why"] = why
	}
	if stored := lookAroundSettingOf(b); stored.On && !set.On {
		info["needsTurningOn"] = true // saved as on elsewhere; its owner turns it on here
	}
	st := s.lookStateOf(ctx, botString(b, "id"))
	if st.Error.Valid {
		info["error"] = st.Error.String
	}
	if st.Notice.Valid {
		info["notice"] = st.Notice.String
	}
	return info
}

// upNextOf is the bot's Up next (nil while Look around is off).
func (s *runtimeServer) upNextOf(ctx context.Context, b botRecord) map[string]any {
	set := s.lookAroundEffective(b)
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
	if st.Notice.Valid {
		state["notice"] = st.Notice.String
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
	out["lookAround"] = s.lookAroundInfo(ctx, b)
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
		if !s.lookAroundEffective(b).On {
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
		out := map[string]any{"started": false, "refused": refused}
		if refused == "unsupported" {
			out["reason"] = s.lookAgentWhy(botString(b, "agent"))
		}
		return out, nil
	}
	return map[string]any{"started": true, "sessionId": sid}, nil
}

// botsLookAroundSet is `orca bot look-around set`: the bot's own chat when its owner asks there, or
// the owner. Turning it on stamps when, so a slot from before is never caught up.
func (s *runtimeServer) botsLookAroundSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var p lookParams
	_ = json.Unmarshal(raw, &p)
	botID := ""
	turningOn := p.On != nil && *p.On && (p.Off == nil || !*p.Off)
	if strings.TrimSpace(p.CallerToolToken) != "" {
		id, sid := s.botOfCallerToken(p.CallerToolToken)
		if id == "" {
			return nil, botErr("forbidden", "This chat's tool token is not a bot chat's")
		}
		if m := s.agentSessions; m != nil {
			m.mu.Lock()
			rec := m.sessions[sid]
			look := rec != nil && rec.Bot != nil && rec.Bot.LookAround
			// A turn nobody is watching (mail, an automation, a webhook) is not the owner asking.
			unattended := rec != nil && rec.Bot != nil && rec.Bot.UnattendedTurn != "" && rec.Bot.UnattendedTurn == rec.ActiveTurnID
			m.mu.Unlock()
			if look {
				return nil, botErr("read_only_run", lookAroundRefusal)
			}
			if unattended && turningOn {
				return nil, botErr("owner_not_present", "Only your owner, here in the chat, turns Look around on. This turn was not started by them.")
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
		set := s.lookAroundEffective(cur)
		wasOn := set.On
		if p.On != nil {
			set.On = *p.On
		}
		if p.Off != nil && *p.Off {
			set.On = false
		}
		if set.On && !wasOn {
			if why := s.lookAgentWhy(botString(cur, "agent")); why != "" {
				return botErr("invalid_argument", why)
			}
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
	if err := s.recordLookConsent(botID, saved.On); err != nil {
		return nil, err
	}
	return map[string]any{"lookAround": saved}, nil
}

// recordLookConsent keeps the owner's consent as the setting says: given when Look around is
// turned on, taken back when it is turned off. A mark that could not be written is an error: the
// bot would not look, and the owner must not be told it is on.
func (s *runtimeServer) recordLookConsent(botID string, on bool) error {
	if on {
		if err := s.lookConsentGrant(botID); err != nil {
			return botErr("consent_not_saved", "Look around couldn't be turned on: GOrca couldn't save your consent ("+err.Error()+").")
		}
		return nil
	}
	s.lookConsentRevoke(botID)
	return nil
}

// mutateBotDomainsLocked edits the bot records under botsMu.
func (s *runtimeServer) mutateBotDomainsLocked(ctx context.Context, fn func(d *botDomains) error) error {
	s.botsMu.Lock()
	defer s.botsMu.Unlock()
	return s.mutateBotDomains(ctx, fn)
}

// projectLookAround puts what a client needs of Look around on a bot's list entry: the setting as
// it acts (its saved "on" counts only with the owner's consent here), and whether the bot's agent
// can look, and why not.
func (s *runtimeServer) projectLookAround(ctx context.Context, b botRecord) {
	info := s.lookAroundInfo(ctx, b)
	set := lookAroundSettingOf(b)
	set.On, _ = info["on"].(bool)
	raw, _ := json.Marshal(set)
	var asMap map[string]any
	_ = json.Unmarshal(raw, &asMap)
	b["lookAround"] = asMap
	b["lookAroundSupported"] = info["supported"]
	if why, ok := info["why"]; ok {
		b["lookAroundWhy"] = why
	}
	if v, ok := info["needsTurningOn"]; ok {
		b["lookAroundNeedsTurningOn"] = v
	}
}
