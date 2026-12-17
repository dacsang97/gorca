package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func sampleTemplates() []BotTemplateGroup {
	return []BotTemplateGroup{
		{Category: "coding", Label: "Coding", Templates: []BotTemplate{
			{ID: "pr-review", Category: "coding", Name: "Pull request review", Line: "Reviews pull requests you’re asked to review and lists risky changes.", Mascot: "B1", Connectors: []string{"github"}},
			{ID: "bug-investigation", Category: "coding", Name: "Bug investigation", Line: "Reproduces a reported bug and finds where it starts.", Mascot: "H1"},
		}},
		{Category: "releases", Label: "Releases & CI", Templates: []BotTemplate{
			{ID: "release", Category: "releases", Name: "Release readiness", Line: "Tracks what’s blocking the next release.", Mascot: "D1", NeedsSetup: "Nothing extra to wire."},
		}},
	}
}

func phase2State() *State {
	s := NewState()
	s.AgentChoices = &AgentChoices{
		Agents:       []string{"claude", "codex", "omp"},
		DefaultAgent: "claude",
		PermissionModes: map[string][]string{
			"claude": {"default", "acceptEdits", "plan", "fullAccess"},
			"codex":  {"default", "acceptEdits", "plan"},
			"omp":    {"default", "acceptEdits", "plan"},
		},
	}
	s.Templates = sampleTemplates()
	return s
}

func textsOf(tester *ui.Tester) string {
	return strings.Join(tester.Texts(), "\n")
}

func TestNewBotDialogCreatesOnlyOnConfirmWithValidName(t *testing.T) {
	s := phase2State()
	s.Bots = []Bot{}
	s.OpenNewBot()
	var created []NewBotDraft
	cb := Callbacks{
		Palette:     theme.Dark,
		OnCreateBot: func(d NewBotDraft) { created = append(created, d) },
		OnNewBot:    func() {},
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"New bot", "Name", "Purpose", "Choose picture", "Browse templates", "Runs on this computer · claude · Ask for approval", "Create"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("new bot dialog missing %q:\n%s", want, texts)
		}
	}
	// Rendering never creates; an empty name also keeps Create disabled.
	tester.Frame()
	if len(created) != 0 {
		t.Fatalf("create fired without a click: %v", created)
	}
	if err := tester.Click("Create"); err == nil {
		tester.Frame()
	}
	if len(created) != 0 {
		t.Fatalf("create fired with an empty name: %v", created)
	}
	// Filling the draft and clicking Create calls OnCreateBot exactly once, with the fields.
	s.NewBot.Name = "Scout"
	s.NewBot.Purpose = "Finds flaky tests."
	s.NewBot.PermissionMode = "plan"
	tester.Frame()
	if err := tester.Click("Create"); err != nil {
		t.Fatalf("Click(Create): %v", err)
	}
	if len(created) != 1 || created[0].Name != "Scout" || created[0].Purpose != "Finds flaky tests." ||
		created[0].Agent != "claude" || created[0].PermissionMode != "plan" {
		t.Fatalf("created = %+v", created)
	}
	if s.NewBotOpen {
		t.Fatal("dialog stayed open after Create")
	}
}

func TestNewBotDialogAgentAndPermissionPickers(t *testing.T) {
	s := phase2State()
	s.OpenNewBot()
	cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	// Options come from bots.agentChoices: claude offers Full access.
	if !strings.Contains(textsOf(tester), "Full access") {
		t.Fatalf("claude modes missing:\n%s", textsOf(tester))
	}
	// Clicking omp changes the draft's agent and drops Full access from the permission picker.
	if err := tester.Click("omp"); err != nil {
		t.Fatalf("Click(omp): %v", err)
	}
	tester.Frame()
	if s.NewBot.Agent != "omp" {
		t.Fatalf("agent = %q", s.NewBot.Agent)
	}
	texts := textsOf(tester)
	if !strings.Contains(texts, "Runs on this computer · omp · Ask for approval") {
		t.Fatalf("runs-on line not updated:\n%s", texts)
	}
	if strings.Contains(texts, "Full access") {
		t.Fatalf("omp offered Full access:\n%s", texts)
	}
}

