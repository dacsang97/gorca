package automations

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Validate IANA names on clients without system tzdata.

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

// EditorDraft is what the automation editor edits. Its fields are signals the
// form binds, made once with NewEditorDraft: opening the editor writes new
// values into them, and nothing else does, so what the user typed stays
// whatever polls bring.
type EditorDraft struct {
	Open                   *ui.Signal[bool]
	IsEdit                 *ui.Signal[bool]
	MachineID              *ui.Signal[string]
	Name                   *ui.Signal[string]
	AgentID                *ui.Signal[string]
	SurfaceIndex           *ui.Signal[int] // 0 = Terminal (default), 1 = Chat (Zero-PTY Relay opt-in)
	PermissionMode         *ui.Signal[string]
	Model                  *ui.Signal[string]
	ExtraAgentArgs         *ui.Signal[string]
	PromptBuf              *ui.Signal[*ui.TextBuffer] // A new buffer for each opening of the editor
	WorkspaceIndex         *ui.Signal[int]            // 0 = Existing workspace, 1 = New worktree per run
	WorkspaceID            *ui.Signal[string]
	RepoID                 *ui.Signal[string]
	BaseBranch             *ui.Signal[string]
	SetupIndex             *ui.Signal[int] // 0 = Skip orca.yaml setup, 1 = Run with an approved pin
	HooksLoadedFor         *ui.Signal[string]
	HooksLoading           *ui.Signal[bool]
	HooksInfo              *ui.Signal[*orcarpc.RepoHooksInfo]
	HooksErr               *ui.Signal[string]
	setupApproval          *ui.Signal[setupApproval]
	ReuseSession           *ui.Signal[bool]
	Preset                 *ui.Signal[string] // "daily" | "weekdays" | "hourly" | "weekly" | "custom"
	TimeHHMM               *ui.Signal[string]
	IntervalHours          *ui.Signal[string]
	Weekday                *ui.Signal[string]
	CustomSchedule         *ui.Signal[string] // 5-field cron or RRULE
	Timezone               *ui.Signal[string]
	MissedRunGraceMinutes  *ui.Signal[string]
	PrecheckCommand        *ui.Signal[string]
	PrecheckTimeoutSeconds *ui.Signal[string]
	TimeoutMinutes         *ui.Signal[string]
	KeepWorkspaces         *ui.Signal[string]
	AdvancedOpen           *ui.Signal[bool]
	TemplateMenuOpen       *ui.Signal[bool]
	ValidationErr          *ui.Signal[string]
	Submitting             *ui.Signal[bool]

	// Set as the editor opens, and not shown.
	EditID           string
	ExpectedOwner    any
	CreationKey      string
	Enabled          bool
	originalTimezone string
}

func NewEditorDraft() EditorDraft {
	return EditorDraft{
		Open:                   ui.NewSignal(false),
		IsEdit:                 ui.NewSignal(false),
		MachineID:              ui.NewSignal(""),
		Name:                   ui.NewSignal(""),
		AgentID:                ui.NewSignal(""),
		SurfaceIndex:           ui.NewSignal(0),
		PermissionMode:         ui.NewSignal(""),
		Model:                  ui.NewSignal(""),
		ExtraAgentArgs:         ui.NewSignal(""),
		PromptBuf:              ui.NewSignal(ui.NewTextBuffer("")),
		WorkspaceIndex:         ui.NewSignal(0),
		WorkspaceID:            ui.NewSignal(""),
		RepoID:                 ui.NewSignal(""),
		BaseBranch:             ui.NewSignal(""),
		SetupIndex:             ui.NewSignal(0),
		HooksLoadedFor:         ui.NewSignal(""),
		HooksLoading:           ui.NewSignal(false),
		HooksInfo:              ui.NewSignal[*orcarpc.RepoHooksInfo](nil),
		HooksErr:               ui.NewSignal(""),
		setupApproval:          ui.NewSignal(setupApproval{}),
		ReuseSession:           ui.NewSignal(false),
		Preset:                 ui.NewSignal(""),
		TimeHHMM:               ui.NewSignal(""),
		IntervalHours:          ui.NewSignal(""),
		Weekday:                ui.NewSignal(""),
		CustomSchedule:         ui.NewSignal(""),
		Timezone:               ui.NewSignal(""),
		MissedRunGraceMinutes:  ui.NewSignal(""),
		PrecheckCommand:        ui.NewSignal(""),
		PrecheckTimeoutSeconds: ui.NewSignal(""),
		TimeoutMinutes:         ui.NewSignal(""),
		KeepWorkspaces:         ui.NewSignal(""),
		AdvancedOpen:           ui.NewSignal(false),
		TemplateMenuOpen:       ui.NewSignal(false),
		ValidationErr:          ui.NewSignal(""),
		Submitting:             ui.NewSignal(false),
	}
}

