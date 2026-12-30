package shell

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// appPreferences are this GOrca app's own choices on this computer. They are
// never written to a runtime, so a remote machine or Orca Mobile never sees
// them, and a runtime's settings never change them.
type appPreferences struct {
	Sidebar  *sidebar.Preferences `json:"sidebar,omitempty"`
	Theme    string               `json:"theme,omitempty"`
	FontSize int                  `json:"fontSize,omitempty"`
	// MachineNames holds the names the user gave saved machines, by machine
	// ID. Like Orca's host display labels they stay on this computer: the
	// saved link and the remote machine keep their own names.
	MachineNames             map[string]string `json:"machineNames,omitempty"`
	ShowAppRail              *bool             `json:"showAppRail,omitempty"`
	HideAutomationWorkspaces *bool             `json:"hideAutomationWorkspaces,omitempty"`
	HideBotWorkspaces        *bool             `json:"hideBotCreatedWorkspaces,omitempty"`
	// SkipBotAgentSwitchConfirm: switching a bot's agent is not confirmed.
	SkipBotAgentSwitchConfirm bool              `json:"skipBotAgentSwitchConfirm,omitempty"`
	BotItemKeys               map[string]string `json:"botItemKeys,omitempty"`
}

var botItemActions = [...]string{bots.ItemBack: "back", bots.ItemPrevious: "previous", bots.ItemNext: "next"}

func botItemOverrides(keys bots.ItemKeys) map[string]string {
	defaults := bots.DefaultItemKeys()
	var overrides map[string]string
	for i, key := range keys {
		if key != defaults[i] {
			if overrides == nil {
				overrides = make(map[string]string)
			}
			overrides[botItemActions[i]] = key.Accelerator()
		}
	}
	return overrides
}

func loadBotItemKeys(overrides map[string]string) bots.ItemKeys {
	keys := bots.DefaultItemKeys()
	for i, name := range botItemActions {
		if text, ok := overrides[name]; ok {
			key, err := ui.ParseKeyShortcut(text)
			if err != nil || workspaceShortcut(key) || !key.IsZero() && key.Mods&^ui.Shift == 0 && (key.Key < ui.KeyF1 || key.Key > ui.KeyF12) {
				continue
			}
			keys[i] = key
		}
	}
	// Validate after applying all overrides so swapping two keys works.
	for i, key := range keys {
		if !key.IsZero() && slices.Contains(keys[:i], key) {
			return bots.DefaultItemKeys()
		}
	}
	return keys
}

// LoadAppPreferences applies the saved theme and font size from
// PreferencesPath. Without a saved file, the first connection to this
// computer's runtime adopts what earlier versions stored there.
func (a *App) LoadAppPreferences() {
	if a.PreferencesPath == "" {
		return
	}
	raw, err := os.ReadFile(a.PreferencesPath)
	if err != nil {
		return
	}
	var prefs appPreferences
	if json.Unmarshal(raw, &prefs) != nil {
		return
	}
	a.prefsLoaded.Store(true)
	if mode, ok := parseThemeMode(prefs.Theme); ok {
		a.setThemeMode(mode)
	}
	if prefs.FontSize >= 10 && prefs.FontSize <= 24 {
		a.setFontSize(prefs.FontSize)
	}
	a.setMachineNames(prefs.MachineNames)
	a.settings.AskBotAgentSwitch = !prefs.SkipBotAgentSwitchConfirm
	a.settings.BotItemKeys = loadBotItemKeys(prefs.BotItemKeys)
	if prefs.ShowAppRail != nil {
		a.settings.ShowAppRail = *prefs.ShowAppRail
		if !*prefs.ShowAppRail && a.currentSection() == "automations" {
			a.SetActiveSection("workspaces")
		}
	}
	if prefs.Sidebar != nil && a.Sidebar != nil {
		a.Sidebar.Preferences = *prefs.Sidebar
		a.settings.LegacySidebar = prefs.Sidebar.LegacySidebar
		if a.Bots != nil {
			a.Bots.Folded = prefs.Sidebar.BotsFolded
		}
	}
	if prefs.HideAutomationWorkspaces != nil && a.Sidebar != nil {
		a.Sidebar.HideAutomationWorkspaces = *prefs.HideAutomationWorkspaces
	}
	if prefs.HideBotWorkspaces != nil && a.Sidebar != nil {
		a.Sidebar.HideBotWorkspaces = *prefs.HideBotWorkspaces
	}
}

// saveAppPreferences writes the current theme and font size beside the app's
// other local state.
func (a *App) saveAppPreferences() {
	if a.PreferencesPath == "" {
		return
	}
	a.prefsLoaded.Store(true)
	showRail := a.settings.ShowAppRail
	var filters *sidebar.Preferences
	hideAuto := false
	hideBots := true
	if a.Sidebar != nil {
		snapshot := a.Sidebar.Preferences
		snapshot.ThreadChoices = maps.Clone(snapshot.ThreadChoices)
		snapshot.LastChatWorkspace = maps.Clone(snapshot.LastChatWorkspace)
		snapshot.ActivityCleared = maps.Clone(snapshot.ActivityCleared)
		filters = &snapshot
		hideAuto = a.Sidebar.HideAutomationWorkspaces
		hideBots = a.Sidebar.HideBotWorkspaces
	}
	raw, err := json.MarshalIndent(appPreferences{
		Sidebar:                  filters,
		Theme:                    themeModeValue(a.settings.ThemeMode),
		FontSize:                 a.settings.FontSize,
		MachineNames:             a.machineNamesSnapshot(),
		ShowAppRail:              &showRail,
		HideAutomationWorkspaces: &hideAuto,
		HideBotWorkspaces:        &hideBots,

		SkipBotAgentSwitchConfirm: !a.settings.AskBotAgentSwitch,
		BotItemKeys:               botItemOverrides(a.settings.BotItemKeys),
	}, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(a.PreferencesPath), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return
	}
	tmp := a.PreferencesPath + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, a.PreferencesPath)
	}
}

// ApplyThemeSource hands the chosen theme to the window system once the app
// is ready.
func (a *App) ApplyThemeSource() {
	switch a.settings.ThemeMode {
	case theme.ModeLight:
		mygo.Theme.SetSource(mygo.ThemeLight)
	case theme.ModeSystem:
		mygo.Theme.SetSource(mygo.ThemeSystem)
	default:
		mygo.Theme.SetSource(mygo.ThemeDark)
	}
}

func parseThemeMode(raw string) (theme.Mode, bool) {
	mode := theme.Mode(strings.ToLower(strings.TrimSpace(raw)))
	switch mode {
	case theme.ModeLight, theme.ModeSystem, theme.ModeDark:
		return mode, true
	}
	return "", false
}

func themeModeValue(mode theme.Mode) string {
	switch mode {
	case theme.ModeLight:
		return "light"
	case theme.ModeSystem:
		return "system"
	}
	return "dark"
}
