package automations

import (
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/ui"
)

// EditorDraft is what the automation editor edits. Its fields are signals the
// form binds, made once with NewEditorDraft: opening the editor writes new
// values into them, and nothing else does, so what the user typed stays
// whatever polls bring.
type EditorDraft struct {
	item                   *BotItemOption
	Open                   *ui.Signal[bool]
	IsEdit                 *ui.Signal[bool]
	MachineID              *ui.Signal[string]
	DestinationIndex       *ui.Signal[int] // 0 = Workspace, 1 = Bot
	BotID                  *ui.Signal[string]
	BotAgent               *ui.Signal[string] // empty follows the bot
	BotModel               *ui.Signal[string]
	BotEffort              *ui.Signal[string]
	RunsIn                 *ui.Signal[string] // new, chat (Home Chat), or chat:<session id>
	ResultsTo              *ui.Signal[string]
	LetBotReact            *ui.Signal[bool]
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
	setupReview            *orcarpc.AutomationSetupReview
	skippedSetupHash       string
	ReuseSession           *ui.Signal[bool]
	Preset                 *ui.Signal[string]
	events                 *ui.Signal[[]*draftEvent]
	eventSerial            int
	botPreset              string
	OnceDate               *ui.Signal[string]
	HourlyMinute           *ui.Signal[string]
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
	decisionOpen           *ui.Signal[bool]
	replacement            *AutomationTemplate // fixed while the decision is open; nil means discard
	baseline               editorInputs

	// Set as the editor opens, and not shown.
	EditID           string
	ExpectedOwner    any
	CreationKey      string
	Enabled          bool
	original         *orcarpc.AutomationItem
	originalRule     string
	originalTimezone string
}

func NewEditorDraft() EditorDraft {
	return EditorDraft{
		Open:                   ui.NewSignal(false),
		IsEdit:                 ui.NewSignal(false),
		MachineID:              ui.NewSignal(""),
		DestinationIndex:       ui.NewSignal(0),
		BotID:                  ui.NewSignal(""),
		BotAgent:               ui.NewSignal(""),
		BotModel:               ui.NewSignal(""),
		BotEffort:              ui.NewSignal(""),
		RunsIn:                 ui.NewSignal("new"),
		ResultsTo:              ui.NewSignal("chat"),
		LetBotReact:            ui.NewSignal(false),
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
		events:                 ui.NewSignalFunc([]*draftEvent(nil), nil),
		OnceDate:               ui.NewSignal(""),
		HourlyMinute:           ui.NewSignal("00"),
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
		decisionOpen:           ui.NewSignal(false),
	}
}

