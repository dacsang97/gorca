package bots

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

type NewBotDraft struct {
	// Hand to bot creates on the chosen computer and sends the first turn
	// only after the workspace has moved under the new home.
	TakeOverMachine                            string
	OnTakeOver                                 func(Bot)
	generator                                  avatarDraft
	picture                                    *ui.Bitmap
	png                                        []byte
	Name, Avatar, Panel, ImportApp, ImportPath string
	Purpose                                    ui.TextBuffer
	Agent, Tint                                int
	Launch                                     BotLaunchDraft
	// PermissionIntent is "" for Default (inherit Settings -> Agents), or a canonical mode ID.
	// Retained across agent switches so an unsupported pick safely falls back without losing intent.
	PermissionIntent                  string
	PickedAgent, Submitted, WithSkill bool
	Template                          *bottemplates.Template
	WithSchedules                     []bool
	browser                           templateBrowser
}

type NewBotRequest struct {
	PicturePNG                                                       []byte
	Name, Avatar, Color, Agent, Mode, Purpose, ImportApp, ImportPath string
	Launch                                                           BotLaunch
	Template                                                         *bottemplates.Template
	WithSkill                                                        bool
	Schedules                                                        []bottemplates.Schedule
}

func (r NewBotRequest) Params() map[string]any {
	params := map[string]any{
		"name":        r.Name,
		"avatar":      r.Avatar,
		"avatarColor": r.Color,
		"agent":       r.Agent,
		"purpose":     r.Purpose,
	}
	if r.Mode != "" {
		params["permissionMode"] = r.Mode
	}
	if lp := r.Launch.ToParams(); lp != nil {
		params["launch"] = lp
	}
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
	agentNames = []string{"Claude Code", "Codex", "Antigravity", "Pi", "Oh My Pi"}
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

// effectivePermissionMode returns the pinned mode to send on creation for the draft's current agent,
// or "" when inheriting Settings -> Agents (or when the agent asks no approvals).
func (d *NewBotDraft) effectivePermissionMode() string {
	agent := agents[max(0, min(d.Agent, len(agents)-1))]
	if orcarpc.ChatAsksNoApprovals(agent) || d.PermissionIntent == "" {
		return ""
	}
	norm := orcarpc.NormalizeBotPermissionMode(d.PermissionIntent)
	if slices.Contains(agentPermissionModes(agent), norm) {
		return norm
	}
	return ""
}

func (d *NewBotDraft) request(existing []Bot) (NewBotRequest, string) {
	agentIdx := max(0, min(d.Agent, len(agents)-1))
	r := NewBotRequest{
		PicturePNG: d.png,
		Name:       strings.TrimSpace(d.Name),
		Avatar:     d.Avatar,
		Color:      botTints[d.Tint],
		Agent:      agents[agentIdx],
		Launch:     d.Launch.Launch(),
		Mode:       d.effectivePermissionMode(),
		Purpose:    strings.TrimSpace(d.Purpose.String()),
		ImportApp:  d.ImportApp,
		ImportPath: d.ImportPath,
		Template:   d.Template,
		WithSkill:  d.WithSkill,
	}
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

func (d *NewBotDraft) botPicture() *ui.Bitmap {
	if d.picture != nil {
		return d.picture
	}
	return Picture(d.Avatar)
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
