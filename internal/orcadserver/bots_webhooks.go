package orcadserver

// Local webhooks (P8). A bot's automation may start on `--on "webhook.call [where=...] [contains=...]
// [pick=...] [subject-from=...] [subject=...]"` (Orca's rule shape): saving it makes a hook,
// wh_<16>, served by orcad's own webhook listener (bots_webhook_listener.go) at
// POST /hooks/<hookId>. Each hook has a secret kept in a private file (never in bots.db, never
// logged, never printed by a CLI command or shown to an agent); only the owner reveals or rotates
// it. Calls are recorded in bots.db (the last 50 per hook, bodies up to 256 KiB); refused,
// over-budget and replayed requests are counted per minute.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var (
	webhookHookIDText = regexp.MustCompile(`^wh_[A-Za-z0-9]{16}$`)
	webhookCallIDText = regexp.MustCompile(`^call_[A-Za-z0-9]{20}$`)
	webhookWhereOps   = []string{"=", "!=", "in", "contains", "exists", "!exists"}
)

const (
	webhookRulePrefix     = "wh-"
	webhookCallsKept      = 50
	webhookBodyMax        = 256 << 10
	webhookTextMax        = 4096
	webhookRotateOverlap  = 24 * time.Hour
	webhookPathMax        = 200
	webhookWhereMax       = 10
	webhookPickMax        = 10
	webhookSecretBytes    = 32
	webhookPastedSecretMn = 16
)

type webhookWhere struct {
	Path   string   `json:"path"`
	Op     string   `json:"op"`
	Values []string `json:"values,omitempty"`
}

// webhookTrigger is Orca's AutomationWebhookTrigger.
type webhookTrigger struct {
	ID           string         `json:"id"`
	Source       string         `json:"source"`
	Event        string         `json:"event"`
	Rev          int            `json:"rev"`
	Where        []webhookWhere `json:"where,omitempty"`
	TextContains string         `json:"textContains,omitempty"`
	Pick         []string       `json:"pick,omitempty"`
	SubjectFrom  string         `json:"subjectFrom,omitempty"`
	Subject      string         `json:"subject,omitempty"`
}

func (t webhookTrigger) hookID() string { return strings.TrimPrefix(t.ID, webhookRulePrefix) }

func randomAlnum(n int) string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	for i := range b {
		v, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		b[i] = letters[v.Int64()]
	}
	return string(b)
}

func newWebhookSecret() string {
	b := make([]byte, webhookSecretBytes)
	_, _ = rand.Read(b)
	return "whsec_" + fmt.Sprintf("%x", b)
}

// parseWebhookOnSpec reads `webhook.call key=value ...` (Orca's webhook-trigger-spec grammar).
func parseWebhookOnSpec(spec string) (webhookTrigger, *orcarpc.RPCError) {
	t := webhookTrigger{Source: "webhook", Event: "call"}
	locs := onToken.FindAllStringSubmatchIndex(spec, -1)
	for i, loc := range locs {
		if i == 0 {
			continue
		}
		var key, value string
		if loc[6] >= 0 {
			word := spec[loc[6]:loc[7]]
			k, v, ok := strings.Cut(word, "=")
			if !ok {
				return t, onInvalid(fmt.Sprintf("Unknown filter %q in --on %q. Filters are written key=value.", word, spec))
			}
			key, value = k, v
		} else {
			key = spec[loc[2]:loc[3]]
			value = onQuotedEscape.ReplaceAllString(spec[loc[4]:loc[5]], "$1")
		}
		switch key {
		case "where":
			fields := strings.Fields(value)
			if len(fields) < 2 {
				return t, onInvalid(fmt.Sprintf("--on %q: where= takes \"<path> <op> <value>\", with op one of %s.", spec, strings.Join(webhookWhereOps, ", ")))
			}
			w := webhookWhere{Path: fields[0], Op: fields[1]}
			rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(value), w.Path))
			rest = strings.TrimSpace(strings.TrimPrefix(rest, w.Op))
			switch w.Op {
			case "exists", "!exists":
				if rest != "" {
					return t, onInvalid(fmt.Sprintf("--on %q: where=\"%s %s\" takes no value.", spec, w.Path, w.Op))
				}
			case "in":
				for _, v := range strings.Split(rest, ",") {
					w.Values = append(w.Values, strings.TrimSpace(v))
				}
			default:
				w.Values = []string{rest}
			}
			t.Where = append(t.Where, w)
		case "contains":
			t.TextContains = value
		case "pick":
			for _, p := range strings.Split(value, ",") {
				t.Pick = append(t.Pick, strings.TrimSpace(p))
			}
		case "subject-from":
			t.SubjectFrom = value
		case "subject":
			t.Subject = value
		default:
			return t, onInvalid(fmt.Sprintf("Unknown filter \"%s=\" in --on %q. Use where=, contains=, pick=, subject-from= or subject=.", key, spec))
		}
	}
	return t, nil
}

