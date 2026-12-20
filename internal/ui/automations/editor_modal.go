package automations

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Validate IANA names on clients without system tzdata.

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

	title := "Create automation"
	okText := "Create automation"
	if d.IsEdit {
		title = "Edit automation"
		okText = "Save changes"
	}

	activeMach := findMachineInfo(cb.Machines, d.MachineID)
	showHostPicker := len(cb.Machines) > 1 || d.MachineID != ""

	if d.WorkspaceIndex == 1 && d.SetupIndex == 1 && d.RepoID != "" && cb.OnLoadRepoHooks != nil {
		if target := d.hookTarget(); d.HooksLoadedFor != target && !d.HooksLoading {
			d.HooksLoadedFor = target
			d.HooksLoading = true
			d.HooksInfo, d.HooksErr = nil, ""
			cb.OnLoadRepoHooks(d.MachineID, d.RepoID, strings.TrimSpace(d.BaseBranch))
		}
	}

	winW, winH := c.Size()
	if winW <= 0 {
		winW = 1200
	}
	if winH <= 0 {
		winH = 800
	}
	twoPane := winW >= 760
	dialogW := float32(900)
	dialogH := min(float32(640), winH*0.92)
	if !twoPane {
		dialogW = min(float32(560), winW-32)
	}
	if dialogH < 480 {
		dialogH = min(float32(480), winH-24)
	}
	promptBoxH := max(float32(190), dialogH-220)
	if !twoPane {
		promptBoxH = 156
	}

	okDisabled := d.Submitting || (d.WorkspaceIndex == 1 && d.SetupIndex == 1 && d.HooksLoading)
	var confirmed bool

	ui.DialogBase(c, &d.Open, func(backdrop, panel ui.Element) {
		backdrop.Padding(20, 16).Background(p.BgMask)

		panel.Column().Width(dialogW).MaxWidthPercent(96).MaxHeightPercent(92).
			Radius(theme.RadiusLG).Clip().
			Background(p.BgElevated).TextColor(p.TextPrimary).
			Transition(ui.ElementTransition{
				Duration:     theme.DurMid,
				Ease:         theme.SoftEase,
				ExitDuration: theme.DurFast,
				ExitEase:     theme.ExitEase,
				Enter:        &ui.Motion{Scale: 0.97},
				Exit:         &ui.Motion{Scale: 0.98, Y: -4},
			})
		if twoPane {
			panel.Height(dialogH)
		}
		p.Elevate(panel, theme.ElevationDialog)

		panel.Children(func() {
			// 1. Slim Studio Header
			ui.Row(c).FillWidth().Height(46).PaddingX(18).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(theme.FontLG - 1).FontWeight(theme.WeightSemibold).
					TextColor(p.TextPrimary).SingleLine()

				ui.Box(c).Grow(1).MinWidth(0)

				if !d.IsEdit {
					tplBtn := uikit.Button(c.Key("ed-tpl-btn"), "Use template", p, uikit.ButtonProps{
						Variant:      uikit.BtnDefault,
						Size:         theme.SizeSM,
						Icon:         icons.Sparkles,
						TrailingIcon: icons.ChevronDown,
						Active:       d.TemplateMenuOpen,
					})
					if tplBtn.Clicked() {
						d.TemplateMenuOpen = !d.TemplateMenuOpen
					}
					ui.PopoverBase(c, tplBtn, &d.TemplateMenuOpen, func(pop ui.Element) {
						uikit.StyleMenuPopup(pop, 320, p)
						pop.Children(func() {
							renderTemplatePickerPopover(c, d, p)
						})
					})
				}

				uikit.Hotkey(c, "esc", true, p)
				if uikit.ActionIcon(c.Key("ed-close"), icons.Close, p, uikit.ActionIconProps{
					BoxSize:   26,
					GlyphSize: 14,
					Title:     "Close",
				}).Clicked() {
					d.Open = false
				}
			})
			theme.HDivider(c, p.BorderSubtle)

			// 2. Studio Body: Prompt-First Main Canvas (Left) + Recessed Settings Sidebar (Right)
			if twoPane {
				ui.Row(c).Fill().MinHeight(0).Children(func() {
					// Left Prompt Canvas
					ui.Column(c).Grow(1).FillHeight().MinWidth(0).Padding(18, 22).Gap(12).Children(func() {
						renderEditorPromptCanvas(c, d, promptBoxH, true, p)
					})

					theme.VDivider(c, p.BorderSubtle)

					// Right Settings Sidebar
					ui.Column(c).Width(320).FillHeight().Shrink(0).Background(p.FillQuaternary).Children(func() {
						ui.Scroll(c).Fill().MinHeight(0).Children(func() {
							ui.Column(c).FillWidth().Padding(14, 15, 18, 15).Gap(12).Children(func() {
								renderEditorSettingsSidebar(c, d, activeMach, showHostPicker, p, cb)
							})
						})
					})
				})
			} else {
				ui.Scroll(c).Shrink(1).MinHeight(0).FillWidth().Children(func() {
					ui.Column(c).FillWidth().Padding(16, 18).Gap(16).Children(func() {
						renderEditorPromptCanvas(c, d, promptBoxH, false, p)
						theme.HDivider(c, p.BorderSubtle)
						renderEditorSettingsSidebar(c, d, activeMach, showHostPicker, p, cb)
					})
				})
			}

			// 3. Slim Footer with Live Schedule Summary + Cancel / Primary Submit
			theme.HDivider(c, p.BorderSubtle)
			ui.Row(c).FillWidth().Height(52).PaddingX(18).Gap(12).AlignItems(ui.Center).Shrink(0).Background(p.BgElevated).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.CalendarClock).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
					ui.Text(c, previewDraftSummary(d)).FontSize(theme.FontSM).FontFeatures("tnum").
						TextColor(p.TextMuted).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				})

				if uikit.Button(c.Key("ed-cancel"), "Cancel", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault,
				}).Clicked() {
					d.Open = false
				}
				if uikit.Button(c.Key("ed-submit"), okText, p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Disabled: okDisabled,
				}).Clicked() && !okDisabled {
					confirmed = true
				}
			})
		})
	})

	if confirmed {
		sub, vErr := BuildEditorSubmission(d, activeMach)
		if vErr != "" {
			d.ValidationErr = vErr
			d.Open = true
			return
		}
		d.ValidationErr = ""
		d.Open = false
		if cb.OnSubmitEditor != nil {
			cb.OnSubmitEditor(sub)
		}
	}
}

