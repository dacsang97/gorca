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
			{
				ID: "pr-review", Category: "coding", Name: "Pull request review",
				Line:      "Reviews pull requests you’re asked to review and lists risky changes.",
				FirstChat: "Asks which repos to cover, then reviews open pull requests waiting on your review.",
				Mascot:    "B1", Watches: "Pull requests waiting on your review",
				Does: "Reviews each one and lists risky changes.", Reports: "Here, when a review is requested",
				Connectors: []string{"github"},
				Events: []BotTemplateEvent{{
					ID: "review-requested", Name: "When you’re asked to review a pull request: review it and post here",
					Source: "github", Event: "review_requested", Prompt: "Review it.",
				}},
				Skills: []string{"pr-review-checklist"},
				Example: []string{
					"#4121: the retry counter is never reset, so a second outage stops retries.",
					"No test covers the new timeout path.",
				},
			},
			{ID: "bug-investigation", Category: "coding", Name: "Bug investigation", Line: "Reproduces a reported bug and finds where it starts.", Mascot: "H1"},
		}},
		{Category: "releases", Label: "Releases & CI", Templates: []BotTemplate{
			{
				ID: "release", Category: "releases", Name: "Release readiness",
				Line: "Tracks what’s blocking the next release.", Mascot: "D1", NeedsSetup: "Nothing extra to wire.",
				Connectors: []string{"github"},
				Schedules: []BotTemplateSchedule{{
					ID: "readiness-list", When: "Weekdays at 9 AM", What: "Readiness list",
					RRule: "0 9 * * 1-5", Prompt: "Update the list.",
				}},
				Skills:  []string{"release-readiness"},
				Example: []string{"1.5 is blocked by one failing check.", "Two pull requests need review."},
			},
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
	// Clicking a row selects it and keeps the detail open; the Use pill or Use template applies.
	if err := tester.Click("Pull request review"); err != nil {
		t.Fatalf("Click(template): %v", err)
	}
	tester.Frame()
	if !s.TemplateOpen || s.TemplateSelected != "pr-review" || s.NewBot.TemplateID != "" {
		t.Fatalf("selection after row click: open=%v selected=%q draft=%+v", s.TemplateOpen, s.TemplateSelected, s.NewBot)
	}
	texts = textsOf(tester)
	for _, want := range []string{
		"Pull request review", "Coding · by Orca", "Use template…", "Pull request review in its chat",
		"#4121: the retry counter is never reset, so a second outage stops retries.",
		"What it does first", "Comes with", "pr-review-checklist",
		"Read a diff for behaviour changes, missing tests and risky edits; cite each finding.",
		"When you’re asked to review a pull request", "First chat", "GitHub", "Set up after creation",
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("detail missing %q:\n%s", want, texts)
		}
	}
	if err := tester.Click("Use template…"); err != nil {
		t.Fatalf("Click(Use template…): %v", err)
	}
	tester.Frame()
	if s.TemplateOpen {
		t.Fatal("gallery stayed open after Use template")
	}
	if s.NewBot.TemplateID != "pr-review" || s.NewBot.Purpose != "Reviews pull requests you’re asked to review and lists risky changes." ||
		s.NewBot.Name != "Pull request review" || s.NewBot.Avatar != "mascot:B1" ||
		s.NewBot.Watches != "Pull requests waiting on your review" || len(s.NewBot.Skills) != 1 || s.NewBot.Skills[0] != "pr-review-checklist" {
		t.Fatalf("draft after template = %+v", s.NewBot)
	}
	if !s.NewBotOpen {
		t.Fatal("New bot did not open after applying a template")
	}
	if !strings.Contains(textsOf(tester), "From template: Pull request review") {
		t.Fatalf("dialog does not show the picked template:\n%s", textsOf(tester))
	}
	if strings.Contains(textsOf(tester), "Not connected") {
		t.Fatalf("new bot displayed a connection status:\n%s", textsOf(tester))
	}
}

