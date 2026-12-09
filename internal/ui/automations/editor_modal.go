package automations

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func renderEditorModal(c *ui.Context, s *State, cb Callbacks) {
	if !s.Editor.Open {
		return
	}
	p := cb.Palette
	d := &s.Editor

	title := "New Scheduled Automation"
	okText := "Create Automation"
	if d.IsEdit {
		title = "Edit Automation"
		okText = "Save Changes"
	}

	activeMach := findMachineInfo(cb.Machines, d.MachineID)

	// Automatically trigger `repo.hooks` lookup when `WorkspaceMode == "new_per_run"` and `Setup: Run`!
	if d.WorkspaceIndex == 1 && d.SetupIndex == 1 && d.RepoID != "" {
		baseRef := strings.TrimSpace(d.BaseBranch)
		hookKey := d.MachineID + "::" + d.RepoID + "::" + baseRef
		if d.HooksLoadedFor != hookKey && !d.HooksLoading {
			d.HooksLoadedFor = hookKey
			d.HooksLoading = true
			d.HooksErr = ""
			if cb.OnLoadRepoHooks != nil {
				cb.OnLoadRepoHooks(d.MachineID, d.RepoID, baseRef)
			}
		}
	}

	confirmed := uikit.Modal(c, &d.Open, p, uikit.ModalProps{
		Title:      title,
		Subtitle:   "Runs unattended on the selected host's 24/7 orcad daemon across UI restarts.",
		Width:      560,
		OkText:     okText,
		OkDisabled: d.Submitting || (d.WorkspaceIndex == 1 && d.SetupIndex == 1 && d.HooksLoading),
	}, func() {
		if d.ValidationErr != "" {
			ui.Column(c).FillWidth().Padding(8, 12).Radius(theme.RadiusMD).
				Background(p.DangerSoft).Border(1, p.DangerBorder).Children(func() {
				ui.Text(c, d.ValidationErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			})
		}

		// 1. Execution Host (Host-First selection!)
		uikit.Field(c, "Execution host", "Paired 24/7 hosts execute schedules locally on that machine.", "", p, func() {
			machLbl := lookupMachineName(cb.Machines, d.MachineID)
			uikit.Button(c.Key("ed-machine"), machLbl, p, uikit.ButtonProps{
				Variant:      uikit.BtnDefault,
				TrailingIcon: icons.ChevronDown,
				Disabled:     d.IsEdit,
				Block:        true,
			}).PopoverMenuButton(func(m *ui.Menu) {
				if m.Item("This computer").Checked(d.MachineID == "").Chosen() {
					selectDraftMachine(d, "", cb.Machines)
				}
				for _, mach := range cb.Machines {
					if mach.ID == "" {
						continue
					}
					mid := mach.ID
					if m.Item(mach.Name).Checked(d.MachineID == mid).Chosen() {
						selectDraftMachine(d, mid, cb.Machines)
					}
				}
			})
		})

		// 2. Name
		uikit.Field(c, "Name", "", "", p, func() {
			uikit.Input(c.Key("ed-name"), &d.Name, p, uikit.InputProps{
				Placeholder: "e.g. Morning PR & CI Triage",
				Label:       "Automation name",
			})
		})

		// 3. Workspace Mode & Target
		uikit.Field(c, "Workspace mode", "", "", p, func() {
			uikit.Segmented(c.Key("ed-wsmode"), &d.WorkspaceIndex, []string{
				"Existing workspace",
				"New worktree per run",
			}, p, uikit.SegmentedProps{Block: true})
		})

		if d.WorkspaceIndex == 0 {
			uikit.Field(c, "Target workspace", "", "", p, func() {
				spaceLbl := selectSpaceLabel(activeMach.Spaces, d.WorkspaceID)
				uikit.Button(c.Key("ed-space"), spaceLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					TrailingIcon: icons.ChevronDown,
					Block:        true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					for _, sp := range activeMach.Spaces {
						sid := sp.ID
						lbl := sp.Name
						if sp.RepoName != "" && sp.RepoName != sp.Name {
							lbl = sp.RepoName + " / " + sp.Name
						}
						if m.Item(lbl).Checked(d.WorkspaceID == sid).Chosen() {
							d.WorkspaceID = sid
						}
					}
				})
			})
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Reuse live agent session across runs").FontSize(theme.FontSM).TextColor(p.TextSecondary)
				uikit.Switch(c.Key("ed-reuse"), &d.ReuseSession, p, uikit.SwitchProps{Size: theme.SizeSM, Label: "Reuse session"})
			})
		} else {
			uikit.Field(c, "Git repository", "Creates a clean collision-safe branch & git worktree (-r<runNumber>) per run.", "", p, func() {
				repoLbl := selectProjectLabel(activeMach.Projects, d.RepoID)
				uikit.Button(c.Key("ed-repo"), repoLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					TrailingIcon: icons.ChevronDown,
					Block:        true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					for _, pr := range activeMach.Projects {
						if pr.Kind == "folder" {
							continue
						}
						pid := pr.ID
						if m.Item(pr.Name).Checked(d.RepoID == pid).Chosen() {
							d.RepoID = pid
							d.HooksLoadedFor = ""
							d.HooksInfo = nil
						}
					}
				})
			})
			uikit.Field(c, "Base branch (optional)", "Defaults to the repository's default HEAD branch when blank.", "", p, func() {
				uikit.Input(c.Key("ed-basebranch"), &d.BaseBranch, p, uikit.InputProps{
					Placeholder: "main",
					Label:       "Base branch",
				})
			})
			uikit.Field(c, "orca.yaml setup script", "Fail-closed SHA-256 trust pinning verifies orca.yaml has not been altered before running setup.", d.HooksErr, p, func() {
				uikit.Segmented(c.Key("ed-setup"), &d.SetupIndex, []string{
					"Skip setup script",
					"Run & pin trusted setup",
				}, p, uikit.SegmentedProps{Block: true})
				if d.SetupIndex == 1 && d.HooksInfo != nil {
					if d.HooksInfo.Found && d.HooksInfo.SetupTrustHash != "" {
						shortHash := d.HooksInfo.SetupTrustHash
						if len(shortHash) > 12 {
							shortHash = shortHash[:12]
						}
						ui.Text(c, fmt.Sprintf("Pinned setupTrustHash: %s… (%d command(s))", shortHash, len(d.HooksInfo.SetupCommands))).
							FontSize(theme.FontXS).FontFeatures("tnum").TextColor(p.Success)
					} else {
						ui.Text(c, "No setup commands found in orca.yaml (runs will proceed without setup).").
							FontSize(theme.FontXS).TextColor(p.TextMuted)
					}
				}
			})
		}

		// 4. Schedule & Timezone
		uikit.Field(c, "Schedule", "", "", p, func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				presetLbl := schedulePresetLabel(d.Preset)
				uikit.Button(c.Key("ed-preset"), presetLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					TrailingIcon: icons.ChevronDown,
				}).PopoverMenuButton(func(m *ui.Menu) {
					for _, opt := range []struct{ k, lbl string }{
						{"daily", "Daily"},
						{"weekdays", "Weekdays (Mon–Fri)"},
						{"hourly", "Hourly interval"},
						{"weekly", "Weekly"},
						{"custom", "5-field Cron or RRULE"},
					} {
						key := opt.k
						if m.Item(opt.lbl).Checked(d.Preset == key).Chosen() {
							d.Preset = key
						}
					}
				})

				switch d.Preset {
				case "hourly":
					uikit.Input(c.Key("ed-interval"), &d.IntervalHours, p, uikit.InputProps{
						Placeholder: "Hours (1-24)",
						Label:       "Interval hours",
						Width:       110,
					})
				case "weekly":
					uikit.Input(c.Key("ed-weekday"), &d.Weekday, p, uikit.InputProps{
						Placeholder: "MO",
						Label:       "Weekday (MO..SU)",
						Width:       80,
					})
					uikit.Input(c.Key("ed-time-wk"), &d.TimeHHMM, p, uikit.InputProps{
						Placeholder: "09:00",
						Label:       "Time HH:MM",
						Width:       100,
					})
				case "custom":
					uikit.Input(c.Key("ed-custom-sched"), &d.CustomSchedule, p, uikit.InputProps{
						Placeholder: "0 9 * * 1-5  or  FREQ=DAILY;BYHOUR=9;BYMINUTE=0",
						Label:       "Cron or RRULE",
						Grow:        true,
					})
				default:
					uikit.Input(c.Key("ed-time"), &d.TimeHHMM, p, uikit.InputProps{
						Placeholder: "09:00",
						Label:       "Time HH:MM",
						Width:       110,
					})
				}

				uikit.Input(c.Key("ed-tz"), &d.Timezone, p, uikit.InputProps{
					Placeholder: "America/Los_Angeles",
					Label:       "IANA Timezone",
					Grow:        d.Preset != "custom",
				})
			})
		})

		// 5. Agent, Surface (Default Terminal + Chat Opt-In), Owner Permission Mode & Prompt
		uikit.Field(c, "Coding agent", "", "", p, func() {
			uikit.Button(c.Key("ed-agent"), d.AgentID, p, uikit.ButtonProps{
				Variant:      uikit.BtnDefault,
				TrailingIcon: icons.ChevronDown,
				Block:        true,
			}).PopoverMenuButton(func(m *ui.Menu) {
				for _, ag := range []string{"claude", "codex", "antigravity", "gemini", "opencode", "pi", "omp", "cursor"} {
					slug := ag
					if m.Item(slug).Checked(d.AgentID == slug).Chosen() {
						d.AgentID = slug
						if !SupportsStructuredChat(slug) {
							d.SurfaceIndex = 0
						}
					}
				}
			})
		})

		if SupportsStructuredChat(d.AgentID) {
			uikit.Field(c, "Execution surface", "Terminal (default) populates terminalPaneKey so Orca Mobile's Open agent button works out of the box.", "", p, func() {
				uikit.Segmented(c.Key("ed-surface"), &d.SurfaceIndex, []string{
					"Terminal (PTY + Hooks)",
					"Chat (Zero-PTY Relay)",
				}, p, uikit.SegmentedProps{Block: true})
			})
		}

		// Owner-local socket (`d.MachineID == ""`) supports structured unattended `permissionMode`!
		if d.MachineID == "" {
			uikit.Field(c, "Permission mode (this computer)", "Owner-local unattended permission policy (never passed via raw extraAgentArgs).", "", p, func() {
				permLbl := permissionModeLabel(d.PermissionMode)
				uikit.Button(c.Key("ed-perm"), permLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					TrailingIcon: icons.ChevronDown,
					Block:        true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					for _, opt := range []struct{ k, lbl string }{
						{"default", "Default (prompt for approvals via Mobile Push)"},
						{"auto", "Auto"},
						{"bypassPermissions", "Full access (unattended)"},
					} {
						val := opt.k
						if m.Item(opt.lbl).Checked(d.PermissionMode == val).Chosen() {
							d.PermissionMode = val
						}
					}
				})
			})
		}

		uikit.Field(c, "Prompt", "", "", p, func() {
			uikit.TextAreaBuffer(c.Key("ed-prompt"), d.PromptBuf, p, uikit.TextAreaProps{
				Placeholder: "Describe what the scheduled agent should inspect, test, or summarize…",
				Label:       "Automation prompt",
				Height:      92,
			})
		})

		// 6. Optional Model, Extra Flags, Shell Precheck & Guardrails
		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				uikit.Field(c, "Model (optional)", "", "", p, func() {
					uikit.Input(c.Key("ed-model"), &d.Model, p, uikit.InputProps{
						Placeholder: "e.g. sonnet",
						Label:       "Model",
					})
				})
			})
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				uikit.Field(c, "Extra flags (allowlisted)", "", "", p, func() {
					uikit.Input(c.Key("ed-extra"), &d.ExtraAgentArgs, p, uikit.InputProps{
						Placeholder: "--effort high",
						Label:       "Extra agent args",
					})
				})
			})
		})

		uikit.Field(c, "Scheduled precheck command (optional)", "Runs before provisioning worktrees or waking agents; non-zero exit skips the tick cleanly.", "", p, func() {
			uikit.Input(c.Key("ed-precheck"), &d.PrecheckCommand, p, uikit.InputProps{
				Placeholder: "git fetch -q && [ \"$(git rev-parse HEAD)\" != \"$(git rev-parse @{u})\" ]",
				Label:       "Precheck command",
			})
		})

		ui.Row(c).FillWidth().Gap(10).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				uikit.Field(c, "Run timeout (minutes)", "", "", p, func() {
					uikit.Input(c.Key("ed-timeout"), &d.TimeoutMinutes, p, uikit.InputProps{
						Placeholder: "60",
						Label:       "Run timeout minutes",
					})
				})
			})
			if d.WorkspaceIndex == 1 {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Field(c, "Keep clean worktrees", "", "", p, func() {
						uikit.Input(c.Key("ed-keep"), &d.KeepWorkspaces, p, uikit.InputProps{
							Placeholder: "5",
							Label:       "Keep clean worktrees",
						})
					})
				})
			}
		})
	})

	if confirmed {
		sub, vErr := BuildEditorSubmission(d, activeMach)
		if vErr != "" {
			d.ValidationErr = vErr
			return
		}
		d.ValidationErr = ""
		d.Open = false
		if cb.OnSubmitEditor != nil {
			cb.OnSubmitEditor(sub)
		}
	}
}

