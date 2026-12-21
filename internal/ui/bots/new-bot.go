package bots

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type NewBotDraft struct {
	generator                                  avatarDraft
	picture                                    *ui.Bitmap
	png                                        []byte
	Name, Avatar, Panel, ImportApp, ImportPath string
	Purpose                                    ui.TextBuffer
	Agent, Mode, Tint                          int
	PickedAgent, Submitted, WithSkill          bool
	Template                                   *bottemplates.Template
	WithSchedules                              []bool
	browser                                    templateBrowser
}

type NewBotRequest struct {
	PicturePNG                                                       []byte
	Name, Avatar, Color, Agent, Mode, Purpose, ImportApp, ImportPath string
	Template                                                         *bottemplates.Template
	WithSkill                                                        bool
	Schedules                                                        []bottemplates.Schedule
}

func (r NewBotRequest) Params() map[string]any {
	params := map[string]any{"name": r.Name, "avatar": r.Avatar, "avatarColor": r.Color, "agent": r.Agent, "permissionMode": r.Mode, "purpose": r.Purpose}
	if r.Template != nil {
		params["templateId"] = r.Template.ID
		params["omitSkill"] = !r.WithSkill
	}
	if r.ImportApp != "" {
		params["importedFrom"] = map[string]string{"app": r.ImportApp, "path": r.ImportPath}
	}
	return params
}

var (
	botTints   = []string{"#679EEB", "#45B7A5", "#92B657", "#E9AC52", "#E67F70", "#DC83B2", "#A18AEB"}
	agentNames = []string{"Claude Code", "Codex", "Oh My Pi"}
)

func (s *State) StartNewBot() {
	if s.NewBot != nil || s.Busy["create"] {
		return
	}
	s.ClearKeys()
	s.ActionError = ""
	s.NewBot = &NewBotDraft{Avatar: "mascot:A1"}
	for i, id := range mascots {
		used := false
		for _, b := range s.Bots {
			if b.Avatar == "mascot:"+id {
				used = true
				break
			}
		}
		if !used {
			s.NewBot.Avatar = "mascot:" + id
			s.NewBot.Tint = i % len(botTints)
			break
		}
	}
}

func (d *NewBotDraft) request(existing []Bot) (NewBotRequest, string) {
	r := NewBotRequest{PicturePNG: d.png, Name: strings.TrimSpace(d.Name), Avatar: d.Avatar, Color: botTints[d.Tint], Agent: agents[d.Agent], Mode: permModes[d.Mode], Purpose: strings.TrimSpace(d.Purpose.String()), ImportApp: d.ImportApp, ImportPath: d.ImportPath, Template: d.Template, WithSkill: d.WithSkill}
	if d.Template != nil {
		for i, keep := range d.WithSchedules {
			if keep {
				r.Schedules = append(r.Schedules, d.Template.Schedules[i])
			}
		}
	}
	if problem := botNameError(r.Name, "", existing); problem != "" {
		return r, problem
	}
	if utf8.RuneCountInString(r.Purpose) > 1000 {
		return r, "Use 1,000 characters or fewer for the identity."
	}
	return r, ""
}

func botNameError(name, currentID string, existing []Bot) string {
	switch {
	case name == "":
		return "Give your bot a name."
	case utf8.RuneCountInString(name) > 64:
		return "Use 64 characters or fewer for the name."
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return "Remove control characters from the name."
	}
	for _, b := range existing {
		if (currentID == "" || b.ID != currentID) && strings.EqualFold(b.Name, name) {
			return "A bot already uses this name."
		}
	}
	return ""
}

