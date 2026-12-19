package orcadserver

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

type botsTestEnv struct {
	srv      *runtimeServer
	orcaHome string // stands in for ~/.orca
	candRoot string
}

// setupBotsTestServer imports a fake Orca profile whose documents are docs (domain -> JSON) into a
// temp GOrca profile. Nothing outside t.TempDir() is read or written.
func setupBotsTestServer(t *testing.T, docs map[string]string, beforeOpen func(candRoot string)) *botsTestEnv {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("ORCA_USER_DATA_PATH", t.TempDir())
	srcRoot := t.TempDir()
	candRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(srcRoot, "profiles", "local-default"), 0o700); err != nil {
		t.Fatal(err)
	}
	idx := `{"schemaVersion":1,"activeProfileId":"local-default","profiles":[{"id":"local-default","name":"Default","kind":"local","createdAt":1700000000000,"updatedAt":1700000000000,"lastOpenedAt":1700000000000,"avatar":{"kind":"initials","initials":"DE","color":"neutral"}}]}`
	if err := os.WriteFile(filepath.Join(srcRoot, "orca-profile-index.json"), []byte(idx), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(srcRoot, "profiles", "local-default", "profile-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA user_version=3;`,
		`CREATE TABLE profile_state_meta (key TEXT PRIMARY KEY NOT NULL, value TEXT NOT NULL);`,
		`CREATE TABLE profile_state_documents (domain TEXT PRIMARY KEY NOT NULL, payload TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs_meta (domain TEXT PRIMARY KEY NOT NULL, presence TEXT NOT NULL, domain_version INTEGER NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL, content_hash TEXT NOT NULL);`,
		`CREATE TABLE profile_state_automation_runs (run_id TEXT PRIMARY KEY NOT NULL, ordinal INTEGER NOT NULL, payload TEXT NOT NULL, content_hash TEXT NOT NULL, revision INTEGER NOT NULL, updated_at INTEGER NOT NULL);`,
		`INSERT INTO profile_state_meta(key, value) VALUES ('profile_id', 'local-default'), ('revision', '3');`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	all := map[string]string{
		"repos": `[]`, "projects": `[]`, "projectHostSetups": `[]`, "projectGroups": `[]`,
		"folderWorkspaces": `[]`, "worktreeMeta": `{}`, "workspaceSession": `{}`,
		"workspaceSessionsByHostId": `{}`, "remoteLayoutSnapshots": `{}`,
		"settings": `{"theme":"dark"}`,
	}
	for k, v := range docs {
		all[k] = v
	}
	for k, v := range all {
		sum := sha256.Sum256([]byte(v))
		if _, err := db.Exec(`INSERT INTO profile_state_documents(domain,payload,domain_version,revision,updated_at,content_hash) VALUES(?,?,1,3,1700000000000,?)`, k, v, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}
	emptyHash := sha256.Sum256([]byte("[]"))
	if _, err := db.Exec(`INSERT INTO profile_state_automation_runs_meta(domain,presence,domain_version,revision,updated_at,content_hash) VALUES('automationRuns','absent',1,3,1700000000000,?)`, hex.EncodeToString(emptyHash[:])); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	_ = db.Close()
	if _, err := profile.ImportFromOrcaSource(context.Background(), profile.ImportOptions{SourceRoot: srcRoot, CandidateRoot: candRoot}); err != nil {
		t.Fatalf("ImportFromOrcaSource: %v", err)
	}
	if beforeOpen != nil {
		beforeOpen(candRoot)
	}
	cat, err := openCandidateCatalog(context.Background(), candRoot, "", RunOptions{})
	if err != nil {
		t.Fatalf("openCandidateCatalog: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	srv := &runtimeServer{id: "rt-bots", root: candRoot, catalog: cat}
	srv.catalog.server = srv
	registerBotAccessServer(srv)
	orcaHome := filepath.Join(t.TempDir(), ".orca")
	srv.orcaHomeOverride = orcaHome
	// bots.db is closed once the bot work is done: Windows can't delete a temp folder holding an open file.
	t.Cleanup(func() {
		srv.itemsDBMu.Lock()
		defer srv.itemsDBMu.Unlock()
		if srv.itemsDB != nil {
			_ = srv.itemsDB.Close()
			srv.itemsDB = nil
		}
	})
	// Bot work still running (a turn's end, a timeout) finishes before the temp folders go.
	t.Cleanup(func() { waitBotWork(t, srv) })
	// Registered last, so it runs first-after-work: Windows cannot delete a bots.db still open.
	t.Cleanup(func() {
		srv.itemsDBMu.Lock()
		defer srv.itemsDBMu.Unlock()
		if srv.itemsDB != nil {
			_ = srv.itemsDB.Close()
			srv.itemsDB = nil
		}
	})
	return &botsTestEnv{srv: srv, orcaHome: orcaHome, candRoot: candRoot}
}

func (e *botsTestEnv) call(t *testing.T, method string, params any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	raw, _ := json.Marshal(params)
	out, rpcErr, handled := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{ID: "1", Method: method, Params: raw})
	if !handled {
		t.Fatalf("%s not handled", method)
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: result is not an object: %s", method, b)
	}
	return m, nil
}

func (e *botsTestEnv) mustCall(t *testing.T, method string, params any) map[string]any {
	t.Helper()
	out, rpcErr := e.call(t, method, params)
	if rpcErr != nil {
		t.Fatalf("%s: %s %s", method, rpcErr.Code, rpcErr.Message)
	}
	return out
}

func (e *botsTestEnv) wantErr(t *testing.T, method string, params any, code string) {
	t.Helper()
	_, rpcErr := e.call(t, method, params)
	if rpcErr == nil || rpcErr.Code != code {
		t.Fatalf("%s: want error %s, got %+v", method, code, rpcErr)
	}
}

const botsOn = `{"theme":"dark","gorcaBotsEnabled":true}`

func TestBotsGuardOffRefusesWritesAndAnswersEmptyReads(t *testing.T) {
	e := setupBotsTestServer(t, nil, nil)
	list := e.mustCall(t, "bots.list", nil)
	if list["botsEnabled"] != false || len(list["bots"].([]any)) != 0 {
		t.Fatalf("bots.list with bots off: %v", list)
	}
	for _, m := range []string{"bots.create", "bots.update", "bots.delete", "bots.import.orca", "bots.chat.open", "bots.groups.send", "bots.memory.forget"} {
		e.wantErr(t, m, map[string]any{"name": "x", "botId": "x"}, "bots_disabled")
	}
	if out := e.mustCall(t, "bots.groups.list", nil); len(out["groups"].([]any)) != 0 {
		t.Fatalf("groups.list: %v", out)
	}
	// Orca's own botsEnabled does not turn GOrca's bots on.
	e2 := setupBotsTestServer(t, map[string]string{"settings": `{"botsEnabled":true}`}, nil)
	e2.wantErr(t, "bots.create", map[string]any{"name": "x"}, "bots_disabled")
}

func TestBotsMobileStubShapes(t *testing.T) {
	installAgentBinaries(t, "claude", "codex", "omp")
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	for m, stub := range botsMobileReadStubs {
		want := stub()
		got := e.mustCall(t, m, map[string]any{"botId": "b"})
		for k, v := range want {
			gv, ok := got[k]
			if !ok {
				t.Fatalf("%s: missing key %q in %v", m, k, got)
			}
			switch v.(type) {
			case []any:
				if _, ok := gv.([]any); !ok {
					t.Fatalf("%s.%s: want array, got %T", m, k, gv)
				}
			case map[string]any:
				if _, ok := gv.(map[string]any); !ok {
					t.Fatalf("%s.%s: want object, got %T", m, k, gv)
				}
			}
		}
		if _, ok := got["ok"]; ok && m != "bots.access.list" {
			t.Fatalf("%s: a read stub must not answer ok", m)
		}
	}
	for m := range botsMobileWriteStubs {
		e.wantErr(t, m, map[string]any{"botId": "b"}, "not_supported_yet")
	}
	for m := range botsMobileNotFoundReads {
		e.wantErr(t, m, map[string]any{"botId": "b"}, "not_found")
	}
	choices := e.mustCall(t, "bots.agentChoices", nil)
	if got := choices["agents"].([]any); len(got) != 3 || got[0] != "claude" || got[1] != "codex" || got[2] != "omp" {
		t.Fatalf("agentChoices: %v", choices)
	}
}

func TestBotsAgentChoicesIncludePermissionModesPerAgent(t *testing.T) {
	installAgentBinaries(t, "claude", "codex", "omp")
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	choices := e.mustCall(t, "bots.agentChoices", nil)
	if choices["defaultAgent"] != "claude" {
		t.Fatalf("defaultAgent: %v", choices["defaultAgent"])
	}
	byAgent, ok := choices["permissionModes"].(map[string]any)
	if !ok {
		t.Fatalf("permissionModes missing or not an object: %v", choices)
	}
	want := map[string][]string{
		"claude": {"default", "acceptEdits", "plan", "fullAccess"},
		"codex":  {"default", "acceptEdits", "plan"},
		"omp":    {"default", "acceptEdits", "plan"},
	}
	for agent, wantModes := range want {
		got := anyStrings(byAgent[agent])
		if strings.Join(got, ",") != strings.Join(wantModes, ",") {
			t.Errorf("%s permissionModes = %v, want %v", agent, got, wantModes)
		}
	}
	// Existing shape stays: newChatAgents is an array of {agent} objects.
	chatAgents, ok := choices["newChatAgents"].([]any)
	if !ok || len(chatAgents) != 3 {
		t.Fatalf("newChatAgents: %v", choices["newChatAgents"])
	}
	if a, _ := chatAgents[2].(map[string]any); a["agent"] != "omp" {
		t.Fatalf("newChatAgents[2]: %v", chatAgents[2])
	}
}

func TestBotsPermissionModesPerAgent(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	for _, agent := range []string{"claude", "codex", "omp"} {
		for _, mode := range []string{"default", "acceptEdits", "plan"} {
			out := e.mustCall(t, "bots.create", map[string]any{"name": agent + "-" + mode, "agent": agent, "permissionMode": mode})
			bot := out["bot"].(map[string]any)
			if bot["agent"] != agent || bot["permissionMode"] != mode {
				t.Fatalf("created %s/%s: %v", agent, mode, bot)
			}
		}
	}
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Full", "agent": "claude", "permissionMode": "fullAccess"})["bot"].(map[string]any)
	id := b["id"].(string)
	if b["permissionMode"] != "fullAccess" {
		t.Fatalf("claude fullAccess: %v", b)
	}
	for _, agent := range []string{"codex", "omp"} {
		e.wantErr(t, "bots.create", map[string]any{"name": "No " + agent, "agent": agent, "permissionMode": "fullAccess"}, "invalid_argument")
	}
	// Switching from an agent that offers fullAccess to one that does not needs an explicit mode.
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"agent": "omp"}}, "invalid_argument")
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"agent": "omp", "permissionMode": "default"}})
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "fullAccess"}}, "invalid_argument")
	for _, tc := range []struct {
		agent, mode string
		ok          bool
	}{
		{"claude", "fullAccess", true},
		{"codex", "fullAccess", false},
		{"omp", "fullAccess", false},
		{"omp", "default", true},
		{"unknown", "default", false},
	} {
		if got := validBotPermissionModeFor(tc.agent, tc.mode); got != tc.ok {
			t.Errorf("validBotPermissionModeFor(%q, %q) = %v, want %v", tc.agent, tc.mode, got, tc.ok)
		}
		if got := validBotOption(tc.agent, "permissionMode", tc.mode); got != tc.ok {
			t.Errorf("validBotOption(%q, permissionMode, %q) = %v, want %v", tc.agent, tc.mode, got, tc.ok)
		}
	}
}