// BuildEditorSubmission validates `EditorDraft` and compiles the RPC payload for `automation.create` / `automation.update`,
// including `creationKey`, default `"terminal"` surface, owner `permissionMode`, and `repo.hooks` `setupTrustHash` pinning.
func BuildEditorSubmission(d *EditorDraft, mach MachineInfo) (EditorSubmission, string) {
	name := strings.TrimSpace(d.Name)
	if name == "" {
		return EditorSubmission{}, "Automation name is required."
	}
	prompt := ""
	if d.PromptBuf != nil {
		prompt = strings.TrimSpace(d.PromptBuf.String())
	}
	if prompt == "" {
		return EditorSubmission{}, "Prompt is required."
	}

	rruleOrSchedule, schedKey, schedErr := compileDraftSchedule(d)
	if schedErr != "" {
		return EditorSubmission{}, schedErr
	}
	tz := strings.TrimSpace(d.Timezone)
	if tz == "" {
		tz = defaultIANATimezone()
	}

	surface := "terminal"
	if d.SurfaceIndex == 1 && SupportsStructuredChat(d.AgentID) {
		surface = "chat"
	}

	payload := map[string]any{
		"name":           name,
		"prompt":         prompt,
		"agentId":        d.AgentID,
		"surface":        surface,
		"timezone":       tz,
		"enabled":        d.Enabled,
		"extraAgentArgs": strings.TrimSpace(d.ExtraAgentArgs),
	}
	if !d.IsEdit && d.CreationKey != "" {
		payload["creationKey"] = d.CreationKey
	}
	payload[schedKey] = rruleOrSchedule

	if d.WorkspaceIndex == 0 {
		if strings.TrimSpace(d.WorkspaceID) == "" {
			return EditorSubmission{}, "Please select a target workspace."
		}
		payload["workspaceMode"] = "existing"
		payload["workspaceId"] = strings.TrimSpace(d.WorkspaceID)
		payload["reuseSession"] = d.ReuseSession
	} else {
		if strings.TrimSpace(d.RepoID) == "" {
			return EditorSubmission{}, "Please select a git repository for new worktrees."
		}
		repoID := strings.TrimSpace(d.RepoID)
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
		if bb := strings.TrimSpace(d.BaseBranch); bb != "" {
			payload["baseBranch"] = bb
		} else {
			payload["baseBranch"] = nil
		}
		if d.SetupIndex == 1 {
			payload["setupDecision"] = "run"
			if d.HooksInfo != nil && d.HooksInfo.SetupTrustHash != "" {
				payload["setupTrustHash"] = d.HooksInfo.SetupTrustHash
			}
		} else {
			payload["setupDecision"] = "skip"
			payload["setupTrustHash"] = ""
		}
	}

	prefs := map[string]any{}
	if m := strings.TrimSpace(d.Model); m != "" {
		prefs["model"] = m
	}
	if d.MachineID == "" && d.PermissionMode != "" && d.PermissionMode != "default" {
		prefs["permissionMode"] = d.PermissionMode
	}
	if len(prefs) > 0 {
		payload["launchPreferences"] = prefs
	}

	if pc := strings.TrimSpace(d.PrecheckCommand); pc != "" {
		payload["precheck"] = map[string]any{
			"command":        pc,
			"timeoutSeconds": 30,
		}
	} else {
		payload["precheck"] = nil
	}

	if tmStr := strings.TrimSpace(d.TimeoutMinutes); tmStr != "" {
		tm, err := strconv.Atoi(tmStr)
		if err != nil || tm < 1 || tm > 1440 {
			return EditorSubmission{}, "Run timeout must be between 1 and 1440 minutes."
		}
		payload["runTimeoutMinutes"] = tm
	}
	if d.WorkspaceIndex == 1 {
		if kwStr := strings.TrimSpace(d.KeepWorkspaces); kwStr != "" {
			kw, err := strconv.Atoi(kwStr)
			if err != nil || kw < 0 || kw > 100 {
				return EditorSubmission{}, "Keep clean worktrees must be between 0 and 100."
			}
			payload["keepCleanWorkspaces"] = kw
		}
	}

	return EditorSubmission{
		IsEdit:        d.IsEdit,
		MachineID:     d.MachineID,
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

	switch d.Preset {
	case "daily":
		h, m, ok := parseHHMM(d.TimeHHMM)
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		return fmt.Sprintf("FREQ=DAILY;BYHOUR=%d;BYMINUTE=%d", h, m), "rrule", ""
	case "weekdays":
		h, m, ok := parseHHMM(d.TimeHHMM)
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=%d;BYMINUTE=%d", h, m), "rrule", ""
	case "hourly":
		iv, err := strconv.Atoi(strings.TrimSpace(d.IntervalHours))
		if err != nil || iv < 1 || iv > 24 {
			return nil, "", "Hourly interval must be between 1 and 24 hours."
		}
		if iv == 1 {
			return "FREQ=HOURLY;BYMINUTE=0", "rrule", ""
		}
		return fmt.Sprintf("0 */%d * * *", iv), "rrule", ""
	case "weekly":
		h, m, ok := parseHHMM(d.TimeHHMM)
		if !ok {
			return nil, "", "Time must be formatted as HH:MM (00:00–23:59)."
		}
		day := strings.ToUpper(strings.TrimSpace(d.Weekday))
		if day == "" {
			day = "MO"
		}
		return fmt.Sprintf("FREQ=WEEKLY;BYDAY=%s;BYHOUR=%d;BYMINUTE=%d", day, h, m), "rrule", ""
	case "custom":
		raw := strings.TrimSpace(d.CustomSchedule)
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

func findMachineInfo(machines []MachineInfo, id string) MachineInfo {
	for _, m := range machines {
		if m.ID == id {
			return m
		}
	}
	return MachineInfo{ID: id, Name: lookupMachineName(machines, id)}
}

func selectDraftMachine(d *EditorDraft, machineID string, machines []MachineInfo) {
	d.MachineID = machineID
	d.HooksLoadedFor = ""
	d.HooksInfo = nil
	if machineID != "" {
		d.PermissionMode = "default"
	}
	m := findMachineInfo(machines, machineID)
	if len(m.Spaces) > 0 {
		d.WorkspaceID = m.Spaces[0].ID
	} else {
		d.WorkspaceID = ""
	}
	d.RepoID = ""
	for _, pr := range m.Projects {
		if pr.Kind != "folder" {
			d.RepoID = pr.ID
			break
		}
	}
}

func selectSpaceLabel(spaces []state.Worktree, id string) string {
	for _, sp := range spaces {
		if sp.ID == id {
			if sp.RepoName != "" && sp.RepoName != sp.Name {
				return sp.RepoName + " / " + sp.Name
			}
			return sp.Name
		}
	}
	if id != "" {
		return id
	}
	return "Select workspace…"
}

func selectProjectLabel(projects []state.Project, id string) string {
	for _, pr := range projects {
		if pr.ID == id {
			return pr.Name
		}
	}
	if id != "" {
		return id
	}
	return "Select git repository…"
}

func schedulePresetLabel(preset string) string {
	switch preset {
	case "weekdays":
		return "Weekdays"
	case "hourly":
		return "Hourly"
	case "weekly":
		return "Weekly"
	case "custom":
		return "Cron / RRULE"
	default:
		return "Daily"
	}
}

func permissionModeLabel(pm string) string {
	switch pm {
	case "auto":
		return "Auto"
	case "bypassPermissions", "full-access":
		return "Full access (unattended)"
	default:
		return "Default"
	}
}
