package automations

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func botAgentChoices(setup *orcarpc.AutomationBotAgentSetupWire) (agent, model, effort string) {
	if setup != nil {
		agent = setup.Agent
		if setup.Launch != nil {
			model, effort = setup.Launch.Model, setup.Launch.Options["effort"]
		}
	}
	return
}

func (d *EditorDraft) setBotAgent(setup *orcarpc.AutomationBotAgentSetupWire) {
	agent, model, effort := botAgentChoices(setup)
	d.BotAgent.Set(agent)
	d.BotModel.Set(model)
	d.BotEffort.Set(effort)
}

var botModelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,119}$`)

// Return the saved object for an unchanged pin. A rename must not rewrite a
// target, including launch options this editor doesn't offer.
func (d *EditorDraft) botAgentSetup() (*orcarpc.AutomationBotAgentSetupWire, string) {
	agent := d.BotAgent.Get()
	if d.RunsIn.Get() != "new" || agent == "" {
		return nil, ""
	}
	model, effort := strings.TrimSpace(d.BotModel.Get()), d.BotEffort.Get()
	var saved *orcarpc.AutomationBotAgentSetupWire
	if d.original != nil && d.original.Bot != nil {
		saved = d.original.Bot.AgentSetup
	}
	previous, oldModel, oldEffort := botAgentChoices(saved)
	if agent == previous && model == oldModel && effort == oldEffort {
		return saved, ""
	}
	if !slices.Contains(orcarpc.BotAgents, agent) {
		return nil, "Choose a supported bot agent."
	}
	if model != "" && (!botModelID.MatchString(model) || strings.EqualFold(model, "default")) {
		return nil, "Enter a valid model ID or leave it blank for the default."
	}
	var options map[string]string
	if agent == previous && model == oldModel && saved.Launch != nil {
		options = maps.Clone(saved.Launch.Options)
		delete(options, "effort")
	}
	if effort != "" {
		if options == nil {
			options = map[string]string{}
		}
		options["effort"] = effort
	}
	setup := &orcarpc.AutomationBotAgentSetupWire{Agent: agent}
	if model != "" || len(options) != 0 {
		setup.Launch = &orcarpc.ChatBotLaunch{Model: model, Options: options}
	}
	return setup, ""
}

func (v *view) botAgentSettings() {
	d, p := &v.s.Editor, v.p
	inChat := func() bool { return d.RunsIn.Get() != "new" }
	inherit := func() string {
		bot := v.editorBot()
		if bot.Name == "" {
			return "Same as bot"
		}
		label := "Same as " + bot.Name
		if bot.Agent != "" {
			label += " · " + orcarpc.BotAgentLabel(bot.Agent)
		}
		if bot.Model != "" {
			label += " · " + bot.Model
		}
		return label
	}
	v.field("Agent", func() {
		uikit.Select(d.BotAgent, func() []uikit.Option[string] {
			opts := []uikit.Option[string]{{Label: inherit()}}
			for _, agent := range orcarpc.BotAgents {
				opts = append(opts, uikit.Option[string]{Value: agent, Label: orcarpc.BotAgentLabel(agent), Leading: func() { icons.RenderAgent(agent, 16, p.TextPrimary) }})
			}
			return opts
		}, p, uikit.SelectProps[string]{
			Size: theme.SizeSM, Block: true,
			Disabled: func() bool { return inChat() || d.Submitting.Get() || d.BotID.Get() == "" },
			Text: func() string {
				if inChat() {
					return "This chat’s agent"
				}
				if agent := d.BotAgent.Get(); agent != "" {
					return orcarpc.BotAgentLabel(agent)
				}
				return inherit()
			},
			OnChange: func(string) { d.BotModel.Set(""); d.BotEffort.Set("") },
		}).Key("ed-bot-agent")
	})
	ui.Show(func() bool { return !inChat() && d.BotAgent.Get() != "" }, func() {
		ui.Show(func() bool { return orcarpc.ChatAsksNoApprovals(d.BotAgent.Get()) }, func() {
			v.editorHint("This agent runs with Full access and never asks for approval.")
		})
		models := rx.DeriveDeep(func() tabstrip.LauncherModels {
			if v.cb.AgentModels == nil {
				return tabstrip.LauncherModels{}
			}
			return v.cb.AgentModels(d.MachineID.Get(), d.BotAgent.Get())
		})
		ui.DynamicOn(func() string {
			catalog := models.Get()
			if len(catalog.Models) == 0 && catalog.Status != uikit.ModelsLoading {
				return "No model list available. Enter a model ID or leave it blank for the agent’s default."
			}
			return uikit.ModelsNote(catalog.Status, orcarpc.BotAgentShortLabel(d.BotAgent.Get()), len(catalog.Models) != 0)
		}, func(note string) {
			if note != "" {
				v.editorHint(note)
			}
		})
		v.field("Model", func() {
			ui.Show(func() bool { return len(models.Get().Models) > 0 }, func() {
				uikit.Select(d.BotModel, func() []uikit.Option[string] {
					opts := []uikit.Option[string]{{Label: "Chat default"}}
					missing := d.BotModel.Get()
					for _, m := range models.Get().Models {
						if m.ID == missing {
							missing = ""
						}
						opts = append(opts, uikit.Option[string]{Value: m.ID, Label: firstNonEmptyStr(m.Label, m.ID)})
					}
					if missing != "" {
						opts = append(opts, uikit.Option[string]{Value: missing, Label: missing + " (not listed)"})
					}
					return opts
				}, p, uikit.SelectProps[string]{Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get, OnChange: func(string) { d.BotEffort.Set("") }}).Key("ed-bot-model")
			}, func() {
				ui.Show(func() bool { return models.Get().Status == uikit.ModelsLoading }, func() {
					v.editorHint(firstNonEmptyStr(d.BotModel.Get(), "Chat default"))
				}, func() {
					v.input("ed-bot-model-id", d.BotModel, theme.SizeSM, "Model ID", "Chat default")
				})
			})
		})
		efforts := rx.DeriveDeep(func() []tabstrip.LauncherEffort {
			id := d.BotModel.Get()
			for _, model := range models.Get().Models {
				if model.ID == id || id == "" && model.IsDefault {
					return model.Efforts
				}
			}
			return nil
		})
		ui.Show(func() bool {
			catalog := models.Get()
			return len(efforts.Get()) > 0 || d.BotEffort.Get() != "" || len(catalog.Models) == 0 && catalog.Status != uikit.ModelsLoading
		}, func() {
			v.field("Effort", func() {
				uikit.Select(d.BotEffort, func() []uikit.Option[string] {
					opts := []uikit.Option[string]{{Label: "Default"}}
					missing := d.BotEffort.Get()
					for _, effort := range efforts.Get() {
						if effort.Value == missing {
							missing = ""
						}
						opts = append(opts, uikit.Option[string]{Value: effort.Value, Label: firstNonEmptyStr(effort.Label, effort.Value)})
					}
					if len(models.Get().Models) == 0 {
						for _, level := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "auto", "none", "off", "ultracode", "persistent"} {
							if level == missing {
								missing = ""
							}
							opts = append(opts, uikit.Option[string]{Value: level, Label: level})
						}
					}
					if missing != "" {
						opts = append(opts, uikit.Option[string]{Value: missing, Label: missing + " (not listed)"})
					}
					return opts
				}, p, uikit.SelectProps[string]{Size: theme.SizeSM, Block: true, Disabled: d.Submitting.Get}).Key("ed-bot-effort")
			})
		})
	})
}
