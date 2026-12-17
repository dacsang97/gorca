package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderNewBotModal is the New bot dialog: name, picture, purpose, template, runs-on line, agent
// and permission mode. It calls OnCreateBot only when the owner clicks Create.
func renderNewBotModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	confirmed := uikit.Modal(c, &s.NewBotOpen, p, uikit.ModalProps{
		Title:      "New bot",
		Subtitle:   "Its home folder is created on this computer when you click Create.",
		Width:      580,
		OkText:     "Create",
		CancelText: "Cancel",
		OkDisabled: !s.NewBotCanCreate(),
		OnClose: func() {
			s.NewBotOpen = false
			s.TemplateOpen = false
			s.ResetNewBot()
		},
	}, func() {
		renderNewBotFields(c, s, p, cb)
	})
	if confirmed && s.NewBotCanCreate() {
		s.NewBotOpen = false
		s.NewBotBusy = true
		if cb.OnCreateBot != nil {
			cb.OnCreateBot(s.NewBot)
		}
	}
}

func renderNewBotFields(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	// Picture
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
		renderNewBotAvatar(c, s, 48, p)
		ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				if uikit.Button(c.Key("newbot-pick-picture"), "Choose picture", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnPickNewBotAvatar != nil {
					cb.OnPickNewBotAvatar()
				}
				ui.Text(c, newBotPictureNote(s.NewBot)).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Shrink(1).MinWidth(0).Ellipsis("…")
			})
			ui.Text(c, "PNG, JPEG or WebP, up to 2 MB. Cropped square when saved.").FontSize(theme.FontXS).TextColor(p.TextMuted)
		})
	})

	// Name
	uikit.Input(c.Key("newbot-name"), &s.NewBot.Name, p, uikit.InputProps{
		Label: "Name", Placeholder: "Name", Invalid: len([]rune(strings.TrimSpace(s.NewBot.Name))) > NewBotNameMax,
	})
	if len([]rune(strings.TrimSpace(s.NewBot.Name))) > NewBotNameMax {
		ui.Text(c, fmt.Sprintf("Bot names are at most %d characters.", NewBotNameMax)).FontSize(theme.FontXS).TextColor(p.Danger)
	}

	// Purpose
	uikit.Input(c.Key("newbot-purpose"), &s.NewBot.Purpose, p, uikit.InputProps{
		Label: "Purpose", Placeholder: "Who it is and what it does",
	})

	// Template
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		if uikit.Button(c.Key("newbot-browse-templates"), "Browse templates", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
			s.OpenTemplates()
			if cb.OnListTemplates != nil && len(s.Templates) == 0 {
				cb.OnListTemplates()
			}
		}
		if tpl := FindTemplate(s.Templates, s.NewBot.TemplateID); tpl != nil {
			uikit.Tag(c, "From template: "+tpl.Name, p, uikit.TagProps{Tone: uikit.ToneAccent})
		} else if s.NewBot.TemplateID != "" {
			uikit.Tag(c, "From template: "+s.NewBot.TemplateID, p, uikit.TagProps{Tone: uikit.ToneAccent})
		}
	})
	if tpl := FindTemplate(s.Templates, s.NewBot.TemplateID); tpl != nil {
		ui.Text(c, tpl.Line).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		if tpl.NeedsSetup != "" {
			ui.Text(c, "Needs setup: "+tpl.NeedsSetup).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
		}
	}

	// Computer picker and Runs on line (local stays "this computer").
	renderNewBotComputerPicker(c, s, p)
	agent := s.NewBot.Agent
	if agent == "" {
		agent = "the default agent"
	}
	perm := s.NewBot.PermissionMode
	if perm == "" {
		perm = "default"
	}
	hostLabel := s.NewBotHostLabel()
	if hostLabel == "" {
		hostLabel = "this computer"
	}
	runsOn := fmt.Sprintf("Runs on %s · %s · %s", hostLabel, agent, permLabel(perm))
	ui.Text(c, runsOn).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()

	// Agent picker
	agentOpts := s.AgentOptions(Bot{Agent: s.NewBot.Agent})
	if len(agentOpts) > 0 {
		agentValues := append([]string(nil), agentOpts...)
		agentLabels := append([]string(nil), agentOpts...)
		agentIdx := 0
		for i, a := range agentValues {
			if a == s.NewBot.Agent {
				agentIdx = i
			}
		}
		pickedAgent := agentIdx
		uikit.SettingRow(c, "Agent", "The agent this bot runs on.", nil, p, func() {
			uikit.Segmented(c.Key("newbot-agent"), &pickedAgent, agentLabels, p, uikit.SegmentedProps{Size: theme.SizeSM})
		})
		if pickedAgent != agentIdx && pickedAgent >= 0 && pickedAgent < len(agentValues) {
			s.NewBot.Agent = agentValues[pickedAgent]
			modes := s.NewBotPermissionModes()
			offered := false
			for _, m := range modes {
				if m == s.NewBot.PermissionMode {
					offered = true
				}
			}
			if !offered {
				s.NewBot.PermissionMode = modes[0]
			}
		}
	}

	// Permission mode picker
	modeOpts := s.NewBotPermissionModes()
	modeValues := append([]string(nil), modeOpts...)
	modeLabels := make([]string, len(modeValues))
	for i, m := range modeValues {
		modeLabels[i] = permLabel(m)
	}
	pickedMode := 0
	for i, m := range modeValues {
		if m == s.NewBot.PermissionMode {
			pickedMode = i
		}
	}
	uikit.SettingRow(c, "Permission mode", "How much it may do without asking you. Default asks before every tool call.", nil, p, func() {
		uikit.Segmented(c.Key("newbot-perm"), &pickedMode, modeLabels, p, uikit.SegmentedProps{Size: theme.SizeSM})
	})
	// Only a click on another option writes: compare with the rendered selection.
	renderedMode := 0
	for i, m := range modeValues {
		if m == s.NewBot.PermissionMode {
			renderedMode = i
		}
	}
	if pickedMode != renderedMode && pickedMode >= 0 && pickedMode < len(modeValues) {
		s.NewBot.PermissionMode = modeValues[pickedMode]
	}

	if s.NewBotErr != "" {
		ui.Text(c, s.NewBotErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
	}
}

func newBotPictureNote(d NewBotDraft) string {
	switch {
	case d.AvatarBase64 != "":
		return "Picture ready — uploaded when you create the bot"
	case strings.HasPrefix(d.Avatar, "mascot:"):
		return "Picture: " + strings.TrimPrefix(d.Avatar, "mascot:")
	case d.Avatar != "":
		return "Picture: " + d.Avatar
	}
	return "No picture yet"
}

func permLabel(mode string) string {
	switch mode {
	case "default":
		return "Ask for approval"
	case "acceptEdits":
		return "Accept edits"
	case "plan":
		return "Plan"
	case "fullAccess":
		return "Full access"
	}
	return mode
}
