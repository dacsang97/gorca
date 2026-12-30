package bots

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestBotWorkSettings(t *testing.T) {
	b := BotFromRecord(map[string]any{"id": "scout", "name": "Scout", "agent": "codex", "workChoiceDefaults": map[string]any{"codeWork": "self", "questions": "chat"}, "questions": "needs-you"})
	b.MachineID, b.MachineName = "host", "Studio"
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "questions")
	var got string
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnBotWork: func(bot Bot, topic, value string) {
		got = bot.MachineID + "/" + bot.ID + "/" + topic + "/" + value
	}}}
	tt := mountBot(t, s, cb, b.ID, func(v *view) {
		ui.Column().Style(fill, style.Height(style.Fill), style.Background(v.p.BgPanel)).Children(v.settings)
	}, 340, 760)
	if !tt.HasText("Default") || !tt.HasText("Only for Scout") || !tt.HasText("Reset to default") {
		t.Fatal(tt.Texts())
	}
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "bot-work-settings.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	click := clicker(t, tt)
	check := func(label, want string) {
		t.Helper()
		got = ""
		click(label)
		if got != "host/scout/"+want {
			t.Fatalf("%s: got %q, wanted %q", label, got, want)
		}
	}
	s.Busy[WorkSaveKey(b, "questions")] = true
	s.Rev.Touch()
	settle(tt)
	check("Use worker agents", "codeWork/workers")
	delete(s.Busy, WorkSaveKey(b, "questions"))
	s.Rev.Touch()
	settle(tt)
	check("Track tasks and questions", "questions/chat")
	check("Track tasks and questions: Reset to default", "questions/default")
	b = BotFromRecord(map[string]any{"id": "scout", "name": "Scout", "agent": "codex", "codeWork": "workers", "effectiveCodeWork": "workers", "effectiveQuestions": "chat"})
	b.MachineID = "host"
	s.SetBots([]Bot{b})
	s.Rev.Touch()
	settle(tt)
	check("Use worker agents", "codeWork/self")
	check("Use worker agents: Reset to default", "codeWork/default")
	check("Track tasks and questions", "questions/needs-you")
	b.EffectiveCodeWork, b.EffectiveQuestions = "", ""
	s.SetBots([]Bot{b})
	s.Rev.Touch()
	settle(tt)
	if tt.HasText("Use worker agents") || tt.HasText("Track tasks and questions") {
		t.Fatal("unsupported host shows work choices")
	}
}
