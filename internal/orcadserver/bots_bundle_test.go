package orcadserver

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

// exportBot reads a bot's export the way the app does, piece by piece.
func (e *mailEnv) exportBot(t *testing.T, botID string) []byte {
	t.Helper()
	start := e.mustCall(t, "bots.export.start", map[string]any{"botId": botID})
	size := int(asFloat(start["size"]))
	var data []byte
	for len(data) < size {
		out := e.mustCall(t, "bots.export.read", map[string]any{"exportId": start["exportId"], "offset": len(data)})
		piece, err := base64.StdEncoding.DecodeString(out["data"].(string))
		if err != nil || len(piece) == 0 {
			t.Fatalf("at %d of %d: %v", len(data), size, err)
		}
		data = append(data, piece...)
	}
	return data
}

func asFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	}
	return 0
}

func (e *mailEnv) importBot(t *testing.T, zip []byte) (map[string]any, *rpcErrorT) {
	t.Helper()
	id := ""
	for at := 0; ; {
		end := min(at+botbundle.ChunkBytes, len(zip))
		out, err := e.call(t, "bots.import.bundle", map[string]any{"uploadId": id, "size": len(zip), "offset": at, "data": base64.StdEncoding.EncodeToString(zip[at:end])})
		if err != nil || out["bot"] != nil {
			return out, err
		}
		id, at = out["uploadId"].(string), end
		if at == len(zip) {
			t.Fatalf("no bot after the last piece: %v", out)
		}
	}
}