var webhookPathText = regexp.MustCompile(`^[A-Za-z0-9_$-]+(?:\.[A-Za-z0-9_$-]+)*$`)

func checkWebhookTrigger(t *webhookTrigger) *orcarpc.RPCError {
	if t.Source != "webhook" || t.Event != "call" {
		return onInvalid("A webhook rule is webhook.call")
	}
	if len(t.Where) > webhookWhereMax || len(t.Pick) > webhookPickMax {
		return onInvalid(fmt.Sprintf("A webhook rule takes at most %d where= and %d pick= paths", webhookWhereMax, webhookPickMax))
	}
	okPath := func(p string) bool { return len(p) <= webhookPathMax && webhookPathText.MatchString(p) }
	for _, w := range t.Where {
		known := false
		for _, op := range webhookWhereOps {
			known = known || op == w.Op
		}
		if !known || !okPath(w.Path) {
			return onInvalid(fmt.Sprintf("where= takes \"<path> <op> <value>\": a dotted path, op one of %s", strings.Join(webhookWhereOps, ", ")))
		}
		if (w.Op == "exists" || w.Op == "!exists") != (len(w.Values) == 0) {
			return onInvalid("where=: exists and !exists take no value; the other ops take one (in: a comma-separated list)")
		}
	}
	for _, p := range t.Pick {
		if !okPath(p) {
			return onInvalid("pick= takes dotted paths, comma-separated")
		}
	}
	if t.SubjectFrom != "" && !okPath(t.SubjectFrom) {
		return onInvalid("subject-from= takes a dotted path")
	}
	if len(t.TextContains) > 500 || len(t.Subject) > 500 {
		return onInvalid("contains= and subject= are at most 500 characters")
	}
	if t.ID != "" && !webhookHookIDText.MatchString(t.hookID()) {
		return onInvalid("A webhook rule's id is wh-<hook id>")
	}
	return nil
}

// onRules is an automation's --on rules: GitHub's, Discord's, and at most one webhook.
type onRules struct {
	github  []githubTrigger
	discord []discordTrigger
	webhook *webhookTrigger
}

func (r onRules) empty() bool { return len(r.github) == 0 && len(r.discord) == 0 && r.webhook == nil }

func (r onRules) marshal() json.RawMessage {
	var all []any
	for _, g := range r.github {
		all = append(all, g)
	}
	for _, d := range r.discord {
		all = append(all, d)
	}
	if r.webhook != nil {
		all = append(all, *r.webhook)
	}
	if len(all) == 0 {
		return nil
	}
	b, _ := json.Marshal(all)
	return b
}

// webhookTriggerOf is a saved automation's webhook rule, if it has one.
func (a Automation) webhookTrigger() *webhookTrigger {
	if !rawJSONEventsSet(a.On) {
		return nil
	}
	var items []json.RawMessage
	_ = json.Unmarshal(a.On, &items)
	for _, it := range items {
		var w webhookTrigger
		if json.Unmarshal(it, &w) == nil && w.Source == "webhook" {
			return &w
		}
	}
	return nil
}

// ---------- secrets (a private file, never bots.db) ----------

type webhookSecretEntry struct {
	Secret        string `json:"secret"`
	Previous      string `json:"previous,omitempty"`
	PreviousUntil int64  `json:"previousUntil,omitempty"`
	Generation    int    `json:"generation"`
}

