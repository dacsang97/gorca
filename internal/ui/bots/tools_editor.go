package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// renderToolsSection is the bot's own tools editor: add a web (URL) or command tool, paste MCP
// server configs, see details (URL/command/args and env names, never secret values), edit, remove,
// approve a pending command tool, sign-in status + finish sign-in, and the host MCP servers toggle.
func renderToolsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	uikit.SectionGroup(c, "Tools", "Tools of its own, added at a URL or as a command. A command's tool waits for your approval; env and secret values are never shown here.", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Own tools").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1)
				if uikit.Button(c.Key("tools-add-open-"+b.ID), "Add tool", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
					s.ToolsAddOpen = !s.ToolsAddOpen
					s.ToolErr = ""
				}
			})
			if s.ToolsAddOpen {
				ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0).Children(func() {
							uikit.Input(c.Key("tool-add-source-"+b.ID), &s.ToolDraftSource, p, uikit.InputProps{Label: "Tool URL or command", Placeholder: "https://mcp.example.com/mcp or npx -y @scope/server", Size: theme.SizeSM})
						})
						ui.Box(c).Width(140).Children(func() {
							uikit.Input(c.Key("tool-add-name-"+b.ID), &s.ToolDraftName, p, uikit.InputProps{Label: "Tool name (optional)", Placeholder: "name", Size: theme.SizeSM})
						})
						if uikit.Button(c.Key("tool-add-submit-"+b.ID), "Add", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: strings.TrimSpace(s.ToolDraftSource) == ""}).Clicked() && cb.OnToolAdd != nil {
							src, name := strings.TrimSpace(s.ToolDraftSource), strings.TrimSpace(s.ToolDraftName)
							s.ToolDraftSource, s.ToolDraftName, s.ToolsAddOpen = "", "", false
							cb.OnToolAdd(b, src, name)
						}
					})
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Grow(1).MinWidth(0).Children(func() {
							uikit.Input(c.Key("tool-paste-"+b.ID), &s.ToolPasteDraft, p, uikit.InputProps{Label: "Paste MCP server config JSON", Placeholder: `{"mcpServers":{"name":{"command":"npx","args":["-y","server"]}}}`, Size: theme.SizeSM})
						})
						if uikit.Button(c.Key("tool-paste-submit-"+b.ID), "Add pasted servers", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(s.ToolPasteDraft) == ""}).Clicked() && cb.OnToolAddConfig != nil {
							specs, err := ParsePastedTools(s.ToolPasteDraft)
							if err != nil {
								s.ToolErr = err.Error()
							} else {
								s.ToolErr, s.ToolPasteDraft = "", ""
								for _, spec := range specs {
									cb.OnToolAddConfig(b, spec.Name, spec.Config)
								}
							}
						}
					})
					if s.ToolErr != "" {
						ui.Text(c, s.ToolErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
					}
				})
			}
			if len(d.Tools) == 0 {
				uikit.SettingRow(c, "No tools of its own", "Add one at a URL or as a command, or paste an MCP server config.", nil, p, nil)
			}
			for _, t := range d.Tools {
				t := t
				renderToolRow(c, s, b, t, p, cb)
			}
		})
	})
	// Your own MCP servers (host MCP).
	uikit.SectionGroup(c, "Your own MCP servers", "Whether the MCP servers in your own agent setup reach "+b.Name+" too.", p, func() {
		host := b.HostMcp
		uikit.SettingRow(c, "Host MCP servers", map[bool]string{true: "On", false: "Off"}[host], nil, p, func() {
			if uikit.Switch(c.Key("hostmcp-"+b.ID), &host, p, uikit.SwitchProps{Label: "Toggle host MCP servers"}) && cb.OnHostMcp != nil {
				cb.OnHostMcp(b, host)
			}
		})
		if d.HostMcpNote != "" {
			uikit.SettingRow(c, "Note", d.HostMcpNote, nil, p, nil)
		}
		if len(d.InheritedTools) > 0 {
			uikit.SettingRow(c, "From your setup", strings.Join(d.InheritedTools, ", "), nil, p, nil)
		}
	})
}