func renderTemplatePickerPopover(c *ui.Context, d *EditorDraft, p theme.Palette) {
	ui.Text(c, "STARTER TEMPLATES").FontSize(theme.FontXS-0.5).FontWeight(theme.WeightSemibold).
		TextColor(p.TextMuted).Padding(6, 8, 4, 8).SingleLine()

	for i, tpl := range StarterTemplates() {
		if i > 0 {
			ui.Box(c).FillWidth().PaddingX(6).Children(func() { theme.HDivider(c, p.Split) })
		}
		item := tpl
		btn := ui.ButtonBase(c.Key("ed-pop-tpl-"+item.ID)).
			FillWidth().Padding(8, 9).Radius(theme.RadiusXS).
			AlignItems(ui.Start).Label(item.Name).Cursor(ui.CursorPointer).
			Transition(theme.MenuItemTransition)
		if btn.Hovered() || btn.Focused() {
			btn.Background(p.FillTertiary)
		}
		btn.Children(func() {
			ui.Column(c).FillWidth().Gap(3).AlignItems(ui.Start).Children(func() {
				ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, item.Name).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightSemibold).
						TextColor(p.TextPrimary).SingleLine()
					ui.Text(c, item.ScheduleBadge).FontSize(theme.FontXS).FontFeatures("tnum").
						TextColor(p.TextMuted).SingleLine().Shrink(0)
				})
				ui.Text(c, item.Description).FontSize(theme.FontXS + 0.5).TextColor(p.TextSecondary).Wrap()
			})
		})
		if btn.Clicked() {
			ApplyTemplate(d, item)
		}
	}
}

