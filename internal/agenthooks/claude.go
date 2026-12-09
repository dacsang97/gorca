package agenthooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type claudeEventSpec struct {
	Name       string
	Matcher    string
	MinVersion string
}

// Version-gated Claude Code hook events so older CLIs never reject settings.json
// due to unknown event keys.
var claudeManagedEvents = []claudeEventSpec{
	{Name: "SessionStart", MinVersion: "1.0.62"},
	{Name: "UserPromptSubmit", MinVersion: "1.0.53"},
	{Name: "PreToolUse", Matcher: "*", MinVersion: "1.0.23"},
	{Name: "PostToolUse", Matcher: "*", MinVersion: "1.0.23"},
	{Name: "Stop", MinVersion: "1.0.31"},
	{Name: "SubagentStop", MinVersion: "1.0.41"},
	{Name: "SubagentStart", MinVersion: "2.0.43"},
	{Name: "PermissionRequest", Matcher: "*", MinVersion: "2.0.45"},
	{Name: "PostToolUseFailure", Matcher: "*", MinVersion: "2.0.56"},
	{Name: "TeammateIdle", MinVersion: "2.1.33"},
	{Name: "Elicitation", Matcher: "*", MinVersion: "2.1.63"},
	{Name: "ElicitationResult", Matcher: "*", MinVersion: "2.1.63"},
	{Name: "PostCompact", MinVersion: "2.1.76"},
	{Name: "StopFailure", MinVersion: "2.1.78"},
	{Name: "PostToolBatch", MinVersion: "2.1.118"},
	{Name: "SessionEnd", MinVersion: "2.1.261"},
}

func claudeConfigDir(homeDir string) string {
	if env := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); env != "" && filepath.IsAbs(env) {
		return env
	}
	return filepath.Join(homeDir, ".claude")
}

func claudeSettingsJSONPath(homeDir string) string {
	return filepath.Join(claudeConfigDir(homeDir), "settings.json")
}

func claudeManagedScriptPath(homeDir, goos string) string {
	return managedScriptPath(homeDir, goos, ProviderClaude)
}

// BuildClaudeHookCommand returns the stable command string stored in `~/.claude/settings.json`.
// On missing script, drains stdin and prints `{}` so Claude Code never blocks or errors.
func BuildClaudeHookCommand(goos string) string {
	return buildManagedHookCommand(goos, ProviderClaude, true)
}

func buildClaudeScriptContent(goos string) string {
	return buildManagedScriptContent(goos, ProviderClaude, true)
}

func isGorcaClaudeCommand(cmd string) bool {
	return isManagedHookCommand(cmd, ProviderClaude)
}

func plannedClaudeEventsForVersion(claudeVersion string) (install []claudeEventSpec, retire []claudeEventSpec) {
	effective := strings.TrimSpace(claudeVersion)
	hasExactVersion := effective != ""
	if !hasExactVersion {
		// Conservative floor accepted by every supported Claude Code release.
		effective = MinClaudeVersion
	}
	for _, spec := range claudeManagedEvents {
		if VersionAtLeast(effective, spec.MinVersion) {
			install = append(install, spec)
		} else if hasExactVersion {
			retire = append(retire, spec)
		}
	}
	return install, retire
}

func buildClaudeWantedGroupRaw(goos string, spec claudeEventSpec, claudeVersion string) (json.RawMessage, error) {
	handler := map[string]any{
		"command": BuildClaudeHookCommand(goos),
		"timeout": 5,
		"type":    "command",
	}
	// Claude 2.1.280+ supports async UserPromptSubmit with prompt_id turn correlation.
	if spec.Name == "UserPromptSubmit" && VersionAtLeast(claudeVersion, "2.1.280") {
		handler["async"] = true
	}
	group := map[string]any{
		"hooks": []any{handler},
	}
	if spec.Matcher != "" {
		group["matcher"] = spec.Matcher
	}
	return marshalJSONNoEscapeCompact(group)
}

func stripGorcaFromClaudeGroup(rawGroup json.RawMessage) (kept json.RawMessage, hadOther bool, removedAny bool) {
	kept, hadOther, removed := stripManagedCommandFromGroup(rawGroup, isGorcaClaudeCommand)
	return kept, hadOther, len(removed) > 0
}

