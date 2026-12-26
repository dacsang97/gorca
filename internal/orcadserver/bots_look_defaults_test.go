package orcadserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// lookOnInRecord saves Look around as on in a bot's record, the way an import, a copied profile
// folder or a bot saved before the consent mark would have it.
func lookOnInRecord(t *testing.T, srv *runtimeServer, botID string) {
	t.Helper()
	if err := srv.mutateBotDomainsLocked(context.Background(), func(d *botDomains) error {
		i, cur := findBot(d.Bots, botID)
		if i < 0 {
			t.Fatalf("no bot %s", botID)
		}
		next := cloneBot(cur)
		next["lookAround"] = map[string]any{"on": true, "every": "mornings", "weekdaysOnly": false, "since": 1}
		d.Bots[i] = next
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func listedLookAround(t *testing.T, e interface {
	mustCall(*testing.T, string, any) map[string]any
}, botID string,
) map[string]any {
	t.Helper()
	for _, b := range e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any) {
		if row := b.(map[string]any); row["id"] == botID {
			la, _ := row["lookAround"].(map[string]any)
			return la
		}
	}
	t.Fatalf("bot %s not listed", botID)
	return nil
}

// finishLook ends the look a bot has running, as its agent saying nothing would.
func finishLook(t *testing.T, e *mailEnv, botID string) {
	t.Helper()
	ctx := context.Background()
	var sid string
	waitFor(t, "the look's chat", func() bool {
		st := e.srv.lookStateOf(ctx, botID)
		sid = st.RunningSession.String
		return st.RunningSession.Valid && sid != "starting" && len(e.sendsTo(sid)) == 1
	})
	e.claude(sid, claudeInit, claudeResult(botQuietMarker, "l1"))
	waitFor(t, "the look to end", func() bool { return !e.srv.lookStateOf(ctx, botID).RunningSession.Valid })
}

func TestNewBotsHaveLookAroundOffOnEveryAgentAndPath(t *testing.T) {
	withTestedOmp(t, "19.8.12")
	e := newMailEnv(t)
	ctx := context.Background()
	if bottemplates.Find("pr-review") == nil {
		t.Fatal("the template this test uses is gone")
	}
	for _, agent := range botAgents {
		for _, template := range []string{"", "pr-review"} {
			name := fmt.Sprintf("Fresh %s %s", agent, template)
			params := map[string]any{
				"name": name, "agent": agent,
				// What a hostile or sloppy client might add: ignored, never taken as a setting.
				"lookAround": map[string]any{"on": true}, "lookAroundOn": true,
			}
			if template != "" {
				params["templateId"] = template
			}
			made := e.mustCall(t, "bots.create", params)["bot"].(map[string]any)
			id := made["id"].(string)
			if _, has := made["lookAround"]; has {
				t.Errorf("%s: the new record carries lookAround: %v", name, made["lookAround"])
			}
			b := mustBot(t, e, id)
			if lookAroundSettingOf(b).On || e.srv.lookAroundEffective(b).On || e.srv.lookConsentHas(id) {
				t.Errorf("%s: on", name)
			}
			if la := listedLookAround(t, e.botsTestEnv, id); la["on"] != false {
				t.Errorf("%s: listed %v", name, la)
			}
			if up := e.mustCall(t, "bots.activity", map[string]any{"botId": id})["upNext"]; up != nil {
				t.Errorf("%s: Up next while off: %v", name, up)
			}
		}
	}
	// A tick at a slot of every preset starts nothing for them.
	day := time.Now().AddDate(0, 0, 1)
	e.srv.tickLookArounds(ctx, time.Date(day.Year(), day.Month(), day.Day(), 8, 30, 0, 0, day.Location()))
	db, _ := e.srv.botItemsDB()
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM bot_look_runs`).Scan(&n)
	if n != 0 {
		t.Errorf("%d looks started for bots that never turned it on", n)
	}
}

// The consent mark: a record that says on, with no mark made here, is off.
func TestALookNeedsTheOwnersMarkOnThisComputer(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	lookOnInRecord(t, e.srv, e.alpha)
	b := mustBot(t, e, e.alpha)
	if !lookAroundSettingOf(b).On || e.srv.lookAroundEffective(b).On {
		t.Fatal("a saved-on record without the mark acts as on")
	}
	la := listedLookAround(t, e.botsTestEnv, e.alpha)
	if la["on"] != false {
		t.Fatalf("listed as %v", la)
	}
	list := e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any)
	for _, row := range list {
		if row.(map[string]any)["id"] == e.alpha && row.(map[string]any)["lookAroundNeedsTurningOn"] != true {
			t.Fatalf("the list does not say to turn it on: %v", row)
		}
	}
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.alpha}); out["refused"] != "off" {
		t.Fatalf("look now without the mark: %+v", out)
	}
	if out := e.mustCall(t, "bots.activity", map[string]any{"botId": e.alpha}); out["upNext"] != nil {
		t.Fatalf("Up next without the mark: %+v", out)
	}
	// The scheduled look of a slot after it was saved: nothing starts.
	day := time.Now().AddDate(0, 0, 2)
	e.srv.tickLookArounds(ctx, time.Date(day.Year(), day.Month(), day.Day(), 8, 30, 0, 0, day.Location()))
	if st := e.srv.lookStateOf(ctx, e.alpha); st.RunningSession.Valid || st.LastSlot != 0 {
		t.Fatalf("the tick started a look: %+v", st)
	}
	// The owner turns it on once more: now it is on, and the mark exists outside the profile.
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"lookAround": map[string]any{"on": true}}})
	if !e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("not on after turning it on")
	}
	path, _ := e.srv.lookConsentPath()
	if path == "" || strings.HasPrefix(path, e.srv.root) {
		t.Fatalf("the mark's file %q is not outside the profile folder %q", path, e.srv.root)
	}
	if raw, _ := os.ReadFile(path); strings.Contains(string(raw), "mornings") || !strings.Contains(string(raw), e.alpha) {
		t.Fatalf("mark file: %s", raw)
	}
	// Off takes the mark back; a record saved on, restored from a backup, is off again.
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "off": true})
	if e.srv.lookConsentHas(e.alpha) {
		t.Fatal("the mark outlived turning it off")
	}
	lookOnInRecord(t, e.srv, e.alpha)
	if e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("a restored record is on")
	}
	// A mark made for another profile folder, or another bot, does not stand for this one.
	if err := e.srv.lookConsentGrant(e.beta); err != nil {
		t.Fatal(err)
	}
	if e.srv.lookConsentHas(e.alpha) {
		t.Fatal("beta's mark stands for alpha")
	}
	other := &runtimeServer{root: t.TempDir()}
	if other.lookConsentHas(e.beta) {
		t.Fatal("a mark of this profile stands in a copy of it")
	}
	// Deleting the bot takes its mark.
	e.mustCall(t, "bots.delete", map[string]any{"botId": e.beta})
	waitFor(t, "the mark to go", func() bool { return !e.srv.lookConsentHas(e.beta) })
}

// Every way a bot can arrive with Look around on arrives off.
func TestImportedBotsArriveWithLookAroundOff(t *testing.T) {
	on := map[string]any{"on": true, "every": "every-2h", "weekdaysOnly": false, "focus": "everything"}
	rec := func(id, name string, extra map[string]any) map[string]any {
		b := map[string]any{
			"id": id, "name": name, "hostId": "local", "agent": "claude", "avatar": nil, "paused": false,
			"notifications": map[string]any{"needsPermission": true, "taskComplete": true, "couldNotFinish": true},
			"members":       []any{}, "slack": nil, "linear": nil, "github": nil,
			"createdAt": 1, "updatedAt": 1, "lookAround": on,
		}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	orcaBot := rec("orca-1", "From Orca", map[string]any{"folder": "from-orca", "folderWorkspaceId": "fw-1"})
	gorcaBot := rec("gorca-1", "From GOrca", map[string]any{botHomeOriginKey: "gorca", "folder": "from-gorca"})
	for name, payload := range map[string][]any{"a list": {orcaBot, gorcaBot}} {
		raw, _ := json.Marshal(payload)
		e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": string(raw)}, nil)
		for _, id := range []string{"orca-1", "gorca-1"} {
			b, _ := e.srv.resolveAutomationBot(context.Background(), id)
			if b == nil {
				t.Fatalf("%s: no bot %s", name, id)
			}
			if _, has := b["lookAround"]; has {
				t.Errorf("%s: %s kept lookAround through the import: %v", name, id, b["lookAround"])
			}
			if la := listedLookAround(t, e, id); la["on"] != false {
				t.Errorf("%s: %s listed as %v", name, id, la)
			}
		}
	}
	// The wrapped form of earlier builds.
	raw, _ := json.Marshal(map[string]any{"bots": []any{orcaBot, gorcaBot}})
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": string(raw)}, nil)
	for _, id := range []string{"orca-1", "gorca-1"} {
		b, _ := e.srv.resolveAutomationBot(context.Background(), id)
		if b == nil {
			t.Fatalf("wrapped: no bot %s", id)
		}
		if _, has := b["lookAround"]; has {
			t.Errorf("wrapped: %s kept lookAround: %v", id, b["lookAround"])
		}
	}
}

// A profile folder copied to this computer after the import step (so nothing scrubbed it), or a
// bot imported by an earlier build, carries `on` and no mark here: off, until its owner says.
func TestACopiedProfileFolderHasLookAroundOff(t *testing.T) {
	on := map[string]any{"on": true, "every": "every-4h", "weekdaysOnly": true}
	b := map[string]any{
		"id": "copied-1", "name": "Copied", "hostId": "local", "agent": "omp", "avatar": nil, "paused": false,
		"notifications": map[string]any{}, "members": []any{}, "slack": nil, "linear": nil, "github": nil,
		"createdAt": 1, "updatedAt": 1, "lookAround": on, botHomeOriginKey: "gorca", "folder": "copied",
	}
	raw, _ := json.Marshal([]any{b})
	// After the import step, as a copy of the folder puts it there.
	plant := func(candRoot string) {
		db, err := sql.Open("sqlite", filepath.Join(candRoot, "profiles", "local-default", "profile-state.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`UPDATE profile_state_documents SET payload = ? WHERE domain = 'bots'`, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn, "bots": `[]`}, plant)
	got, _ := e.srv.resolveAutomationBot(context.Background(), "copied-1")
	if got == nil {
		t.Fatal("the copied bot is not there")
	}
	if !lookAroundSettingOf(got).On {
		t.Fatalf("the fixture lost its on: %v", got["lookAround"])
	}
	if e.srv.lookAroundEffective(got).On {
		t.Fatal("a copied profile folder looks")
	}
	if la := listedLookAround(t, e, "copied-1"); la["on"] != false {
		t.Fatalf("listed as %v", la)
	}
	day := time.Now().AddDate(0, 0, 2)
	e.srv.tickLookArounds(context.Background(), time.Date(day.Year(), day.Month(), day.Day(), 8, 30, 0, 0, day.Location()))
	if st := e.srv.lookStateOf(context.Background(), "copied-1"); st.RunningSession.Valid || st.LastSlot != 0 {
		t.Fatalf("the copy looked: %+v", st)
	}
	// Orca's record, once imported, has no setting to carry into the new home.
	next := cloneBot(got)
	if normalizeImportedBot(next); next["lookAround"] != nil {
		t.Fatalf("normalizeImportedBot kept it: %v", next["lookAround"])
	}
}

// Only the owner, here, turns it on: not a turn nobody started (mail, an automation).
func TestAnUnattendedTurnCannotTurnLookAroundOn(t *testing.T) {
	e := newMailEnv(t)
	e.m.mu.Lock()
	rec := e.m.sessions[e.alphaHome]
	rec.ActiveTurnID, rec.Bot.UnattendedTurn = "turn_mail", "turn_mail"
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.lookAround.set", map[string]any{"on": true, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "owner_not_present" {
		t.Fatalf("an unattended turn turned it on: %+v", err)
	}
	if e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("on")
	}
	// Turning it off is always allowed.
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true})
	if _, err := e.call(t, "bots.lookAround.set", map[string]any{"off": true, "callerToolToken": "tt_alpha"}); err != nil {
		t.Fatalf("turning it off from an unattended turn: %+v", err)
	}
	if e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("still on")
	}
	// The owner's own turn in the chat may.
	e.m.mu.Lock()
	rec.Bot.UnattendedTurn = ""
	e.m.mu.Unlock()
	if _, err := e.call(t, "bots.lookAround.set", map[string]any{"on": true, "callerToolToken": "tt_alpha"}); err != nil {
		t.Fatalf("the owner asking in the chat: %+v", err)
	}
}

func TestLookLimits(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	if lookAroundRunTimeout != 10*time.Minute || lookAroundScheduledPerDay != 12 || lookAroundNowPerBotPerDay != 3 || lookAroundStagger != time.Minute || lookAroundAutoOffAfter != 10 {
		t.Fatal("the cost limits changed")
	}
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true})
	db, _ := e.srv.botItemsDB()
	insert := func(bot, kind string, n int, failed any) {
		for range n {
			if _, err := db.Exec(`INSERT INTO bot_look_runs(bot_id, started_at, kind, failed) VALUES(?, ?, ?, ?)`, bot, time.Now().UnixMilli(), kind, failed); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Look now: 3 a day for a bot; another bot is not held by it.
	insert(e.alpha, "now", 3, 0)
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.alpha}); out["refused"] != "now_limit" {
		t.Fatalf("a fourth look now: %+v", out)
	}
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.beta, "on": true})
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.beta}); out["started"] != true {
		t.Fatalf("beta's look now: %+v", out)
	}
	finishLook(t, e, e.beta)
	// Scheduled: 12 a day for the profile, counted over all bots.
	insert(e.beta, "slot", 12, 0)
	if r := e.srv.lookLimitRefusal(ctx, e.alpha, "slot"); r != "daily_limit" {
		t.Fatalf("the 13th scheduled look: %q", r)
	}
	if r := e.srv.lookLimitRefusal(ctx, e.alpha, "now"); r != "now_limit" {
		t.Fatalf("now: %q", r)
	}
	// Yesterday's looks do not count.
	if _, err := db.Exec(`UPDATE bot_look_runs SET started_at = ?`, time.Now().Add(-26*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if r := e.srv.lookLimitRefusal(ctx, e.alpha, "slot"); r != "" {
		t.Fatalf("a new day: %q", r)
	}
}

func TestScheduledLooksStartOneAMinute(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	for _, id := range []string{e.alpha, e.beta} {
		e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": id, "on": true, "everyDay": true, "every": "mornings"})
	}
	at := time.Now()
	slot := time.Date(at.Year(), at.Month(), at.Day()+1, 8, 0, 0, 0, at.Location())
	started := func() int {
		n := 0
		for _, id := range []string{e.alpha, e.beta} {
			if e.srv.lookStateOf(ctx, id).LastSlot > 0 {
				n++
			}
		}
		return n
	}
	e.srv.tickLookArounds(ctx, slot.Add(30*time.Second))
	if started() != 1 {
		t.Fatalf("%d looks started in one tick", started())
	}
	first := e.alpha
	if e.srv.lookStateOf(ctx, e.beta).LastSlot > 0 {
		first = e.beta
	}
	finishLook(t, e, first)
	e.srv.tickLookArounds(ctx, slot.Add(40*time.Second)) // 10 s later: not yet
	if started() != 1 {
		t.Fatalf("a second look started 10 s after the first")
	}
	e.srv.tickLookArounds(ctx, slot.Add(95*time.Second)) // a minute on
	if started() != 2 {
		t.Fatalf("the second bot's look did not start a minute on (%d)", started())
	}
	second := e.alpha
	if first == e.alpha {
		second = e.beta
	}
	finishLook(t, e, second)
}

func TestLookAroundTurnsItselfOffAfterTenFailuresInARow(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true})
	db, _ := e.srv.botItemsDB()
	fail := func() {
		if _, err := db.Exec(`INSERT INTO bot_look_runs(bot_id, started_at, kind, failed) VALUES(?, ?, 'now', NULL)`, e.alpha, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
		e.srv.noteLookRun(ctx, e.alpha, true)
	}
	for range lookAroundAutoOffAfter - 1 {
		fail()
	}
	if !e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("off after 9 failures")
	}
	// A success in between starts the count over.
	if _, err := db.Exec(`INSERT INTO bot_look_runs(bot_id, started_at, kind, failed) VALUES(?, ?, 'now', NULL)`, e.alpha, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	e.srv.noteLookRun(ctx, e.alpha, false)
	fail()
	if !e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("off though a look succeeded in between")
	}
	for range lookAroundAutoOffAfter - 1 {
		fail()
	}
	b := mustBot(t, e, e.alpha)
	if e.srv.lookAroundEffective(b).On || lookAroundSettingOf(b).On || e.srv.lookConsentHas(e.alpha) {
		t.Fatalf("still on after %d failures in a row: %v", lookAroundAutoOffAfter, b["lookAround"])
	}
	if st := e.srv.lookStateOf(ctx, e.alpha); !strings.Contains(st.Error.String, "turned itself off") {
		t.Fatalf("no notice: %+v", st)
	}
	if la := e.mustCall(t, "bots.activity", map[string]any{"botId": e.alpha})["lookAround"].(map[string]any); la["on"] != false || !strings.Contains(fmt.Sprint(la["error"]), "turned itself off") {
		t.Fatalf("activity says %v", la)
	}
}

// A bot set to Full access does not look with it: its look's turn asks about every call, and the
// driver answers none of them on its own.
func TestAFullAccessBotsLookStillAsksAboutEveryCall(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	if err := e.srv.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, e.alpha)
		next := cloneBot(cur)
		next["permissionMode"] = botFullAccess
		d.Bots[i] = next
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var got []agentwire.Options
	e.m.relayTurnForTest = func(_ string, opts agentwire.Options, _ agentwire.Turn) error {
		got = append(got, opts)
		return nil
	}
	// The bot's own chat runs with the access it was given: the control.
	e.send(t, ctx, e.alphaHome, "hello")
	sid := e.lookChat(t)
	e.send(t, withBotTurnLookAround(withBotTurnUnattended(ctx)), sid, "look")
	if len(got) != 2 {
		t.Fatalf("%d turns reached the agent", len(got))
	}
	if got[0].Permission != agentwire.PermissionFullAccess {
		t.Fatalf("the control chat's permission is %q: the test proves nothing", got[0].Permission)
	}
	if got[1].Permission != agentwire.PermissionAsk || got[1].BotMode != "default" {
		t.Fatalf("a look of a Full access bot runs with %q / %q", got[1].Permission, got[1].BotMode)
	}
}

// A restart cuts a look off: its turn is failed, its chat closed, and the next look is a new
// session of its own.
func TestARestartDuringALookEndsItsTurnAndChat(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true})
	// The chat and its running turn survive a restart, but the old runLookAround
	// goroutine does not. Leaving it alive lets it clear the next look's session.
	sid := e.lookChat(t)
	if err := e.srv.editLookState(ctx, e.alpha, `running_session = ?`, sid); err != nil {
		t.Fatal(err)
	}
	e.send(t, withBotTurnLookAround(withBotTurnUnattended(ctx)), sid, "look")
	if !e.session(sid).AwaitingTurnEnd {
		t.Fatal("expected an active turn before restart")
	}
	e.srv.reconcileLookArounds(ctx)
	waitFor(t, "the turn to end", func() bool {
		rec := e.session(sid)
		return !rec.AwaitingTurnEnd && rec.Bot.Retired
	})
	if st := e.srv.lookStateOf(ctx, e.alpha); st.RunningSession.Valid || !strings.Contains(st.Error.String, "restarted") {
		t.Fatalf("after a restart: %+v", st)
	}
	next := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.alpha})
	if next["started"] != true || next["sessionId"] == sid {
		t.Fatalf("the next look: %+v", next)
	}
	finishLook(t, e, e.alpha)
}

// A consent mark that cannot be written is an error to the owner, never "on" in the UI while the
// bot is off.
func TestTurningLookAroundOnFailsLoudlyWhenConsentCannotBeSaved(t *testing.T) {
	e := newMailEnv(t)
	blocked := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := lookAroundConsentDir
	lookAroundConsentDir = func() string { return filepath.Join(blocked, "marks") }
	t.Cleanup(func() { lookAroundConsentDir = old })

	if _, err := e.call(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true}); err == nil || err.Code != "consent_not_saved" {
		t.Fatalf("set on without a place for the mark: %+v", err)
	}
	if _, err := e.call(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"lookAround": map[string]any{"on": true}}}); err == nil || err.Code != "consent_not_saved" {
		t.Fatalf("update on without a place for the mark: %+v", err)
	}
	if la := listedLookAround(t, e.botsTestEnv, e.alpha); la["on"] != false {
		t.Fatalf("listed as on though the bot would not look: %v", la)
	}
	// Turning it off needs no mark and works.
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "off": true})
}

// A look skipped by the daily limit is a notice, not "Last look failed" (the bot's error).
func TestALookSkippedByTheDailyLimitIsANoticeNotAnError(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true, "everyDay": true, "every": "mornings"})
	db, _ := e.srv.botItemsDB()
	for range lookAroundScheduledPerDay {
		if _, err := db.Exec(`INSERT INTO bot_look_runs(bot_id, started_at, kind, failed) VALUES(?, ?, 'slot', 0)`, e.beta, time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	slot := time.Date(at.Year(), at.Month(), at.Day()+1, 8, 0, 0, 0, at.Location())
	e.srv.tickLookArounds(ctx, slot.Add(30*time.Second))
	st := e.srv.lookStateOf(ctx, e.alpha)
	if !strings.Contains(st.Notice.String, "Skipped this look") || st.Error.Valid || st.RunningSession.Valid {
		t.Fatalf("state after a skipped look: %+v", st)
	}
	state := e.mustCall(t, "bots.activity", map[string]any{"botId": e.alpha})["upNext"].(map[string]any)["state"].(map[string]any)
	if state["error"] != nil || !strings.Contains(fmt.Sprint(state["notice"]), "Skipped this look") {
		t.Fatalf("activity state: %v", state)
	}
	if la := e.mustCall(t, "bots.activity", map[string]any{"botId": e.alpha})["lookAround"].(map[string]any); la["error"] != nil || la["notice"] == nil {
		t.Fatalf("activity lookAround: %v", la)
	}
	// The next look that starts clears the notice.
	if _, err := db.Exec(`DELETE FROM bot_look_runs`); err != nil {
		t.Fatal(err)
	}
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.alpha}); out["started"] != true {
		t.Fatalf("look now: %+v", out)
	}
	if st := e.srv.lookStateOf(ctx, e.alpha); st.Notice.Valid {
		t.Fatalf("the notice outlived the next look: %+v", st)
	}
	finishLook(t, e, e.alpha)
}
