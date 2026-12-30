package orcadserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func (e *mailEnv) memoryFile(t *testing.T, botID string) string {
	t.Helper()
	_, home, _, err := e.srv.botHomeOf(context.Background(), botID)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(home, "MEMORY.md")
}

func (e *mailEnv) homeFile(t *testing.T, botID, rel string) string {
	t.Helper()
	_, home, _, _ := e.srv.botHomeOf(context.Background(), botID)
	data, _ := os.ReadFile(filepath.Join(home, rel))
	return string(data)
}

const memoryStart = "# Memory\n\n- 2026-12-01: Owner prefers short answers.\n- 2026-12-02: The staging deploy needs VPN.\n- Always run tests before a release.\n"

func (e *mailEnv) seedMemory(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(e.memoryFile(t, e.alpha), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.saveMemoryRecord(e.alpha, text); err != nil {
		t.Fatal(err)
	}
}

func TestTurnEndPutsBackDroppedLinesAndRecordsAddedOnes(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.seedMemory(t, memoryStart)
	// The chat rewrites MEMORY.md: drops the VPN line, adds a fact.
	turn := e.send(t, ctx, e.alphaHome, "tidy that")
	rewritten := "# Memory\n\n- 2026-12-01: Owner prefers short answers.\n- Always run tests before a release.\n- 2026-12-17: The API key rotates monthly.\n"
	_ = os.WriteFile(e.memoryFile(t, e.alpha), []byte(rewritten), 0o600)
	e.claude(e.alphaHome, claudeInit, claudeResult("Done.", "u1"))
	e.waitOutcome(t, e.alphaHome, turn)
	waitFor(t, "the memory check", func() bool { return len(e.srv.memoryHistory(e.alpha)) == 2 })
	got, _ := os.ReadFile(e.memoryFile(t, e.alpha))
	want := "# Memory\n- 2026-12-01: Owner prefers short answers.\n- 2026-12-02: The staging deploy needs VPN.\n- Always run tests before a release.\n- 2026-12-17: The API key rotates monthly.\n"
	if string(got) != want {
		t.Fatalf("MEMORY.md:\n%s", got)
	}
	kinds := map[string]bool{}
	for _, r := range e.srv.memoryHistory(e.alpha) {
		kinds[r.By.Kind] = true
	}
	if !kinds["kept"] || !kinds["chat"] {
		t.Fatalf("history: %+v", e.srv.memoryHistory(e.alpha))
	}
	// Two chats ending together, both having dropped the same line: it comes back once.
	_ = os.WriteFile(e.memoryFile(t, e.alpha), []byte("# Memory\n- 2026-12-01: Owner prefers short answers.\n"), 0o600)
	var wg sync.WaitGroup
	for _, sid := range []string{e.alphaHome, "sess_other"} {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			e.srv.reconcileBotMemory(ctx, e.alpha, sid)
		}(sid)
	}
	wg.Wait()
	got, _ = os.ReadFile(e.memoryFile(t, e.alpha))
	if strings.Count(string(got), "needs VPN") != 1 || strings.Count(string(got), "rotates monthly") != 1 {
		t.Fatalf("after two turn ends:\n%s", got)
	}
}

