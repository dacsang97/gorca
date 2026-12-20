package automations

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func TestAutomationsSearchMatchesComposedWorkspace(t *testing.T) {
	id := "repo::/code/Mu\u0308nchen"
	name := "Révision"
	s := NewState()
	s.Rows = []HostAutomationRow{{
		Automation: orcarpc.AutomationItem{ID: "matched", Name: "Daily", WorkspaceID: &id},
		LatestRun:  &orcarpc.AutomationRunItem{WorkspaceDisplayName: &name},
	}, {Automation: orcarpc.AutomationItem{ID: "unrelated", Name: "Daily"}}}
	for _, query := range []string{"daily MÜNCHEN", "Re\u0301vision"} {
		s.SearchQuery = query
		if got := s.FilteredRows(); len(got) != 1 || got[0].Automation.ID != "matched" {
			t.Fatalf("search %q returned %+v", query, got)
		}
	}
}

func TestAutomationsMultiHostFilteringProfileResetAndOpenSession(t *testing.T) {
	s := NewState()

	wtLocal := "repo-1::/code/gorca"
	ptyLocal := "term_LOCAL1"
	paneLocal := "tab1:tab1"
	errText := "Precheck timed out"

	s.UpsertMachineCatalog("", "This computer", orcarpc.AutomationListResponse{
		Automations: []orcarpc.AutomationItem{
			{
				ID:            "auto-local-1",
				Name:          "Local Triage",
				AgentID:       "claude",
				Surface:       "terminal",
				WorkspaceMode: "existing",
				WorkspaceID:   &wtLocal,
				Enabled:       true,
				RRule:         "FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
				Timezone:      "UTC",
				UpdatedAt:     1000,
			},
		},
		Items: []orcarpc.AutomationListEntry{
			{
				AutomationID: "auto-local-1",
				Selector:     orcarpc.AutomationSelectorWire{Kind: "local"},
			},
		},
		LatestRuns: []orcarpc.AutomationRunItem{
			{
				ID:              "run-local-1",
				AutomationID:    "auto-local-1",
				RunNumber:       1,
				Status:          "completed",
				Trigger:         "scheduled",
				WorkspaceID:     &wtLocal,
				SessionKind:     "terminal",
				TerminalPtyID:   &ptyLocal,
				TerminalPaneKey: &paneLocal,
				OutputSnapshot: &orcarpc.AutomationOutputSnapshot{
					Format:    "plain_text",
					Content:   "preview…",
					Truncated: true,
				},
				CreatedAt: 2000,
			},
		},
	})

	wtRemote := "repo-rem::/srv/api"
	chatRemote := "sess_remote_chat"
	s.UpsertMachineCatalog("studio-1", "Studio Mac", orcarpc.AutomationListResponse{
		Automations: []orcarpc.AutomationItem{
			{
				ID:            "auto-rem-1",
				Name:          "Remote Nightly",
				AgentID:       "codex",
				Surface:       "chat",
				WorkspaceMode: "new_per_run",
				Enabled:       false,
				RRule:         "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=8;BYMINUTE=30",
				Timezone:      "UTC",
				UpdatedAt:     3000,
			},
		},
		Items: []orcarpc.AutomationListEntry{
			{
				AutomationID: "auto-rem-1",
				Selector:     orcarpc.AutomationSelectorWire{Kind: "ssh", TargetID: "ssh-1", TargetGeneration: 2},
			},
		},
		LatestRuns: []orcarpc.AutomationRunItem{
			{
				ID:            "run-rem-1",
				AutomationID:  "auto-rem-1",
				RunNumber:     4,
				Status:        "dispatch_failed",
				Trigger:       "manual",
				WorkspaceID:   &wtRemote,
				SessionKind:   "chat",
				ChatSessionID: &chatRemote,
				Error:         &errText,
				CreatedAt:     5000,
			},
		},
	})

	if !s.HasAttention() {
		t.Fatal("expected HasAttention() == true when remote run failed without runCancelled")
	}
	if s.HasActiveRemoteRun() {
		t.Fatal("expected HasActiveRemoteRun() == false when remote run is in final status")
	}

	// Filter by Machine, Enabled, Outcome, Agent
	s.FilterMachine = "studio-1"
	if got := s.FilteredRows(); len(got) != 1 || got[0].Automation.ID != "auto-rem-1" {
		t.Fatalf("machine filter failed: %+v", got)
	}
	s.FilterMachine = ""
	s.FilterEnabled = "enabled"
	if got := s.FilteredRows(); len(got) != 1 || got[0].Automation.ID != "auto-local-1" {
		t.Fatalf("enabled filter failed: %+v", got)
	}
	s.FilterEnabled = ""
	s.FilterOutcome = "failed"
	if got := s.FilteredRows(); len(got) != 1 || got[0].Automation.ID != "auto-rem-1" {
		t.Fatalf("outcome filter failed: %+v", got)
	}
	s.FilterOutcome = ""
	s.FilterAgent = "codex"
	if got := s.FilteredRows(); len(got) != 1 || got[0].Automation.ID != "auto-rem-1" {
		t.Fatalf("agent filter failed: %+v", got)
	}
	s.FilterAgent = ""

	// Render with ui.NewTester: select local row (whose preview snapshot is truncated -> must auto-request full run!),
	// and click [Open Session]
	s.SelectedRowKey = RowKey("", "auto-local-1")
	s.SelectedRunID = "run-local-1"

	var fetchedFullRunID string
	var openedMachineID, openedRunID string
	var openedWorkspace, openedLink string

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, Callbacks{
			Palette:     theme.Dark,
			RailVisible: true,
			Machines: []MachineInfo{
				{ID: "", Name: "This computer", Online: true},
				{ID: "studio-1", Name: "Studio Mac", Online: true},
			},
			OnOpenRunLink: func(_, workspaceID, link string) {
				openedWorkspace, openedLink = workspaceID, link
			},
			OnFetchFullRun: func(_, _, runID string) {
				fetchedFullRunID = runID
			},
			OnOpenSession: func(machineID string, _ orcarpc.AutomationItem, run orcarpc.AutomationRunItem) {
				openedMachineID = machineID
				openedRunID = run.ID
			},
		})
	}, 1100, 720)
	tester.Frame()

	if fetchedFullRunID != "run-local-1" {
		t.Fatalf("expected truncated preview snapshot to auto-fetch full runId 'run-local-1', got %q", fetchedFullRunID)
	}

	// Simulate full untruncated single run arriving AFTER its PTY exited / was pruned (`TerminalPtyID == nil`)
	// -> full content must be preserved AND "Resume Run" must STILL be available!
	dispatchedAt := int64(1950)
	s.UpsertSingleRun("", orcarpc.AutomationRunItem{
		ID:           "run-local-1",
		AutomationID: "auto-local-1",
		Status:       "completed",
		WorkspaceID:  &wtLocal,
		DispatchedAt: &dispatchedAt,
		OutputSnapshot: &orcarpc.AutomationOutputSnapshot{
			Format:    "plain_text",
			Content:   "Full untruncated 20KB report body! [Open report](file:///tmp/report.md)",
			Truncated: false,
		},
		CreatedAt: 2000,
	})
	if got := s.RunsByRowKey[RowKey("", "auto-local-1")][0].OutputSnapshot.Content; got != "Full untruncated 20KB report body! [Open report](file:///tmp/report.md)" {
		t.Fatalf("unexpected merged snapshot: %q", got)
	}
	tester.Frame()

	if err := tester.Click("Open report"); err != nil {
		t.Fatal(err)
	}
	if openedWorkspace != wtLocal || openedLink != "file:///tmp/report.md" {
		t.Fatalf("output link opened %q in %q", openedLink, openedWorkspace)
	}

	if err := tester.Click("Resume Run"); err != nil {
		t.Fatalf("Click(Resume Run): %v", err)
	}
	if openedMachineID != "" || openedRunID != "run-local-1" {
		t.Fatalf("expected Resume Run callback for pruned local run-local-1, got machine=%q run=%q", openedMachineID, openedRunID)
	}

	// Verify 1-click "Resume" button directly on the Runs dashboard table row as well!
	openedMachineID, openedRunID = "unset", ""
	s.ShowRunsList(RowKey("", "auto-local-1"))
	tester.Frame()
	if err := tester.Click("Resume"); err != nil {
		t.Fatalf("Click(Resume) on Runs dashboard row: %v", err)
	}
	if openedMachineID != "" || openedRunID != "run-local-1" {
		t.Fatalf("expected Runs dashboard Resume button to open local run-local-1, got machine=%q run=%q", openedMachineID, openedRunID)
	}

	// Profile switch clears local rows while preserving paired remote host rows!
	s.ResetForProfileSwitch()
	if len(s.Rows) != 1 || s.Rows[0].MachineID != "studio-1" {
		t.Fatalf("expected ResetForProfileSwitch to clear local rows and retain studio-1, got: %+v", s.Rows)
	}
	// Verify ExpectedOwner wraps `selector` with `targetGeneration` (`C1`)
	eo, _ := s.Rows[0].ExpectedOwner().(map[string]any)
	selMap, _ := eo["selector"].(map[string]any)
	if selMap["kind"] != "ssh" || selMap["targetId"] != "ssh-1" || selMap["targetGeneration"] != 2 {
		t.Fatalf("expected wrapped selector with targetGeneration=2, got: %#v", eo)
	}
}

