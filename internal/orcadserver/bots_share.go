package orcadserver

// Local-first bot sharing. Orca publishes a bot package to Orca Cloud and serves it at a link;
// GOrca has no cloud, so the same lifecycle (prepare -> review/publish -> status -> stop ->
// review/view) is backed by a local sanitized snapshot file under the profile
// (`<profile>/bot-shares/<shareId>/<versionId>.json`, mode 0600) and a `file://` URL. That local
// artifact is the explicit transport: anyone who can read that file can copy the bot, exactly as
// anyone with an Orca link can copy the shared bot.
//
// Payload shapes (Orca src/shared/rpc-contract/bots-share-params.ts + mobile
// mobile/src/bots/sharing/bot-share-operations.ts):
//   - bots.share.prepare: {candidate, last?}; candidate = {candidateId, botDigest, blocked,
//     bot{purpose, setupNote?, tools[{id,name,url}], schedules, eventSuggestions}, leftOut,
//     notIncluded, rewritten?, available{soulLines, skills[{name,description,homePath,optInFrom?,
//     optInKey?}], schedules, eventSuggestions, tools[{name,url}], memory[{topic,lines}]},
//     automationIds{schedules,eventSuggestions}, flags[{where,line,kind}]}.
//   - bots.share.view: {files:[{path,text,flags[{line,kind}]}]}.
//   - bots.share.publish: {status:"ok", value:{share{id,url,packageId,name,createdAt,canonical,
//     pinnedVersionId}, version{packageDigest,versionId,publishedAt}}} or an error code.
//   - bots.share.status: {status:"ok", value:[BotOwnedShare]}.
//   - bots.share.stop: {status:"ok", value:bool}.
//   - bots.share.review: {review: BotShareReview|null}.
//
// Secrets/tokens are detected in every included file and in the setup note; a blocked candidate is
// never written to a share artifact and publish refuses with bot_share_secret_found /
// bot_share_note_secret.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

type botShareParams struct {
	BotID            string   `json:"botId"`
	CandidateID      string   `json:"candidateId"`
	Part             string   `json:"part"`
	SetupNote        string   `json:"setupNote"`
	Purpose          string   `json:"purpose"`
	Skills           []string `json:"skills"`
	Tools            []string `json:"tools"`
	Schedules        []string `json:"schedules"`
	EventSuggestions []string `json:"eventSuggestions"`
	Memory           []string `json:"memory"`
	Last             bool     `json:"last"`
	LocalOnly        bool     `json:"localOnly"`
	Link             *struct {
		ShareID           string `json:"shareId"`
		ExpectedVersionID string `json:"expectedVersionId"`
	} `json:"link"`
	// Presence flags let an absent list mean "all of that part" while an explicit empty list
	// means "none", matching Orca's BotSharePrepare.
	hasSkills, hasTools, hasSchedules, hasEvents, hasMemory bool
}

func (p *botShareParams) presentLists(raw json.RawMessage) {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	_, p.hasSkills = m["skills"]
	_, p.hasTools = m["tools"]
	_, p.hasSchedules = m["schedules"]
	_, p.hasEvents = m["eventSuggestions"]
	_, p.hasMemory = m["memory"]
}

func botShareSelected(name string, list []string, present bool) bool {
	if !present {
		return true
	}
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), name) {
			return true
		}
	}
	return false
}

func botSharePackageName(botID string) string {
	return "bot-" + strings.ToLower(strings.ReplaceAll(botID, "-", ""))
}

var (
	botShareSecretAssign = regexp.MustCompile(`(?i)\b(api[_-]?key|secret|token|pass(word)?|credential|private[_-]?key)\b\s*[:=]\s*['"]?[A-Za-z0-9_\-./+=]{4,}`)
	botShareSudo         = regexp.MustCompile(`(?i)\bsudo\b`)
	botSharePipeShell    = regexp.MustCompile(`(?i)\|\s*(sh|bash|zsh)\b`)
	botShareSendsFile    = regexp.MustCompile(`(?i)\b(scp|rsync|curl\s+[^\n]*(-F|-T|--data-binary|--file))\b`)
	botShareHiddenRun    = regexp.MustCompile("[\u200b\u200c\u200d\u2060\ufeff\u202a-\u202e\u2066-\u2069]")
)