func TestEveryExtensionBotsMethodIsDispatched(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	for method, want := range extensionPermissionTable {
		if got := permissionForMethod(method); got != want {
			t.Errorf("permissionForMethod(%q) = %q, want %q", method, got, want)
		}
		if !strings.HasPrefix(method, "bots.") {
			continue
		}
		_, rpcErr, handled := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{Method: method, Params: json.RawMessage(`{}`)})
		if !handled {
			t.Errorf("extension method %s is not dispatched by dispatchBotsDomain", method)
		}
		if rpcErr != nil && rpcErr.Code == "not_supported_yet" {
			t.Errorf("extension method %s falls through to not_supported_yet", method)
		}
	}
}

func TestBotsCreateUpdateDelete(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	root, err := e.srv.botsRoot()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(root, e.candRoot) {
		t.Fatalf("bots root %s is not under the GOrca profile %s", root, e.candRoot)
	}
	created := e.mustCall(t, "bots.create", map[string]any{"name": "Helper", "purpose": "Reviews pull requests.", "extra": "dropped"})
	bot := created["bot"].(map[string]any)
	id := bot["id"].(string)
	if bot["agent"] != "claude" || bot["paused"] != false || bot["extra"] != nil || bot["folder"] != "helper" {
		t.Fatalf("created bot: %v", bot)
	}
	home := filepath.Join(root, "helper")
	for _, f := range []string{"SOUL.md", "MEMORY.md", "AGENTS.md", "CLAUDE.md", "bot.json", "memory"} {
		if _, err := os.Lstat(filepath.Join(home, f)); err != nil {
			t.Fatalf("home is missing %s: %v", f, err)
		}
	}
	ws := e.srv.catalog.currentStore().Workspace()
	var fwPath, groupID string
	for _, fw := range ws.FolderWorkspaces {
		if fw.ID == bot["folderWorkspaceId"] {
			fwPath, groupID = fw.FolderPath, fw.ProjectGroupID
		}
	}
	if !samePath(fwPath, home) || groupID == "" {
		t.Fatalf("folder workspace: path=%q group=%q", fwPath, groupID)
	}
	roster := e.mustCall(t, "bots.roster", nil)["bots"].([]any)
	if len(roster) != 1 || roster[0].(map[string]any)["specialty"] != "Reviews pull requests." {
		t.Fatalf("roster: %v", roster)
	}
	unnamed := e.mustCall(t, "bots.create", map[string]any{})["bot"].(map[string]any)
	if unnamed["name"] != "New bot" {
		t.Fatalf("unnamed bot: %v", unnamed["name"])
	}
	e.wantErr(t, "bots.create", map[string]any{"name": "helper"}, "bot_name_taken")
	e.wantErr(t, "bots.create", map[string]any{"name": "G", "agent": "gemini"}, "invalid_argument")
	e.wantErr(t, "bots.create", map[string]any{"name": "bad\x07name"}, "invalid_argument")
	e.wantErr(t, "bots.create", map[string]any{"name": strings.Repeat("a", 65)}, "invalid_argument")

	upd := e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"name": "Reviewer", "agent": "codex"}})
	if upd["bot"].(map[string]any)["name"] != "Reviewer" {
		t.Fatalf("update: %v", upd)
	}
	meta, _ := os.ReadFile(filepath.Join(home, "bot.json"))
	if !strings.Contains(string(meta), `"Reviewer"`) || !strings.Contains(string(meta), `"codex"`) {
		t.Fatalf("bot.json not rewritten: %s", meta)
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"folder": "x"}}, "invalid_argument")
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"name": "New bot"}}, "bot_name_taken")

	if out := e.mustCall(t, "bots.delete", map[string]any{"botId": id, "deleteFolder": true}); out["deleted"] != true {
		t.Fatalf("delete: %v", out)
	}
	if _, err := os.Lstat(home); !os.IsNotExist(err) {
		t.Fatalf("home still there after delete: %v", err)
	}
	for _, fw := range e.srv.catalog.currentStore().Workspace().FolderWorkspaces {
		if fw.ID == bot["folderWorkspaceId"] {
			t.Fatal("folder workspace left behind")
		}
	}
	if n := len(e.mustCall(t, "bots.list", nil)["bots"].([]any)); n != 1 {
		t.Fatalf("want 1 bot left, got %d", n)
	}
}