func renderEditorPromptCanvas(c *ui.Context, d *EditorDraft, promptBoxH float32, grow bool, p theme.Palette) {
	if d.ValidationErr != "" {
		uikit.Alert(c, d.ValidationErr, p, uikit.AlertProps{Tone: uikit.ToneDanger})
	}

	// Borderless large editorial title input with subtle focus underline
	ui.Column(c).FillWidth().Gap(6).Shrink(0).Children(func() {
		nameInput := ui.TextInputBase(c.Key("ed-name"), &d.Name).
			FillWidth().FocusRing(false).
			FontSize(theme.FontXL).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).
			Placeholder("Weekday repo audit").PlaceholderColor(p.TextPlaceholder).
			Label("Automation name")
		lineCol := p.Split
		if nameInput.Focused() {
			lineCol = p.BorderFocus
		} else if nameInput.Hovered() {
			lineCol = p.BorderSubtle
		}
		ui.Box(c).FillWidth().Height(1).Background(lineCol)
	})

	// Prompt section kicker
	ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, "PROMPT").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
		surfHint := "Runs in Terminal (PTY)"
		if d.SurfaceIndex == 1 && SupportsStructuredChat(d.AgentID) {
			surfHint = "Runs in Chat"
		}
		ui.Text(c, surfHint).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
	})

	// Full-height Prompt Editor box
	box := ui.Column(c).FillWidth().Padding(10, 12).Radius(theme.RadiusMD).
		Background(p.BgSurface).Transition(theme.FieldTransition)
	if grow {
		box.Grow(1).MinHeight(0)
	}
	var promptFocused bool
	box.Children(func() {
		ta := uikit.TextAreaBuffer(c.Key("ed-prompt"), d.PromptBuf, p, uikit.TextAreaProps{
			Variant:     uikit.FieldBorderless,
			Placeholder: "Run the weekly dependency audit, inspect failing checks, and summarize risky changes.",
			Label:       "Automation prompt",
			Height:      promptBoxH,
		})
		promptFocused = ta.Focused()
	})
	bdr := p.Border
	if promptFocused {
		bdr = p.BorderFocus
		box.Shadow(0, 0, 0, 2, p.AccentSoft)
	} else if box.Hovered() {
		bdr = p.BorderStrong
	}
	box.Border(1, bdr)

	ui.Text(c, "Supports installed skills, workspace file paths, and agent slash commands.").
		FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).Shrink(0).Wrap()
}