type webhookState struct {
	mu      sync.Mutex
	secrets map[string]webhookSecretEntry // loaded lazily from the private file
	loaded  bool

	// The listener's life (bots_webhook_listener.go): lmu guards only these.
	lmu          sync.Mutex
	server       *webhookServer
	listenErr    string            // why the listener could not start, for the card and the owner
	cloudProfile string            // profile cloudURLs belongs to
	cloudURLs    map[string]string // public HTTPS Cloud URLs by local hook ID (no keys)

	// Rate limits and replays, under their own lock so calls never wait on the listener's life.
	rmu      sync.Mutex
	limiters map[string]*webhookBucket
	nonces   map[string]time.Time
	path     string // the secrets file loaded (one per profile)

	cmu       sync.Mutex
	callLocks map[string]*webhookCallLock
}

type webhookCallLock struct {
	mu   sync.Mutex
	refs int
}

func (w *webhookState) lockCall(callID string) func() {
	if callID == "" {
		return func() {}
	}
	w.cmu.Lock()
	if w.callLocks == nil {
		w.callLocks = map[string]*webhookCallLock{}
	}
	entry := w.callLocks[callID]
	if entry == nil {
		entry = &webhookCallLock{}
		w.callLocks[callID] = entry
	}
	entry.refs++
	w.cmu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		w.cmu.Lock()
		entry.refs--
		if entry.refs <= 0 {
			delete(w.callLocks, callID)
		}
		w.cmu.Unlock()
	}
}

func (s *runtimeServer) webhooks() *webhookState {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if s.webhookState == nil {
		s.webhookState = &webhookState{limiters: map[string]*webhookBucket{}, nonces: map[string]time.Time{}}
	}
	return s.webhookState
}

// webhookSecretsPath is the active profile's secrets file: hooks live in its bots.db, so their
// keys go with it (another profile's hooks never see them).
func (s *runtimeServer) webhookSecretsPath() string {
	store := s.catalog.currentStore()
	if s.root == "" || store == nil || store.ActiveProfileID() == "" {
		return ""
	}
	pid := safeFileID(store.ActiveProfileID())
	return filepath.Join(s.root, "bots-webhook-secrets-"+pid+".json")
}

func (w *webhookState) loadLocked(path string) {
	if w.loaded && w.path == path {
		return
	}
	w.path = path
	w.secrets = map[string]webhookSecretEntry{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &w.secrets)
	}
	w.loaded = true
}