func RenderNewBot(c *ui.Context, s *State, cb Callbacks, available map[string]bool) {
	d, p := s.NewBot, cb.Palette
	if d == nil {
		return
	}
	if !d.PickedAgent && !available[agents[d.Agent]] {
		for i, id := range agents {
			if available[id] {
				d.Agent = i
				break
			}
		}
	}
	busy := s.Busy["create"]
	open := true
	tint := ui.Hex(botTints[d.Tint])
	ui.DialogBase(c.Key("new-bot-dialog"), &open, func(backdrop, panel ui.Element) {
		backdrop.Padding(16).Background(p.BgMask)
		panel.Column().Width(472).MaxWidthPercent(100).MaxHeightPercent(94).Radius(16).Clip().Background(p.BgElevated).TextColor(p.TextPrimary)
		p.Elevate(panel, theme.ElevationDialog)
		if d.Panel == "template" {
			d.gallery(c, s, cb, panel)
			return
		}
		submit := panel.Shortcut(ui.Cmd, ui.KeyEnter)
		panel.Children(func() {
			title := "New bot"
			if d.ImportApp != "" {
				title = "Import bot"
			}
			switch d.Panel {
			case "import":
				title = "Import a bot"
			case "picture":
				title = "Bot picture"
			}
			ui.Row(c).FillWidth().Padding(14, 16, 10, 20).Gap(8).AlignItems(ui.Center).Shrink(0).LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{At: 0, Color: theme.Mix(p.BgElevated, tint, .24)}, {At: 1, Color: p.BgElevated}}}).Children(func() {
				if d.Panel != "" && uikit.ActionIcon(c.Key("new-back"), icons.ArrowLeft, p, uikit.ActionIconProps{Title: "Back"}).Clicked() {
					d.generator.stop()
					d.Panel = ""
					s.ActionError = ""
				}
				ui.Text(c, title).FontSize(theme.FontLG).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1)
				if uikit.ActionIcon(c.Key("new-close"), icons.Close, p, uikit.ActionIconProps{Title: "Close", BoxSize: 26, GlyphSize: 15}).Clicked() {
					open = false
				}
			})
			subpage := d.Panel != ""
			ui.Scroll(c.Key("new-bot-" + d.Panel)).FillWidth().Shrink(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(8, 20, 18, 20).Gap(14).Children(func() {
					if subpage {
						d.renderOptions(c, s, cb)
						return
					}
					if d.fields(c, cb, busy, tint, available) {
						submit = true
					}
					_, problem := d.request(s.Bots)
					if problem != "" && (d.Submitted || strings.TrimSpace(d.Name) != "") {
						ui.Text(c, problem).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
					}
					if s.ActionError != "" {
						ui.Text(c, s.ActionError).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
					}
				})
			})
			if subpage {
				return
			}
			theme.HDivider(c, p.BorderSubtle)
			ui.Row(c).FillWidth().Padding(12, 18).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if d.ImportApp == "" && d.Template == nil && d.Name == "" && d.Purpose.String() == "" {
					if uikit.Button(c.Key("templates"), "Template", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Icon: icons.Layers, Size: theme.SizeSM}).Clicked() {
						d.Panel = "template"
					}
					if action(c, "new-import", "Import", p, busy) && cb.OnImport != nil {
						d.Panel = "import"
						cb.OnImport()
					}
				}
				ui.Box(c).Grow(1)
				if action(c, "new-cancel", "Cancel", p, busy) {
					open = false
				}
				label := "Create"
				if d.ImportApp != "" {
					label = "Import bot"
				}
				if uikit.Button(c.Key("new-submit"), label, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: busy}).Clicked() {
					submit = true
				}
			})
			if submit && open && !busy && d.Panel == "" {
				d.Submitted = true
				if r, problem := d.request(s.Bots); problem == "" && cb.OnCreate != nil {
					cb.OnCreate(r)
				}
			}
		})
	})
	if !open && !busy {
		d.generator.stop()
		s.NewBot = nil
		s.ActionError = ""
	}
}