func renderEditorSettingsSidebar(c *ui.Context, d *EditorDraft, activeMach MachineInfo, showHostPicker bool, p theme.Palette, cb Callbacks) {
	sidebarSection := func(kicker string, body func()) {
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, kicker).FontSize(theme.FontXS - 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).SingleLine()
			body()
		})
	}
	compactField := func(label string, control func()) {
		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Text(c, label).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary).SingleLine()
			control()
		})
	}

	// 1. AGENT & LAUNCH
	sidebarSection("AGENT", func() {
		agBtn := ui.ButtonBase(c.Key("ed-agent")).
			FillWidth().Height(28).PaddingX(9).Radius(theme.RadiusSM).
			AlignItems(ui.Center).Justify(ui.SpaceBetween).
			Label("Agent: " + AgentDisplayName(d.AgentID)).Cursor(ui.CursorPointer).
			Transition(theme.ButtonTransition)
		bg := p.BgSurface
		bdr := p.Border
		if agBtn.Hovered() || agBtn.Focused() || d.AgentMenuOpen {
			bg = theme.LayerAlpha(p.BgSurface, p.FillTertiary)
			bdr = p.BorderStrong
		}
		agBtn.Background(bg).Border(1, bdr)
		agBtn.Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				icons.RenderAgent(c, d.AgentID, 14, p.TextPrimary)
				ui.Text(c, AgentDisplayName(d.AgentID)).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).
					TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
				ui.Icon(c, icons.ChevronDown).Size(12, 12).TextColor(p.TextMuted).Shrink(0)
			})
		})
		if agBtn.Clicked() {
			d.AgentMenuOpen = !d.AgentMenuOpen
		}
		ui.PopoverBase(c, agBtn, &d.AgentMenuOpen, func(pop ui.Element) {
			uikit.StyleMenuPopup(pop, 268, p)
			pop.Children(func() {
				for _, slug := range []string{"claude", "codex", "antigravity", "gemini", "opencode", "pi", "omp", "cursor"} {
					ag := slug
					checked := strings.EqualFold(d.AgentID, ag)
					row := ui.ButtonBase(c.Key("ed-ag-opt-" + ag)).
						FillWidth().Height(29).PaddingX(9).Radius(theme.RadiusXS).
						AlignItems(ui.Center).Label(AgentDisplayName(ag)).Cursor(ui.CursorPointer).
						Transition(theme.MenuItemTransition)
					if row.Hovered() || row.Focused() {
						row.Background(p.FillTertiary)
					}
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
							icons.RenderAgent(c, ag, 14, p.TextSecondary)
							w := theme.WeightRegular
							fg := p.TextPrimary
							if checked {
								w = theme.WeightMedium
							}
							ui.Text(c, AgentDisplayName(ag)).FontSize(theme.FontSM + 0.5).FontWeight(w).
								TextColor(fg).SingleLine().Grow(1)
							if checked {
								ui.Icon(c, icons.Check).Size(13, 13).TextColor(p.Accent).Shrink(0)
							}
						})
					})
					if row.Clicked() {
						d.AgentID = ag
						if !SupportsStructuredChat(ag) {
							d.SurfaceIndex = 0
						}
						d.AgentMenuOpen = false
					}
				}
			})
		})

		hasSurf := SupportsStructuredChat(d.AgentID)
		hasPerm := d.MachineID == ""
		if hasSurf && hasPerm {
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Surface", func() {
						uikit.Segmented(c.Key("ed-surface"), &d.SurfaceIndex, []string{
							"Terminal",
							"Chat",
						}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true})
					})
				})
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Permissions", func() {
						uikit.Button(c.Key("ed-perm"), permissionModeLabel(d.PermissionMode), p, uikit.ButtonProps{
							Variant:      uikit.BtnDefault,
							Size:         theme.SizeSM,
							TrailingIcon: icons.ChevronDown,
							Block:        true,
						}).PopoverMenuButton(func(m *ui.Menu) {
							for _, opt := range []struct{ k, lbl string }{
								{"default", "Default (prompt)"},
								{"auto", "Auto"},
								{"bypassPermissions", "Full access"},
							} {
								val := opt.k
								if m.Item(opt.lbl).Checked(d.PermissionMode == val).Chosen() {
									d.PermissionMode = val
								}
							}
						})
					})
				})
			})
		} else if hasSurf {
			compactField("Surface", func() {
				uikit.Segmented(c.Key("ed-surface"), &d.SurfaceIndex, []string{
					"Terminal",
					"Chat",
				}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true})
			})
		} else if hasPerm {
			compactField("Permissions", func() {
				uikit.Button(c.Key("ed-perm"), permissionModeLabel(d.PermissionMode), p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
					TrailingIcon: icons.ChevronDown,
					Block:        true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					for _, opt := range []struct{ k, lbl string }{
						{"default", "Default (prompt)"},
						{"auto", "Auto"},
						{"bypassPermissions", "Full access"},
					} {
						val := opt.k
						if m.Item(opt.lbl).Checked(d.PermissionMode == val).Chosen() {
							d.PermissionMode = val
						}
					}
				})
			})
		}
	})

	theme.HDivider(c, p.Split)

	// 2. TARGET & WORKSPACE
	sidebarSection("WORKSPACE", func() {
		if showHostPicker {
			compactField("Host", func() {
				machLbl := lookupMachineName(cb.Machines, d.MachineID)
				uikit.Button(c.Key("ed-machine"), machLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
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
		}

		uikit.Segmented(c.Key("ed-wsmode"), &d.WorkspaceIndex, []string{
			"Existing space",
			"New worktree",
		}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true})

		if d.WorkspaceIndex == 0 {
			compactField("Target workspace", func() {
				spaceLbl := selectSpaceLabel(activeMach.Spaces, d.WorkspaceID)
				uikit.Button(c.Key("ed-space"), spaceLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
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
			compactField("Session", func() {
				sessLbl := "Fresh each run"
				if d.ReuseSession {
					sessLbl = "Reuse live session"
				}
				uikit.Button(c.Key("ed-reuse"), sessLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
					TrailingIcon: icons.ChevronDown,
					Block:        true,
				}).PopoverMenuButton(func(m *ui.Menu) {
					if m.Item("Fresh each run").Checked(!d.ReuseSession).Chosen() {
						d.ReuseSession = false
					}
					if m.Item("Reuse live session").Checked(d.ReuseSession).Chosen() {
						d.ReuseSession = true
					}
				})
			})
		} else {
			compactField("Project", func() {
				repoLbl := selectProjectLabel(activeMach.Projects, d.RepoID)
				uikit.Button(c.Key("ed-repo"), repoLbl, p, uikit.ButtonProps{
					Variant:      uikit.BtnDefault,
					Size:         theme.SizeSM,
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
						}
					}
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Base branch", func() {
						uikit.Input(c.Key("ed-basebranch"), &d.BaseBranch, p, uikit.InputProps{
							Size:        theme.SizeSM,
							Placeholder: "HEAD",
							Label:       "Base branch",
						})
					})
				})
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Setup (orca.yaml)", func() {
						uikit.Segmented(c.Key("ed-setup"), &d.SetupIndex, []string{
							"Skip",
							"Run",
						}, p, uikit.SegmentedProps{Size: theme.SizeSM, Block: true})
					})
				})
			})
			if d.SetupIndex == 1 && d.RepoID != "" {
				renderSetupApproval(c, d, p)
			}
		}
	})

	theme.HDivider(c, p.Split)

	// 3. SCHEDULE & GRACE
	sidebarSection("SCHEDULE", func() {
		switch d.Preset {
		case "hourly":
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Repeats", func() {
						renderCadenceSelect(c, d, p)
					})
				})
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					compactField("Interval", func() {
						ivLbl := hourlyIntervalLabel(d.IntervalHours)
						uikit.Button(c.Key("ed-interval-sel"), ivLbl, p, uikit.ButtonProps{
							Variant:      uikit.BtnDefault,
							Size:         theme.SizeSM,
							TrailingIcon: icons.ChevronDown,
							Block:        true,
							Tabular:      true,
						}).PopoverMenuButton(func(m *ui.Menu) {
							for _, iv := range []string{"1", "2", "3", "4", "6", "8", "12", "24"} {
								val := iv
								if m.Item(hourlyIntervalLabel(val)).Checked(strings.TrimSpace(d.IntervalHours) == val).Chosen() {
									d.IntervalHours = val
								}
							}
						})
					})
				})
			})

		case "weekly":
			compactField("Repeats", func() {
				renderCadenceSelect(c, d, p)
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					compactField("Day", func() {
						uikit.Button(c.Key("ed-weekday"), WeekdayLabel(d.Weekday), p, uikit.ButtonProps{
							Variant:      uikit.BtnDefault,
							Size:         theme.SizeSM,
							TrailingIcon: icons.ChevronDown,
							Block:        true,
						}).PopoverMenuButton(func(m *ui.Menu) {
							for _, code := range []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU"} {
								dayCode := code
								if m.Item(WeekdayLabel(dayCode)).Checked(strings.EqualFold(d.Weekday, dayCode)).Chosen() {
									d.Weekday = dayCode
								}
							}
						})
					})
				})
				ui.Column(c).Width(88).Shrink(0).Children(func() {
					compactField("Time", func() {
						uikit.Input(c.Key("ed-time-wk"), &d.TimeHHMM, p, uikit.InputProps{
							Size:        theme.SizeSM,
							Placeholder: "09:00",
							Label:       "Time HH:MM",
						})
					})
				})
			})

		case "custom":
			compactField("Repeats", func() {
				renderCadenceSelect(c, d, p)
			})
			compactField("Cron or RRULE", func() {
				uikit.Input(c.Key("ed-custom-sched"), &d.CustomSchedule, p, uikit.InputProps{
					Size:        theme.SizeSM,
					Placeholder: "0 9 * * 1-5",
					Label:       "Cron or RRULE",
				})
			})

		default:
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					compactField("Repeats", func() {
						renderCadenceSelect(c, d, p)
					})
				})
				ui.Column(c).Width(88).Shrink(0).Children(func() {
					compactField("Time (24h)", func() {
						uikit.Input(c.Key("ed-time"), &d.TimeHHMM, p, uikit.InputProps{
							Size:        theme.SizeSM,
							Placeholder: "09:00",
							Label:       "Time HH:MM",
						})
					})
				})
			})
		}

		ui.Row(c).FillWidth().Gap(8).Children(func() {
			ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
				compactField("Timezone", func() {
					uikit.Input(c.Key("ed-tz"), &d.Timezone, p, uikit.InputProps{
						Size:        theme.SizeSM,
						Placeholder: "UTC",
						Label:       "IANA Timezone",
					})
				})
			})
			ui.Column(c).Width(112).Shrink(0).Children(func() {
				compactField("Grace", func() {
					uikit.Button(c.Key("ed-grace"), MissedRunGraceOptionLabel(d.MissedRunGraceMinutes), p, uikit.ButtonProps{
						Variant:      uikit.BtnDefault,
						Size:         theme.SizeSM,
						TrailingIcon: icons.ChevronDown,
						Block:        true,
						Tabular:      true,
					}).PopoverMenuButton(func(m *ui.Menu) {
						for _, mins := range []string{"15", "30", "60", "180", "720", "1440", "2880"} {
							val := mins
							if m.Item(MissedRunGraceOptionLabel(val)).Checked(strings.TrimSpace(d.MissedRunGraceMinutes) == val).Chosen() {
								d.MissedRunGraceMinutes = val
							}
						}
					})
				})
			})
		})
	})

	theme.HDivider(c, p.Split)

	// 4. COLLAPSIBLE ADVANCED DISCLOSURE
	hasAdvValues := strings.TrimSpace(d.PrecheckCommand) != "" ||
		strings.TrimSpace(d.Model) != "" ||
		strings.TrimSpace(d.ExtraAgentArgs) != ""
	advToggle := ui.ButtonBase(c.Key("ed-adv-toggle")).
		FillWidth().Height(28).PaddingX(4).Radius(theme.RadiusXS).
		AlignItems(ui.Center).Label("Advanced options").Cursor(ui.CursorPointer)
	if advToggle.Hovered() || advToggle.Focused() {
		advToggle.Background(p.FillTertiary)
	}
	advToggle.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			chev := icons.ChevronRight
			if d.AdvancedOpen {
				chev = icons.ChevronDown
			}
			ui.Icon(c, chev).Size(13, 13).TextColor(p.TextMuted).Shrink(0)
			ui.Text(c, "Advanced").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).
				TextColor(p.TextSecondary).SingleLine().Grow(1)
			if hasAdvValues && !d.AdvancedOpen {
				ui.Box(c).Size(6, 6).Radius(theme.RadiusPill).Background(p.Accent).Shrink(0)
			}
		})
	})
	if advToggle.Clicked() {
		d.AdvancedOpen = !d.AdvancedOpen
	}

	if d.AdvancedOpen {
		ui.Column(c).FillWidth().Gap(10).PaddingTop(2).Children(func() {
			compactField("Precheck command", func() {
				uikit.Input(c.Key("ed-precheck"), &d.PrecheckCommand, p, uikit.InputProps{
					Placeholder: "git diff --quiet @{u}..HEAD || exit 0",
					Label:       "Precheck command",
				})
			})
			if strings.TrimSpace(d.PrecheckCommand) != "" {
				compactField("Precheck timeout", func() {
					uikit.Button(c.Key("ed-precheck-to"), PrecheckTimeoutOptionLabel(d.PrecheckTimeoutSeconds), p, uikit.ButtonProps{
						Variant:      uikit.BtnDefault,
						TrailingIcon: icons.ChevronDown,
						Block:        true,
						Tabular:      true,
					}).PopoverMenuButton(func(m *ui.Menu) {
						for _, sec := range []string{"30", "60", "120", "300", "600"} {
							val := sec
							if m.Item(PrecheckTimeoutOptionLabel(val)).Checked(strings.TrimSpace(d.PrecheckTimeoutSeconds) == val).Chosen() {
								d.PrecheckTimeoutSeconds = val
							}
						}
					})
				})
			}
			compactField("Model override", func() {
				uikit.Input(c.Key("ed-model"), &d.Model, p, uikit.InputProps{
					Placeholder: "Default agent model",
					Label:       "Model",
				})
			})
			compactField("Extra CLI arguments", func() {
				uikit.Input(c.Key("ed-extra"), &d.ExtraAgentArgs, p, uikit.InputProps{
					Placeholder: "--effort high",
					Label:       "Extra agent args",
				})
			})
			ui.Row(c).FillWidth().Gap(8).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					compactField("Timeout (min)", func() {
						uikit.Input(c.Key("ed-timeout"), &d.TimeoutMinutes, p, uikit.InputProps{
							Placeholder: "60",
							Label:       "Run timeout minutes",
						})
					})
				})
				if d.WorkspaceIndex == 1 {
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						compactField("Keep worktrees", func() {
							uikit.Input(c.Key("ed-keep"), &d.KeepWorkspaces, p, uikit.InputProps{
								Placeholder: "5",
								Label:       "Keep clean worktrees",
							})
						})
					})
				}
			})
		})
	}
}