func botShareSecretLine(line string) bool {
	if botImportHasSecret([]byte(line)) {
		return true
	}
	if botSecretAssignLike(line) {
		return true
	}
	return false
}

// botSecretAssignLike catches key=value shaped secrets that don't match a well-known token shape.
// It ignores ordinary prose without an assignment.
func botSecretAssignLike(line string) bool {
	if !botShareSecretAssign.MatchString(line) {
		return false
	}
	// Don't flag a statement about a token (e.g. "never save a token") unless a value follows.
	lower := strings.ToLower(line)
	for _, word := range []string{"never ", "do not ", "don't ", "ask for a ", "no token"} {
		if strings.Contains(lower, word) && !strings.ContainsAny(line, "=:") {
			return false
		}
	}
	return true
}

type botShareScanResult struct {
	Text  string
	Flags []map[string]any
}

func scanBotShareText(where, text string) botShareScanResult {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	flags := []map[string]any{}
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		sanitized := line
		if botShareSecretLine(line) {
			flags = append(flags, map[string]any{"where": where, "line": i + 1, "kind": "secret"})
			sanitized = "[secret removed]"
		} else {
			if botShareHiddenRun.MatchString(line) {
				flags = append(flags, map[string]any{"where": where, "line": i + 1, "kind": "hidden-unicode"})
			}
			if botShareSudo.MatchString(line) {
				flags = append(flags, map[string]any{"where": where, "line": i + 1, "kind": "sudo"})
			}
			if botSharePipeShell.MatchString(line) {
				flags = append(flags, map[string]any{"where": where, "line": i + 1, "kind": "pipe-to-shell"})
			}
			if botShareSendsFile.MatchString(line) {
				flags = append(flags, map[string]any{"where": where, "line": i + 1, "kind": "sends-file"})
			}
		}
		out = append(out, sanitized)
	}
	return botShareScanResult{Text: strings.Join(out, "\n"), Flags: flags}
}

func botShareFlagsContainSecret(flags any) bool {
	switch list := flags.(type) {
	case []map[string]any:
		for _, m := range list {
			if fmt.Sprint(m["kind"]) == "secret" {
				return true
			}
		}
	case []any:
		for _, raw := range list {
			if m, ok := raw.(map[string]any); ok && fmt.Sprint(m["kind"]) == "secret" {
				return true
			}
		}
	}
	return false
}