// webhookSecret is the hook's current secret and, while its overlap lasts, the one it replaced.
func (s *runtimeServer) webhookSecret(hookID string) (webhookSecretEntry, bool) {
	w := s.webhooks()
	path := s.webhookSecretsPath()
	if path == "" {
		return webhookSecretEntry{}, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loadLocked(path)
	e, ok := w.secrets[hookID]
	return e, ok
}

func (s *runtimeServer) editWebhookSecret(hookID string, fn func(e *webhookSecretEntry, ok bool) bool) error {
	path := s.webhookSecretsPath()
	if path == "" {
		return errors.New("no profile folder for webhook secrets")
	}
	w := s.webhooks()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loadLocked(path)
	e, ok := w.secrets[hookID]
	next := make(map[string]webhookSecretEntry, len(w.secrets)+1)
	for k, v := range w.secrets {
		next[k] = v
	}
	if !fn(&e, ok) {
		delete(next, hookID)
	} else {
		next[hookID] = e
	}
	// On disk first: a key nobody could read back after a restart never goes live.
	data, _ := json.Marshal(next)
	if err := orcad.WritePrivateFileAtomic(path, data); err != nil {
		return err
	}
	w.secrets = next
	return nil
}

// ---------- hooks ----------

type webhookRow struct {
	HookID, BotID, AutomationID string
	CreatedAt                   int64
}

func (s *runtimeServer) webhookRowOf(ctx context.Context, hookID string) (webhookRow, error) {
	var r webhookRow
	db, err := s.botItemsDB()
	if err != nil {
		return r, err
	}
	err = db.QueryRowContext(ctx, `SELECT hook_id, bot_id, automation_id, created_at FROM webhooks WHERE hook_id = ?`, hookID).
		Scan(&r.HookID, &r.BotID, &r.AutomationID, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return r, botErr("webhook_not_found", "No such webhook")
	}
	return r, err
}

// saveWebhookHook makes (or keeps) the hook a saved automation's webhook rule names.
func (s *runtimeServer) saveWebhookHook(ctx context.Context, hookID, botID, automationID string) error {
	if err := s.editWebhookSecret(hookID, func(e *webhookSecretEntry, ok bool) bool {
		if !ok {
			*e = webhookSecretEntry{Secret: newWebhookSecret(), Generation: 1}
		}
		return true
	}); err != nil {
		return err
	}
	err := s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO webhooks(hook_id, bot_id, automation_id, created_at) VALUES(?, ?, ?, ?)
			ON CONFLICT(hook_id) DO NOTHING`, hookID, botID, automationID, time.Now().UnixMilli())
		return err
	})
	if err == nil {
		s.ensureWebhookListener(ctx)
	}
	return err
}

// dropWebhookHook removes a hook, its calls and its secret.
func (s *runtimeServer) dropWebhookHook(ctx context.Context, hookID string) {
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{`DELETE FROM webhooks WHERE hook_id = ?`, `DELETE FROM webhook_calls WHERE hook_id = ?`, `DELETE FROM webhook_refusals WHERE hook_id = ?`} {
			if _, err := tx.ExecContext(ctx, q, hookID); err != nil {
				return err
			}
		}
		return nil
	})
	_ = s.editWebhookSecret(hookID, func(*webhookSecretEntry, bool) bool { return false })
}

// webhookAutomation is the hook's automation and rule, while it still names this hook.
func (s *runtimeServer) webhookAutomation(ctx context.Context, row webhookRow) (Automation, *webhookTrigger, bool) {
	store := s.catalog.currentStore()
	if store == nil {
		return Automation{}, nil, false
	}
	autos, _, err := loadAutomationSnapshotFromStore(ctx, store)
	if err != nil {
		return Automation{}, nil, false
	}
	for _, a := range autos {
		if a.ID == row.AutomationID {
			if w := a.webhookTrigger(); w != nil && w.hookID() == row.HookID {
				return a, w, true
			}
		}
	}
	return Automation{}, nil, false
}

// ---------- calls ----------

type webhookCall struct {
	CallID         string
	HookID         string
	ReceivedAt     int64
	State          string // started, ignored, unavailable, failed
	Sample         bool
	RunID          string
	Reason         string
	Body           []byte
	SignatureValid bool
}

// recordWebhookCall inserts a new webhook call row (bounded to webhookCallsKept per hook). On
// replay of an existing call_id, ON CONFLICT DO NOTHING preserves the earlier recorded outcome.
func (s *runtimeServer) recordWebhookCall(ctx context.Context, c webhookCall) bool {
	inserted := false
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO webhook_calls(call_id, hook_id, received_at, state, sample, run_id, reason, body, signature_valid)
			VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(call_id) DO NOTHING`,
			c.CallID, c.HookID, c.ReceivedAt, c.State, c.Sample, c.RunID, c.Reason, c.Body, c.SignatureValid)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			inserted = true
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM webhook_calls WHERE hook_id = ? AND call_id NOT IN (SELECT call_id FROM webhook_calls WHERE hook_id = ? ORDER BY received_at DESC LIMIT ?)`,
			c.HookID, c.HookID, webhookCallsKept)
		return err
	})
	return inserted
}

func (s *runtimeServer) updateWebhookCallOutcome(ctx context.Context, callID, matchRunID, state, nextRunID, reason string) {
	if !webhookCallIDText.MatchString(callID) {
		return
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE webhook_calls SET state = ?, run_id = ?, reason = ? WHERE call_id = ? AND run_id = ?`,
			state, nextRunID, reason, callID, matchRunID)
		return err
	})
}

func (s *runtimeServer) stageWebhookCallRetry(ctx context.Context, callID, runID string) bool {
	if !webhookCallIDText.MatchString(callID) || runID == "" {
		return false
	}
	staged := false
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE webhook_calls SET state = 'pending', run_id = ?, reason = '' WHERE call_id = ? AND run_id = '' AND state = 'unavailable'`,
			runID, callID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			staged = true
		}
		return nil
	})
	return staged
}

func (s *runtimeServer) markWebhookCallStarted(ctx context.Context, callID, runID string) {
	if !webhookCallIDText.MatchString(callID) || runID == "" {
		return
	}
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE webhook_calls SET state = 'started', reason = '' WHERE call_id = ? AND run_id = ? AND state = 'pending'`,
			callID, runID)
		return err
	})
}

