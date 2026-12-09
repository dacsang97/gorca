package settings

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// developerMCPName is the server name agents register; production and
// `ns dev` get different names so one agent can use both at once.
func developerMCPName(st *orcarpc.DeveloperStatus) string {
	if st.Build == "development" {
		return "gorca-dev"
	}
	return "gorca"
}

// DeveloperClaudeCommand is the `claude mcp add` command for an MCP endpoint.
func DeveloperClaudeCommand(name, url, token string) string {
	return fmt.Sprintf(`claude mcp add --transport http %s %s --header "Authorization: Bearer %s"`, name, url, token)
}

// DeveloperMCPJSON is an `mcpServers` entry for agents configured with JSON.
func DeveloperMCPJSON(name, url, token string) string {
	raw, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{
		name: map[string]any{"type": "http", "url": url, "headers": map[string]string{"Authorization": "Bearer " + token}},
	}}, "", "  ")
	return string(raw)
}

func developerPage(c *ui.Context, s *State, rt state.RuntimeStatus, p theme.Palette, cb Callbacks) {
	st := s.Developer
	configure := func(patch orcarpc.DeveloperPatch) {
		if cb.OnConfigureDeveloper != nil {
			cb.OnConfigureDeveloper(patch)
		}
	}
	copyText := func(what, text string) {
		if cb.OnCopyText != nil && text != "" {
			cb.OnCopyText(what, text)
		}
	}
	disabled := s.DeveloperBusy || st == nil
	uikit.SectionGroup(c, "Developer", "", p, func() {
		if st == nil {
			detail := "Connect to the local runtime to manage Developer Mode."
			if rt.Connected {
				detail = "Developer Mode is not available from this runtime. Update GOrca's runtime helpers."
			}
			uikit.SettingRow(c, "Developer Mode", detail, nil, p, nil)
			return
		}
		uikit.SettingRow(c, "Developer Mode", "Expose settings for development and debugging.", nil, p, func() {
			on := st.DeveloperMode
			if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Toggle Developer Mode", Disabled: disabled}) && !disabled {
				configure(orcarpc.DeveloperPatch{DeveloperMode: &on})
			}
		})
	})
	if st == nil || !st.DeveloperMode {
		return
	}

	name := developerMCPName(st)
	uikit.SectionGroup(c, "Local MCP Server", "", p, func() {
		buildLabel := "Production"
		if st.Build == "development" {
			buildLabel = "Development (ns dev)"
		}
		detail := "Lets coding agents read GOrca's logs and runtime state while they debug. " + buildLabel +
			" build · default port " + strconv.Itoa(st.MCPDefaultPort) + "."
		uikit.SettingRow(c, "MCP server", detail, nil, p, func() {
			switch {
			case st.MCPListening:
				uikit.StatusBadge(c, "Running", uikit.ToneSuccess, p)
			case st.MCPEnabled && st.MCPError != "":
				uikit.StatusBadge(c, "Not running", uikit.ToneWarning, p)
			case st.MCPEnabled:
				uikit.StatusBadge(c, "Starting", uikit.ToneInfo, p)
			}
			on := st.MCPEnabled
			if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Toggle MCP server", Disabled: disabled}) && !disabled {
				configure(orcarpc.DeveloperPatch{MCPEnabled: &on})
			}
		})
		if st.MCPEnabled && st.MCPError != "" {
			theme.HDivider(c, p.Border)
			ui.Box(c).FillWidth().Padding(theme.Space2, theme.Space4).Children(func() {
				uikit.Alert(c, st.MCPError, p, uikit.AlertProps{Tone: uikit.ToneWarning})
			})
		}
		theme.HDivider(c, p.Border)
		uikit.SettingRow(c, "MCP URL", st.MCPLocalURL, nil, p, func() {
			if uikit.Button(c, "", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy MCP URL", Tooltip: "Copy MCP URL",
			}).Clicked() {
				copyText("MCP URL", st.MCPLocalURL)
			}
		})
		theme.HDivider(c, p.Border)
		developerPortRow(c, s, st, p, disabled, configure)
		if st.MCPToken != "" {
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Access token", "Agents send it as a bearer token. A new token disconnects agents using the old one.", nil, p, func() {
				if uikit.Button(c, "Copy", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Label: "Copy access token"}).Clicked() {
					copyText("access token", st.MCPToken)
				}
				if s.confirmDevRotate {
					if uikit.Button(c, "Cancel", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Label: "Keep the current token"}).Clicked() {
						s.confirmDevRotate = false
					}
					if uikit.Button(c, "Replace token", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM, Disabled: disabled}).Clicked() && !disabled {
						s.confirmDevRotate = false
						configure(orcarpc.DeveloperPatch{RotateToken: true})
					}
				} else if uikit.Button(c, "New token…", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: disabled}).Clicked() && !disabled {
					s.confirmDevRotate = true
				}
			})
			theme.HDivider(c, p.Border)
			cmd := DeveloperClaudeCommand(name, st.MCPLocalURL, st.MCPToken)
			uikit.SettingRow(c, "Connect an agent", "Copy a Claude Code command, or an mcpServers entry for other agents, named "+name+".", nil, p, func() {
				if uikit.Button(c, "Claude Code", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy Claude Code command"}).Clicked() {
					copyText("Claude Code command", cmd)
				}
				if uikit.Button(c, "JSON", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy MCP JSON config"}).Clicked() {
					copyText("MCP JSON config", DeveloperMCPJSON(name, st.MCPLocalURL, st.MCPToken))
				}
			})
		}
	})

	uikit.SectionGroup(c, "Remote Debugging", "", p, func() {
		uikit.SettingRow(c, "Serve over Tailscale",
			"Agents on your other devices reach this MCP server through Orcad's embedded Tailscale node, with the same token. Turn on Embedded Tailscale under Runtime first.",
			nil, p, func() {
				on := st.MCPTailnet
				off := disabled || (!st.MCPEnabled && !on)
				if uikit.Switch(c, &on, p, uikit.SwitchProps{Label: "Serve MCP over Tailscale", Disabled: off}) && !off {
					configure(orcarpc.DeveloperPatch{MCPTailnet: &on})
				}
			})
		switch {
		case st.MCPTailnet && st.MCPTailnetURL != "":
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Tailnet MCP URL", st.MCPTailnetURL, nil, p, func() {
				if uikit.Button(c, "", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy tailnet MCP URL", Tooltip: "Copy tailnet MCP URL",
				}).Clicked() {
					copyText("tailnet MCP URL", st.MCPTailnetURL)
				}
				if st.MCPToken != "" && uikit.Button(c, "Claude Code", p, uikit.ButtonProps{
					Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy remote Claude Code command",
				}).Clicked() {
					copyText("remote Claude Code command", DeveloperClaudeCommand(name+"-remote", st.MCPTailnetURL, st.MCPToken))
				}
			})
		case st.MCPTailnet && st.MCPEnabled && st.MCPTailnetError != "":
			theme.HDivider(c, p.Border)
			uikit.SettingRow(c, "Not serving over Tailscale", st.MCPTailnetError, nil, p, nil)
		}
		if st.MCPTailnet && s.Tailnet != nil && s.Tailnet.Enabled && !s.Tailnet.AccountOnly {
			theme.HDivider(c, p.Border)
			ui.Box(c).FillWidth().Padding(theme.Space2, theme.Space4).Children(func() {
				uikit.Alert(c, "Any device in your tailnet that has the token can read logs and terminal output", p, uikit.AlertProps{
					Tone:        uikit.ToneWarning,
					Description: "Turn on Limit access to your Tailscale account under Runtime to admit only your own devices.",
				})
			})
		}
	})

	uikit.SectionGroup(c, "Logs", "", p, func() {
		if len(st.Logs) == 0 {
			uikit.SettingRow(c, "No logs yet", "Orcad and the desktop app write their logs in this profile.", nil, p, nil)
			return
		}
		for i, lf := range st.Logs {
			if i > 0 {
				theme.HDivider(c, p.Border)
			}
			ui.Box(c.Key("log-" + lf.Name)).FillWidth().Children(func() {
				uikit.SettingRow(c, lf.Name+" · "+formatLogSize(lf.Size), lf.Path, nil, p, func() {
					if uikit.Button(c, "", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Copy, Label: "Copy " + lf.Name + " log path", Tooltip: "Copy path",
					}).Clicked() {
						copyText(lf.Name+" log path", lf.Path)
					}
				})
			})
		}
	})
}