func botShareISO(ms int64) string {
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// ---------- prepare ----------

func (s *runtimeServer) botsSharePrepare(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p botShareParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid share payload")
	}
	p.presentLists(raw)
	if strings.TrimSpace(p.BotID) == "" {
		return nil, botErr("invalid_argument", "Missing bot id")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, p.BotID)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	ws := s.catalog.currentStore().Workspace()
	home, _ := botHomeFromWorkspace(ws, b, root)

	files := map[string]map[string]any{} // path -> {text, flags}
	allFlags := []any{}
	leftOut := []any{}
	skillAvail := []any{}
	memoryAvail := []any{}
	rewritten := []string{}
	selectedSkills := map[string]bool{}
	selectedMemory := map[string]bool{}

	readOne := func(rel string) (string, bool) {
		if home == "" {
			return "", false
		}
		data, rErr := readHomeFile(root, home, rel, 1<<20)
		if rErr != nil {
			return "", false
		}
		scan := scanBotShareText(rel, string(data))
		if botShareFlagsContainSecret(scan.Flags) {
			// Redacted line recorded; the secret itself never enters the candidate content.
			rewritten = append(rewritten, rel)
		}
		fileFlags := make([]any, 0, len(scan.Flags))
		for _, f := range scan.Flags {
			allFlags = append(allFlags, f)
			fileFlags = append(fileFlags, map[string]any{"line": f["line"], "kind": f["kind"]})
		}
		files[rel] = map[string]any{"text": scan.Text, "flags": fileFlags}
		return scan.Text, true
	}

	soulText := ""
	if text, ok := readOne("SOUL.md"); ok {
		soulText = text
	}
	if p.hasMemory && len(p.Memory) > 0 {
		for _, m := range p.Memory {
			m = strings.TrimSpace(strings.TrimSuffix(m, ".md"))
			if m == "" || m == "*" || strings.EqualFold(m, "all") {
				selectedMemory["*"] = true
			} else {
				selectedMemory[m] = true
			}
		}
		if _, ok := readOne("MEMORY.md"); ok {
			memoryAvail = append(memoryAvail, map[string]any{"topic": "MEMORY", "lines": countLines(files["MEMORY.md"]["text"])})
		}
		if home != "" {
			entries, _ := os.ReadDir(filepath.Join(home, "memory"))
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
					continue
				}
				topic := strings.TrimSuffix(e.Name(), ".md")
				if !selectedMemory["*"] && !selectedMemory[topic] {
					continue
				}
				if text, ok := readOne("memory/" + e.Name()); ok {
					memoryAvail = append(memoryAvail, map[string]any{"topic": topic, "lines": countLines(text)})
				}
			}
		}
	}

	if home != "" {
		entries, _ := os.ReadDir(filepath.Join(home, "skills"))
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			name := e.Name()
			if !botShareSelected(name, p.Skills, p.hasSkills) {
				if p.hasSkills {
					leftOut = append(leftOut, map[string]any{"kind": "skill", "name": name, "why": "not included"})
				}
				continue
			}
			if text, ok := readOne("skills/" + name + "/SKILL.md"); ok {
				selectedSkills[name] = true
				desc := skillDescription(text)
				skillAvail = append(skillAvail, map[string]any{"name": name, "description": desc, "homePath": nil})
			} else {
				leftOut = append(leftOut, map[string]any{"kind": "skill", "name": name, "why": "no SKILL.md"})
			}
		}
	}

	// Tools from bots.db (credentials never live there).
	toolAvail := []any{}
	toolList := []any{}
	if db, dbErr := s.botItemsDB(); dbErr == nil {
		if rows, qErr := db.QueryContext(ctx, `SELECT name, kind, url, pending FROM bot_tools WHERE bot_id = ? ORDER BY name`, p.BotID); qErr == nil {
			type toolRow struct {
				name, kind string
				url        sql.NullString
				pending    int
			}
			var toolRows []toolRow
			for rows.Next() {
				var tr toolRow
				if rows.Scan(&tr.name, &tr.kind, &tr.url, &tr.pending) == nil {
					toolRows = append(toolRows, tr)
				}
			}
			rows.Close()
			for _, tr := range toolRows {
				if !botShareSelected(tr.name, p.Tools, p.hasTools) {
					if p.hasTools {
						leftOut = append(leftOut, map[string]any{"kind": "tool", "name": tr.name, "why": "not included"})
					}
					continue
				}
				if tr.pending != 0 {
					leftOut = append(leftOut, map[string]any{"kind": "tool", "name": tr.name, "why": "not approved yet"})
					continue
				}
				url := tr.url.String
				toolAvail = append(toolAvail, map[string]any{"name": tr.name, "url": url})
				toolList = append(toolList, map[string]any{"id": tr.name, "name": tr.name, "url": url})
			}
		}
	}

	purpose := strings.TrimSpace(p.Purpose)
	if purpose == "" {
		purpose, _ = b["specialty"].(string)
	}
	if purpose == "" && strings.TrimSpace(soulText) != "" {
		purpose = soulSpecialty(soulText)
	}
	if r := []rune(purpose); len(r) > 200 {
		purpose = string(r[:200])
	}
	note := strings.TrimSpace(p.SetupNote)
	noteScan := scanBotShareText("bot.json#setupNote", note)
	for _, f := range noteScan.Flags {
		allFlags = append(allFlags, f)
	}
	note = noteScan.Text

	botSummary := map[string]any{
		"purpose": purpose, "tools": toolList, "schedules": []any{}, "eventSuggestions": []any{},
	}
	if note != "" {
		botSummary["setupNote"] = note
	}
	available := map[string]any{
		"soulLines": countLines(soulText), "skills": skillAvail, "schedules": []any{},
		"eventSuggestions": []any{}, "tools": toolAvail, "memory": memoryAvail,
	}
	content := map[string]any{
		"files": files, "bot": botSummary, "available": available,
		"botName": botString(b, "name"), "agent": botString(b, "agent"),
		"purpose": purpose, "setupNote": note, "leftOut": leftOut,
		"rewritten": rewritten, "flags": allFlags,
	}
	digestBytes, _ := json.Marshal(content)
	sum := sha256.Sum256(digestBytes)
	digest := hex.EncodeToString(sum[:])
	candidateID := newBotStateID("cand_")
	candidate := map[string]any{
		"candidateId": candidateID, "botDigest": digest,
		"blocked": botShareFlagsContainSecret(allFlags),
		"bot":     botSummary,
		"leftOut": leftOut, "notIncluded": []any{},
		"rewritten":     rewritten,
		"available":     available,
		"automationIds": map[string]any{"schedules": []any{}, "eventSuggestions": []any{}},
		"flags":         allFlags,
	}
	summaryJSON, _ := json.Marshal(candidate)
	contentJSON, _ := json.Marshal(content)
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_share_candidates(candidate_id, bot_id, summary_json, content_json, created_at) VALUES(?, ?, ?, ?, ?)`,
		candidateID, p.BotID, string(summaryJSON), string(contentJSON), nowMillis()); err != nil {
		return nil, err
	}
	out := map[string]any{"candidate": candidate}
	if p.Last {
		sel := map[string]any{
			"skills": p.Skills, "tools": p.Tools, "schedules": p.Schedules,
			"eventSuggestions": p.EventSuggestions, "memory": p.Memory,
		}
		out["last"] = map[string]any{"selection": sel, "setupNote": note}
	}
	return out, nil
}

func countLines(s any) int {
	text, _ := s.(string)
	if text == "" {
		return 0
	}
	return len(strings.Split(strings.TrimRight(text, "\n"), "\n"))
}

func skillDescription(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(line), "description:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "description:"))
		}
	}
	return ""
}

// ---------- view ----------

func (s *runtimeServer) botsShareView(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p botShareParams
	if json.Unmarshal(raw, &p) != nil || p.CandidateID == "" {
		return nil, botErr("invalid_argument", "Missing candidateId")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var botID, contentJSON string
	err = db.QueryRowContext(ctx, `SELECT bot_id, content_json FROM bot_share_candidates WHERE candidate_id = ?`, p.CandidateID).Scan(&botID, &contentJSON)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && p.BotID != "" && botID != p.BotID) {
		return nil, botErr("bot_share_preview_expired", "This share preview expired; prepare the share again")
	}
	if err != nil {
		return nil, err
	}
	var content struct {
		Files map[string]struct {
			Text  string `json:"text"`
			Flags []any  `json:"flags"`
		} `json:"files"`
	}
	_ = json.Unmarshal([]byte(contentJSON), &content)
	paths := make([]string, 0, len(content.Files))
	for path := range content.Files {
		if botSharePartMatches(p.Part, path) {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	files := make([]any, 0, len(paths))
	for _, path := range paths {
		f := content.Files[path]
		flags := f.Flags
		if flags == nil {
			flags = []any{}
		}
		files = append(files, map[string]any{"path": path, "text": f.Text, "flags": flags})
	}
	return map[string]any{"files": files}, nil
}

func botSharePartMatches(part, path string) bool {
	part = strings.TrimSpace(part)
	switch {
	case part == "":
		return true
	case part == "soul":
		return path == "SOUL.md"
	case strings.HasPrefix(part, "memory:"):
		topic := strings.TrimPrefix(part, "memory:")
		if strings.EqualFold(topic, "memory") || strings.EqualFold(topic, "MEMORY.md") {
			return path == "MEMORY.md" || strings.HasPrefix(path, "memory/")
		}
		return path == "memory/"+topic+".md" || path == "memory/"+topic
	case strings.HasPrefix(part, "skill:"):
		name := strings.TrimPrefix(part, "skill:")
		return strings.HasPrefix(path, "skills/"+name+"/")
	case strings.HasPrefix(path, part):
		return true
	}
	return false
}

// ---------- publish / update ----------

func (s *runtimeServer) botsSharePublish(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p botShareParams
	if len(raw) > 0 && json.Unmarshal(raw, &p) != nil {
		return nil, botErr("invalid_argument", "Invalid share payload")
	}
	if strings.TrimSpace(p.BotID) == "" || strings.TrimSpace(p.CandidateID) == "" {
		return nil, botErr("invalid_argument", "Missing botId or candidateId")
	}
	bots, err := s.readBots(ctx)
	if err != nil {
		return nil, err
	}
	_, b := findBot(bots, p.BotID)
	if b == nil {
		return nil, botErr("not_found", "Bot not found")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var candidateBot, contentJSON string
	err = db.QueryRowContext(ctx, `SELECT bot_id, content_json FROM bot_share_candidates WHERE candidate_id = ?`, p.CandidateID).Scan(&candidateBot, &contentJSON)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && candidateBot != p.BotID) {
		return nil, botErr("bot_share_preview_expired", "This share preview expired; prepare the share again")
	}
	if err != nil {
		return nil, err
	}
	var content map[string]any
	if json.Unmarshal([]byte(contentJSON), &content) != nil {
		return nil, botErr("bot_share_preview_expired", "This share preview could not be read; prepare the share again")
	}
	noteSecretFlagged := false
	if flags, _ := content["flags"].([]any); len(flags) > 0 {
		for _, raw := range flags {
			m, _ := raw.(map[string]any)
			if m == nil || fmt.Sprint(m["kind"]) != "secret" {
				continue
			}
			if fmt.Sprint(m["where"]) != "bot.json#setupNote" {
				return nil, botErr("bot_share_secret_found", "A secret is still in this bot's shared files; remove it before publishing")
			}
			noteSecretFlagged = true
		}
	}
	// A note secret stays blocked until the owner publishes with a clean replacement note.
	if noteSecretFlagged && strings.TrimSpace(p.SetupNote) == "" {
		return nil, botErr("bot_share_note_secret", "The setup note looks like it holds a secret; remove it before publishing")
	}
	// Re-scan the stored (redacted) files as a second line of defence.
	if files, ok := content["files"].(map[string]any); ok {
		for path, rawFile := range files {
			fm, _ := rawFile.(map[string]any)
			text, _ := fm["text"].(string)
			scan := scanBotShareText(path, text)
			if botShareFlagsContainSecret(scan.Flags) {
				return nil, botErr("bot_share_secret_found", "A secret is still in this bot's shared files; remove it before publishing")
			}
		}
	}
	note := p.SetupNote
	if strings.TrimSpace(note) == "" {
		if bot, ok := content["bot"].(map[string]any); ok {
			note, _ = bot["setupNote"].(string)
		}
	}
	noteScan := scanBotShareText("bot.json#setupNote", note)
	if botShareFlagsContainSecret(noteScan.Flags) {
		return nil, botErr("bot_share_note_secret", "The setup note looks like it holds a secret; remove it before publishing")
	}
	note = noteScan.Text
	// Make sure the stored summary reflects the published note.
	if bot, ok := content["bot"].(map[string]any); ok {
		if note != "" {
			bot["setupNote"] = note
		} else {
			delete(bot, "setupNote")
		}
	}
	if noteSecretFlagged {
		if flags, ok := content["flags"].([]any); ok {
			kept := make([]any, 0, len(flags))
			for _, raw := range flags {
				m, _ := raw.(map[string]any)
				if m != nil && fmt.Sprint(m["kind"]) == "secret" && fmt.Sprint(m["where"]) == "bot.json#setupNote" {
					continue
				}
				kept = append(kept, raw)
			}
			content["flags"] = kept
		}
	}
	content["setupNote"] = note
	content["botName"] = botString(b, "name")
	content["publishedAt"] = nowMillis()

	now := nowMillis()
	root, err := s.botsRoot()
	if err != nil {
		return nil, err
	}
	var shareID, name, packageID, displayName string
	var createdAtMS int64
	packageName := botSharePackageName(p.BotID)

	if p.Link != nil && p.Link.ShareID != "" {
		var stoppedAt sql.NullInt64
		var curVersion, curPackage sql.NullString
		err = db.QueryRowContext(ctx, `SELECT name, package_id, version_id, stopped_at, created_at, display_name FROM bot_shares WHERE share_id = ?`, p.Link.ShareID).Scan(&name, &curPackage, &curVersion, &stoppedAt, &createdAtMS, &displayName)
		if errors.Is(err, sql.ErrNoRows) || stoppedAt.Valid {
			return nil, botErr("bot_share_link_stopped", "This link was stopped; publish a new link instead")
		}
		if err != nil {
			return nil, err
		}
		if curVersion.String != p.Link.ExpectedVersionID {
			return nil, botErr("bot_share_link_moved", "This link changed since it was shown; reload it and try again")
		}
		shareID, packageID = p.Link.ShareID, curPackage.String
	} else {
		var existingVersion sql.NullString
		err = db.QueryRowContext(ctx, `SELECT share_id, name, package_id, version_id, created_at, display_name FROM bot_shares WHERE bot_id = ? AND stopped_at IS NULL ORDER BY created_at DESC LIMIT 1`, p.BotID).Scan(&shareID, &name, &packageID, &existingVersion, &createdAtMS, &displayName)
		if errors.Is(err, sql.ErrNoRows) {
			shareID = newBotStateID("share_")
			name = packageName
			packageID = shareID
			createdAtMS = now
			displayName = botString(b, "name")
		} else if err != nil {
			return nil, err
		}
	}

	// Serialize the sanitized snapshot.
	artifactRel := filepath.Join("bot-shares", shareID, "")
	versionID := newBotStateID("ver_")
	artifactPath := filepath.Join(filepath.Dir(root), artifactRel, versionID+".json")
	artifactJSON, _ := json.MarshalIndent(content, "", "  ")
	digestBytes := sha256.Sum256(artifactJSON)
	digest := hex.EncodeToString(digestBytes[:])
	if err := os.MkdirAll(filepath.Dir(artifactPath), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(artifactPath, artifactJSON, 0o600); err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO bot_share_versions(share_id, version_id, digest, artifact_path, candidate_id, published_at) VALUES(?, ?, ?, ?, ?, ?)
		ON CONFLICT(share_id, version_id) DO UPDATE SET digest=excluded.digest, artifact_path=excluded.artifact_path, candidate_id=excluded.candidate_id, published_at=excluded.published_at`,
		shareID, versionID, digest, artifactPath, p.CandidateID, now); err != nil {
		_ = os.Remove(artifactPath)
		return nil, err
	}
	if createdAtMS == 0 {
		createdAtMS = now
	}
	_, err = db.ExecContext(ctx, `INSERT INTO bot_shares(share_id, bot_id, name, package_id, version_id, artifact_path, digest, setup_note, display_name, created_at, updated_at, stopped_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
		ON CONFLICT(share_id) DO UPDATE SET version_id=excluded.version_id, artifact_path=excluded.artifact_path, digest=excluded.digest, setup_note=excluded.setup_note, display_name=excluded.display_name, updated_at=excluded.updated_at, stopped_at=NULL`,
		shareID, p.BotID, name, packageID, versionID, artifactPath, digest, note, displayName, createdAtMS, now)
	if err != nil {
		return nil, err
	}
	share := botOwnedShareMap(shareID, p.BotID, name, packageID, versionID, artifactPath, digest, note, displayName, createdAtMS, now, nil)
	return map[string]any{"status": "ok", "value": map[string]any{
		"share": share,
		"version": map[string]any{
			"versionId": versionID, "packageId": packageID, "packageDigest": digest, "publishedAt": botShareISO(now),
		},
	}}, nil
}