func TestTemplateGallerySearchCategoryUsePillAndNarrowInPlace(t *testing.T) {
	s := phase2State()
	s.OpenNewBot()
	s.OpenTemplates()
	cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	texts := textsOf(tester)
	for _, want := range []string{"Bot templates", "From a link", "Blank bot", "Search templates", "All", "Coding", "Releases & CI", "Planning & docs"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("dialog chrome missing %q:\n%s", want, texts)
		}
	}
	// Category chip filters the list and selects the first visible template.
	if err := tester.Click("Releases & CI"); err != nil {
		t.Fatalf("Click(Releases & CI): %v", err)
	}
	tester.Frame()
	if s.TemplateCategory != "releases" {
		t.Fatalf("category = %q", s.TemplateCategory)
	}
	if strings.Contains(textsOf(tester), "Bug investigation") || !strings.Contains(textsOf(tester), "Release readiness") {
		t.Fatalf("category filter did not narrow list:\n%s", textsOf(tester))
	}
	// The Use pill uses the selected row's name as its accessible label.
	if err := tester.Click("Use Release readiness"); err != nil {
		t.Fatalf("Click(Use Release readiness): %v", err)
	}
	tester.Frame()
	if s.NewBot.TemplateID != "release" || s.NewBot.Avatar != "mascot:D1" {
		t.Fatalf("draft after Use pill = %+v", s.NewBot)
	}
	// All + search: typing narrows to the matching template.
	s.ResetNewBot()
	s.OpenTemplates()
	tester.Frame()
	if err := tester.Click("All"); err != nil {
		t.Fatalf("Click(All): %v", err)
	}
	tester.Frame()
	if err := tester.Click("Search templates"); err != nil {
		t.Fatalf("Click(Search templates): %v", err)
	}
	tester.Type("bug")
	tester.Frame()
	texts = textsOf(tester)
	if !strings.Contains(texts, "Bug investigation") || strings.Contains(texts, "Release readiness") {
		t.Fatalf("search did not filter:\n%s", texts)
	}
	// No match offers a blank bot carrying the query and Clear search.
	s.TemplateQuery = "zzzz"
	tester.Frame()
	texts = textsOf(tester)
	if !strings.Contains(texts, "No templates match “zzzz”") || !strings.Contains(texts, "Blank bot for “zzzz”") {
		t.Fatalf("empty search state missing:\n%s", texts)
	}
	if err := tester.Click("Clear search"); err != nil {
		t.Fatalf("Click(Clear search): %v", err)
	}
	tester.Frame()
	if s.TemplateQuery != "" {
		t.Fatalf("query after clear = %q", s.TemplateQuery)
	}
	// Keyboard browsing previews the next template and Enter reviews it without creating a bot.
	if err := tester.Click("Pull request review"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Search templates"); err != nil {
		t.Fatal(err)
	}
	tester.Key(0, ui.KeyDown)
	tester.Frame()
	if s.TemplateSelected != "bug-investigation" {
		t.Fatalf("Down selected %q, want Bug investigation", s.TemplateSelected)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if s.TemplateOpen || !s.NewBotOpen || s.NewBot.TemplateID != "bug-investigation" {
		t.Fatalf("Enter did not open the selected template draft: %+v", s.NewBot)
	}
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !s.TemplateOpen || s.NewBotOpen || s.TemplateSelected != "bug-investigation" {
		t.Fatal("cancelling review did not return to the selection")
	}
	// Narrow window: a row opens the detail in place, and All templates goes back.
	narrow := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 800, 700)
	narrow.Frame()
	s.OpenTemplates()
	s.TemplateQuery = ""
	narrow.Frame()
	if err := narrow.Click("Pull request review"); err != nil {
		t.Fatalf("Click(narrow template): %v", err)
	}
	narrow.Frame()
	if !s.TemplateInPlace || !strings.Contains(textsOf(narrow), "Use template…") {
		t.Fatalf("narrow detail did not open in place:\n%s", textsOf(narrow))
	}
	if err := narrow.Click("All templates"); err != nil {
		t.Fatalf("Click(All templates): %v", err)
	}
	narrow.Frame()
	if s.TemplateInPlace {
		t.Fatal("All templates did not return to the list")
	}
}

