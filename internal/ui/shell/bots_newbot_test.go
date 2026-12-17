package shell

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/egoist/mygo/ui"
)

// The Bots area top bar offers New bot and Import; opening New bot shows the dialog and its
// template entry without touching orcad, and an empty Bots area offers New bot too.
func TestBotsAreaOpensNewBotDialogFromTopBar(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.Templates = []bots.BotTemplateGroup{
		{Category: "coding", Label: "Coding", Templates: []bots.BotTemplate{
			{ID: "pr-review", Category: "coding", Name: "Pull request review", Line: "Reviews pull requests.", Mascot: "B1"},
		}},
	}
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1280, 900)
	tester.Frame()
	texts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "New bot") || !strings.Contains(texts, "Import") {
		t.Fatalf("top bar missing New bot/Import:\n%s", texts)
	}
	if err := tester.Click("New bot"); err != nil {
		t.Fatalf("Click(New bot): %v", err)
	}
	tester.Frame()
	texts = strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Purpose", "Browse templates", "Runs on this computer", "Create"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("new bot dialog missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("Browse templates"); err != nil {
		t.Fatalf("Click(Browse templates): %v", err)
	}
	tester.Frame()
	texts = strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "Bot templates") || !strings.Contains(texts, "Pull request review") {
		t.Fatalf("template gallery missing entries:\n%s", texts)
	}
}

// An empty Bots area points at creating a bot instead of the old CLI instructions.
func TestBotsEmptyStateOffersNewBot(t *testing.T) {
	app := sampleBotsApp(t)
	app.Bots.SetBots(nil)
	tester := ui.NewTester(func(c *ui.Context) { app.View(c) }, 1280, 800)
	tester.Frame()
	texts := strings.Join(tester.Texts(), "\n")
	if !strings.Contains(texts, "No bots yet") || !strings.Contains(texts, "New bot") {
		t.Fatalf("empty state:\n%s", texts)
	}
	if strings.Contains(texts, "orca bot create") {
		t.Fatalf("empty state still points at the CLI:\n%s", texts)
	}
}