func renderToolRow(c *ui.Context, s *State, b Bot, t Tool, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	key := "tool-" + b.ID + "-" + t.Name
	detail := t.Detail
	if len(t.Env) > 0 {
		detail += " · env: " + strings.Join(t.Env, ", ")
	}
	ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, t.Name).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
					if t.Kind == "http" || t.Remote {
						uikit.Tag(c, "web", p, uikit.TagProps{Tone: uikit.ToneNeutral})
					} else {
						uikit.Tag(c, "command", p, uikit.TagProps{Tone: uikit.ToneNeutral})
					}
					if t.Pending {
						uikit.Tag(c, "Pending approval", p, uikit.TagProps{Tone: uikit.ToneWarning})
					}
					if !t.Pending {
						if t.Remote && t.SignedIn {
							uikit.Tag(c, "Signed in", p, uikit.TagProps{Tone: uikit.ToneSuccess})
						} else if t.Remote && t.SignIn {
							uikit.Tag(c, "Needs sign-in", p, uikit.TagProps{Tone: uikit.ToneWarning})
						}
					}
				})
				ui.Text(c, detail).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			})
			if uikit.Button(c.Key(key+"-details"), "Details", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnToolDetails != nil {
				s.ToolDetailsFor = t.Name
				s.Busy[key+"-details"] = true
				cb.OnToolDetails(b, t)
			}
			if uikit.Button(c.Key(key+"-edit"), "Edit", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnToolDetails != nil {
				s.ToolEditName = t.Name
				if td, ok := d.ToolDetails[t.Name]; ok {
					s.ToolEditSource = ToolSourceText(td)
				} else {
					s.ToolEditSource = t.Detail
					cb.OnToolDetails(b, t)
				}
			}
			if uikit.Button(c.Key(key+"-remove"), "Remove", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnRemoveTool != nil {
				cb.OnRemoveTool(b, t)
			}
		})
		if prob, ok := d.ToolProblems[t.Name]; ok {
			msg := prob.Detail
			if msg == "" {
				msg = prob.Kind
			}
			ui.Text(c, "Problem: "+msg).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
		}
		if t.Pending && s.IsDesktop {
			if uikit.Button(c.Key("approve-"+b.ID+"-"+t.Name), "Approve", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Loading: s.Busy["approve-"+b.ID+"-"+t.Name]}).Clicked() && cb.OnApproveTool != nil {
				s.Busy["approve-"+b.ID+"-"+t.Name] = true
				cb.OnApproveTool(b, t)
			}
		}
		if s.ToolDetailsFor == t.Name {
			td, ok := d.ToolDetails[t.Name]
			ui.Column(c).FillWidth().Padding(6, 8).Gap(2).Radius(theme.RadiusSM).Background(p.BgSurface).Children(func() {
				if !ok {
					ui.Text(c, "Loading details…").FontSize(theme.FontXS).TextColor(p.TextMuted)
					return
				}
				if td.URL != "" {
					ui.Text(c, "URL: "+td.URL).FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				}
				if td.Command != "" {
					ui.Text(c, "Command: "+ToolSourceText(td)).FontSize(theme.FontXS).TextColor(p.TextSecondary).Wrap()
				}
				if len(t.Env) > 0 {
					ui.Text(c, "Env (names only): "+strings.Join(t.Env, ", ")).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
				}
			})
		}
		if t.Remote {
			ui.Column(c).FillWidth().Padding(6, 8).Gap(6).Radius(theme.RadiusSM).Background(p.BgSurface).Children(func() {
				label := "Not signed in"
				if st, ok := d.SignInStatus[t.Name]; ok {
					label = "Sign-in: " + st.Status
					if st.Error != "" {
						label += " · " + st.Error
					}
				} else if td, ok := d.ToolDetails[t.Name]; ok && td.SignedIn {
					label = "Signed in"
				}
				ui.Text(c, label).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					if uikit.Button(c.Key(key+"-signin"), "Sign in", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnToolConnect != nil {
						cb.OnToolConnect(b, t)
					}
					if uikit.Button(c.Key(key+"-signin-status"), "Check sign-in status", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnToolSignInStatus != nil {
						cb.OnToolSignInStatus(b, t)
					}
				})
				if s.ToolFinishDraft == nil {
					s.ToolFinishDraft = map[string]string{}
				}
				addr := s.ToolFinishDraft[t.Name]
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						uikit.Input(c.Key(key+"-finish-input"), &addr, p, uikit.InputProps{Label: "Finish sign-in address", Placeholder: "Paste the address the browser landed on", Size: theme.SizeSM})
					})
					s.ToolFinishDraft[t.Name] = addr
					if uikit.Button(c.Key(key+"-finish"), "Finish sign-in", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(addr) == ""}).Clicked() && cb.OnToolFinishSignIn != nil {
						text := strings.TrimSpace(addr)
						s.ToolFinishDraft[t.Name] = ""
						cb.OnToolFinishSignIn(b, t, text)
					}
				})
			})
		}
		if s.ToolEditName == t.Name {
			ui.Column(c).FillWidth().Padding(6, 8).Gap(6).Radius(theme.RadiusSM).Background(p.BgSurface).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Grow(1).MinWidth(0).Children(func() {
						uikit.Input(c.Key(key+"-edit-source"), &s.ToolEditSource, p, uikit.InputProps{Label: "Edit tool source", Placeholder: "URL or command with args", Size: theme.SizeSM})
					})
					if uikit.Button(c.Key(key+"-edit-save"), "Save tool", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: strings.TrimSpace(s.ToolEditSource) == ""}).Clicked() && cb.OnToolEdit != nil {
						cfg, err := ToolSourceToConfig(s.ToolEditSource)
						if err != nil {
							s.ToolErr = err.Error()
						} else {
							s.ToolErr, s.ToolEditName = "", ""
							cb.OnToolEdit(b, t, cfg)
						}
					}
					if uikit.Button(c.Key(key+"-edit-cancel"), "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
						s.ToolEditName, s.ToolEditSource = "", ""
					}
				})
				if s.ToolErr != "" {
					ui.Text(c, s.ToolErr).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
				}
			})
		}
	})
	_ = icons.Sparkles
}