func developerPortRow(c *ui.Context, s *State, st *orcarpc.DeveloperStatus, p theme.Palette, disabled bool, configure func(orcarpc.DeveloperPatch)) {
	detail := "Production and ns dev builds default to different ports so both can run at once."
	if st.MCPPort != st.MCPDefaultPort {
		detail = "Custom port. The default for this build is " + strconv.Itoa(st.MCPDefaultPort) + "."
	}
	uikit.SettingRow(c, "Port "+strconv.Itoa(st.MCPPort), detail, nil, p, func() {
		if !s.editingDevPort {
			if uikit.Button(c, "Change", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: disabled, Label: "Change MCP port"}).Clicked() && !disabled {
				s.developerPort, s.editingDevPort = strconv.Itoa(st.MCPPort), true
			}
			return
		}
		port, err := strconv.Atoi(strings.TrimSpace(s.developerPort))
		valid := err == nil && port >= 1024 && port <= 65535
		in := uikit.Input(c, &s.developerPort, p, uikit.InputProps{Size: theme.SizeSM, Label: "MCP port", Width: 80, Invalid: !valid})
		if in.Shortcut(0, ui.KeyEscape) {
			s.editingDevPort = false
		}
		if uikit.Button(c, "Default", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: disabled, Label: "Use the default MCP port"}).Clicked() && !disabled {
			zero := 0
			s.editingDevPort = false
			configure(orcarpc.DeveloperPatch{MCPPort: &zero})
		}
		save := valid && !disabled
		if (uikit.Button(c, "Save", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: !save, Label: "Save MCP port"}).Clicked() || in.Submitted()) && save {
			s.editingDevPort = false
			configure(orcarpc.DeveloperPatch{MCPPort: &port})
		}
	})
}

func formatLogSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return strconv.FormatInt(n, 10) + " B"
}
