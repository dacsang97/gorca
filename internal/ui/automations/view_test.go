package automations

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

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

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, s, Callbacks{
			Palette:     theme.Dark,
			RailVisible: true,
			Machines: []MachineInfo{
				{ID: "", Name: "This computer", Online: true},
				{ID: "studio-1", Name: "Studio Mac", Online: true},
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

	// Simulate full untruncated single run arriving, then a subsequent list preview refresh -> full content must be preserved!
	s.UpsertSingleRun("", orcarpc.AutomationRunItem{
		ID:              "run-local-1",
		AutomationID:    "auto-local-1",
		Status:          "completed",
		WorkspaceID:     &wtLocal,
		TerminalPtyID:   &ptyLocal,
		TerminalPaneKey: &paneLocal,
		OutputSnapshot: &orcarpc.AutomationOutputSnapshot{
			Format:    "plain_text",
			Content:   "Full untruncated 20KB report body!",
			Truncated: false,
		},
		CreatedAt: 2000,
	})
	if got := s.RunsByRowKey[RowKey("", "auto-local-1")][0].OutputSnapshot.Content; got != "Full untruncated 20KB report body!" {
		t.Fatalf("unexpected merged snapshot: %q", got)
	}

	if err := tester.Click("Open Session"); err != nil {
		t.Fatalf("Click(Open Session): %v", err)
	}
	if openedMachineID != "" || openedRunID != "run-local-1" {
		t.Fatalf("expected Open Session callback for local run-local-1, got machine=%q run=%q", openedMachineID, openedRunID)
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
				}
			},
		})
	}, 1100, 800)
	tester.Frame()

	if hooksQueriedFor != "::repo-gorca::" {
		t.Fatalf("expected modal to query repo.hooks for ::repo-gorca::, got %q", hooksQueriedFor)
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