// reset empties the draft before the editor opens on another one.
func (d *EditorDraft) reset() {
	d.IsEdit.Set(false)
	d.MachineID.Set("")
	d.Name.Set("")
	d.AgentID.Set("")
	d.SurfaceIndex.Set(0)
	d.PermissionMode.Set("")
	d.Model.Set("")
	d.ExtraAgentArgs.Set("")
	d.PromptBuf.Set(ui.NewTextBuffer(""))
	d.WorkspaceIndex.Set(0)
	d.WorkspaceID.Set("")
	d.RepoID.Set("")
	d.BaseBranch.Set("")
	d.SetupIndex.Set(0)
	d.HooksLoadedFor.Set("")
	d.HooksLoading.Set(false)
	d.HooksInfo.Set(nil)
	d.HooksErr.Set("")
	d.setupApproval.Set(setupApproval{})
	d.ReuseSession.Set(false)
	d.Preset.Set("")
	d.TimeHHMM.Set("")
	d.IntervalHours.Set("")
	d.Weekday.Set("")
	d.CustomSchedule.Set("")
	d.Timezone.Set("")
	d.MissedRunGraceMinutes.Set("")
	d.PrecheckCommand.Set("")
	d.PrecheckTimeoutSeconds.Set("")
	d.TimeoutMinutes.Set("")
	d.KeepWorkspaces.Set("")
	d.AdvancedOpen.Set(false)
	d.TemplateMenuOpen.Set(false)
	d.ValidationErr.Set("")
	d.Submitting.Set(false)
	d.EditID, d.ExpectedOwner, d.CreationKey, d.Enabled, d.originalTimezone = "", nil, "", false, ""
}

type setupApproval struct {
	target string
	hash   string
}

func (d *EditorDraft) hookTarget() string {
	return d.MachineID.Get() + "::" + d.RepoID.Get() + "::" + strings.TrimSpace(d.BaseBranch.Get())
}

type EditorSubmission struct {
	IsEdit        bool
	MachineID     string
	AutomationID  string
	ExpectedOwner any
	Payload       map[string]any
}

func (s *State) OpenCreateModal(defaultMachineID string, machines []MachineInfo) {
	tz := defaultIANATimezone()
	wsID := ""
	repoID := ""
	for _, m := range machines {
		if m.ID == defaultMachineID {
			for _, p := range m.Projects {
				if p.Kind != "folder" {
					repoID = p.ID
					break
				}
			}
			if repoID == "" && len(m.Projects) > 0 {
				repoID = m.Projects[0].ID
			}
			for _, sp := range m.Spaces {
				if repoID != "" && sp.RepoID == repoID {
					wsID = sp.ID
					break
				}
			}
			if wsID == "" && len(m.Spaces) > 0 {
				wsID = m.Spaces[0].ID
				if repoID == "" && m.Spaces[0].RepoID != "" {
					repoID = m.Spaces[0].RepoID
				}
			}
			break
		}
	}
	d := &s.Editor
	d.reset()
	d.CreationKey = newCreationUUID()
	d.MachineID.Set(defaultMachineID)
	d.AgentID.Set("claude")
	d.PermissionMode.Set("default")
	d.WorkspaceID.Set(wsID)
	d.RepoID.Set(repoID)
	d.Preset.Set("daily")
	d.TimeHHMM.Set("09:00")
	d.IntervalHours.Set("4")
	d.Weekday.Set("MO")
	d.Timezone.Set(tz)
	d.MissedRunGraceMinutes.Set("720")
	d.PrecheckTimeoutSeconds.Set("60")
	d.TimeoutMinutes.Set("60")
	d.KeepWorkspaces.Set("5")
	d.Enabled = true
	d.Open.Set(true)
}