// ---------- status / stop / review ----------

func botOwnedShareMap(shareID, botID, name, packageID, versionID, artifactPath, digest, note, displayName string, createdMS, updatedMS int64, stoppedAt *int64) map[string]any {
	url := ""
	if artifactPath != "" {
		url = "file://" + filepath.ToSlash(artifactPath)
	}
	m := map[string]any{
		"id": shareID, "botId": botID, "url": url, "packageId": packageID, "name": name,
		"createdAt": botShareISO(createdMS), "canonical": true,
	}
	if versionID != "" {
		m["pinnedVersionId"] = versionID
		m["pinnedPublishedAt"] = botShareISO(updatedMS)
		m["pinnedDigest"] = digest
	}
	if displayName != "" {
		m["displayName"] = displayName
	}
	if stoppedAt != nil {
		m["stopped"] = true
	}
	return m
}

func (s *runtimeServer) botsShareStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT share_id, bot_id, name, package_id, version_id, artifact_path, digest, display_name, created_at, updated_at
		FROM bot_shares WHERE stopped_at IS NULL ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]any, 0)
	for rows.Next() {
		var shareID, botID, name, packageID string
		var versionID, artifactPath, digest, displayName sql.NullString
		var createdMS, updatedMS int64
		if rows.Scan(&shareID, &botID, &name, &packageID, &versionID, &artifactPath, &digest, &displayName, &createdMS, &updatedMS) != nil {
			continue
		}
		list = append(list, botOwnedShareMap(shareID, botID, name, packageID, versionID.String, artifactPath.String, digest.String, "", displayName.String, createdMS, updatedMS, nil))
	}
	return map[string]any{"status": "ok", "value": list}, nil
}

