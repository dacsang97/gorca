package settings

import (
	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/macosperm"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type Tab int

const (
	TabAppearance Tab = iota
	TabIntegrations
	TabHosts
	TabKeybindings
	TabRuntime
	TabProfiles
	TabUpdates
	TabExperimental
	TabDeveloper
	TabAgents
	TabBots
)

type HelperStatus struct {
	Installed, Available, Error    string
	Busy, RestartRequired, Managed bool
	Operation                      string
	DesktopVersion                 string
	CoreVersion                    string
	CorePID                        int
	CoreOutdated                   bool
	HelpersOutdated                bool
	BusyRefused                    bool
	// BusyReason is what Orcad said the update waits for, while BusyRefused.
	BusyReason string
	// RestartOverdue: the update has waited so long that it is worth telling the user.
	RestartOverdue bool
	RestartFailed  bool
	ForceTargetPID int
}

// State is what Settings shows. The app changes its plain fields on the UI
// thread and then touches Rev; the fields that are signals tell by themselves.
// Make it with NewState.
type State struct {
	Rev rx.Rev

	ActiveTab     Tab
	ThemeMode     theme.Mode
	FontSize      int
	ShowAppRail   bool
	LegacySidebar bool
	SSHTargets    []orcarpc.SSHTarget
	WSLDistros    []orcarpc.WSLDistro
	SavedRemotes  []orcarpc.SavedRemoteSummary
	// MachineNames holds the labels the user gave saved machines in GOrca,
	// by machine ID.
	MachineNames   map[string]string
	ActiveRemoteID string
	// ActiveConnected reports the active machine's connection. The runtime
	// status Settings is given is always this computer's.
	ActiveConnected  bool
	RemoteLinkDraft  *ui.Signal[string]
	ConfirmForcePID  *ui.Signal[int]
	DesktopRelease   string
	DesktopReady     bool
	RemoteAddress    *ui.Signal[string]
	RemoteReach      *ui.Signal[string]
	RemoteBusy       bool
	RemoteLinkCopied bool
	// RemoteLink is the access link made last, RemoteLinkID the device it makes, and
	// RemoteLinkExpiresAt when it ends unused (Unix ms).
	RemoteLink          string
	RemoteLinkID        string
	RemoteLinkExpiresAt int64
	RemoteLinkUsed      bool
	RemoteShareError    string
	HostTailscaleIP     string
	HostLANIP           string
	SwitchingMachine    bool
	SwitchTargetID      string
	InboundDevices      []orcarpc.SanitizedPairedDevice
	InboundBusy         bool
	InboundError        string

	search *ui.Signal[string]
	// focusMachineInput asks the add machine form to take the keyboard, and
	// focusHelperAction the first control of Updates that can.
	focusMachineInput *ui.Signal[bool]
	focusHelperAction bool

	helperDetails          *ui.Signal[bool]
	addMachineOpen         *ui.Signal[bool]
	addMachineSSH          *ui.Signal[bool]
	shareMachineOpen       *ui.Signal[bool]
	advancedRuntimeNetwork *ui.Signal[bool]
	runtimeDetailsOpen     *ui.Signal[bool]
	removeSSH              *confirmation
	removeRemote           *confirmation
	revokeInbound          *confirmation
	machineRename          *uikit.MachineRename

	// Agents is nil until this computer's agents were first read.
	Agents       *AgentsStatus
	AgentsBusy   bool
	AgentsFailed bool

	// Bots is nil until this computer's bots were first read; BotsFailed tells that it could not be.
	Bots       *BotsStatus
	BotsFailed bool
	// BotsBusy holds the switches being saved, by machine ID and setting.
	BotsBusy      map[string]bool
	BotWorkTarget string
	// AskBotAgentSwitch: moving a bot with a chat to another agent is confirmed first.
	AskBotAgentSwitch bool
	BotItemKeys       bots.ItemKeys
	botsFolded        map[string]*ui.Signal[bool]

	AgentHooks             *agenthooks.SetupStatus
	AgentHooksBusy         bool
	ProgramResumeError     string
	LaunchAtLoginError     string // why the last change of Start at login failed
	OrchestrationSkill     *orcaskills.Status
	OrchestrationSkillBusy bool
	Tailnet                *orcarpc.TailnetStatus
	TailnetBusy            bool
	ConfirmTailnetSignOut  *ui.Signal[bool]
	EditingTailnetHostname *ui.Signal[bool]
	TailnetHostnameDraft   *ui.Signal[string]

	Developer     *orcarpc.DeveloperStatus
	DeveloperBusy bool

	Helpers           HelperStatus
	CanRestartHelpers bool
	RunHelperAction   func(action string)

	MacPermissions     macosperm.Status
	MacPermissionsBusy bool

	// SSHConfigHosts are the Hosts of this computer's ~/.ssh/config.
	SSHConfigHosts []orcarpc.SSHConfigHost
	// SSHTesting is the SSH host being tested.
	SSHTesting string
	newSSH     *sshForm
	editSSH    *sshForm
	editSSHID  *ui.Signal[string]
	editingSSH *ui.Signal[bool]
}

// confirmation is a dialog asking before it acts on one thing of a list. The
// target stays while the dialog closes, which still shows it.
type confirmation struct {
	open     *ui.Signal[bool]
	id, name *ui.Signal[string]
}

func newConfirmation() *confirmation {
	return &confirmation{open: ui.NewSignal(false), id: ui.NewSignal(""), name: ui.NewSignal("")}
}

func (c *confirmation) ask(id, name string) {
	c.id.Set(id)
	c.name.Set(name)
	c.open.Set(true)
}

func NewState() *State {
	return &State{
		ThemeMode:   theme.ModeDark,
		FontSize:    theme.DefaultCodeFontSize,
		ShowAppRail: true,

		AskBotAgentSwitch: true,
		BotItemKeys:       bots.DefaultItemKeys(),
		botsFolded:        map[string]*ui.Signal[bool]{},

		RemoteLinkDraft:        ui.NewSignal(""),
		ConfirmForcePID:        ui.NewSignal(0),
		RemoteAddress:          ui.NewSignal(""),
		RemoteReach:            ui.NewSignal(""),
		search:                 ui.NewSignal(""),
		focusMachineInput:      ui.NewSignal(false),
		helperDetails:          ui.NewSignal(false),
		addMachineOpen:         ui.NewSignal(false),
		addMachineSSH:          ui.NewSignal(false),
		shareMachineOpen:       ui.NewSignal(false),
		advancedRuntimeNetwork: ui.NewSignal(false),
		runtimeDetailsOpen:     ui.NewSignal(false),
		removeSSH:              newConfirmation(),
		removeRemote:           newConfirmation(),
		revokeInbound:          newConfirmation(),
		machineRename:          uikit.NewMachineRename(),
		ConfirmTailnetSignOut:  ui.NewSignal(false),
		EditingTailnetHostname: ui.NewSignal(false),
		TailnetHostnameDraft:   ui.NewSignal(""),
		newSSH:                 newSSHForm(),
		editSSH:                newSSHForm(),
		editSSHID:              ui.NewSignal(""),
		editingSSH:             ui.NewSignal(false),
	}
}

// Callbacks are what the page shows besides its State, and what it asks of the
// app. SharedRemoteCatalog, Profiles, ActiveProfileID and MachineProbeStatus are
// followed, and read again whenever State.Rev is touched; nil is false, or none.
type Callbacks struct {
	// RenderCloudAccount makes the account section each time Profiles opens.
	RenderCloudAccount  func()
	OnBack              func()
	OnChangeTheme       func(mode theme.Mode)
	OnChangeFontSize    func(size int)
	OnChangeShowAppRail func(show bool)
	OnUnifiedSidebar    func(enabled bool)
	ChatStart           func() string
	OnChatStart         func(string)
	OnAddSSH            func(target orcarpc.SSHTarget)
	OnUpdateSSH         func(target orcarpc.SSHTarget)
	OnConnectSSH        func(id string)
	OnDisconnectSSH     func(id string)
	OnTestSSH           func(id string)
	OnRemoveSSH         func(id string)
	OnRetryMachine      func(id string)
	MachineProbeStatus  func(id string) string
	OnInboundAccess     func(revokeID string)
	OnAddRemoteLink     func(link string)
	OnRemoveRemote      func(id string)
	OnRenameMachine     func(id, label string)
	SharedRemoteCatalog func() bool
	OnCreateRemoteLink  func(address, reach string)
	OnCopyRemoteLink    func()
	OnOpenMobilePairing func()
	OnChangeBindMode    func(mode orcad.BindMode)
	OnDismissSafeStg    func()
	Profiles            func() []orcarpc.ProfileSummaryItem
	ActiveProfileID     func() string
	OnSwitchProfile     func(id string)
	OnImportProfile     func()
	OnToggleHooks       func(enabled bool)
	OnRefreshHooks      func()
	// LaunchAtLogin reports whether GOrca starts when the user logs in, and OnChangeLaunchAtLogin
	// changes it, giving why it could not. Both are nil on a system with no such setting here: the
	// Startup section is then not shown.
	LaunchAtLogin         func() bool
	OnChangeLaunchAtLogin func(enabled bool) error
	// OnRefreshAgents reads this computer's shell PATH and agent CLIs again.
	OnRefreshAgents func()
	// OnSetAgentSurfaces saves how new agents open on this computer.
	OnSetAgentSurfaces func(orcarpc.AgentSurfaces)
	// OnSetAgentPermissions saves default and per-agent permission choices.
	OnSetAgentPermissions func(orcarpc.AgentPermissions)
	// OnOpenURL opens a page in the system browser.
	OnOpenURL func(url string)
	// OnSetOrchestrationSkill installs (true) or removes the Orchestrator skills.
	OnSetOrchestrationSkill     func(installed bool)
	OnRefreshOrchestrationSkill func()
	OnSetTailnet                func(enabled bool)
	OnTailnetLogin              func(url string)
	OnTailnetSignOut            func()
	OnConfigureTailnet          func(orcarpc.TailnetSettingsPatch)
	// OnHelperAction runs an update action; nil uses State.RunHelperAction, which may come later.
	OnHelperAction            func(action string)
	OnCheckAppUpdates         func()
	OnRestartApp              func()
	OnOpenMacPermissionsGuide func()
	OnRefreshMacPermissions   func()
	OnCopyMacPermPath         func(path string)
	OnRevealMacPermPath       func(path string)
	OnConfigureDeveloper      func(orcarpc.DeveloperPatch)
	// OnSetBots turns bots on or off on a machine, and OnSetBotCleanup the deletion of its bots'
	// finished workspaces. "" is this computer.
	OnSetBots         func(machineID string, on bool)
	OnSetBotCleanup   func(machineID string, on bool)
	OnSetBotWorkers   func(machineID string, on bool)
	OnSetBotQuestions func(machineID string, on bool)
	OnBotItemKeys     func(bots.ItemKeys)
	WorkspaceShortcut func(ui.KeyShortcut) bool

	// OnAskBotAgentSwitch sets whether switching a bot's agent is confirmed.
	OnAskBotAgentSwitch func(ask bool)
	// OnOpenBot opens a bot's settings, on its Connectors page when connectors is set.
	OnOpenBot     func(machineID, botID string, connectors bool)
	OnRefreshBots func()
	// RenderBotFace draws a bot's round picture.
	RenderBotFace func(machineID, botID string, size float32)
	// OnCopyText copies text and confirms with a toast naming what was copied.
	OnCopyText func(what, text string)
}