func TestAutomationsEditorModalPinsRepoHooksTrustHashAndDefaultsTerminalSurface(t *testing.T) {
	s := NewState()
	machines := []MachineInfo{
		{
			ID:     "",
			Name:   "This computer",
			Online: true,
			Projects: []state.Project{
				{ID: "repo-gorca", Name: "gorca", Kind: "git", Path: "/code/gorca"},
			},
			Spaces: []state.Worktree{
				{ID: "repo-gorca::/code/gorca", RepoID: "repo-gorca", Name: "main", Path: "/code/gorca"},
			},
		},
	}
	s.OpenCreateModal("", machines)
	s.Editor.Name = "Nightly Worktree Audit"
	s.Editor.PromptBuf = ui.NewTextBuffer("Run tests and summarize failures")
	s.Editor.WorkspaceIndex = 1 // new_per_run
	s.Editor.SetupIndex = 1     // Run & pin trusted setup
	s.Editor.PermissionMode = "bypassPermissions"

	var hooksQueriedFor string
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, Callbacks{
			Palette:  theme.Dark,
			Machines: machines,
			OnLoadRepoHooks: func(machineID, repoID, baseBranch string) {
				hooksQueriedFor = machineID + "::" + repoID + "::" + baseBranch
				s.Editor.HooksLoading = false
				s.Editor.HooksInfo = &orcarpc.RepoHooksInfo{
					Found:          true,
					SetupCommands:  []string{"npm ci"},
					SetupTrustHash: "deadbeefcafe0123456789abcdef0123456789abcdef0123456789abcdef0123",
					TrustContent:   "npm ci",
				}
			},
		})
	}, 1100, 800)
	tester.Frame()

	if hooksQueriedFor != "::repo-gorca::" {
		t.Fatalf("expected modal to query repo.hooks for ::repo-gorca::, got %q", hooksQueriedFor)
	}
	if _, err := BuildEditorSubmission(&s.Editor, machines[0]); err != "Review and approve the current setup commands before saving." {
		t.Fatalf("unapproved setup must not be pinned: %q", err)
	}
	if err := tester.Click("Approve setup commands"); err != nil {
		t.Fatalf("approve displayed setup: %v", err)
	}

	// Verify hourly interval > 1 & custom 5-field cron compile without forbidden prefixes (`C2`), and runContext has workspace-run (`H1`)
	s.Editor.Preset = "hourly"
	s.Editor.IntervalHours = "4"
	sub, vErr := BuildEditorSubmission(&s.Editor, machines[0])
	if vErr != "" {
		t.Fatalf("BuildEditorSubmission failed: %v", vErr)
	}
	if sub.Payload["rrule"] != "0 */4 * * *" {
		t.Fatalf("expected hourly interval=4 to emit '0 */4 * * *', got %v", sub.Payload["rrule"])
	}
	rcMap, _ := sub.Payload["runContext"].(map[string]any)
	if rcMap["kind"] != "workspace-run" || rcMap["projectHostSetupId"] != "setup:local:repo-gorca" {
		t.Fatalf("expected Orca Mobile compatible runContext (kind=workspace-run, projectHostSetupId), got %#v", rcMap)
	}
	s.Editor.Preset = "custom"
	s.Editor.CustomSchedule = "0 9 * * 1-5"
	subCron, vErr2 := BuildEditorSubmission(&s.Editor, machines[0])
	if vErr2 != "" || subCron.Payload["rrule"] != "0 9 * * 1-5" {
		t.Fatalf("expected raw 5-field cron without CRON: prefix, got err=%q rrule=%v", vErr2, subCron.Payload["rrule"])
	}
	if sub.Payload["surface"] != "terminal" {
		t.Fatalf("expected default surface='terminal' for Orca Mobile Open-agent parity, got %v", sub.Payload["surface"])
	}
	if sub.Payload["setupDecision"] != "run" || sub.Payload["setupTrustHash"] != "deadbeefcafe0123456789abcdef0123456789abcdef0123456789abcdef0123" {
		t.Fatalf("expected pinned setupTrustHash in create payload, got %#v", sub.Payload)
	}
	if sub.Payload["creationKey"] == nil || sub.Payload["creationKey"] == "" {
		t.Fatalf("expected idempotent creationKey in create payload, got %#v", sub.Payload)
	}
	prefs, _ := sub.Payload["launchPreferences"].(map[string]any)
	if prefs["permissionMode"] != "bypassPermissions" {
		t.Fatalf("expected owner-local permissionMode='bypassPermissions', got %#v", prefs)
	}

	// Verify empty-state "Create First Automation" button opens the Create modal (`M2`)
	emptyState := NewState()
	emptyTester := ui.NewTester(func(c *ui.Context) {
		Render(c, emptyState, Callbacks{Palette: theme.Dark, Machines: machines})
	}, 900, 640)
	emptyTester.Frame()
	if err := emptyTester.Click("Create First Automation"); err != nil {
		t.Fatalf("Click(Create First Automation): %v", err)
	}
	if !emptyState.Editor.Open {
		t.Fatal("expected clicking 'Create First Automation' in empty state to open Create modal")
	}
}