// settleWebhookCallBeforeDispatch updates an existing webhook_calls row when an accepted webhook's
// run skips or fails before dispatching its prompt, without resurrecting rows already evicted past
// webhookCallsKept.
func (s *runtimeServer) settleWebhookCallBeforeDispatch(ctx context.Context, run AutomationRun, state, reason string) {
	if isAutomationRerun(run) {
		return
	}
	ev := run.webhookEvent()
	if ev == nil || run.ID == "" {
		return
	}
	hook, _ := ev["webhook"].(map[string]any)
	callID, _ := hook["callId"].(string)
	s.updateWebhookCallOutcome(ctx, callID, run.ID, state, run.ID, reason)
}

// countWebhookRefusal counts a refused, over-budget or replayed request in its minute.
func (s *runtimeServer) countWebhookRefusal(ctx context.Context, hookID, kind string) {
	minute := time.Now().Truncate(time.Minute).UnixMilli()
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO webhook_refusals(hook_id, minute, kind, count) VALUES(?, ?, ?, 1)
			ON CONFLICT(hook_id, minute, kind) DO UPDATE SET count = count + 1`, hookID, minute, kind)
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM webhook_refusals WHERE minute < ?`, time.Now().Add(-24*time.Hour).UnixMilli())
		}
		return err
	})
}

// ---------- matching ----------

// webhookValueAt is the value at a dotted path in a JSON body, as text.
func webhookValueAt(doc any, path string) (string, bool) {
	cur := doc
	for _, part := range strings.Split(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[part]
			if !ok {
				return "", false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(v) {
				return "", false
			}
			cur = v[i]
		default:
			return "", false
		}
	}
	switch v := cur.(type) {
	case string:
		return v, true
	case nil:
		return "null", true
	default:
		b, _ := json.Marshal(v)
		return string(b), true
	}
}

// webhookMatches: the call passes the rule's filters (a body that isn't JSON meets only contains=
// and !exists).
func webhookMatches(t webhookTrigger, body []byte) bool {
	var doc any
	isJSON := json.Unmarshal(body, &doc) == nil
	for _, w := range t.Where {
		v, ok := "", false
		if isJSON {
			v, ok = webhookValueAt(doc, w.Path)
		}
		switch w.Op {
		case "exists":
			if !ok {
				return false
			}
		case "!exists":
			if ok {
				return false
			}
		case "=":
			if !ok || v != w.Values[0] {
				return false
			}
		case "!=":
			if ok && v == w.Values[0] {
				return false
			}
		case "in":
			if !ok || !containsFold(w.Values, v) {
				return false
			}
		case "contains":
			if !ok || !strings.Contains(strings.ToLower(v), strings.ToLower(w.Values[0])) {
				return false
			}
		}
	}
	if t.TextContains != "" && !strings.Contains(strings.ToLower(string(body)), strings.ToLower(t.TextContains)) {
		return false
	}
	if t.Subject != "" {
		sub, _ := webhookSubject(t, body)
		if sub != t.Subject {
			return false
		}
	}
	return true
}

func webhookSubject(t webhookTrigger, body []byte) (string, bool) {
	if t.SubjectFrom == "" {
		return "", false
	}
	var doc any
	if json.Unmarshal(body, &doc) != nil {
		return "", false
	}
	return webhookValueAt(doc, t.SubjectFrom)
}

// webhookCallText is what a run quotes of a call: the picked fields, or the start of the body.
func webhookCallText(t webhookTrigger, body []byte) string {
	if len(t.Pick) > 0 {
		var doc any
		if json.Unmarshal(body, &doc) == nil {
			var lines []string
			for _, p := range t.Pick {
				if v, ok := webhookValueAt(doc, p); ok {
					lines = append(lines, p+": "+v)
				}
			}
			return truncateUTF8(strings.Join(lines, "\n"), webhookTextMax)
		}
	}
	return truncateUTF8(string(body), webhookTextMax)
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8ValidTail(s) {
		s = s[:len(s)-1]
	}
	return s
}

func utf8ValidTail(s string) bool { return strings.ToValidUTF8(s, "\x00") == s }