func (d *EditorDraft) setupInspectionError() string {
	if d.HooksErr != "" {
		return d.HooksErr
	}
	info := d.HooksInfo
	if info == nil || (info.SetupTrustHash != "" && strings.TrimSpace(info.TrustContent) == "") ||
		(info.SetupTrustHash == "" && len(info.SetupCommands) != 0) {
		return "Could not inspect setup commands."
	}
	return ""
}

func renderSetupApproval(c *ui.Context, d *EditorDraft, p theme.Palette) {
	target := d.hookTarget()
	if d.HooksLoadedFor != target || d.HooksLoading {
		ui.Text(c, "Checking setup commands…").FontSize(theme.FontXS).TextColor(p.TextMuted)
		return
	}
	if problem := d.setupInspectionError(); problem != "" {
		ui.Text(c, problem).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		if uikit.Button(c.Key("ed-setup-retry"), "Retry setup check", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
			d.HooksLoadedFor = ""
		}
		return
	}
	info := d.HooksInfo
	if info.SetupTrustHash == "" {
		ui.Text(c, "No setup commands in orca.yaml.").FontSize(theme.FontXS).TextColor(p.TextMuted)
		return
	}

	approval := setupApproval{target: target, hash: info.SetupTrustHash}
	if d.setupApproval == approval {
		ui.Text(c, "Current setup commands approved.").FontSize(theme.FontXS).TextColor(p.Success)
		return
	}
	ui.Text(c, "Review the commands before allowing this automation to run them.").FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
	ui.Text(c, info.TrustContent).FontSize(theme.FontXS).TextColor(p.TextPrimary).Wrap()
	if uikit.Button(c.Key("ed-setup-approve"), "Approve setup commands", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
		d.setupApproval = approval
	}
}