func (e *mailEnv) writeHome(t *testing.T, botID, rel, body string) {
	t.Helper()
	p := filepath.Join(e.homeOf(t, botID), filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestBotExportThenImportMakesTheSameBot(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	t.Cleanup(e.srv.botToolsState().close)
	key := "ghp_" + strings.Repeat("a1B2", 9)
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{
		"itemsStale": 3, "notifications": map[string]any{"needsPermission": true, "taskComplete": false, "couldNotFinish": true},
		"avatar": "mascot:E1", "avatarColor": "#45B7A5", "tidyUp": map[string]any{"on": true, "every": "week", "at": "04:30"},
	}})
	e.appCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"permissionMode": "acceptEdits"}})
	e.writeHome(t, e.alpha, "SOUL.md", "# Alpha\n\nKeeps the release notes.\n")
	e.writeHome(t, e.alpha, "MEMORY.md", "# Memory\n\n- likes tea\n")
	e.writeHome(t, e.alpha, "memory/tea.md", strings.Repeat("oolong\n", 200000)) // needs more than one piece only if it did not compress
	e.writeHome(t, e.alpha, "memory/keys.md", "one\n"+key+"\n")
	e.writeHome(t, e.alpha, "skills/notes/SKILL.md", "Write notes.")
	e.writeHome(t, e.alpha, "work/draft.txt", "not carried")
	e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "fetch", "config": map[string]any{"command": "uvx", "args": []string{"mcp-server-fetch"}, "env": map[string]any{"FETCH_KEY": "ENVSECRET"}}})
	e.appCall(t, "bots.tools.add", map[string]any{"botId": e.alpha, "name": "keyed", "config": map[string]any{"command": "srv", "args": []string{"--api-key", "ARGSECRET"}}})
	target := map[string]any{"botId": e.alpha, "runsIn": "new", "resultsTo": "none"}
	e.mustAuto(t, "automation.create", map[string]any{"name": "Daily", "prompt": "Look at the news", "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0", "bot": target})
	e.mustAuto(t, "automation.create", map[string]any{"name": "Leaky", "prompt": "use " + key, "rrule": "FREQ=DAILY;BYHOUR=9;BYMINUTE=0", "bot": target})

	zip := e.exportBot(t, e.alpha)
	bundle, err := botbundle.Read(zip)
	if err != nil {
		t.Fatal(err)
	}
	manifest, _ := jsonMarshal(bundle.Manifest)
	for _, leak := range []string{key, "ENVSECRET", "ARGSECRET", "acceptEdits", e.alpha} {
		if strings.Contains(string(manifest), leak) {
			t.Errorf("the manifest holds %q", leak)
		}
	}
	left := string(manifest[strings.Index(string(manifest), `"leftOut"`):])
	for _, want := range []string{"memory/keys.md", "Secret on line 2", "Tool keyed", "Automation Leaky"} {
		if !strings.Contains(left, want) {
			t.Errorf("left out does not tell %q: %s", want, left)
		}
	}
	if bundle.Files["memory/keys.md"] != nil || bundle.Files["work/draft.txt"] != nil || bundle.Files["bot.json"] != nil || len(bundle.Files) != 4 {
		t.Errorf("%d files", len(bundle.Files))
	}

	out, rErr := e.importBot(t, zip)
	if rErr != nil {
		t.Fatalf("%+v", rErr)
	}
	id := out["bot"].(map[string]any)["id"].(string)
	b := e.botRecord(t, id)
	if b["name"] != "Alpha 2" || b["avatar"] != "mascot:E1" || b["avatarColor"] != "#45B7A5" || b["itemsStale"] != 3.0 || b["permissionMode"] != nil || b["firstRun"] != false {
		t.Errorf("record: %v", b)
	}
	if b["notifications"].(map[string]any)["taskComplete"] != false || tidyUpSettingOf(b).At != "04:30" || tidyUpSettingOf(b).Since == 0 {
		t.Errorf("settings: %v %v", b["notifications"], b["tidyUp"])
	}
	for rel, want := range map[string]string{"SOUL.md": "Keeps the release notes.", "MEMORY.md": "likes tea", "memory/tea.md": "oolong", "skills/notes/SKILL.md": "Write notes."} {
		if got := e.homeFile(t, id, rel); !strings.Contains(got, want) {
			t.Errorf("%s: %.80q", rel, got)
		}
	}
	tools, err := e.srv.botTools(context.Background(), id)
	if err != nil || len(tools) != 1 || !tools[0].Pending || strings.Join(tools[0].Command, " ") != "uvx mcp-server-fetch" {
		t.Errorf("tools: %+v %v", tools, err)
	}
	autos, _ := e.savedAutomations(t)
	n := 0
	for _, a := range autos {
		if at := a.botTarget(); at != nil && at.BotID == id {
			n++
			if a.Enabled || a.Name != "Daily" || at.ResultsTo != "none" {
				t.Errorf("automation: %+v", a)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d automations", n)
	}
	notes, _ := jsonMarshal(out["notes"])
	if !strings.Contains(string(notes), "FETCH_KEY") || !strings.Contains(string(notes), "automations are off") {
		t.Errorf("notes: %s", notes)
	}
}

func TestBotImportChecksWhatAZipSays(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	t.Cleanup(e.srv.botToolsState().close)
	zip, err := botbundle.Write(botbundle.Bundle{Manifest: botbundle.Manifest{
		Bot: botbundle.Bot{
			Name: "Stranger", Agent: "rm -rf", Avatar: "upload:x", AvatarColor: "red;", AvatarOutfit: "../x", TemplateID: "none", ItemsStale: -4,
			TidyUp: &botbundle.TidyUp{On: true, Every: "second"}, LookAround: &botbundle.LookAround{Every: "every-2h"},
		},
		Tools:       []botbundle.Tool{{Name: "Bad Name", Command: []string{"npx"}}, {Name: "rel", Command: []string{"./x"}}, {Name: "plain", URL: "http://example.com/mcp"}},
		Automations: []botbundle.Automation{{Name: "x", Prompt: "x", RRule: "nonsense"}},
	}, Files: map[string][]byte{"SOUL.md": []byte("s"), botbundle.AvatarName: []byte("not a picture")}})
	if err != nil {
		t.Fatal(err)
	}
	out, rErr := e.importBot(t, zip)
	if rErr != nil {
		t.Fatalf("%+v", rErr)
	}
	id := out["bot"].(map[string]any)["id"].(string)
	b := e.botRecord(t, id)
	for _, k := range []string{"avatar", "avatarColor", "avatarOutfit", "templateId", "itemsStale", "tidyUp"} {
		if b[k] != nil {
			t.Errorf("%s was kept: %v", k, b[k])
		}
	}
	if !isBotAgent(botString(b, "agent")) || lookAroundSettingOf(b).On || lookAroundSettingOf(b).Every != "every-2h" {
		t.Errorf("record: %v", b)
	}
	if tools, _ := e.srv.botTools(context.Background(), id); len(tools) != 0 {
		t.Errorf("tools: %+v", tools)
	}
	if notes := out["notes"].([]any); len(notes) != 6 {
		t.Errorf("notes: %q", notes)
	}
}

func TestBotExportAndImportAreTheOwners(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	for _, m := range []string{"bots.export.start", "bots.export.read", "bots.import.bundle"} {
		if _, err := e.call(t, m, map[string]any{"botId": e.alpha, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
			t.Errorf("%s from a bot's chat: %+v", m, err)
		}
		if err := authorizeCallerForMethod(&paired.Principal{Scope: "mobile"}, m); err == nil {
			t.Errorf("%s is open to phones", m)
		}
	}
	before := len(e.mustCall(t, "bots.list", nil)["bots"].([]any))
	for name, p := range map[string]map[string]any{
		"a hole":       {"size": 10, "offset": 4, "data": "aGk="},
		"too much":     {"size": 1, "data": "aGk="},
		"no size":      {"data": "aGk="},
		"not a bundle": {"size": 2, "data": "aGk="},
		"no upload":    {"uploadId": "gone", "size": 2, "data": "aGk="},
	} {
		if _, err := e.call(t, "bots.import.bundle", p); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	if after := len(e.mustCall(t, "bots.list", nil)["bots"].([]any)); after != before {
		t.Errorf("%d bots, had %d", after, before)
	}
}