func TestMemoryForgetEditHistoryAndUndo(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.withBetaToken()
	e.seedMemory(t, memoryStart)
	if _, err := e.call(t, "bots.memory.forget", map[string]any{"fact": "2026-12", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "ambiguous" {
		t.Fatalf("an ambiguous fact: %v", err)
	}
	if _, err := e.call(t, "bots.memory.forget", map[string]any{"fact": "nothing like it", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "not_found" {
		t.Fatalf("no such fact: %v", err)
	}
	if _, err := e.call(t, "bots.memory.forget", map[string]any{"botId": e.alpha, "fact": "VPN", "callerToolToken": "tt_beta"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("another bot's forget: %v", err)
	}
	// The owner's line is theirs: the bot can't forget it.
	if _, err := e.call(t, "bots.memory.forget", map[string]any{"fact": "Always run tests", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "owners_line" {
		t.Fatalf("a bot forgot its owner's line: %v", err)
	}
	out := e.mustCall(t, "bots.memory.forget", map[string]any{"fact": "staging deploy", "callerToolToken": "tt_alpha"})
	if !strings.Contains(out["forgot"].(string), "needs VPN") {
		t.Fatalf("forget: %+v", out)
	}
	// Forgotten is gone for good: a turn end doesn't put it back.
	e.srv.reconcileBotMemory(ctx, e.alpha, e.alphaHome)
	if got, _ := os.ReadFile(e.memoryFile(t, e.alpha)); strings.Contains(string(got), "VPN") {
		t.Fatalf("a forgotten fact came back:\n%s", got)
	}
	// The owner adds and rewords; a bot can't.
	if _, err := e.call(t, "bots.memory.edit", map[string]any{"botId": e.alpha, "text": "x", "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot's edit: %v", err)
	}
	e.mustCall(t, "bots.memory.edit", map[string]any{"botId": e.alpha, "text": "Release day is Thursday."})
	e.mustCall(t, "bots.memory.edit", map[string]any{"botId": e.alpha, "fact": "short answers", "text": "- 2026-12-17: Owner prefers short, plain answers."})
	got, _ := os.ReadFile(e.memoryFile(t, e.alpha))
	if !strings.Contains(string(got), ": Release day is Thursday.") || !strings.Contains(string(got), "short, plain answers") || strings.Contains(string(got), "prefers short answers") {
		t.Fatalf("after edits:\n%s", got)
	}
	// History newest first; undo the forget.
	rows := e.mustCall(t, "bots.memory.history", map[string]any{"botId": e.alpha})["rows"].([]any)
	var forgetRow string
	for _, r := range rows {
		m := r.(map[string]any)
		if m["by"].(map[string]any)["kind"] == "bot" {
			forgetRow = m["id"].(string)
		}
	}
	if len(rows) != 3 || forgetRow == "" {
		t.Fatalf("history: %+v", rows)
	}
	if _, err := e.call(t, "bots.memory.undo", map[string]any{"botId": e.alpha, "id": forgetRow, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot's undo: %v", err)
	}
	e.mustCall(t, "bots.memory.undo", map[string]any{"botId": e.alpha, "id": forgetRow})
	if got, _ := os.ReadFile(e.memoryFile(t, e.alpha)); !strings.Contains(string(got), "needs VPN") {
		t.Fatalf("undo:\n%s", got)
	}
	if _, err := e.call(t, "bots.memory.undo", map[string]any{"botId": e.alpha, "id": forgetRow}); err == nil || err.Code != "already_undone" {
		t.Fatalf("a second undo: %v", err)
	}
	// A secret-looking line is never kept in history, so its row can't be undone.
	e.mustCall(t, "bots.memory.edit", map[string]any{"botId": e.alpha, "text": "token ghp_abcdefghijklmnopqrstuvwxyz0123456789"})
	row := e.srv.memoryHistory(e.alpha)[0]
	b, _ := json.Marshal(row)
	if row.Undoable || strings.Contains(string(b), "ghp_") {
		t.Fatalf("a secret in history: %s", b)
	}
	// History lives outside the bot's home.
	if _, home, _, _ := e.srv.botHomeOf(ctx, e.alpha); strings.HasPrefix(e.srv.memoryHistoryPath(e.alpha), home) {
		t.Fatal("memory history is inside the bot's home")
	}
}

func TestClosingAnItemWritesItsJournalLine(t *testing.T) {
	e := newMailEnv(t)
	it := itemOf(e.mustCall(t, "bots.items.add", map[string]any{"title": "Ship 1.2", "callerToolToken": "tt_alpha"}))
	e.mustCall(t, "bots.items.done", map[string]any{"item": it["number"], "note": "released", "callerToolToken": "tt_alpha"})
	month := time.Now().Format("2006-01")
	j := e.homeFile(t, e.alpha, filepath.Join("memory", "journal", month+".md"))
	if !strings.Contains(j, fmt.Sprintf(`item %v "Ship 1.2" done: released`, it["number"])) {
		t.Fatalf("journal:\n%s", j)
	}
	// The owner closing one writes it too, once.
	it2 := itemOf(e.mustCall(t, "bots.items.add", map[string]any{"title": "Drop the beta", "callerToolToken": "tt_alpha"}))
	for i := 0; i < 2; i++ {
		e.mustCall(t, "bots.items.owner.status", map[string]any{"botId": e.alpha, "item": it2["number"], "status": "canceled"})
	}
	j = e.homeFile(t, e.alpha, filepath.Join("memory", "journal", month+".md"))
	if strings.Count(j, `"Drop the beta" canceled`) != 1 {
		t.Fatalf("journal:\n%s", j)
	}
}

func TestTidyUpAppliesCheckedOpsAndCanBeUndone(t *testing.T) {
	e := newMailEnv(t)
	start := "# Memory\n" +
		"- 2026-11-01: Releases go out on Thursdays.\n" + // L2
		"- 2026-11-20: Releases ship on Thursday.\n" + // L3
		"- 2026-12-01: PR #412 is in review round 3.\n" + // L4
		"- 2026-12-02: Deploy notes: run migrations first.\n" + // L5
		"- 2026-12-03: Deploy notes: then warm the cache.\n" + // L6
		"- Always ask before merging.\n" + // L7 (owner's)
		"- 2026-12-04: Fact four.\n- 2026-12-05: Fact five.\n- 2026-12-06: Fact six.\n- 2026-12-07: Fact seven.\n" +
		"- 2026-12-08: deploy token ghp_abcdefghijklmnopqrstuvwxyz0123456789\n" // L12: looks like a secret
	e.seedMemory(t, start)
	lines := memoryLines(start)
	ref := func(n int) string { return fmt.Sprintf("L%d#%s", n, shortHash(lines[n-1])) }
	var prompt string
	old := tidyUpAgentRun
	tidyUpAgentRun = func(_ context.Context, _, _ string, _ *botLaunch, p string) (string, error) {
		prompt = p
		ops := []map[string]any{
			{"op": "merge", "lines": []string{ref(2), ref(3)}, "keep": ref(3)},
			{"op": "retire", "line": ref(4), "reason": "done"},
			{"op": "demote", "lines": []string{ref(5), ref(6)}, "topic": "deploy"},
			{"op": "retire", "line": ref(7), "reason": "stale"},               // the owner's: skipped
			{"op": "retire", "line": "L8#0000", "reason": "stale"},            // a stale ref: skipped
			{"op": "demote", "lines": []string{ref(8)}, "topic": "../../etc"}, // a bad topic: skipped
			{"op": "retire", "line": ref(12)},                                 // a secret-looking line stays
			{"op": "retire", "line": ref(9)},
			{"op": "retire", "line": ref(10)}, // L9 fits; L10 is over the 30% limit (3 of 12)
		}
		b, _ := json.Marshal(ops)
		return "Here you go:\n" + string(b), nil
	}
	t.Cleanup(func() { tidyUpAgentRun = old })
	out := e.mustCall(t, "bots.tidyUp.now", map[string]any{"botId": e.alpha})
	e.srv.botWork.Wait()
	if out["started"] != true {
		t.Fatal(out)
	}
	if strings.Contains(prompt, "ghp_") {
		t.Fatal("a secret-looking line was sent to the provider")
	}
	if !strings.Contains(prompt, "You have no tools in this run") || !strings.Contains(prompt, ref(4)+" - 2026-12-01: PR #412") || !strings.Contains(prompt, "(owner's: leave alone)") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	got, _ := os.ReadFile(e.memoryFile(t, e.alpha))
	for _, gone := range []string{"go out on Thursdays", "PR #412", "Deploy notes"} {
		if strings.Contains(string(got), gone) {
			t.Errorf("%q stayed in MEMORY.md:\n%s", gone, got)
		}
	}
	for _, kept := range []string{"ship on Thursday", "Always ask before merging", "Fact four"} {
		if !strings.Contains(string(got), kept) {
			t.Errorf("%q left MEMORY.md:\n%s", kept, got)
		}
	}
	if a := e.homeFile(t, e.alpha, "memory/archive.md"); !strings.Contains(a, "go out on Thursdays") || !strings.Contains(a, "PR #412") {
		t.Fatalf("archive:\n%s", a)
	}
	if d := e.homeFile(t, e.alpha, "memory/deploy.md"); !strings.Contains(d, "run migrations first") || !strings.Contains(d, "warm the cache") {
		t.Fatalf("topic:\n%s", d)
	}
	view := e.mustCall(t, "bots.tidyUp.get", map[string]any{"botId": e.alpha})["tidyUp"].(map[string]any)
	last := view["last"].(map[string]any)
	if strings.Contains(e.homeFile(t, e.alpha, "memory/archive.md"), "ghp_") || !strings.Contains(string(got), "ghp_") {
		t.Fatal("a secret-looking line was filed away")
	}
	if last["merged"].(float64) != 1 || last["moved"].(float64) != 4 || len(last["skipped"].([]any)) < 5 {
		t.Fatalf("summary: %+v", last)
	}
	note := false
	for _, it := range e.session(e.alphaHome).Items {
		note = note || strings.Contains(it.Text, "Tidied memory · 5 changes")
	}
	if !note {
		t.Fatal("no Home Chat note")
	}
	// Undo puts MEMORY.md back.
	e.mustCall(t, "bots.tidyUp.undo", map[string]any{"botId": e.alpha, "rowId": last["rowId"]})
	got, _ = os.ReadFile(e.memoryFile(t, e.alpha))
	for _, back := range []string{"go out on Thursdays", "PR #412", "run migrations first"} {
		if !strings.Contains(string(got), back) {
			t.Errorf("undo left out %q:\n%s", back, got)
		}
	}
	// The blocks it filed go too.
	if a := e.homeFile(t, e.alpha, "memory/archive.md"); strings.Contains(a, "PR #412") {
		t.Fatalf("archive after undo:\n%s", a)
	}
	if d := e.homeFile(t, e.alpha, "memory/deploy.md"); strings.Contains(d, "run migrations") {
		t.Fatalf("topic after undo:\n%s", d)
	}
	if v := e.mustCall(t, "bots.tidyUp.get", map[string]any{"botId": e.alpha})["tidyUp"].(map[string]any)["last"].(map[string]any); v["undone"] != true {
		t.Fatalf("undone: %+v", v)
	}
	// Only the owner runs or undoes it.
	if _, err := e.call(t, "bots.tidyUp.now", map[string]any{"botId": e.alpha, "callerToolToken": "tt_alpha"}); err == nil || err.Code != "forbidden" {
		t.Fatalf("a bot ran its own tidy-up: %v", err)
	}
}

func TestTidyUpRunsOncePerNightInItsWindow(t *testing.T) {
	e := newMailEnv(t)
	runs := 0
	old := tidyUpAgentRun
	tidyUpAgentRun = func(_ context.Context, _, agent string, _ *botLaunch, _ string) (string, error) {
		if agent != "omp" {
			t.Fatalf("scheduled the wrong provider: %s", agent)
		}
		runs++
		return "[]", nil
	}
	t.Cleanup(func() { tidyUpAgentRun = old })
	fakeAgentBinary(t, "omp")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "omp"}})
	e.mustCall(t, "bots.update", map[string]any{"botId": e.beta, "updates": map[string]any{"tidyUp": map[string]any{"on": false}}})
	ctx := context.Background()
	day := time.Now().AddDate(0, 0, 1)
	before := time.Date(day.Year(), day.Month(), day.Day(), 2, 0, 0, 0, time.Local)
	at := time.Date(day.Year(), day.Month(), day.Day(), 3, 30, 0, 0, time.Local)
	late := time.Date(day.Year(), day.Month(), day.Day(), 9, 0, 0, 0, time.Local)
	// At 2:00 the slot open is the night before (made before the bot existed? no: it is on since
	// its creation), so the first tick runs it; the next ticks of the same slot don't.
	e.srv.tickTidyUps(ctx, before)
	first := runs
	e.srv.tickTidyUps(ctx, before.Add(time.Minute))
	if runs != first {
		t.Fatalf("ran twice in one slot: %d", runs)
	}
	e.srv.tickTidyUps(ctx, at)
	if runs != first+1 {
		t.Fatalf("the 3:00 slot didn't run once: %d", runs-first)
	}
	e.srv.tickTidyUps(ctx, late.AddDate(0, 0, 1)) // 9:00 next day: past its window
	if runs != first+1 {
		t.Fatalf("ran outside its window: %d", runs-first)
	}
	if st := e.srv.tidyUpState(e.beta); st.LastRunAt != 0 {
		t.Fatal("a bot with tidy-up off ran")
	}
}

func TestTwoChatsEndingTogetherRestoreOnce(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.seedMemory(t, memoryStart)
	other, err := e.srv.newBotMailChat(ctx, e.alpha, "Side")
	if err != nil {
		t.Fatal(err)
	}
	// Chat A added Y; chat B dropped X (not through forget). Both turns end at once.
	if err := os.WriteFile(e.memoryFile(t, e.alpha), []byte("# Memory\n\n- 2026-12-01: Owner prefers short answers.\n- Always run tests before a release.\n- 2026-12-17: Y is new.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, sid := range []string{e.alphaHome, other} {
		wg.Add(1)
		go func(sid string) {
			defer wg.Done()
			e.srv.reconcileBotMemory(ctx, e.alpha, sid)
		}(sid)
	}
	wg.Wait()
	got, _ := os.ReadFile(e.memoryFile(t, e.alpha))
	if strings.Count(string(got), "needs VPN") != 1 || strings.Count(string(got), "Y is new") != 1 {
		t.Fatalf("MEMORY.md:\n%s", got)
	}
	kept := 0
	for _, r := range e.srv.memoryHistory(e.alpha) {
		if r.By.Kind == "kept" {
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("%d kept rows: %+v", kept, e.srv.memoryHistory(e.alpha))
	}
}

// TestTidyUpClaudeFlagsAreAccepted runs the installed claude once (opt-in: it spends a little usage).
func TestTidyUpClaudeFlagsAreAccepted(t *testing.T) {
	args := tidyUpClaudeArgs()
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--tools  --setting-sources project") {
		t.Fatalf("args: %q", args)
	}
	if os.Getenv("GORCA_LIVE_CLAUDE") != "1" {
		t.Skip("set GORCA_LIVE_CLAUDE=1 to check the tidy-up flags against the installed claude")
	}
	bin, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("no claude")
	}
	cmd := exec.Command(bin, args...)
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader("Reply with only []")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "[]") {
		t.Fatalf("claude %q: %v\n%s", args, err, out)
	}
}

func TestTidyUpRunsOutsideHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", filepath.Join(home, "tmp"))
	if runtime.GOOS == "windows" {
		t.Skip("the temp folder stays in the profile on Windows")
	}
	if base := tidyUpTempBase(); strings.HasPrefix(base, home) {
		t.Fatalf("tidy-up runs under $HOME: %s", base)
	}
}