func TestAutomationSetupEditDoesNotReuseApprovalForChangedOrUninspectedCommands(t *testing.T) {
	s := NewState()
	s.OpenEditModal(HostAutomationRow{Automation: orcarpc.AutomationItem{
		ID: "auto-1", Name: "Nightly", Prompt: "Run tests", ProjectID: "repo-1",
		WorkspaceMode: "new_per_run", SetupDecision: "run", SetupTrustHash: "previous-pin",
		RRule: "0 9 * * *", Timezone: "UTC",
	}})
	d := &s.Editor
	mach := MachineInfo{Projects: []state.Project{{ID: "repo-1", Path: "/repo"}}}
	d.HooksLoadedFor = d.hookTarget()
	d.HooksInfo = &orcarpc.RepoHooksInfo{SetupTrustHash: "previous-pin", TrustContent: "echo previous"}

	if sub, err := BuildEditorSubmission(d, mach); err != "" || sub.Payload["setupTrustHash"] != "previous-pin" {
		t.Fatalf("an unchanged, inspected pin should be reusable: %+v, %q", sub.Payload, err)
	}
	d.HooksInfo = &orcarpc.RepoHooksInfo{SetupTrustHash: "changed-pin", TrustContent: "echo changed"}
	if _, err := BuildEditorSubmission(d, mach); err != "Review and approve the current setup commands before saving." {
		t.Fatalf("changed content silently reused approval: %q", err)
	}
	d.BaseBranch = "release"
	if _, err := BuildEditorSubmission(d, mach); err != "Wait for the current setup commands to be checked." {
		t.Fatalf("a changed branch used a previous inspection: %q", err)
	}
	d.HooksLoadedFor = d.hookTarget()
	d.HooksErr = "Inspection failed."
	if _, err := BuildEditorSubmission(d, mach); err != d.HooksErr {
		t.Fatalf("failed inspection allowed submission: %q", err)
	}
	d.HooksInfo, d.HooksErr = &orcarpc.RepoHooksInfo{}, ""
	if sub, err := BuildEditorSubmission(d, mach); err != "" || sub.Payload["setupTrustHash"] != "" {
		t.Fatalf("an empty inspection should clear the stale pin: %+v, %q", sub.Payload, err)
	}
}