func (s *State) OpenCreateModalFromTemplate(defaultMachineID string, machines []MachineInfo, tpl AutomationTemplate) {
	s.OpenCreateModal(defaultMachineID, machines)
	ApplyTemplate(&s.Editor, tpl)
}

func (s *State) OpenEditModal(row HostAutomationRow) {
	a := row.Automation
	surfIdx := 0
	if strings.EqualFold(a.Surface, "chat") && SupportsStructuredChat(a.AgentID) {
		surfIdx = 1
	}
	permMode := "default"
	model := ""
	if a.LaunchPreferences != nil {
		if a.LaunchPreferences.PermissionMode != "" {
			permMode = a.LaunchPreferences.PermissionMode
		}
		model = a.LaunchPreferences.Model
	}
	wsIdx := 0
	if a.WorkspaceMode == "new_per_run" {
		wsIdx = 1
	}
	wsID := ""
	if a.WorkspaceID != nil {
		wsID = *a.WorkspaceID
	}
	repoID := a.ProjectID
	if a.RunContext != nil && a.RunContext.RepoID != "" {
		repoID = a.RunContext.RepoID
	}
	baseBranch := ""
	if a.BaseBranch != nil {
		baseBranch = *a.BaseBranch
	}
	setupIdx := 0
	if a.SetupDecision == "run" {
		setupIdx = 1
	}
	precheckCmd := ""
	precheckTimeout := "60"
	if a.Precheck != nil {
		precheckCmd = a.Precheck.Command
		if a.Precheck.TimeoutSeconds > 0 {
			precheckTimeout = strconv.Itoa(a.Precheck.TimeoutSeconds)
		}
	}
	graceStr := "720"
	if a.MissedRunGraceMinutes > 0 {
		graceStr = strconv.Itoa(a.MissedRunGraceMinutes)
	}
	timeoutStr := "60"
	if a.RunTimeoutMinutes != nil && *a.RunTimeoutMinutes > 0 {
		timeoutStr = strconv.Itoa(*a.RunTimeoutMinutes)
	}
	keepStr := "5"
	if a.KeepCleanWorkspaces != nil && *a.KeepCleanWorkspaces >= 0 {
		keepStr = strconv.Itoa(*a.KeepCleanWorkspaces)
	}
	preset, hhmm, interval, weekday, custom := inferDraftScheduleFromRRule(a.RRule)
	tz := firstNonEmptyStr(a.Timezone, defaultIANATimezone())
	advOpen := strings.TrimSpace(model) != "" ||
		strings.TrimSpace(a.ExtraAgentArgs) != "" ||
		strings.TrimSpace(precheckCmd) != ""

	d := &s.Editor
	d.reset()
	d.IsEdit.Set(true)
	d.EditID = a.ID
	d.ExpectedOwner = row.ExpectedOwner()
	d.MachineID.Set(row.MachineID)
	d.Name.Set(a.Name)
	d.AgentID.Set(firstNonEmptyStr(a.AgentID, "claude"))
	d.SurfaceIndex.Set(surfIdx)
	d.PermissionMode.Set(permMode)
	d.Model.Set(model)
	d.ExtraAgentArgs.Set(a.ExtraAgentArgs)
	d.PromptBuf.Set(ui.NewTextBuffer(a.Prompt))
	d.WorkspaceIndex.Set(wsIdx)
	d.WorkspaceID.Set(wsID)
	d.RepoID.Set(repoID)
	d.BaseBranch.Set(baseBranch)
	d.SetupIndex.Set(setupIdx)
	d.ReuseSession.Set(a.ReuseSession)
	d.Preset.Set(preset)
	d.TimeHHMM.Set(hhmm)
	d.IntervalHours.Set(interval)
	d.Weekday.Set(weekday)
	d.CustomSchedule.Set(custom)
	d.Timezone.Set(tz)
	d.originalTimezone = tz
	d.MissedRunGraceMinutes.Set(graceStr)
	d.PrecheckCommand.Set(precheckCmd)
	d.PrecheckTimeoutSeconds.Set(precheckTimeout)
	d.TimeoutMinutes.Set(timeoutStr)
	d.KeepWorkspaces.Set(keepStr)
	d.Enabled = a.Enabled
	d.AdvancedOpen.Set(advOpen)
	if a.SetupTrustHash != "" {
		d.setupApproval.Set(setupApproval{target: d.hookTarget(), hash: a.SetupTrustHash})
	}

	d.Open.Set(true)
}