func groupMatchesExactClaudeWanted(rawGroup, wantedRaw json.RawMessage) bool {
	var a, b any
	if json.Unmarshal(rawGroup, &a) != nil || json.Unmarshal(wantedRaw, &b) != nil {
		return false
	}
	ca, _ := marshalJSONNoEscapeCompact(a)
	cb, _ := marshalJSONNoEscapeCompact(b)
	return bytes.Equal(ca, cb)
}

func groupContainsGorcaClaudeHandler(rawGroup json.RawMessage) bool {
	return groupContainsManagedCommand(rawGroup, isGorcaClaudeCommand)
}

// InstallClaudeHooks additively merges GOrca's command hooks into `~/.claude/settings.json`
// while preserving unrelated settings, permissions, statusLine, and user or Orca hooks.
func InstallClaudeHooks(homeDir, goos, claudeVersion string, backupStore *pristineBackupStore) error {
	scriptPath := claudeManagedScriptPath(homeDir, goos)
	scriptPerm := os.FileMode(0o700)
	if goos == "windows" {
		scriptPerm = 0o600
	}
	if err := WriteOwnedArtifact(scriptPath, []byte(buildClaudeScriptContent(goos)), managedScriptMarker, scriptPerm); err != nil {
		return err
	}

	settingsPath := claudeSettingsJSONPath(homeDir)
	installSpecs, retireSpecs := plannedClaudeEventsForVersion(claudeVersion)

	return MutateSharedConfigAtomically(settingsPath, true, func(previous []byte, existed bool) ([]byte, bool, error) {
		top := make(map[string]json.RawMessage)
		if existed && len(bytes.TrimSpace(previous)) > 0 {
			if err := json.Unmarshal(previous, &top); err != nil || top == nil {
				return nil, false, fmt.Errorf("could not parse Claude settings.json: %w", err)
			}
		}
		hooksMap := make(map[string][]json.RawMessage)
		if rawHooks, ok := top["hooks"]; ok && len(bytes.TrimSpace(rawHooks)) > 0 && string(bytes.TrimSpace(rawHooks)) != "null" {
			if err := json.Unmarshal(rawHooks, &hooksMap); err != nil {
				return nil, false, fmt.Errorf("could not parse hooks table in Claude settings.json: %w", err)
			}
		}

		hadAnyGorcaBefore := false
		for _, groups := range hooksMap {
			for _, g := range groups {
				if groupContainsGorcaClaudeHandler(g) {
					hadAnyGorcaBefore = true
					break
				}
			}
		}

		changed := false
		for _, spec := range installSpecs {
			wantedRaw, err := buildClaudeWantedGroupRaw(goos, spec, claudeVersion)
			if err != nil {
				return nil, false, err
			}
			groups := hooksMap[spec.Name]
			alreadyExactAtEnd := len(groups) > 0 && groupMatchesExactClaudeWanted(groups[len(groups)-1], wantedRaw)
			if alreadyExactAtEnd {
				hasEarlierGorca := false
				for _, g := range groups[:len(groups)-1] {
					if groupContainsGorcaClaudeHandler(g) {
						hasEarlierGorca = true
						break
					}
				}
				if !hasEarlierGorca {
					continue
				}
			}

			var nextGroups []json.RawMessage
			for _, g := range groups {
				cleaned, keep, _ := stripGorcaFromClaudeGroup(g)
				if keep {
					nextGroups = append(nextGroups, cleaned)
				}
			}
			nextGroups = append(nextGroups, wantedRaw)
			hooksMap[spec.Name] = nextGroups
			changed = true
		}

		for _, spec := range retireSpecs {
			groups, exists := hooksMap[spec.Name]
			if !exists {
				continue
			}
			var nextGroups []json.RawMessage
			removed := false
			for _, g := range groups {
				cleaned, keep, r := stripGorcaFromClaudeGroup(g)
				if r {
					removed = true
				}
				if keep {
					nextGroups = append(nextGroups, cleaned)
				}
			}
			if removed {
				changed = true
				if len(nextGroups) == 0 {
					delete(hooksMap, spec.Name)
				} else {
					hooksMap[spec.Name] = nextGroups
				}
			}
		}

		if !changed {
			return previous, false, nil
		}

		hooksRaw, err := marshalJSONNoEscapeCompact(hooksMap)
		if err != nil {
			return nil, false, err
		}
		top["hooks"] = hooksRaw
		nextBytes, err := marshalJSONNoEscapeIndent(top)
		if err != nil {
			return nil, false, err
		}
		if existed && !hadAnyGorcaBefore && backupStore != nil {
			backupStore.recordPreInstall(settingsPath, previous)
		}
		return nextBytes, true, nil
	})
}

