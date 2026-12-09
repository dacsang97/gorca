package shell

import (
	"maps"
	"strings"
)

// setMachineNames replaces the user-given machine labels, as read from the
// app preferences. Blank labels are dropped: they mean "use the saved name".
func (a *App) setMachineNames(names map[string]string) {
	clean := make(map[string]string, len(names))
	for id, name := range names {
		if name = strings.TrimSpace(name); id != "" && name != "" {
			clean[id] = name
		}
	}
	a.mu.Lock()
	a.machineNames = clean
	a.mu.Unlock()
	a.settings.MachineNames = maps.Clone(clean)
}

func (a *App) machineNamesSnapshot() map[string]string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.machineNames) == 0 {
		return nil
	}
	return maps.Clone(a.machineNames)
}

// renameMachine sets the label GOrca shows for a saved machine on this
// computer; an empty label restores the name its saved link carries. The
// saved link itself is never rewritten, so Orca Desktop and the remote
// machine keep their names.
func (a *App) renameMachine(id, label string) {
	if id == "" {
		return
	}
	label = strings.TrimSpace(label)
	a.mu.Lock()
	if a.machineNames == nil {
		a.machineNames = make(map[string]string)
	}
	if label == "" {
		delete(a.machineNames, id)
	} else {
		a.machineNames[id] = label
	}
	names := maps.Clone(a.machineNames)
	a.mu.Unlock()
	a.settings.MachineNames = names
	a.saveAppPreferences()
	if label == "" {
		a.PostToast("Machine name reset")
	} else {
		a.PostToast("Renamed machine to " + label)
	}
	a.invalidateSettings()
	a.InvalidateViews()
}

// forgetMachineName drops the label of a machine that was removed, so a new
// link that reuses its ID starts with its own name.
func (a *App) forgetMachineName(id string) {
	a.mu.Lock()
	_, had := a.machineNames[id]
	delete(a.machineNames, id)
	names := maps.Clone(a.machineNames)
	a.mu.Unlock()
	if had {
		a.settings.MachineNames = names
		a.saveAppPreferences()
	}
}