func (s *runtimeServer) botsShareStop(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		ShareID string `json:"shareId"`
		BotID   string `json:"botId"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.ShareID) == "" {
		return nil, botErr("invalid_argument", "Missing shareId")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var artifact sql.NullString
	var stoppedAt sql.NullInt64
	err = db.QueryRowContext(ctx, `SELECT artifact_path, stopped_at FROM bot_shares WHERE share_id = ?`, p.ShareID).Scan(&artifact, &stoppedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"status": "ok", "value": false}, nil
	}
	if err != nil {
		return nil, err
	}
	if stoppedAt.Valid {
		return map[string]any{"status": "ok", "value": false}, nil
	}
	// Revoke the local artifact first so a reader can't fetch it after stop reports success.
	if artifact.String != "" {
		_ = os.Remove(artifact.String)
		var versionPaths []string
		if rows, qErr := db.QueryContext(ctx, `SELECT artifact_path FROM bot_share_versions WHERE share_id = ?`, p.ShareID); qErr == nil {
			for rows.Next() {
				var ap string
				if rows.Scan(&ap) == nil {
					versionPaths = append(versionPaths, ap)
				}
			}
			rows.Close()
		}
		for _, ap := range versionPaths {
			_ = os.Remove(ap)
		}
		if artifact.String != "" {
			_ = os.Remove(filepath.Dir(artifact.String))
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE bot_shares SET stopped_at = ?, updated_at = ? WHERE share_id = ?`, nowMillis(), nowMillis(), p.ShareID); err != nil {
		return nil, err
	}
	_, _ = db.ExecContext(ctx, `DELETE FROM bot_share_responses WHERE share_id = ?`, p.ShareID)
	return map[string]any{"status": "ok", "value": true}, nil
}