func TestTemplateFromLinkBlankBotAndMascotPicker(t *testing.T) {
	s := phase2State()
	s.OpenNewBot()
	s.OpenTemplates()
	cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()

	// From a link: a built-in template link applies locally.
	if err := tester.Click("From a link"); err != nil {
		t.Fatalf("Click(From a link): %v", err)
	}
	tester.Frame()
	if !strings.Contains(textsOf(tester), "Back to templates") || !strings.Contains(textsOf(tester), "nothing is fetched") {
		t.Fatalf("from-link panel missing:\n%s", textsOf(tester))
	}
	s.TemplateLinkDraft = "gorca://template/release"
	tester.Frame()
	if err := tester.Click("Review draft"); err != nil {
		t.Fatalf("Click(Review draft): %v", err)
	}
	tester.Frame()
	if s.TemplateOpen || !s.NewBotOpen || s.NewBot.TemplateID != "release" || s.NewBot.Name != "Release readiness" {
		t.Fatalf("after template link: open=%v newbot=%+v", s.TemplateOpen, s.NewBot)
	}

	// A cloud share link is refused with an honest explanation and stays in the panel.
	s.OpenTemplates()
	tester.Frame()
	if err := tester.Click("From a link"); err != nil {
		t.Fatalf("Click(From a link): %v", err)
	}
	s.TemplateLinkDraft = "orca://bots/share/abc123"
	tester.Frame()
	if err := tester.Click("Review draft"); err != nil {
		t.Fatalf("Click(Review draft): %v", err)
	}
	tester.Frame()
	if !s.TemplateOpen || s.TemplateLinkErr == "" || !strings.Contains(textsOf(tester), "does not download Orca cloud shares") {
		t.Fatalf("cloud share link should be refused: err=%q texts=%s", s.TemplateLinkErr, textsOf(tester))
	}
	// A local bot config JSON prefills name, purpose and mascot.
	s.TemplateLinkDraft = `{"name":"Config Bot","purpose":"Checks docs.","mascot":"H1"}`
	tester.Frame()
	if err := tester.Click("Review draft"); err != nil {
		t.Fatalf("Click(Review draft) config: %v", err)
	}
	tester.Frame()
	if s.TemplateOpen || s.NewBot.Name != "Config Bot" || s.NewBot.Purpose != "Checks docs." || s.NewBot.Avatar != "mascot:H1" || s.NewBot.TemplateID != "" {
		t.Fatalf("draft after config = %+v", s.NewBot)
	}

	// Blank bot opens a fresh draft with the template cleared.
	s.OpenTemplates()
	tester.Frame()
	if err := tester.Click("Blank bot"); err != nil {
		t.Fatalf("Click(Blank bot): %v", err)
	}
	tester.Frame()
	if s.TemplateOpen || !s.NewBotOpen || s.NewBot.TemplateID != "" || s.NewBot.Name != "" || s.NewBot.Purpose != "" {
		t.Fatalf("blank bot draft = %+v open=%v", s.NewBot, s.TemplateOpen)
	}

	// New bot mascot grid picks preset mascot artwork.
	if err := tester.Click("Mascots"); err != nil {
		t.Fatalf("Click(Mascots): %v", err)
	}
	tester.Frame()
	if !strings.Contains(textsOf(tester), "Choose a mascot") {
		t.Fatalf("mascot picker missing:\n%s", textsOf(tester))
	}
	// Orca's carousel: arrows step through the mascots; swatches and outfits dress the current one.
	for range 2 {
		if err := tester.Click("Next picture"); err != nil {
			t.Fatalf("Click(Next picture): %v", err)
		}
	}
	if err := tester.Click("Color Mint"); err != nil {
		t.Fatalf("Click(Color Mint): %v", err)
	}
	if err := tester.Click("Detective"); err != nil {
		t.Fatalf("Click(Detective): %v", err)
	}
	tester.Frame()
	if s.NewBot.Avatar != "mascot:D1" || s.NewBot.AvatarColor != "#b5e3d8" || s.NewBot.AvatarOutfit != "detective" {
		t.Fatalf("draft after carousel = %+v", s.NewBot)
	}
	if texts := textsOf(tester); !strings.Contains(texts, "Mascot 3 of 19") {
		t.Fatalf("carousel description missing:\n%s", texts)
	}
}

