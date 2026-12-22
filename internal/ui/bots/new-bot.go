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