func renderCadenceSelect(c *ui.Context, d *EditorDraft, p theme.Palette) {
	uikit.Button(c.Key("ed-preset"), schedulePresetLabel(d.Preset), p, uikit.ButtonProps{
		Variant:      uikit.BtnDefault,
		Size:         theme.SizeSM,
		TrailingIcon: icons.ChevronDown,
		Block:        true,
	}).PopoverMenuButton(func(m *ui.Menu) {
		for _, opt := range []struct{ k, lbl string }{
			{"hourly", "Hourly"},
			{"daily", "Daily"},
			{"weekdays", "Weekdays (Mon–Fri)"},
			{"weekly", "Weekly"},
			{"custom", "Custom cron / RRULE"},
		} {
			key := opt.k
			if m.Item(opt.lbl).Checked(d.Preset == key).Chosen() {
				d.Preset = key
			}
		}
	})
}

func previewDraftSummary(d *EditorDraft) string {
	rrule, _, errMsg := compileDraftSchedule(d)
	sched := "Invalid schedule"
	if errMsg == "" {
		if rStr, ok := rrule.(string); ok {
			sched = FormatScheduleHuman(rStr, strings.TrimSpace(d.Timezone))
		}
	}
	mode := "Existing workspace"
	if d.WorkspaceIndex == 1 {
		mode = "New worktree per run"
	}
	return fmt.Sprintf("%s  ·  %s  ·  %s", sched, AgentDisplayName(d.AgentID), mode)
}