func (d *NewBotDraft) fields(c *ui.Context, cb Callbacks, busy bool, tint ui.Color, available map[string]bool) bool {
	p := cb.Palette
	submit := false
	ui.Row(c).FillWidth().Gap(14).AlignItems(ui.Center).Children(func() {
		tile := ui.ButtonBase(c.Key("new-picture")).Label("Bot avatar").Size(66, 66).Radius(18).Background(theme.Mix(p.BgElevated, tint, .25)).Cursor(ui.CursorPointer).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
		if tile.Hovered() {
			tile.Border(2, tint)
		}
		tile.Children(func() { ui.Image(c, d.botPicture()).Size(56, 56) })
		if tile.Clicked() && !busy {
			d.Panel = "picture"
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			field := ui.TextInputBase(c.Key("bot-name"), &d.Name).Label("Name").Placeholder("Name").PlaceholderColor(p.TextMuted).FillWidth().Height(32).FontSize(21).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).FocusRing(false).Disabled(busy)
			field.AutoFocus()
			if field.Submitted() {
				submit = true
			}
			if uikit.Button(c.Key("edit-picture"), "Change picture", p, uikit.ButtonProps{Icon: icons.Paintbrush, AlignStart: true, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: busy}).Clicked() {
				d.Panel = "picture"
			}
		})
	})
	if d.ImportApp != "" {
		ui.Text(c, d.ImportPath).TextColor(p.TextMuted).FontSize(theme.FontSM).Wrap()
	} else {
		uikit.TextAreaBuffer(c.Key("bot-identity"), &d.Purpose, p, uikit.TextAreaProps{Label: "Identity", Placeholder: "Who it is and what it does", Height: 112, Disabled: busy})
		if n := utf8.RuneCountInString(d.Purpose.String()); n >= 800 {
			ui.Text(c, fmt.Sprintf("%d / 1,000", n)).TextColor(p.TextMuted).FontSize(theme.FontXS)
		}
	}
	if d.Template != nil {
		d.templateParts(c, p, busy)
	}
	ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Runs on").TextColor(p.TextPrimary).FontWeight(theme.WeightMedium).FontSize(theme.FontBase).Grow(1)
		ui.Text(c, "This computer").TextColor(p.TextSecondary).FontSize(theme.FontSM)
		if cb.OnRescan != nil && uikit.ActionIcon(c.Key("rescan-bot-agents"), icons.Refresh, p, uikit.ActionIconProps{Title: "Rescan agents", Tooltip: "Scan this computer for agent CLIs", BoxSize: 24, GlyphSize: 14}).Clicked() && !cb.ScanningAgents {
			cb.OnRescan()
		}
	})
	ui.Row(c).FillWidth().Gap(6).Children(func() {
		for i, id := range agents {
			btn := ui.ButtonBase(c.Key("agent-" + id)).Grow(1).Basis(0).MinWidth(0).Height(40).Radius(9).Cursor(ui.CursorPointer).Label(agentNames[i]).AlignItems(ui.Center).Justify(ui.Center).Gap(6).Row()
			if available != nil && !available[id] {
				btn.Opacity(.52).Tooltip("Not available for chat on this computer")
			}
			if d.Agent == i {
				btn.Background(theme.Mix(p.BgElevated, tint, .15)).Border(1, tint)
			} else if btn.Hovered() {
				btn.Background(p.FillTertiary)
			} else {
				btn.Border(1, p.BorderSubtle)
			}
			btn.Children(func() {
				icons.RenderAgent(c, id, 16, p.TextPrimary)
				ui.Text(c, agentNames[i]).FontSize(theme.FontSM).TextColor(p.TextPrimary).SingleLine()
			})
			if btn.Clicked() && !busy {
				d.Agent = i
				d.PickedAgent = true
			}
		}
	})
	if cb.ScanningAgents {
		ui.Text(c, "Checking installed agents…").TextColor(p.TextMuted).FontSize(theme.FontSM)
	} else if cb.ScanFailed {
		ui.Text(c, "Couldn’t check all agents. Try scanning again.").TextColor(p.Warning).FontSize(theme.FontSM)
	} else if available != nil && !available[agents[d.Agent]] {
		ui.Text(c, agentNames[d.Agent]+" isn’t available locally. Install and sign in before chatting.").TextColor(p.Warning).FontSize(theme.FontSM).Wrap()
	}
	if len(cb.OtherAgents) > 0 {
		ui.Text(c, "Installed without Bot support · "+strings.Join(cb.OtherAgents, ", ")).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, "Permissions").FontSize(theme.FontBase).TextColor(p.TextPrimary).Grow(1)
		uikit.Segmented(c.Key("new-mode"), &d.Mode, modeNames, p, uikit.SegmentedProps{Size: theme.SizeSM})
	})
	return submit
}

