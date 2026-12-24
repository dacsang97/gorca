package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func TestLookRefusalsAreSaidInWords(t *testing.T) {
	for out, want := range map[string]string{
		"running":     "Already looking around.",
		"paused":      "Turn the bot on to look around.",
		"off":         "Turn on Look around for this bot first.",
		"failed":      "Could not start a look. Try again.",
		"not_found":   "Could not start a look. Try again.",
		"now_limit":   "You can ask for 3 looks a day for each bot. Try tomorrow.",
		"daily_limit": "Today’s look limit is reached. Try tomorrow.",
		"unsupported": "Look around isn’t available for this agent yet.",
	} {
		if got := lookRefusalText(map[string]any{"refused": out}); got != want {
			t.Errorf("%s: %q", out, got)
		}
	}
	if got := lookRefusalText(map[string]any{"refused": "unsupported", "reason": "Codex can’t look around yet."}); got != "Codex can’t look around yet." {
		t.Errorf("a reason from orcad: %q", got)
	}
	for _, internal := range []string{"running", "paused", "unsupported", "failed"} {
		if got := lookRefusalText(map[string]any{"refused": internal}); got == internal {
			t.Errorf("the internal code %q reached the owner", internal)
		}
	}
}

func toasts(app *App) []string {
	app.mu.Lock()
	defer app.mu.Unlock()
	return append([]string(nil), app.pendingToasts...)
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// Start on a suggestion keeps its words for that bot, whichever bot is open when the answer comes.
func TestStartKeepsItsAskForItsBot(t *testing.T) {
	app := sampleBotsApp(t)
	gone := false
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		if req.Method == "bots.suggestions.start" {
			if gone {
				return nil, &orcarpc.RPCError{Code: "not_found", Message: "No such suggestion in Up next"}
			}
			return map[string]any{"started": true, "ask": "Please review acme/web#12"}, nil
		}
		return map[string]any{}, nil
	})
	acts := app.localBotActions()
	other := *app.Bots.Selected() // b1 is open; the suggestion is Beta's
	beta := bots.Bot{ID: "b2", Name: "Beta", Agent: "claude"}
	if other.ID == beta.ID {
		t.Fatal("the fixture opened Beta")
	}
	acts.OnSuggestion(beta, "sug1", "start")
	waitUntil(t, "Beta's words", func() bool { return app.Bots.Asks["b2"] == "Please review acme/web#12" })
	if app.Bots.Asks["b1"] != "" {
		t.Fatalf("the words went to the open bot: %v", app.Bots.Asks)
	}
	waitUntil(t, "the toast", func() bool { return strings.Contains(strings.Join(toasts(app), "|"), "waiting in Beta") })

	// A suggestion that is no longer listed says so, not "Bot action failed: ...".
	gone = true
	app.mu.Lock()
	app.pendingToasts = nil
	app.mu.Unlock()
	acts.OnSuggestion(beta, "sug2", "start")
	waitUntil(t, "the toast", func() bool { return len(toasts(app)) > 0 })
	if got := toasts(app); got[0] != "That suggestion is no longer listed." {
		t.Fatalf("toast: %v", got)
	}
}