func hourlyIntervalLabel(ivStr string) string {
	iv, err := strconv.Atoi(strings.TrimSpace(ivStr))
	if err != nil || iv <= 1 {
		return "Every hour"
	}
	return fmt.Sprintf("Every %d hours", iv)
}

// BuildEditorSubmission validates `EditorDraft` and compiles the RPC payload for `automation.create` / `automation.update`,
// including `creationKey`, default `"terminal"` surface, owner `permissionMode`, `missedRunGraceMinutes`, `precheck`, and `setupTrustHash` pinning.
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
	baselineTZ := d.originalTimezone
	if !d.IsEdit {
		baselineTZ = defaultIANATimezone()
		if tz == "" {
			tz = baselineTZ
		}
	}
	zoneChanged := tz != baselineTZ
	if !d.IsEdit || zoneChanged {
		if _, err := time.LoadLocation(tz); tz == "" || tz == "Local" || err != nil {
			return EditorSubmission{}, fmt.Sprintf("Unknown time zone %q; use an IANA name like America/New_York.", tz)
		}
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
		"enabled":        d.Enabled,
		"extraAgentArgs": strings.TrimSpace(d.ExtraAgentArgs),
	}
	if !d.IsEdit || zoneChanged {
		payload["timezone"] = tz
	}
	if zoneChanged {
		// Upstream hosts otherwise preserve a previously explicit zone on update.
		payload["timezoneExplicit"] = true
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
			return EditorSubmission{}, "Please select a project repository for new worktrees."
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
			target := d.hookTarget()
			if d.HooksLoading || d.HooksLoadedFor != target {
				return EditorSubmission{}, "Wait for the current setup commands to be checked."
			}
			if problem := d.setupInspectionError(); problem != "" {
				return EditorSubmission{}, problem
			}
			info := d.HooksInfo
			if info.SetupTrustHash != "" && d.setupApproval != (setupApproval{target: target, hash: info.SetupTrustHash}) {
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
	if m := strings.TrimSpace(d.Model); m != "" {
		prefs["model"] = m
	}
	if d.MachineID == "" && d.PermissionMode != "" && d.PermissionMode != "default" {
		prefs["permissionMode"] = d.PermissionMode
	}
	if len(prefs) > 0 {
		payload["launchPreferences"] = prefs
	}

	if graceStr := strings.TrimSpace(d.MissedRunGraceMinutes); graceStr != "" {
		graceMins, err := strconv.Atoi(graceStr)
		if err != nil || graceMins < 1 {
			return EditorSubmission{}, "Missed-run grace must be at least 1 minute."
		}
		payload["missedRunGraceMinutes"] = graceMins
	}

	if pc := strings.TrimSpace(d.PrecheckCommand); pc != "" {
		pcTimeout := 60
		if toStr := strings.TrimSpace(d.PrecheckTimeoutSeconds); toStr != "" {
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
	if machineID != "" {
		d.PermissionMode = "default"
	}
	m := findMachineInfo(machines, machineID)
	d.RepoID = ""
	for _, pr := range m.Projects {
		if pr.Kind != "folder" {
			d.RepoID = pr.ID
			break
		}
	}
	d.WorkspaceID = ""
	for _, sp := range m.Spaces {
		if d.RepoID != "" && sp.RepoID == d.RepoID {
			d.WorkspaceID = sp.ID
			break
		}
	}
	if d.WorkspaceID == "" && len(m.Spaces) > 0 {
		d.WorkspaceID = m.Spaces[0].ID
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
	return "Select project…"
}

func schedulePresetLabel(preset string) string {
	switch preset {
	case "weekdays":
		return "Weekdays (Mon–Fri)"
	case "hourly":
		return "Hourly"
	case "weekly":
		return "Weekly"
	case "custom":
		return "Custom cron / RRULE"
	default:
		return "Daily"
	}
}

func permissionModeLabel(pm string) string {
	switch pm {
	case "auto":
		return "Auto"
	case "bypassPermissions", "full-access":
		return "Full access"
	default:
		return "Default"
	}
}