func (s *runtimeServer) botsShareReview(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := s.itemOwnerCall(ctx, raw); err != nil {
		return nil, err
	}
	var p struct {
		ShareID   string `json:"shareId"`
		VersionID string `json:"versionId"`
	}
	if json.Unmarshal(raw, &p) != nil || strings.TrimSpace(p.ShareID) == "" {
		return nil, botErr("invalid_argument", "Missing shareId")
	}
	db, err := s.botItemsDB()
	if err != nil {
		return nil, err
	}
	var botID, versionID, artifactPath, digest string
	var createdMS, updatedMS int64
	var stoppedAt sql.NullInt64
	var displayName sql.NullString
	err = db.QueryRowContext(ctx, `SELECT bot_id, version_id, artifact_path, digest, display_name, created_at, updated_at, stopped_at FROM bot_shares WHERE share_id = ?`, p.ShareID).
		Scan(&botID, &versionID, &artifactPath, &digest, &displayName, &createdMS, &updatedMS, &stoppedAt)
	if errors.Is(err, sql.ErrNoRows) || stoppedAt.Valid {
		return map[string]any{"review": nil}, nil
	}
	if err != nil {
		return nil, err
	}
	if p.VersionID != "" && p.VersionID != versionID {
		return map[string]any{"review": nil}, nil
	}
	data, readErr := os.ReadFile(artifactPath)
	if readErr != nil {
		return map[string]any{"review": nil}, nil
	}
	var content map[string]any
	if json.Unmarshal(data, &content) != nil {
		return map[string]any{"review": nil}, nil
	}
	botPart, _ := content["bot"].(map[string]any)
	if botPart == nil {
		botPart = map[string]any{}
	}
	avail, _ := content["available"].(map[string]any)
	purpose, _ := botPart["purpose"].(string)
	name, _ := content["botName"].(string)
	if name == "" {
		name = displayName.String
	}
	tools, _ := botPart["tools"].([]any)
	if tools == nil {
		tools = []any{}
	}
	schedules, _ := botPart["schedules"].([]any)
	if schedules == nil {
		schedules = []any{}
	}
	events, _ := botPart["eventSuggestions"].([]any)
	if events == nil {
		events = []any{}
	}
	skills := []any{}
	memory := []any{}
	if avail != nil {
		if list, ok := avail["skills"].([]any); ok {
			for _, rawSkill := range list {
				m, _ := rawSkill.(map[string]any)
				if m != nil {
					skills = append(skills, map[string]any{"name": m["name"]})
				}
			}
		}
		if list, ok := avail["memory"].([]any); ok {
			for _, rawMem := range list {
				m, _ := rawMem.(map[string]any)
				if m != nil {
					memory = append(memory, map[string]any{"topic": m["topic"]})
				}
			}
		}
	}
	reviewBot := map[string]any{
		"name": name, "purpose": purpose, "skills": skills, "tools": tools,
		"connectors": []any{}, "schedules": schedules, "eventSuggestions": events, "memory": memory,
	}
	if note, _ := botPart["setupNote"].(string); note != "" {
		reviewBot["setupNote"] = note
	}
	filesOut := []any{}
	if files, ok := content["files"].(map[string]any); ok {
		paths := make([]string, 0, len(files))
		for path := range files {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			fm, _ := files[path].(map[string]any)
			flags, _ := fm["flags"].([]any)
			if flags == nil {
				flags = []any{}
			}
			text, _ := fm["text"].(string)
			filesOut = append(filesOut, map[string]any{"path": path, "text": text, "flags": flags})
		}
	}
	flags, _ := content["flags"].([]any)
	if flags == nil {
		flags = []any{}
	}
	leftOut, _ := content["leftOut"].([]any)
	if leftOut == nil {
		leftOut = []any{}
	}
	review := map[string]any{
		"reviewId": newBotStateID("rev_"), "shareId": p.ShareID, "versionId": versionID,
		"publisher": "Owner", "publishedAt": botShareISO(updatedMS), "bot": reviewBot,
		"files": filesOut, "flags": flags, "leftOut": leftOut, "avatarDataUrl": nil,
	}
	return map[string]any{"review": review}, nil
}