// RemoveClaudeHooks removes only GOrca-owned entries from `~/.claude/settings.json`
// and deletes `~/.gorca/agent-hooks/claude-hook.sh` (`.cmd`), leaving all user and
// Orca hooks untouched.
func RemoveClaudeHooks(homeDir, goos string, backupStore *pristineBackupStore) error {
	settingsPath := claudeSettingsJSONPath(homeDir)

	cfgErr := MutateSharedConfigAtomically(settingsPath, false, func(previous []byte, existed bool) ([]byte, bool, error) {
		if !existed || len(bytes.TrimSpace(previous)) == 0 {
			return previous, false, nil
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(previous, &top); err != nil || top == nil {
			return nil, false, fmt.Errorf("could not parse Claude settings.json: %w", err)
		}
		rawHooks, hasHooks := top["hooks"]
		if !hasHooks || len(bytes.TrimSpace(rawHooks)) == 0 || string(bytes.TrimSpace(rawHooks)) == "null" {
			return previous, false, nil
		}
		var hooksMap map[string][]json.RawMessage
		if err := json.Unmarshal(rawHooks, &hooksMap); err != nil {
			return nil, false, fmt.Errorf("could not parse hooks table in Claude settings.json: %w", err)
		}

		changed := false
		for eventName, groups := range hooksMap {
			var nextGroups []json.RawMessage
			for _, g := range groups {
				cleaned, keep, removed := stripGorcaFromClaudeGroup(g)
				if removed {
					changed = true
				}
				if keep {
					nextGroups = append(nextGroups, cleaned)
				}
			}
			if len(nextGroups) == 0 {
				delete(hooksMap, eventName)
			} else {
				hooksMap[eventName] = nextGroups
			}
		}
		if !changed {
			return previous, false, nil
		}
		if len(hooksMap) == 0 {
			delete(top, "hooks")
		} else {
			hooksRaw, err := marshalJSONNoEscapeCompact(hooksMap)
			if err != nil {
				return nil, false, err
			}
			top["hooks"] = hooksRaw
		}
		nextBytes, err := marshalJSONNoEscapeIndent(top)
		if err != nil {
			return nil, false, err
		}
		if backupStore != nil {
			if orig, ok := backupStore.restoreIfEquivalent(settingsPath, nextBytes); ok {
				return orig, true, nil
			}
		}
		return nextBytes, true, nil
	})

	scriptErr := RemoveOwnedArtifact(claudeManagedScriptPath(homeDir, goos), managedScriptMarker)
	return errors.Join(cfgErr, scriptErr)
}

// InspectClaudeStatus reports `not_installed`, `unsupported`, `ready`, `disabled`, or `error`
// for Claude Code without mutating disk state.
func InspectClaudeStatus(homeDir, goos string, enabled bool) ProviderStatus {
	settingsPath := claudeSettingsJSONPath(homeDir)
	st, ok := inspectProviderPreflight(ProviderClaude, homeDir, settingsPath, enabled)
	if !ok {
		return st
	}
	if okArt, detail := inspectManagedRegularArtifact(
		claudeManagedScriptPath(homeDir, goos),
		managedScriptMarker,
		"GOrca Claude hook script is not installed yet.",
		"Refused customized Claude hook script; revert or remove it manually.",
	); !okArt {
		st.State = "error"
		st.Detail = detail
		return st
	}

	rawSettings, err := os.ReadFile(settingsPath)
	if err != nil {
		st.State = "error"
		st.Detail = "Claude settings.json has not been configured yet."
		return st
	}
	var parsed struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(rawSettings, &parsed) != nil {
		st.State = "error"
		st.Detail = "Could not parse Claude settings.json."
		return st
	}

	expectedCmd := BuildClaudeHookCommand(goos)
	installSpecs, _ := plannedClaudeEventsForVersion(st.Version)
	var missing []string
	for _, spec := range installSpecs {
		found := false
		for _, grp := range parsed.Hooks[spec.Name] {
			for _, h := range grp.Hooks {
				if h.Command == expectedCmd {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		if !found {
			missing = append(missing, spec.Name)
		}
	}
	if len(missing) > 0 {
		st.State = "error"
		st.Detail = "Missing GOrca Claude hook entries: " + strings.Join(missing, ", ")
		return st
	}

	st.State = "ready"
	return st
}