// snapshotTree records every entry under root: file hashes, link targets and modes.
func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, _ := os.Readlink(p)
			out[rel] = "link:" + target
		case info.IsDir():
			out[rel] = "dir:" + info.Mode().String()
		default:
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			out[rel] = info.Mode().String() + ":" + info.ModTime().String() + ":" + hex.EncodeToString(sum[:])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestBotsOrcaImportNeverWritesOrcaAndCopiesOnlySafeFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixtures need a Unix filesystem")
	}
	// The Orca side: a bot home under the fake ~/.orca/bots with secrets, generated files and links.
	fakeOrca := filepath.Join(t.TempDir(), ".orca")
	orcaHome := filepath.Join(fakeOrca, "bots", "old-helper")
	files := map[string]string{
		"SOUL.md":                   "# Old Helper\n\nTriages issues.\n",
		"MEMORY.md":                 "# Memory\n\n- 2026-01-01 owner likes short replies\n",
		"memory/notes.md":           "notes\n",
		"memory/journal/2026-12.md": "- closed #1\n",
		"skills/triage/SKILL.md":    "# triage\n",
		"tools.json":                `{"servers":[{"url":"https://x"}]}`,
		"bot.json":                  `{"id":"orca-bot-1"}`,
		"AGENTS.md":                 "orca generated\n",
		"CLAUDE.md":                 "@AGENTS.md\n",
		".env":                      "SECRET=1\n",
		"credentials/slack.json":    `{"token":"xoxb"}`,
		"memory/api-token.md":       "tok\n",
		"skills/triage/key.pem":     "-----BEGIN-----\n",
		"skills/triage/id_rsa":      "x\n",
		"skills/triage/.npmrc":      "//registry:_authToken=x\n",
		"skills/triage/.netrc":      "machine x\n",
		"skills/triage/.pypirc":     "[pypi]\n",
		"skills/triage/cert.p12":    "x",
		"skills/triage/kubeconfig":  "apiVersion: v1\n",
		"skills/triage/notes.md":    "use ghp_abcdefghijklmnopqrstuvwxyz0123 here\n",
		"memory/aws.md":             "key AKIAABCDEFGHIJKLMNOP\n",
		"memory/pk.md":              "-----BEGIN OPENSSH PRIVATE KEY-----\n",
		"memory/kebab.md":           "uses task-management-skill and risk-assessment-checklist\n",
	}
	for rel, data := range files {
		p := filepath.Join(orcaHome, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(orcaHome, "memory", "linked-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(orcaHome, "memory", "linked.md")); err != nil {
		t.Fatal(err)
	}

	orcaBot := map[string]any{
		"id": "orca-bot-1", "name": "Old Helper", "hostId": "local", "folder": "old-helper",
		"folderWorkspaceId": "fw-orca", "agent": "claude", "avatar": nil, "paused": false,
		"notifications": map[string]any{"needsPermission": true, "taskComplete": true, "couldNotFinish": true},
		"members":       []any{}, "slack": nil, "linear": nil, "github": nil,
		"chatSessionId": "orca-chat-1", "chatAgent": "claude",
		"handedPairedWorkspaces": []any{map[string]any{"environmentId": "e", "worktreeId": "w"}},
		"futureOrcaField":        "kept",
		"permissionMode":         "bypassPermissions",
		"createdAt":              1, "updatedAt": 1,
	}
	botsJSON, _ := json.Marshal([]any{orcaBot})
	fwJSON, _ := json.Marshal([]any{map[string]any{"id": "fw-orca", "name": "Old Helper", "folderPath": orcaHome, "projectGroupId": "pg-orca"}})
	docs := map[string]string{"settings": botsOn, "bots": string(botsJSON), "folderWorkspaces": string(fwJSON)}

	// An Orca chat session imported with the profile, in the bot's Orca home.
	writeImportedSession := func(candRoot string) {
		db, err := sql.Open("sqlite", filepath.Join(candRoot, "agent-session-domain.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		rec := `{"agent":"claude","title":"Old chat","location":{"workspaceId":"fw-orca"}}`
		for _, q := range []string{
			`CREATE TABLE agent_session_records (session_id TEXT PRIMARY KEY, record_json TEXT NOT NULL)`,
			`INSERT INTO agent_session_records VALUES ('orca-chat-1', '` + rec + `')`,
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
	}
	e := setupBotsTestServer(t, docs, writeImportedSession)
	e.srv.orcaHomeOverride = fakeOrca
	before := snapshotTree(t, fakeOrca)

	// The imported record is imported and paused, with Orca's ids gone and its other fields kept.
	list := e.mustCall(t, "bots.list", nil)["bots"].([]any)
	if len(list) != 1 {
		t.Fatalf("bots.list: %v", list)
	}
	b := list[0].(map[string]any)
	if b["status"] != "imported" || b["paused"] != true || b["importedFolder"] != "old-helper" || b["futureOrcaField"] != "kept" {
		t.Fatalf("imported bot not normalized: %v", b)
	}
	for _, k := range []string{"chatSessionId", "chatAgent", "handedPairedWorkspaces", "folderWorkspaceId", "permissionMode"} {
		if _, ok := b[k]; ok {
			t.Fatalf("imported bot still has %s: %v", k, b)
		}
	}
	e.wantErr(t, "bots.chat.open", map[string]any{"botId": "orca-bot-1"}, "bot_imported_needs_home")
	e.wantErr(t, "bots.update", map[string]any{"botId": "orca-bot-1", "updates": map[string]any{"paused": false}}, "bot_imported_needs_home")

	// The imported Orca session is history only.
	replaceSessionManager(t, e.srv)
	if e.srv.agentSessions.sessions["orca-chat-1"] == nil {
		t.Fatal("imported session not loaded")
	}
	body, _ := json.Marshal("hello")
	if _, rpcErr := e.srv.agentSessions.submitTurn(context.Background(), "orca-chat-1", body, ""); rpcErr == nil || rpcErr.Code != "session_read_only_imported" {
		t.Fatalf("send to an imported Orca session: %+v", rpcErr)
	}

	// Import Orca bots: copy only the soul, memory notes and skills.
	out := e.mustCall(t, "bots.import.orca", map[string]any{"botId": "orca-bot-1"})
	var copied []string
	for _, c := range out["copied"].([]any) {
		copied = append(copied, c.(string))
	}
	sort.Strings(copied)
	want := []string{"MEMORY.md", "SOUL.md", "memory/journal/2026-12.md", "memory/kebab.md", "memory/notes.md", "skills/triage/SKILL.md"}
	if strings.Join(copied, ",") != strings.Join(want, ",") {
		t.Fatalf("copied %v, want %v", copied, want)
	}
	skipped := strings.Join(func() []string {
		var s []string
		for _, x := range out["skipped"].([]any) {
			s = append(s, x.(string))
		}
		return s
	}(), ",")
	for _, w := range []string{
		"memory/linked-dir (link)", "memory/linked.md (link)", "tools.json", "bot.json",
		"skills/triage/id_rsa", "skills/triage/.npmrc", "skills/triage/.netrc", "skills/triage/.pypirc",
		"skills/triage/cert.p12", "skills/triage/kubeconfig",
		"skills/triage/notes.md (looks like it holds a secret)", "memory/aws.md (looks like it holds a secret)",
		"memory/pk.md (looks like it holds a secret)",
	} {
		if !strings.Contains(skipped, w) {
			t.Fatalf("skipped %q does not list %q", skipped, w)
		}
	}
	nb := out["bot"].(map[string]any)
	if nb["paused"] != true || nb["status"] != nil {
		t.Fatalf("imported bot after import: %v", nb)
	}
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, nb["folder"].(string))
	got := snapshotTree(t, home)
	allowed := map[string]bool{
		".": true, "SOUL.md": true, "MEMORY.md": true, "AGENTS.md": true, "CLAUDE.md": true, "bot.json": true,
		"memory": true, "memory/journal": true, "memory/journal/2026-12.md": true, "memory/notes.md": true, "memory/kebab.md": true,
		"skills": true, "skills/triage": true, "skills/triage/SKILL.md": true,
	}
	for rel, v := range got {
		if !allowed[filepath.ToSlash(rel)] {
			t.Fatalf("GOrca home has unexpected %s", rel)
		}
		if strings.HasPrefix(v, "link:") {
			t.Fatalf("GOrca home has a link %s", rel)
		}
	}
	soul, _ := os.ReadFile(filepath.Join(home, "SOUL.md"))
	agents, _ := os.ReadFile(filepath.Join(home, "AGENTS.md"))
	if string(soul) != files["SOUL.md"] || string(agents) == files["AGENTS.md"] {
		t.Fatalf("soul copied=%q, AGENTS.md regenerated=%v", soul, string(agents) != files["AGENTS.md"])
	}
	if out := e.mustCall(t, "bots.chat.open", map[string]any{"botId": "orca-bot-1"}); out["sessionId"] == "" {
		t.Fatalf("chat.open after import: %v", out)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": "orca-bot-1", "updates": map[string]any{"paused": false}})

	// Deleting with its folder removes the GOrca home only.
	e.mustCall(t, "bots.delete", map[string]any{"botId": "orca-bot-1", "deleteFolder": true})

	after := snapshotTree(t, fakeOrca)
	if len(before) != len(after) {
		t.Fatalf("Orca tree changed: %d entries before, %d after", len(before), len(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("Orca tree changed at %s: %q -> %q", k, v, after[k])
		}
	}
}

func TestBotsOldGOrcaStubRecordIsTreatedAsImported(t *testing.T) {
	// Earlier GOrca builds saved {"bots":[...]} with free-form records and no home.
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": `{"bots":[{"id":"bot_abc","name":"Stub"}]}`}, nil)
	b := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if b["status"] != "imported" || b["paused"] != true {
		t.Fatalf("stub record: %v", b)
	}
	e.wantErr(t, "bots.import.orca", map[string]any{"botId": "bot_abc"}, "not_found")
}

func TestBotHomeRefusesOutsideRootAndSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixtures need a Unix filesystem")
	}
	root := filepath.Join(t.TempDir(), "bots")
	if err := os.MkdirAll(filepath.Join(root, "ok"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := assertBotOwnsHome(root, filepath.Join(root, "ok"), "b1"); err != nil {
		t.Fatalf("plain home refused: %v", err)
	}
	if err := assertBotOwnsHome(root, t.TempDir(), "b1"); !errors.Is(err, errBotHomeOutsideRoot) {
		t.Fatalf("outside home: %v", err)
	}
	if err := assertBotOwnsHome(root, root, "b1"); !errors.Is(err, errBotHomeOutsideRoot) {
		t.Fatalf("the root itself: %v", err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	if err := assertBotOwnsHome(root, filepath.Join(root, "linked"), "b1"); err == nil {
		t.Fatal("symlinked home accepted")
	}
	if err := os.WriteFile(filepath.Join(root, "ok", "bot.json"), []byte(`{"id":"other"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := assertBotOwnsHome(root, filepath.Join(root, "ok"), "b1"); !errors.Is(err, errBotFolderNotOwned) {
		t.Fatalf("another bot's home: %v", err)
	}
	// A planted link at a generated file is replaced, never written through.
	home := filepath.Join(root, "ok2")
	_ = os.MkdirAll(home, 0o700)
	target := filepath.Join(outside, "victim")
	_ = os.WriteFile(target, []byte("keep"), 0o600)
	if err := os.Symlink(target, filepath.Join(home, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := writeHomeFile(root, home, "AGENTS.md", []byte("new"), false); !errors.Is(err, errBotHomeSymlink) {
		t.Fatalf("write through link: %v", err)
	}
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Fatalf("link target changed: %q", data)
	}
	if err := os.Symlink(outside, filepath.Join(home, "memory")); err != nil {
		t.Fatal(err)
	}
	if err := writeHomeFile(root, home, "memory/x.md", []byte("x"), false); !errors.Is(err, errBotHomeSymlink) {
		t.Fatalf("write into linked folder: %v", err)
	}
}

func TestBotSessionCLIPointsAtGOrcaLauncher(t *testing.T) {
	// Bot chats are agent sessions; the CLI their shell runs must be GOrca's launcher.
	launcher := filepath.Join(t.TempDir(), "cli", "bin", "orca")
	env, _ := BuildChildProcessEnv(ChildEnvParams{
		StructuredSession: true,
		LauncherPath:      launcher,
		ExtraEnv:          map[string]string{"ORCA_CLI_COMMAND": "/Applications/Orca.app/Contents/Resources/bin/orca"},
	})
	if env["ORCA_CLI_COMMAND"] != launcher {
		t.Fatalf("ORCA_CLI_COMMAND = %q, want %q", env["ORCA_CLI_COMMAND"], launcher)
	}
}

// Every bots.* method the catalog lets a phone call has an answer: built, an empty read, a
// not-found read or a refusing write. None falls through to the old {"ok":true} default.
func TestBotsEveryMobileMethodIsCovered(t *testing.T) {
	built := map[string]bool{
		"bots.list": true, "bots.roster": true, "bots.agentChoices": true, "bots.asks": true, "bots.chats": true,
		"bots.request.outcome": true, "bots.avatar.read": true,
		"bots.access.list": true, "bots.share.status": true, "bots.share.view": true,
		"bots.chatTree": true, "bots.chats.own": true, "bots.chats.search": true, "bots.chats.unseen": true,
	}
	for m := range botsBuiltWrites {
		built[m] = true
	}
	for m := range botItemMethods {
		built[m] = true
	}
	for m := range botGroupMethods {
		built[m] = true
	}
	for m := range botConnectorMethods {
		built[m] = true
	}
	for _, m := range []string{
		"bots.memory.forget", "bots.memory.edit", "bots.memory.history", "bots.memory.undo", "bots.tidyUp.get", "bots.tidyUp.now", "bots.tidyUp.undo",
		"bots.activity", "bots.suggest", "bots.suggestions.start", "bots.suggestions.dismiss", "bots.upNext.seen", "bots.upNext.unseen",
		"bots.lookAround.lookNow", "bots.lookAround.set",
		"bots.tools.list", "bots.tools.problems", "bots.tools.cancelProblems", "bots.tools.add", "bots.tools.update",
		"bots.tools.remove", "bots.tools.details", "bots.tools.context", "bots.tools.connect", "bots.tools.finishSignIn",
		"bots.tools.signInStatus", "bots.tools.setHostMcpServers", "bots.import.sources",
		"bots.skillProjects.scan",
	} {
		built[m] = true
	}
	for m, meta := range baselineRPCCatalog {
		if !strings.HasPrefix(m, "bots.") || !meta.MobileAllow {
			continue
		}
		_, read := botsMobileReadStubs[m]
		if !read && !botsMobileWriteStubs[m] && !botsMobileNotFoundReads[m] && !built[m] && !botsRemovedMethod(m) {
			t.Errorf("mobile-allowed %s has no stub", m)
		}
	}
	for m := range botsMobileWriteStubs {
		if _, read := botsMobileReadStubs[m]; read {
			t.Errorf("%s is both a read and a write stub", m)
		}
	}
}

func TestBotsGOrcaBotLosingItsFolderWorkspaceIsNotImported(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	ctx := context.Background()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Keeper"})["bot"].(map[string]any)
	id := bot["id"].(string)
	// Give it a chat id, as P2 will, then remove its folder workspace the way any folder goes.
	if err := e.srv.mutateBotDomains(ctx, func(d *botDomains) error {
		_, b := findBot(d.Bots, id)
		b["chatSessionId"] = "sess_keep"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, rpcErr, _ := e.srv.catalog.removeFolderWorkspaceByID(ctx, bot["folderWorkspaceId"].(string)); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	got := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if got["status"] != "home_missing" || got["paused"] != false || got["chatSessionId"] != "sess_keep" || got["importedFolder"] != nil {
		t.Fatalf("GOrca bot without its folder workspace: %v", got)
	}
	e.wantErr(t, "bots.chat.open", map[string]any{"botId": id}, "bot_home_missing")
	out := e.mustCall(t, "bots.home.restore", map[string]any{"botId": id})
	if out["restored"] != "existing" {
		t.Fatalf("restore: %v", out)
	}
	got = e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if got["status"] != nil || got["chatSessionId"] != "sess_keep" {
		t.Fatalf("after restore: %v", got)
	}
}

func TestBotsPermissionModeAndAgentAllowlists(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	for _, mode := range []string{"bypassPermissions", "yolo", "full-access", "dontAsk", "anything"} {
		e.wantErr(t, "bots.create", map[string]any{"name": "M " + mode, "permissionMode": mode}, "invalid_argument")
	}
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Planner", "permissionMode": "plan"})["bot"].(map[string]any)
	id := b["id"].(string)
	for _, mode := range []string{"default", "acceptEdits", "plan"} {
		e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": mode}})
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"permissionMode": "bypassPermissions"}}, "invalid_argument")
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"agent": "gemini"}}, "invalid_argument")
}

func TestBotsConcurrentCreatesWithOneName(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	errs := make(chan *orcarpc.RPCError, 4)
	for i := 0; i < 4; i++ {
		go func() {
			raw, _ := json.Marshal(map[string]any{"name": "Twin"})
			_, rpcErr, _ := e.srv.dispatchBotsDomain(context.Background(), localrpc.Request{Method: "bots.create", Params: raw})
			errs <- rpcErr
		}()
	}
	ok, taken := 0, 0
	for i := 0; i < 4; i++ {
		switch err := <-errs; {
		case err == nil:
			ok++
		case err.Code == "bot_name_taken":
			taken++
		default:
			t.Fatalf("unexpected error %+v", err)
		}
	}
	if ok != 1 || taken != 3 {
		t.Fatalf("ok=%d taken=%d", ok, taken)
	}
	entries, _ := os.ReadDir(func() string { r, _ := e.srv.botsRoot(); return r }())
	if len(entries) != 1 {
		t.Fatalf("want one home folder, got %d", len(entries))
	}
}

func TestBotsUnknownMethodsNeverAnswerOK(t *testing.T) {
	e := setupBotsTestServer(t, nil, nil)
	e.wantErr(t, "bots.somethingNew", nil, "method_not_found")
	e2 := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	e2.wantErr(t, "bots.somethingNew", nil, "method_not_found")
}

func TestBotsDeleteNeedsItsOwnBotJSON(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Owned"})["bot"].(map[string]any)
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, b["folder"].(string))
	if err := os.Remove(filepath.Join(home, "bot.json")); err != nil {
		t.Fatal(err)
	}
	e.wantErr(t, "bots.delete", map[string]any{"botId": b["id"], "deleteFolder": true}, "bot_folder_not_owned")
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("home removed without its bot.json: %v", err)
	}
	if n := len(e.mustCall(t, "bots.list", nil)["bots"].([]any)); n != 1 {
		t.Fatalf("record removed after a refused delete: %d", n)
	}
}

func TestBotHomeWritesStayInsideTheHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixtures need a Unix filesystem")
	}
	root := filepath.Join(t.TempDir(), "bots")
	home := filepath.Join(root, "h")
	if err := os.MkdirAll(filepath.Join(home, "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, "skills", "x")); err != nil {
		t.Fatal(err)
	}
	if err := writeHomeFile(root, home, "skills/x/SKILL.md", []byte("x"), false); !errors.Is(err, errBotHomeSymlink) {
		t.Fatalf("write into a linked skill folder: %v", err)
	}
	// Even past the link checks, the home's os.Root refuses a path that leaves it.
	r, err := openBotHomeRoot(root, home)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if f, err := r.OpenFile("skills/x/evil.md", os.O_WRONLY|os.O_CREATE, 0o600); err == nil {
		_ = f.Close()
		t.Fatal("os.Root let a write leave the home")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("something was written outside: %v", entries)
	}
	// Leftover temp files from an interrupted write are cleared.
	_ = os.MkdirAll(filepath.Join(home, "memory"), 0o700)
	for _, p := range []string{filepath.Join(home, ".gorca-bot-old"), filepath.Join(home, "memory", ".gorca-bot-old")} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeBotHome(root, home, botRecord{"id": "b", "name": "B"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(home, ".gorca-bot-old"), filepath.Join(home, "memory", ".gorca-bot-old")} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("temp file %s left behind", p)
		}
	}
	// Reads stop at their limit.
	big := make([]byte, 2048)
	_ = os.WriteFile(filepath.Join(home, "big.md"), big, 0o600)
	if _, err := readRootFile(r, "big.md", 1024); err == nil {
		t.Fatal("oversize read accepted")
	}
}

func TestOrcaFoldersRefuseAgentsAndTerminals(t *testing.T) {
	e := setupBotsTestServer(t, nil, nil)
	orcaBot := filepath.Join(e.srv.orcaHomeOverride, "bots", "old")
	if err := os.MkdirAll(orcaBot, 0o700); err != nil {
		t.Fatal(err)
	}
	// A session whose extra folder is Orca's is refused, like one running in Orca's folder.
	replaceSessionManager(t, e.srv)
	m := e.srv.agentSessions
	m.mu.Lock()
	m.sessions["sess_adddir"] = &persistedAgentSession{
		SessionID: "sess_adddir", Agent: "claude", WorktreePath: t.TempDir(), AddDirs: []string{orcaBot},
		Status: "idle", Fence: 1, Epoch: "ep_x", DetailByItemID: map[string]string{}, PendingPrompts: map[string]*pendingPromptState{}, Receipts: map[string]operationReceipt{},
	}
	m.mu.Unlock()
	body, _ := json.Marshal("hi")
	if _, rpcErr := m.submitTurn(context.Background(), "sess_adddir", body, ""); rpcErr == nil || rpcErr.Code != "session_read_only_imported" {
		t.Fatalf("addDir under Orca: %+v", rpcErr)
	}
	tm := &terminals{server: e.srv}
	if _, rpcErr := tm.createLocked(context.Background(), orcarpc.TerminalCreateParams{Cwd: orcaBot}, e.srv.catalog, "", "", nil); rpcErr == nil || rpcErr.Code != "folder_read_only_imported" {
		t.Fatalf("terminal in an Orca bot home: %+v", rpcErr)
	}
}

func TestBotImportSecretScanHasWordBoundaries(t *testing.T) {
	clean := []string{
		"uses task-management-skill and risk-assessment-checklist",
		"the desk-organizer-tool-kit-v2 plan",
		"a box-xoxo-greeting and an inbox-xoxp-like word",
		"set the password field in the form",
		"KAKIAABCDEFGHIJKLMNOPQ is not a key",
		"see the docs at sk-learn and my_sk_live_example",
	}
	for _, s := range clean {
		if botImportHasSecret([]byte(s)) {
			t.Errorf("false positive: %q", s)
		}
	}
	secret := []string{
		"key: sk-proj-abcdefghijklmnopqrstuvwxyz012345",
		"sk-ant-api03-abcdefghijklmnopqrstuvwx",
		"STRIPE=sk_live_abcdefghijklmnopqrst",
		"rk_live_abcdefghijklmnopqrst",
		"token ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"xoxb-123456789012-abcdefghij",
		"xapp-1-A0123456789-abcdefghij",
		"AKIAABCDEFGHIJKLMNOP",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U",
		"password=hunter2222",
		"API_KEY: abcdef123456",
		"-----BEGIN RSA PRIVATE KEY-----",
	}
	for _, s := range secret {
		if !botImportHasSecret([]byte(s)) {
			t.Errorf("missed secret: %q", s)
		}
	}
}

func TestBotsMarkerPointingOutsideTheRootIsNotTrusted(t *testing.T) {
	recs, _ := json.Marshal([]any{
		map[string]any{"id": "copied", "name": "Copied", "folder": "x", "folderWorkspaceId": "fw-out", "homeOrigin": "gorca", "agent": "claude", "paused": false},
		map[string]any{"id": "odd", "name": "Odd", "folder": "../escape", "homeOrigin": "gorca", "agent": "claude", "paused": false},
	})
	fws, _ := json.Marshal([]any{map[string]any{"id": "fw-out", "name": "x", "folderPath": filepath.Join(t.TempDir(), ".orca", "bots", "x")}})
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": string(recs), "folderWorkspaces": string(fws)}, nil)
	for _, raw := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
		b := raw.(map[string]any)
		if b["status"] != "imported" || b["paused"] != true {
			t.Fatalf("a marked record pointing outside the bots root must be imported: %v", b)
		}
	}
}

func TestBotsMarkedBotWithNoHomeLeftIsHomeMissing(t *testing.T) {
	// GOrca's own record whose folder workspace and folder are both gone.
	recs, _ := json.Marshal([]any{
		map[string]any{
			"id": "mine", "name": "Mine", "folder": "mine", "folderWorkspaceId": "fw-gone", "homeOrigin": "gorca",
			"agent": "claude", "paused": false, "chatSessionId": "sess_keep",
		},
	})
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": string(recs)}, nil)
	b := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if b["status"] != "home_missing" || b["paused"] != false || b["chatSessionId"] != "sess_keep" || b["importedFolder"] != nil {
		t.Fatalf("marked bot with nothing left: %v", b)
	}
	out := e.mustCall(t, "bots.home.restore", map[string]any{"botId": "mine"})
	if out["restored"] != "new" {
		t.Fatalf("restore: %v", out)
	}
	b = e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if b["status"] != nil || b["chatSessionId"] != "sess_keep" {
		t.Fatalf("after restore: %v", b)
	}
	root, _ := e.srv.botsRoot()
	if _, err := os.Stat(filepath.Join(root, b["folder"].(string), "SOUL.md")); err != nil {
		t.Fatalf("new home not written: %v", err)
	}
}

func TestRootErrMapsEscapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink fixtures need a Unix filesystem")
	}
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "f"), filepath.Join(dir, "lnk")); err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, name := range []string{"out/new.md", "lnk"} {
		_, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE, 0o600)
		if err == nil {
			t.Fatalf("%s: os.Root allowed an escape", name)
		}
		if !errors.Is(rootErr(err), errBotHomeSymlink) {
			t.Fatalf("%s: rootErr(%v) does not map to the link error on this Go", name, err)
		}
	}
	if err := r.MkdirAll("out/deeper", 0o700); err == nil || !errors.Is(rootErr(err), errBotHomeSymlink) {
		t.Fatalf("MkdirAll through a link: %v", err)
	}
}

func TestRemoveTempFilesLeavesSkillsAlone(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bots")
	home := filepath.Join(root, "h")
	keep := filepath.Join(home, "skills", "a", ".gorca-bot-mine")
	if err := os.MkdirAll(filepath.Dir(keep), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeBotHome(root, home, botRecord{"id": "b", "name": "B"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("a file under skills/ was removed: %v", err)
	}
}