// reset empties the draft before the editor opens on another one.
func (d *EditorDraft) reset() {
	d.item = nil
	d.IsEdit.Set(false)
	d.MachineID.Set("")
	d.DestinationIndex.Set(0)
	d.BotID.Set("")
	d.setBotAgent(nil)
	d.RunsIn.Set("new")
	d.ResultsTo.Set("chat")
	d.LetBotReact.Set(false)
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
	d.setupReview, d.skippedSetupHash = nil, ""
	d.ReuseSession.Set(false)
	d.Preset.Set("")
	d.events.Set(nil)
	d.eventSerial, d.botPreset = 0, ""
	d.OnceDate.Set("")
	d.HourlyMinute.Set("00")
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
	d.decisionOpen.Set(false)
	d.replacement = nil
	d.EditID, d.ExpectedOwner, d.CreationKey, d.Enabled, d.originalTimezone = "", nil, "", false, ""
	d.original, d.originalRule = nil, ""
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

func (d *EditorDraft) openEditor() {
	d.markClean()
	d.Open.Set(true)
}

func (s *State) OpenCreateModal(defaultMachineID string, machines []MachineInfo) {
	s.newDraft(defaultMachineID, machines)
	s.Editor.openEditor()
}

// OpenCreateForWorkspace includes the invoking workspace in the opening defaults.
func (s *State) OpenCreateForWorkspace(machineID string, wt state.Worktree, machines []MachineInfo) {
	s.newDraft(machineID, machines)
	if wt.ID != "" && !wt.Archived {
		s.Editor.RepoID.Set(wt.RepoID)
		s.Editor.WorkspaceID.Set(wt.ID)
	}
	s.Editor.openEditor()
}

// OpenCreateForBot starts a new automation on the host of the selected bot.
func (s *State) OpenCreateForBot(machineID, botID string, machines []MachineInfo) {
	s.newDraft(machineID, machines)
	s.Editor.DestinationIndex.Set(1)
	if botID != "" {
		s.Editor.BotID.Set(botID)
	}
	s.Editor.openEditor()
}

func (s *State) newDraft(machineID string, machines []MachineInfo) {
	s.PendingRecord = RunKey{}
	d := &s.Editor
	d.reset()
	d.CreationKey = newCreationUUID()
	selectDraftMachine(d, machineID, machines)
	d.AgentID.Set("claude")
	d.PermissionMode.Set("default")
	d.Preset.Set("daily")
	d.TimeHHMM.Set("09:00")
	d.IntervalHours.Set("4")
	d.Weekday.Set("MO")
	d.Timezone.Set(defaultIANATimezone())
	d.MissedRunGraceMinutes.Set("720")
	d.PrecheckTimeoutSeconds.Set("60")
	d.TimeoutMinutes.Set("60")
	d.KeepWorkspaces.Set("5")
	d.Enabled = true
}

func (s *State) OpenCreateModalFromTemplate(defaultMachineID string, machines []MachineInfo, tpl AutomationTemplate) {
	s.newDraft(defaultMachineID, machines)
	ApplyTemplate(&s.Editor, tpl)
	s.Editor.openEditor()
}

func (s *State) OpenEditModal(row HostAutomationRow) {
	s.PendingRecord = RunKey{}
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
	tz := firstNonEmptyStr(a.Timezone, defaultIANATimezone())
	advOpen := strings.TrimSpace(model) != "" ||
		strings.TrimSpace(a.ExtraAgentArgs) != "" ||
		strings.TrimSpace(precheckCmd) != ""

	d := &s.Editor
	d.reset()
	d.IsEdit.Set(true)
	d.original = &a
	if a.Bot != nil {
		d.DestinationIndex.Set(1)
		d.BotID.Set(a.Bot.BotID)
		d.setBotAgent(a.Bot.AgentSetup)
		d.RunsIn.Set(botRunsIn(a.Bot))
		d.ResultsTo.Set(firstNonEmptyStr(a.Bot.ResultsTo, "chat"))
		d.LetBotReact.Set(a.Bot.LetBotReact != nil && *a.Bot.LetBotReact)
		d.loadEvents(a.On)
	}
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
	d.loadSchedule(a.RRule)
	d.Timezone.Set(tz)
	d.originalTimezone = tz
	d.MissedRunGraceMinutes.Set(graceStr)
	d.PrecheckCommand.Set(precheckCmd)
	d.PrecheckTimeoutSeconds.Set(precheckTimeout)
	d.TimeoutMinutes.Set(timeoutStr)
	d.KeepWorkspaces.Set(keepStr)
	d.Enabled = a.Enabled
	d.AdvancedOpen.Set(advOpen)
	if pendingSetupReview(row) {
		runID, hash, _ := latestSetupSkip(row)
		d.setupReview = &orcarpc.AutomationSetupReview{
			RunID: runID, RepoID: repoID, BaseBranch: strings.TrimSpace(baseBranch), PreviousTrustHash: a.SetupTrustHash,
		}
		d.skippedSetupHash = hash
	} else if pinnedSetup(a) {
		d.setupApproval.Set(setupApproval{target: d.hookTarget(), hash: a.SetupTrustHash})
	}

	d.openEditor()
}

func (d *EditorDraft) setupInspectionError() string {
	if d.HooksErr.Get() != "" {
		return d.HooksErr.Get()
	}
	info := d.HooksInfo.Get()
	if info != nil && info.ParseError != "" {
		return info.ParseError
	}
	if info == nil || (info.SetupTrustHash != "" && strings.TrimSpace(info.TrustContent) == "") ||
		(info.SetupTrustHash == "" && len(info.SetupCommands) != 0) {
		return "Could not inspect setup commands."
	}
	return ""
}

// BuildEditorSubmission keeps the host's saved values for fields not edited here.
// Bot targets have their own wire contract: project and launch fields are forbidden.
func BuildEditorSubmission(d *EditorDraft, mach MachineInfo) (EditorSubmission, string) {
	payload := make(map[string]any)
	// A review by itself must not rewrite unrelated launch or schedule fields
	// from the opening snapshot. The host checks the original target on save.
	if d.setupReview != nil && d.setupReview.RunID != "" {
		inputs := d.inputs()
		inputs.approval = d.baseline.approval
		if inputs == d.baseline {
			if problem := d.writeSetup(payload); problem != "" {
				return EditorSubmission{}, problem
			}
			return d.submission(payload), ""
		}
	}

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

	old := d.original
	if old == nil || name != old.Name {
		payload["name"] = name
	}
	if old == nil || prompt != strings.TrimSpace(old.Prompt) {
		payload["prompt"] = prompt
	}
	if old == nil {
		payload["enabled"] = d.Enabled
		if d.CreationKey != "" {
			payload["creationKey"] = d.CreationKey
		}
	}
	if problem := d.writeSchedule(payload); problem != "" {
		return EditorSubmission{}, problem
	}
	if d.isBot() {
		if problem := d.writeEvents(payload); problem != "" {
			return EditorSubmission{}, problem
		}
		if problem := d.writeBotTarget(payload, mach, name, prompt); problem != "" {
			return EditorSubmission{}, problem
		}
	} else if problem := d.writeWorkspace(payload, mach); problem != "" {
		return EditorSubmission{}, problem
	}
	if problem := d.writeRunOptions(payload); problem != "" {
		return EditorSubmission{}, problem
	}

	return d.submission(payload), ""
}

func (d *EditorDraft) submission(payload map[string]any) EditorSubmission {
	return EditorSubmission{
		IsEdit:        d.IsEdit.Get(),
		MachineID:     d.MachineID.Get(),
		AutomationID:  d.EditID,
		ExpectedOwner: d.ExpectedOwner,
		Payload:       payload,
	}
}

const setupApprovalRequired = "Review and approve the current setup commands before saving."

func (d *EditorDraft) writeSetup(payload map[string]any) string {
	if d.SetupIndex.Get() != 1 {
		payload["setupDecision"] = "skip"
		payload["setupTrustHash"] = ""
		return ""
	}
	target := d.hookTarget()
	if d.HooksLoading.Get() || d.HooksLoadedFor.Get() != target {
		return "Wait for the current setup commands to be checked."
	}
	if problem := d.setupInspectionError(); problem != "" {
		return problem
	}
	info := d.HooksInfo.Get()
	if info.SetupTrustHash != "" && d.setupApproval.Get() != (setupApproval{target: target, hash: info.SetupTrustHash}) {
		return setupApprovalRequired
	}
	payload["setupDecision"] = "run"
	payload["setupTrustHash"] = info.SetupTrustHash
	if review := d.setupReview; review != nil && review.RunID != "" {
		payload["setupReview"] = *review
	}
	return ""
}

func (d *EditorDraft) writeWorkspace(payload map[string]any, mach MachineInfo) string {
	payload["agentId"] = d.AgentID.Get()
	payload["surface"] = "terminal"
	if d.SurfaceIndex.Get() == 1 && SupportsStructuredChat(d.AgentID.Get()) {
		payload["surface"] = "chat"
	}
	extra := strings.TrimSpace(d.ExtraAgentArgs.Get())

	if d.WorkspaceIndex.Get() == 0 {
		if strings.TrimSpace(d.WorkspaceID.Get()) == "" {
			return "Please select a target workspace."
		}
		payload["workspaceMode"] = "existing"
		payload["workspaceId"] = strings.TrimSpace(d.WorkspaceID.Get())
		payload["reuseSession"] = d.ReuseSession.Get()
	} else {
		if strings.TrimSpace(d.RepoID.Get()) == "" {
			return "Please select a project repository for new worktrees."
		}
		repoID := strings.TrimSpace(d.RepoID.Get())
		payload["workspaceMode"] = "new_per_run"
		payload["reuseSession"] = false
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
		if problem := d.writeSetup(payload); problem != "" {
			return problem
		}
	}

	prefs := map[string]any{}
	if m := strings.TrimSpace(d.Model.Get()); m != "" {
		prefs["model"] = m
	}
	if d.MachineID.Get() == "" && d.PermissionMode.Get() != "" && d.PermissionMode.Get() != "default" {
		prefs["permissionMode"] = d.PermissionMode.Get()
	}
	// Launch preferences merge on update. Clearing a model requires retiring
	// that choice; the host rejects a launch patch alongside top-level extras.
	old := d.original
	if old != nil && old.AgentID == d.AgentID.Get() && old.LaunchPreferences != nil {
		if d.MachineID.Get() == "" && old.LaunchPreferences.PermissionMode != "" && d.PermissionMode.Get() == "default" {
			prefs["permissionMode"] = "default"
		}
		if old.LaunchPreferences.Model != "" && strings.TrimSpace(d.Model.Get()) == "" {
			payload["launchSetupPatch"] = map[string]any{
				"sources": map[string]any{"retiredChoices": []string{"model"}, "extraAgentArgs": extra},
			}
		}
	}
	if payload["launchSetupPatch"] == nil {
		payload["extraAgentArgs"] = extra
	}
	if len(prefs) > 0 {
		payload["launchPreferences"] = prefs
	}
	if d.WorkspaceIndex.Get() == 1 {
		if kwStr := strings.TrimSpace(d.KeepWorkspaces.Get()); kwStr != "" {
			kw, err := strconv.Atoi(kwStr)
			if err != nil || kw < 0 || kw > 100 {
				return "Keep clean worktrees must be between 0 and 100."
			}
			payload["keepCleanWorkspaces"] = kw
		}
	}
	return ""
}

func (d *EditorDraft) writeRunOptions(payload map[string]any) string {
	old := d.original
	if pc := strings.TrimSpace(d.PrecheckCommand.Get()); pc != "" {
		pcTimeout := 60
		if toStr := strings.TrimSpace(d.PrecheckTimeoutSeconds.Get()); toStr != "" {
			parsed, err := strconv.Atoi(toStr)
			if err != nil || parsed < 1 || parsed > 600 {
				return "Precheck timeout must be between 1 and 600 seconds."
			}
			pcTimeout = parsed
		}
		if old == nil || old.Precheck == nil || old.Precheck.Command != pc || old.Precheck.TimeoutSeconds != pcTimeout {
			payload["precheck"] = map[string]any{"command": pc, "timeoutSeconds": pcTimeout}
		}
	} else if old != nil && old.Precheck != nil {
		payload["precheck"] = nil
	}

	if tmStr := strings.TrimSpace(d.TimeoutMinutes.Get()); tmStr != "" {
		tm, err := strconv.Atoi(tmStr)
		if err != nil || tm < 1 || tm > 1440 {
			return "Run timeout must be between 1 and 1440 minutes."
		}
		if old == nil || (old.RunTimeoutMinutes == nil && tm != 60) || (old.RunTimeoutMinutes != nil && tm != *old.RunTimeoutMinutes) {
			payload["runTimeoutMinutes"] = tm
		}
	}
	return ""
}

func selectDraftMachine(d *EditorDraft, machineID string, machines []MachineInfo) {
	d.MachineID.Set(machineID)
	if machineID != "" {
		d.PermissionMode.Set("default")
	}
	m := findMachineInfo(machines, machineID)
	d.BotID.Set("")
	d.setBotAgent(nil)
	if len(m.Bots) == 1 {
		d.BotID.Set(m.Bots[0].ID)
	}
	d.RunsIn.Set("new")
	d.LetBotReact.Set(false)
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