func TestTemplateGalleryListsEntriesAndPickingFillsDraft(t *testing.T) {
	s := phase2State()
	s.OpenNewBot()
	s.OpenTemplates()
	cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"Bot templates", "Coding", "Releases & CI", "Pull request review", "Bug investigation", "Release readiness", "Reviews pull requests you’re asked to review and lists risky changes."} {
		if !strings.Contains(texts, want) {
			t.Fatalf("gallery missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("Pull request review"); err != nil {
		t.Fatalf("Click(template): %v", err)
	}
	tester.Frame()
	if s.TemplateOpen {
		t.Fatal("gallery stayed open after picking a template")
	}
	if s.NewBot.TemplateID != "pr-review" || s.NewBot.Purpose != "Reviews pull requests you’re asked to review and lists risky changes." ||
		s.NewBot.Name != "Pull request review" || s.NewBot.Avatar != "mascot:B1" {
		t.Fatalf("draft after template = %+v", s.NewBot)
	}
	if !strings.Contains(textsOf(tester), "From template: Pull request review") {
		t.Fatalf("dialog does not show the picked template:\n%s", textsOf(tester))
	}
}

func TestImportWizardSourcesPlanDoneShowsRefusalNotes(t *testing.T) {
	s := phase2State()
	s.OpenImport()
	s.SetImportSources([]ImportSource{
		{App: "openclaw", Home: "~/.openclaw", Bots: []ImportSourceBot{
			{Agent: "sage", Name: "Sage", Path: "~/.openclaw/sage", AbsolutePath: "/home/me/.openclaw/sage"},
		}},
		{App: "orca", Home: "~/.orca", Bots: []ImportSourceBot{
			{Agent: "over-lord", Name: "OverLord", Path: "~/.orca/bots/over-lord", AbsolutePath: "/home/me/.orca/bots/over-lord"},
		}},
	}, "")
	var picked ImportPick
	var pickedName string
	cb := Callbacks{
		Palette: theme.Dark,
		OnConfirmImport: func(pick ImportPick, name string) {
			picked, pickedName = pick, name
			s.SetImportResult(ImportResult{
				BotID: "b1", BotName: "OverLord",
				Copied:     []string{"SOUL.md", "MEMORY.md"},
				Skipped:    []string{"memory/.env (key file)", "credentials/key.txt (login file)"},
				SkillFiles: []string{"skills/triage/run.sh"},
			})
		},
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"Import a bot", "OpenClaw · ~/.openclaw", "Sage", "Orca · ~/.orca", "OverLord"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("sources step missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("OverLord"); err != nil {
		t.Fatalf("Click(source): %v", err)
	}
	tester.Frame()
	if s.ImportStep != 1 {
		t.Fatalf("step = %d, want 1", s.ImportStep)
	}
	texts = textsOf(tester)
	for _, want := range []string{"Import plan", "Bring OverLord over from Orca.", "Its files stay in Orca.", "Back", "Import"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("plan step missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("Import"); err != nil {
		t.Fatalf("Click(Import): %v", err)
	}
	tester.Frame()
	if picked.App != "orca" || picked.Path != "/home/me/.orca/bots/over-lord" || pickedName != "OverLord" {
		t.Fatalf("picked = %+v name=%q", picked, pickedName)
	}
	if s.ImportStep != 2 {
		t.Fatalf("step after import = %d, want 2", s.ImportStep)
	}
	texts = textsOf(tester)
	for _, want := range []string{
		"Imported", "OverLord", "SOUL.md",
		"Skipped (keys, login files and other refused files)",
		"memory/.env (key file)", "credentials/key.txt (login file)",
		"skills/triage/run.sh",
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("done step missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("Done"); err != nil {
		t.Fatalf("Click(Done): %v", err)
	}
	if s.ImportOpen {
		t.Fatal("import wizard stayed open")
	}
}

func TestSettingsPurposePictureHomeActionsAndDeleteConfirm(t *testing.T) {
	s := phase2State()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", ItemsStale: "7", Specialty: "Old purpose.", HomePath: "/tmp/bots/alpha"}})
	s.SelectedID, s.Tab = "b1", TabSettings
	var purposeCalls []string
	var uploadCalls, revealCalls, openCalls []string
	var restoreCalls int
	var deleteCalls []struct {
		id     string
		folder bool
	}
	cb := Callbacks{
		Palette:        theme.Dark,
		OnSetPurpose:   func(_ Bot, purpose string) { purposeCalls = append(purposeCalls, purpose) },
		OnUploadAvatar: func(b Bot) { uploadCalls = append(uploadCalls, b.ID) },
		OnRevealHome:   func(b Bot) { revealCalls = append(revealCalls, b.HomePath) },
		OnOpenHome:     func(b Bot) { openCalls = append(openCalls, b.HomePath) },
		OnRestoreHome:  func(Bot) { restoreCalls++ },
		OnDeleteBot: func(b Bot, deleteFolder bool) {
			deleteCalls = append(deleteCalls, struct {
				id     string
				folder bool
			}{b.ID, deleteFolder})
		},
	}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1100, 2600)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"Purpose", "Old purpose.", "Save purpose", "Picture", "Upload picture", "Reveal folder", "Open folder", "Delete bot…"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("settings missing %q:\n%s", want, texts)
		}
	}
	// Purpose edits are click-driven.
	if err := tester.Click("Save purpose"); err == nil {
		tester.Frame()
	}
	if len(purposeCalls) != 0 {
		t.Fatalf("unchanged purpose fired save: %v", purposeCalls)
	}
	s.PurposeDraft = "New purpose."
	tester.Frame()
	if err := tester.Click("Save purpose"); err != nil {
		t.Fatalf("Click(Save purpose): %v", err)
	}
	if len(purposeCalls) != 1 || purposeCalls[0] != "New purpose." {
		t.Fatalf("purpose calls = %v", purposeCalls)
	}
	if err := tester.Click("Upload picture"); err != nil {
		t.Fatalf("Click(Upload picture): %v", err)
	}
	if len(uploadCalls) != 1 || uploadCalls[0] != "b1" {
		t.Fatalf("upload calls = %v", uploadCalls)
	}
	if err := tester.Click("Reveal folder"); err != nil {
		t.Fatalf("Click(Reveal folder): %v", err)
	}
	if err := tester.Click("Open folder"); err != nil {
		t.Fatalf("Click(Open folder): %v", err)
	}
	if len(revealCalls) != 1 || revealCalls[0] != "/tmp/bots/alpha" || len(openCalls) != 1 {
		t.Fatalf("home calls: reveal=%v open=%v", revealCalls, openCalls)
	}
	// Delete opens a confirm dialog and never deletes before the confirm click.
	if err := tester.Click("Delete bot…"); err != nil {
		t.Fatalf("Click(Delete bot…): %v", err)
	}
	tester.Frame()
	if !s.DeleteConfirmOpen || len(deleteCalls) != 0 {
		t.Fatalf("confirm open=%v delete calls=%v", s.DeleteConfirmOpen, deleteCalls)
	}
	if !strings.Contains(textsOf(tester), "Delete Alpha?") {
		t.Fatalf("confirm dialog text missing:\n%s", textsOf(tester))
	}
	if err := tester.Click("Also delete its home folder (SOUL.md, MEMORY.md, skills)"); err != nil {
		t.Fatalf("Click(delete folder): %v", err)
	}
	tester.Frame()
	if !s.DeleteFolder {
		t.Fatal("folder checkbox did not toggle")
	}
	if err := tester.Click("Delete"); err != nil {
		t.Fatalf("Click(Delete): %v", err)
	}
	if len(deleteCalls) != 1 || deleteCalls[0].id != "b1" || !deleteCalls[0].folder {
		t.Fatalf("delete calls = %+v", deleteCalls)
	}
	// A missing home offers Restore.
	s.Bots[0].Status = "home_missing"
	tester.Frame()
	if err := tester.Click("Restore home"); err != nil {
		t.Fatalf("Click(Restore home): %v", err)
	}
	if restoreCalls != 1 {
		t.Fatalf("restore calls = %d", restoreCalls)
	}
}

func TestTemplateFilterAndCount(t *testing.T) {
	groups := sampleTemplates()
	if got := TemplateCount(groups); got != 3 {
		t.Fatalf("count = %d", got)
	}
	if matches := FilterTemplateGroups(groups, "bug"); len(matches) != 1 || matches[0].Templates[0].ID != "bug-investigation" {
		t.Fatalf("filter bug = %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "github release"); len(matches) != 0 {
		t.Fatalf("filter github release should miss: %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "release readiness"); len(matches) != 1 || matches[0].Templates[0].ID != "release" {
		t.Fatalf("filter release readiness = %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "zzzz"); len(matches) != 0 {
		t.Fatalf("filter zzzz = %+v", matches)
	}
}