func TestAutomationsDrillDownNavigationTemplatesAndStudioPayload(t *testing.T) {
	machines := []MachineInfo{
		{
			ID:     "",
			Name:   "This computer",
			Online: true,
			Projects: []state.Project{
				{ID: "repo-gorca", Name: "gorca", Kind: "git", Path: "/code/gorca"},
			},
			Spaces: []state.Worktree{
				{ID: "repo-gorca::/code/gorca", RepoID: "repo-gorca", RepoName: "gorca", Name: "main", Path: "/code/gorca"},
			},
		},
	}

	// 1. Clicking a starter template card in Empty State opens Create studio pre-filled with template values
	tplState := NewState()
	tplTester := ui.NewTester(func(c *ui.Context) {
		Render(c, tplState, Callbacks{Palette: theme.Dark, Machines: machines})
	}, 1100, 760)
	tplTester.Frame()
	if err := tplTester.Click("Release readiness"); err != nil {
		t.Fatalf("Click(Release readiness template): %v", err)
	}
	if !tplState.Editor.Open || tplState.Editor.Name != "Release readiness" || tplState.Editor.Preset != "weekly" || tplState.Editor.Weekday != "FR" {
		t.Fatalf("expected Release readiness template to prefill studio draft, got %+v", tplState.Editor)
	}

	// Verify missedRunGraceMinutes & precheck.timeoutSeconds compile into RPC payload
	tplState.Editor.MissedRunGraceMinutes = "180"
	tplState.Editor.PrecheckCommand = "git fetch -q origin"
	tplState.Editor.PrecheckTimeoutSeconds = "120"
	sub, vErr := BuildEditorSubmission(&tplState.Editor, machines[0])
	if vErr != "" {
		t.Fatalf("BuildEditorSubmission from template failed: %v", vErr)
	}
	if sub.Payload["missedRunGraceMinutes"] != 180 {
		t.Fatalf("expected missedRunGraceMinutes=180, got %v", sub.Payload["missedRunGraceMinutes"])
	}
	pcMap, _ := sub.Payload["precheck"].(map[string]any)
	if pcMap["command"] != "git fetch -q origin" || pcMap["timeoutSeconds"] != 120 {
		t.Fatalf("expected precheck command + timeoutSeconds=120, got %#v", pcMap)
	}
	if sub.Payload["rrule"] != "FREQ=WEEKLY;BYDAY=FR;BYHOUR=15;BYMINUTE=0" {
		t.Fatalf("expected Friday 15:00 RRULE, got %v", sub.Payload["rrule"])
	}

	// 2. Drill-down flow: Automations Table -> Automation Detail -> All N runs -> Run Details -> Breadcrumb back
	s := NewState()
	wt := "repo-gorca::/code/gorca"
	spend := 0.25
	s.UpsertMachineCatalog("", "This computer", orcarpc.AutomationListResponse{
		Automations: []orcarpc.AutomationItem{
			{
				ID:                    "auto-drill-1",
				Name:                  "Weekday repo audit",
				Prompt:                "Audit dependencies and tests.",
				AgentID:               "claude",
				Surface:               "terminal",
				ProjectID:             "repo-gorca",
				WorkspaceMode:         "existing",
				WorkspaceID:           &wt,
				Timezone:              "UTC",
				RRule:                 "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=0",
				Enabled:               true,
				MissedRunGraceMinutes: 720,
				UpdatedAt:             10_000,
			},
		},
		Items: []orcarpc.AutomationListEntry{
			{
				AutomationID: "auto-drill-1",
				Selector:     orcarpc.AutomationSelectorWire{Kind: "local"},
				UsageSummary: &orcarpc.AutomationUsageSummaryWire{
					KnownRuns:        2,
					TotalTokens:      42_000,
					EstimatedCostUSD: &spend,
				},
			},
		},
		LatestRuns: []orcarpc.AutomationRunItem{
			{
				ID:           "run-2",
				AutomationID: "auto-drill-1",
				RunNumber:    2,
				Status:       "completed",
				Trigger:      "scheduled",
				WorkspaceID:  &wt,
				CreatedAt:    20_000,
			},
		},
	})
	lastOccurrence := int64(30_000)
	s.UpsertRuns("", "auto-drill-1", []orcarpc.AutomationRunItem{
		{
			ID:               "run-1",
			AutomationID:     "auto-drill-1",
			RunNumber:        1,
			Status:           "skipped",
			Trigger:          "scheduled",
			WorkspaceID:      &wt,
			CreatedAt:        15_000,
			ScheduledFor:     14_000,
			OccurrenceCount:  3,
			LastOccurrenceAt: &lastOccurrence,
		},
	})

	// Default landing view must be "automations" (even after background UpsertRuns!)
	if got := s.EffectivePageView(); got != "automations" {
		t.Fatalf("expected initial EffectivePageView() == 'automations', got %q", got)
	}

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, Callbacks{Palette: theme.Dark, RailVisible: true, Machines: machines})
	}, 1200, 800)
	tester.Frame()

	// Click row to drill into Automation Detail
	if err := tester.Click("Weekday repo audit"); err != nil {
		t.Fatalf("Click(Weekday repo audit row): %v", err)
	}
	if got := s.EffectivePageView(); got != "detail" {
		t.Fatalf("expected EffectivePageView() == 'detail' after row click, got %q", got)
	}
	if !tester.HasText("$0.25") {
		t.Fatal("expected Automation Detail health strip to render '$0.25' Est. spend")
	}

	// Click "All 2 runs" in Recent runs rail to view Runs dashboard filtered to this automation
	if err := tester.Click("All 2 runs"); err != nil {
		t.Fatalf("Click(All 2 runs): %v", err)
	}
	if got := s.EffectivePageView(); got != "runs" || s.RunsAutoFilterKey != RowKey("", "auto-drill-1") {
		t.Fatalf("expected Runs dashboard filtered to auto-drill-1, got view=%q filter=%q", got, s.RunsAutoFilterKey)
	}

	entries := s.FilteredRunEntries()
	if len(entries) != 2 || entries[0].Run.ID != "run-1" {
		t.Fatal("expected the folded run to appear first by its latest occurrence")
	}
	if !tester.HasText("3 times · " + FormatTimestampCompact(lastOccurrence)) {
		t.Fatal("expected the folded row to show its count and latest occurrence")
	}

	// Click Run #2 row in Runs dashboard to drill into Run Details
	if err := tester.Click("Weekday repo audit Run 2"); err != nil {
		t.Fatalf("Click(Weekday repo audit Run 2): %v", err)
	}
	if got := s.EffectivePageView(); got != "run" || s.SelectedRunID != "run-2" {
		t.Fatalf("expected Run Details for run-2, got view=%q run=%q", got, s.SelectedRunID)
	}

	// Click Older run stepper to inspect Run #1
	if err := tester.Click("Older run"); err != nil {
		t.Fatalf("Click(Older run): %v", err)
	}
	if s.SelectedRunID != "run-1" {
		t.Fatalf("expected Older run stepper to select run-1, got %q", s.SelectedRunID)
	}

	// Click breadcrumb "Automations" to return to root table
	if err := tester.Click("Automations"); err != nil {
		t.Fatalf("Click(Automations breadcrumb): %v", err)
	}
	if got := s.EffectivePageView(); got != "automations" {
		t.Fatalf("expected breadcrumb click to return to 'automations' list, got %q", got)
	}
}

func TestRunStatusLabelsShowInterruptedRuns(t *testing.T) {
	if label, tone := RunStatusBadge("dispatch_failed", "runInterrupted"); label != "Interrupted" || tone != uikit.ToneDanger {
		t.Fatalf("RunStatusBadge(runInterrupted) = %q, %v", label, tone)
	}
	p := theme.ForMode(theme.ModeDark, true)
	if label, _, _ := runOutcomeVisual("dispatch_failed", "runInterrupted", p); label != "Interrupted" {
		t.Fatalf("runOutcomeVisual(runInterrupted) = %q", label)
	}
	if label, _, _ := runOutcomeVisual("dispatch_failed", "", p); label != "Failed" {
		t.Fatalf("runOutcomeVisual(no error code) = %q", label)
	}
}