func (d *NewBotDraft) botPicture() *ui.Bitmap {
	if d.picture != nil {
		return d.picture
	}
	return Picture(d.Avatar)
}

func (d *NewBotDraft) renderOptions(c *ui.Context, s *State, cb Callbacks) {
	p := cb.Palette
	switch d.Panel {
	case "picture":
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Box(c).Size(88, 88).Radius(22).Background(theme.Mix(p.BgElevated, ui.Hex(botTints[d.Tint]), .3)).Children(func() { ui.Image(c, d.botPicture()).Size(82, 82) })
		})
		ui.Row(c).FillWidth().Gap(10).Justify(ui.Center).Children(func() {
			for i, col := range botTints {
				swatch := ui.ButtonBase(c.Key(col)).Label("Color "+col).Size(23, 23).Radius(12).Background(ui.Hex(col)).Cursor(ui.CursorPointer)
				if i == d.Tint {
					swatch.Border(2, p.TextPrimary)
				}
				if swatch.Clicked() {
					d.Tint = i
				}
			}
		})
		theme.HDivider(c, p.BorderSubtle)
		ui.Row(c).FillWidth().Justify(ui.Center).Children(func() {
			ui.Column(c).Width(336).MaxWidthPercent(100).Children(func() {
				picturePicker(c, p, d.Avatar, func(avatar string) { d.generator.stop(); d.Avatar = avatar; d.picture, d.png = nil, nil })
			})
		})
		d.generator.render(c, cb, func(data []byte, pic *ui.Bitmap) { d.picture, d.png = pic, data; d.Panel = "" })
		if uikit.Button(c.Key("picture-done"), "Done", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Block: true}).Clicked() {
			d.generator.stop()
			d.Panel = ""
		}
	case "import":
		if s.Busy["sources"] {
			ui.Text(c, "Looking for local bots…").TextColor(p.TextMuted)
			return
		}
		if s.ActionError != "" {
			ui.Text(c, s.ActionError).TextColor(p.Danger).Wrap()
			return
		}
		count := 0
		for _, src := range s.Sources {
			for _, b := range src.Bots {
				count++
				label := b.Name + " · " + src.App
				if b.ImportedAs != nil {
					label += " · Already imported"
				}
				if action(c, "source-"+src.App+b.AbsolutePath, label, p, b.ImportedAs != nil) {
					d.Name = b.Name
					d.ImportApp = src.App
					d.ImportPath = b.AbsolutePath
					d.Agent = indexOf(agents, b.RuntimeAgent)
					d.PickedAgent = b.RuntimeAgent != ""
					d.Panel = ""
				}
			}
		}
		if count == 0 {
			ui.Text(c, "No local bots found in Orca, OpenClaw, Hermes or OpenBot.").TextColor(p.TextMuted).Wrap()
		}
	}
}

// ChatAgents keeps the host's order, availability and labels. Only agents
// with a bot driver can run with bot permissions.
func ChatAgents(inventory []orcarpc.RegisteredAgent) []orcarpc.RegisteredAgent {
	return slices.DeleteFunc(slices.Clone(inventory), func(agent orcarpc.RegisteredAgent) bool { return !slices.Contains(agents, agent.Key()) })
}

func OtherInstalledAgents(inventory []orcarpc.InstalledAgent) []string {
	var names []string
	for _, a := range inventory {
		if !slices.Contains(agents, a.ID) {
			names = append(names, orcarpc.AgentCLIName(a.ID))
		}
	}
	return names
}