func (d *EditorDraft) setupInspectionError() string {
	if d.HooksErr.Get() != "" {
		return d.HooksErr.Get()
	}
	info := d.HooksInfo.Get()
	if info == nil || (info.SetupTrustHash != "" && strings.TrimSpace(info.TrustContent) == "") ||
		(info.SetupTrustHash == "" && len(info.SetupCommands) != 0) {
		return "Could not inspect setup commands."
	}
	return ""
}

// BuildEditorSubmission validates `EditorDraft` and compiles the RPC payload for `automation.create` / `automation.update`,
// including `creationKey`, default `"terminal"` surface, owner `permissionMode`, `missedRunGraceMinutes`, `precheck`, and `setupTrustHash` pinning.
func BuildEditorSubmission(d *EditorDraft, mach MachineInfo) (EditorSubmission, string) {
	name := strings.TrimSpace(d.Name.Get())
	if name == "" {
		return EditorSubmission{}, "Automation name is required."
	}
	prompt := ""
	if d.PromptBuf.Get() != nil {
		prompt = strings.TrimSpace(d.PromptBuf.Get().String())
	}
	if prompt == "" {
		return EditorSubmission{}, "Prompt is required."
	}

	rruleOrSchedule, schedKey, schedErr := compileDraftSchedule(d)
	if schedErr != "" {
		return EditorSubmission{}, schedErr
	}
	tz := strings.TrimSpace(d.Timezone.Get())
	baselineTZ := d.originalTimezone
	if !d.IsEdit.Get() {
		baselineTZ = defaultIANATimezone()
		if tz == "" {
			tz = baselineTZ
		}
	}
	zoneChanged := tz != baselineTZ
	if !d.IsEdit.Get() || zoneChanged {
		if _, err := time.LoadLocation(tz); tz == "" || tz == "Local" || err != nil {
			return EditorSubmission{}, fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz)
		}
	}

	surface := "terminal"
	if d.SurfaceIndex.Get() == 1 && SupportsStructuredChat(d.AgentID.Get()) {
		surface = "chat"
	}

	payload := map[string]any{
		"name":           name,
		"prompt":         prompt,
		"agentId":        d.AgentID.Get(),
		"surface":        surface,
		"enabled":        d.Enabled,
		"extraAgentArgs": strings.TrimSpace(d.ExtraAgentArgs.Get()),
	}
	if !d.IsEdit.Get() || zoneChanged {
		payload["timezone"] = tz
	}
	if zoneChanged {
		// Upstream hosts otherwise preserve a previously explicit zone on update.
		payload["timezoneExplicit"] = true
	}
	if !d.IsEdit.Get() && d.CreationKey != "" {
		payload["creationKey"] = d.CreationKey
	}
	payload[schedKey] = rruleOrSchedule

	if d.WorkspaceIndex.Get() == 0 {
		if strings.TrimSpace(d.WorkspaceID.Get()) == "" {
			return EditorSubmission{}, "Please select a target workspace."
		}
		payload["workspaceMode"] = "existing"
		payload["workspaceId"] = strings.TrimSpace(d.WorkspaceID.Get())
		payload["reuseSession"] = d.ReuseSession.Get()
	} else {
		if strings.TrimSpace(d.RepoID.Get()) == "" {
			return EditorSubmission{}, "Please select a project repository for new worktrees."
		}
		repoID := strings.TrimSpace(d.RepoID.Get())
		payload["workspaceMode"] = "new_per_run"
		payload["projectId"] = repoID
		repoPath := ""
		for _, pr := range mach.Projects {
			if pr.ID == repoID {
				repoPath = pr.Path
				break
			}
		}
		payload["runContext"] = map[string]any{
			"kind":               "workspace-run",
			"projectId":          repoID,
			"hostId":             "local",
			"projectHostSetupId": "setup:local:" + repoID,
			"repoId":             repoID,
			"path":               repoPath,
		}
		if bb := strings.TrimSpace(d.BaseBranch.Get()); bb != "" {
			payload["baseBranch"] = bb
		} else {
			payload["baseBranch"] = nil
		}
		if d.SetupIndex.Get() == 1 {
			target := d.hookTarget()
			if d.HooksLoading.Get() || d.HooksLoadedFor.Get() != target {
				return EditorSubmission{}, "Wait for the current setup commands to be checked."
			}
			if problem := d.setupInspectionError(); problem != "" {
				return EditorSubmission{}, problem
			}
			info := d.HooksInfo.Get()
			if info.SetupTrustHash != "" && d.setupApproval.Get() != (setupApproval{target: target, hash: info.SetupTrustHash}) {
				return EditorSubmission{}, "Review and approve the current setup commands before saving."
			}
			payload["setupDecision"] = "run"
			payload["setupTrustHash"] = info.SetupTrustHash
		} else {
			payload["setupDecision"] = "skip"
			payload["setupTrustHash"] = ""
		}
	}

	prefs := map[string]any{}
	if m := strings.TrimSpace(d.Model.Get()); m != "" {
		prefs["model"] = m
	}
	if d.MachineID.Get() == "" && d.PermissionMode.Get() != "" && d.PermissionMode.Get() != "default" {
		prefs["permissionMode"] = d.PermissionMode.Get()
	}
	if len(prefs) > 0 {
		payload["launchPreferences"] = prefs
	}

	if graceStr := strings.TrimSpace(d.MissedRunGraceMinutes.Get()); graceStr != "" {
		graceMins, err := strconv.Atoi(graceStr)
		if err != nil || graceMins < 1 {
			return EditorSubmission{}, "Missed-run grace must be at least 1 minute."
		}
		payload["missedRunGraceMinutes"] = graceMins
	}

	if pc := strings.TrimSpace(d.PrecheckCommand.Get()); pc != "" {
		pcTimeout := 60
		if toStr := strings.TrimSpace(d.PrecheckTimeoutSeconds.Get()); toStr != "" {
			parsed, err := strconv.Atoi(toStr)
			if err != nil || parsed < 1 || parsed > 600 {
				return EditorSubmission{}, "Precheck timeout must be between 1 and 600 seconds."
			}
			pcTimeout = parsed
		}
		payload["precheck"] = map[string]any{
			"command":        pc,
			"timeoutSeconds": pcTimeout,
		}
	} else {
		payload["precheck"] = nil
	}

	if tmStr := strings.TrimSpace(d.TimeoutMinutes.Get()); tmStr != "" {
		tm, err := strconv.Atoi(tmStr)
		if err != nil || tm < 1 || tm > 1440 {
			return EditorSubmission{}, "Run timeout must be between 1 and 1440 minutes."
		}
		payload["runTimeoutMinutes"] = tm
	}
	if d.WorkspaceIndex.Get() == 1 {
		if kwStr := strings.TrimSpace(d.KeepWorkspaces.Get()); kwStr != "" {
			kw, err := strconv.Atoi(kwStr)
			if err != nil || kw < 0 || kw > 100 {
				return EditorSubmission{}, "Keep clean worktrees must be between 0 and 100."
			}
			payload["keepCleanWorkspaces"] = kw
		}
	}

	return EditorSubmission{
		IsEdit:        d.IsEdit.Get(),
		MachineID:     d.MachineID.Get(),
		AutomationID:  d.EditID,
		ExpectedOwner: d.ExpectedOwner,
		Payload:       payload,
	}, ""
}