func TestTemplateLinkReviewRejectsCloudAndInvalidDraftBeforeLocalImport(t *testing.T) {
	s := phase2State()
	s.OpenNewBot()
	s.NewBot.Name = "Keep my draft"
	s.OpenTemplates()
	localImportCount := 0
	cb := Callbacks{Palette: theme.Dark, OnImport: func() {
		localImportCount++
		s.OpenImport()
	}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1280, 900)
	tester.Frame()
	if err := tester.Click("From a link"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, test := range []struct{ input, message string }{
		{"https://app.onorca.dev/bots/share/aBc123?template=release", "does not download Orca cloud shares"},
		{"https://example.org/templates/pr-review?template=release", "isn’t a supported template reference"},
		{`{"templateId":"release","name":"Replace draft","mascot":"UNKNOWN"}`, "Unknown mascot"},
	} {
		s.TemplateLinkDraft = test.input
		tester.Frame()
		if err := tester.Click("Review draft"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if !s.TemplateFromLink || s.NewBot.Name != "Keep my draft" || s.NewBot.TemplateID != "" ||
			localImportCount != 0 || !strings.Contains(textsOf(tester), test.message) {
			t.Fatalf("invalid link mutated the draft or opened import: %q, draft=%+v, error=%q", test.input, s.NewBot, s.TemplateLinkErr)
		}
	}
	if err := tester.Click("Import from this computer"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if localImportCount != 1 || !s.ImportOpen || s.TemplateOpen || s.NewBotOpen {
		t.Fatal("local import did not replace the link dialog with the existing import wizard")
	}
}

func TestMascotArtworkDecodesForEveryOrcaId(t *testing.T) {
	if len(MascotIDs) != 20 {
		t.Fatalf("mascot ids = %d, want 20", len(MascotIDs))
	}
	if len(PickableMascotIDs) != 19 {
		t.Fatalf("pickable mascots = %d, want 19 (S2 retired)", len(PickableMascotIDs))
	}
	for _, id := range MascotIDs {
		src := MascotImageSource(id)
		if src == nil {
			t.Fatalf("mascot %s did not decode", id)
		}
		if w, h := ui.ImageSize(src); w != 256 || h != 256 {
			t.Fatalf("mascot %s size = %vx%v", id, w, h)
		}
	}
	if got, ok := ParseMascotAvatar("mascot:B1"); !ok || got != "B1" {
		t.Fatalf("parse mascot:B1 = %q %v", got, ok)
	}
	if _, ok := ParseMascotAvatar("mascot:NOPE"); ok {
		t.Fatal("unknown mascot id parsed")
	}
	// A bot avatar with mascot artwork renders without falling back or erroring.
	s := phase2State()
	s.SetBots([]Bot{{ID: "b1", Name: "Reviewer", Agent: "claude", Avatar: "mascot:B1", PermissionMode: "default", ItemsStale: "7"}})
	s.SelectedID = "b1"
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, Callbacks{Palette: theme.Dark}) }, 1000, 700)
	tester.Frame()
	if !tester.HasText("Reviewer") {
		t.Fatalf("bot row missing:\n%s", textsOf(tester))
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
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1100, 3200)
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
	if matches := FilterTemplateGroups(groups, "github release"); len(matches) != 1 || matches[0].Templates[0].ID != "release" {
		t.Fatalf("filter github release should match the connector: %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "github bug"); len(matches) != 0 {
		t.Fatalf("filter github bug should miss: %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "release readiness"); len(matches) != 1 || matches[0].Templates[0].ID != "release" {
		t.Fatalf("filter release readiness = %+v", matches)
	}
	if matches := FilterTemplateGroups(groups, "zzzz"); len(matches) != 0 {
		t.Fatalf("filter zzzz = %+v", matches)
	}
}

func TestSettingsMascotPickerSetsAvatarOnClickOnly(t *testing.T) {
	s := phase2State()
	s.SetBots([]Bot{{ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "default", Avatar: "upload:original", HomePath: "/tmp/bots/alpha"}})
	s.SelectedID, s.Tab = "b1", TabSettings
	var calls []string
	cb := Callbacks{Palette: theme.Dark, OnSetAvatar: func(b Bot, avatar, color, outfit string) {
		calls = append(calls, b.ID+"="+avatar+"/"+color+"/"+outfit)
	}}
	tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, 1100, 3200)
	tester.Frame()
	if strings.Contains(textsOf(tester), "Mascot B1") || len(calls) != 0 {
		t.Fatal("picker must be closed and silent until clicked")
	}
	if err := tester.Click("Mascots"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	for _, move := range []string{"Next picture", "Previous picture"} {
		if err := tester.Click(move); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	if !strings.Contains(textsOf(tester), "Your picture") || strings.Contains(textsOf(tester), "Color Mint") || len(calls) != 0 {
		t.Fatalf("round trip did not return to the upload without a write: %v\n%s", calls, textsOf(tester))
	}
	for _, control := range []string{"Save picture", "Mascots", "Next picture", "Color Mint", "Detective"} {
		if err := tester.Click(control); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	if len(calls) != 0 {
		t.Fatalf("preview changed saved picture: %v", calls)
	}
	if err := tester.Click("Save picture"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(calls) != 1 || calls[0] != "b1=mascot:A1/#b5e3d8/detective" || strings.Contains(textsOf(tester), "Choose a mascot") {
		t.Fatalf("save did not commit the chosen look once: %v", calls)
	}
}

func TestNewBotCarouselReturnsToUnsavedUpload(t *testing.T) {
	s := phase2State()
	s.NewBot.AvatarBase64 = "pending-picture"
	s.NewBotAvatar = MascotImageSource("A1")
	s.NewBotMascotOpen = true
	tester := ui.NewTester(func(c *ui.Context) { renderNewBotFields(c, s, theme.Dark, Callbacks{}) }, 900, 1000)
	tester.Frame()
	for _, move := range []string{"Previous picture", "Next picture"} {
		if err := tester.Click(move); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
	}
	if s.NewBot.Avatar != "" || s.NewBot.AvatarBase64 != "pending-picture" || !strings.Contains(textsOf(tester), "Picture ready") {
		t.Fatalf("new bot lost its pending upload: %+v", s.NewBot)
	}
}

func TestMascotLookLayersWearOutfitsAndRim(t *testing.T) {
	for _, dark := range []string{"#3a3f4b", "#1f2126"} {
		if !IsDarkMascotColor(dark) {
			t.Errorf("%s should be dark", dark)
		}
	}
	for _, light := range []string{DefaultMascotColor, "#ffffff", "#8fa3b8"} {
		if IsDarkMascotColor(light) {
			t.Errorf("%s should be light", light)
		}
	}
	for _, size := range []bool{false, true} {
		for _, outfit := range MascotOutfits {
			base, rim, face, faceRect, art := mascotLook{id: "A1", color: DefaultMascotColor, outfit: outfit, large: size}.layers()
			if base == nil || rim != nil {
				t.Fatalf("size large=%v outfit=%s: base/rim = %v/%v", size, outfit, base, rim)
			}
			if art.sheet == nil || art.at == [4]float32{} || art.rect[2] <= 0 {
				t.Fatalf("size large=%v outfit=%s: no outfit art %+v", size, outfit, art)
			}
			// Only the reviewer redraws the face (the eyes looking down).
			if outfit == "reviewer" && (face == nil || faceRect == [4]float32{}) {
				t.Fatalf("size large=%v: reviewer face missing", size)
			}
			if outfit != "reviewer" && face != nil {
				t.Fatalf("size large=%v outfit=%s: unexpected face", size, outfit)
			}
		}
	}
	if _, rim, _, _, _ := (mascotLook{id: "H2", color: "#1f2126"}).layers(); rim == nil {
		t.Fatal("dark color should draw the rim bitmap")
	}
	if _, _, _, _, art := (mascotLook{id: "A1", outfit: "nope"}).layers(); art.sheet != nil {
		t.Fatal("unknown outfit should draw nothing")
	}
}

func TestTemplateCategoryChipsWrapSoNoLabelIsClippedWhenNarrow(t *testing.T) {
	for _, width := range []int{520, 640, 900} {
		s := phase2State()
		s.OpenNewBot()
		s.OpenTemplates()
		cb := Callbacks{Palette: theme.Dark, OnNewBot: func() {}}
		tester := ui.NewTester(func(c *ui.Context) { Render(c, s, cb) }, width, 900)
		tester.Frame()
		var rows = map[float32]bool{}
		for _, cat := range templateCategories {
			r, ok := tester.Find(cat.Label)
			if !ok {
				t.Fatalf("width %d: category chip %q is not drawn", width, cat.Label)
			}
			if r.X < 0 || r.X+r.W > float32(width) {
				t.Fatalf("width %d: chip %q is clipped by the dialog (x=%.0f w=%.0f)", width, cat.Label, r.X, r.W)
			}
			rows[r.Y] = true
		}
		if width <= 640 && len(rows) < 2 {
			t.Fatalf("width %d: chips fit one row, so the test does not exercise wrapping", width)
		}
	}
}