func compileDraftSchedule(d *EditorDraft) (val any, key string, errMsg string) {
	parseHHMM := func(s string) (int, int, bool) {
		parts := strings.Split(strings.TrimSpace(s), ":")
		if len(parts) != 2 {
			return 0, 0, false
		}
		h, e1 := strconv.Atoi(parts[0])
		m, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
			return 0, 0, false
		}
		return h, m, true
	}

	switch d.Preset.Get() {
	case "daily":
		h, m, ok := parseHHMM(d.TimeHHMM.Get())
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		return fmt.Sprintf("FREQ=DAILY;BYHOUR=%d;BYMINUTE=%d", h, m), "rrule", ""
	case "weekdays":
		h, m, ok := parseHHMM(d.TimeHHMM.Get())
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=%d;BYMINUTE=%d", h, m), "rrule", ""
	case "hourly":
		iv, err := strconv.Atoi(strings.TrimSpace(d.IntervalHours.Get()))
		if err != nil || iv < 1 || iv > 24 {
			return nil, "", "Hourly interval must be between 1 and 24 hours."
		}
		if iv == 1 {
			return "FREQ=HOURLY;BYMINUTE=0", "rrule", ""
		}
		return fmt.Sprintf("0 */%d * * *", iv), "rrule", ""
	case "weekly":
		h, m, ok := parseHHMM(d.TimeHHMM.Get())
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		day := strings.ToUpper(strings.TrimSpace(d.Weekday.Get()))
		if day == "" {
			day = "MO"
		}
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=%s;BYHOUR=%d;BYMINUTE=%d", day, h, m), "rrule", ""
	case "custom":
		raw := strings.TrimSpace(d.CustomSchedule.Get())
		if raw == "" {
			return nil, "", "Enter a 5-field cron expression or RRULE."
		}
		if len(raw) >= 5 && strings.EqualFold(raw[:5], "CRON:") {
			raw = strings.TrimSpace(raw[5:])
		}
		if strings.Contains(strings.ToUpper(raw), "FREQ=") {
			if len(raw) >= 6 && strings.EqualFold(raw[:6], "RRULE:") {
				raw = strings.TrimSpace(raw[6:])
			}
			return raw, "rrule", ""
		}
		fields := strings.Fields(raw)
		if len(fields) == 5 {
			return strings.Join(fields, " "), "rrule", ""
		}
		return nil, "", "Custom schedule must be a 5-field cron expression (e.g. 0 9 * * 1-5) or RRULE (FREQ=...)."
	default:
		return "FREQ=DAILY;BYHOUR=9;BYMINUTE=0", "rrule", ""
	}
}

func selectDraftMachine(d *EditorDraft, machineID string, machines []MachineInfo) {
	d.MachineID.Set(machineID)
	if machineID != "" {
		d.PermissionMode.Set("default")
	}
	m := findMachineInfo(machines, machineID)
	d.RepoID.Set("")
	for _, pr := range m.Projects {
		if pr.Kind != "folder" {
			d.RepoID.Set(pr.ID)
			break
		}
	}
	d.WorkspaceID.Set("")
	for _, sp := range m.Spaces {
		if d.RepoID.Get() != "" && sp.RepoID == d.RepoID.Get() {
			d.WorkspaceID.Set(sp.ID)
			break
		}
	}
	if d.WorkspaceID.Get() == "" && len(m.Spaces) > 0 {
		d.WorkspaceID.Set(m.Spaces[0].ID)
	}
}
