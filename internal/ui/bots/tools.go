package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// ToolEditor belongs to one dialog. Async results never populate a different bot's draft.
type ToolEditor struct {
	Name, Source, URL, Command     string
	Args                           []string
	Version                        int
	Remote, Loading, Saving, Saved bool
	Error                          string
}

func renderTools(c *ui.Context, s *State, b Bot, cb Callbacks) {
	p, d, data := cb.Palette, &s.Panel.prefs, s.Detail(b.ID)
	agent := agentNames[indexOf(agents, b.Agent)]
	var names, inherited []string
	for _, t := range data.Tools {
		names = append(names, t.Name)
	}
	for _, t := range data.Inherited {
		inherited = append(inherited, t.Name)
	}
	summary := strings.Join(names, ", ")
	if n := len(inherited); n > 0 {
		if summary == "" {
			summary = fmt.Sprintf("%d from %s", n, agent)
		} else {
			summary += fmt.Sprintf(" · %d more from %s", n, agent)
		}
	}
	if data.HostServers != nil && *data.HostServers {
		if summary != "" {
			summary = ", " + summary
		}
		summary = "Your MCP servers" + summary
	}
	if summary == "" && data.ToolsError == "" {
		summary = "None"
	}
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		ui.Text(c, "Tools").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		if summary != "" {
			ui.Text(c, summary).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
	})
	inset(c, p, "", func() {
		if data.HostServers != nil {
			on := *data.HostServers
			locked := b.Agent == "omp" || b.Agent == "codex" || cb.OnHostMcp == nil
			ui.Column(c).FillWidth().PaddingY(6).Children(func() {
				prefRow(c, p, icons.Server, "Your MCP servers", "", nil, func() {
					if uikit.Switch(c.Key("host-mcp"), &on, p, uikit.SwitchProps{Label: "Your MCP servers", Size: theme.SizeSM, Disabled: locked}) && !locked {
						cb.OnHostMcp(b, on)
					}
				})
			})
			theme.HDivider(c, p.BorderSubtle)
		}
		found := false
		for _, t := range data.Tools {
			detail := t.Detail
			switch {
			case t.Pending:
				detail = "Needs approval · " + detail
			case t.Problem != "":
				detail = "Won’t start · " + t.Problem
			case t.SignIn && !t.SignedIn:
				detail = "Sign-in required · " + detail
			}
			if toolRow(c, p, "Review "+t.Name, t.Name, detail, d.tool == t.Name) {
				if d.tool == t.Name {
					d.tool = ""
				} else {
					d.tool = t.Name
				}
				d.removeTool, d.signInTool, d.address = "", "", ""
			}
			if d.tool == t.Name {
				found = true
				renderToolDetails(c, s, b, cb, t)
			}
			theme.HDivider(c, p.BorderSubtle)
		}
		if !found {
			d.tool, d.removeTool, d.signInTool, d.address = "", "", "", ""
		}
		if n := len(inherited); n > 0 {
			title, detail := fmt.Sprintf("%d more from your %s", n, agent), strings.Join(inherited, ", ")
			if d.inheritedOpen {
				title = fmt.Sprintf("%d from your %s", n, agent)
				detail = "Read-only here. Change them in " + agent + "."
			}
			if toolRow(c, p, "Inherited tools", title, detail, d.inheritedOpen) {
				d.inheritedOpen = !d.inheritedOpen
			}
			if d.inheritedOpen {
				for _, t := range data.Inherited {
					kind := ""
					if t.Plugin {
						kind = "Plugin"
					}
					prefRow(c, p, icons.Server, t.Name, kind, nil, nil)
				}
			}
			theme.HDivider(c, p.BorderSubtle)
		}
		if data.ToolsError != "" {
			panelNote(c, data.ToolsError, p)
			if action(c, "retry-tools", "Check again", p, s.Loading) && cb.OnRefresh != nil {
				cb.OnRefresh()
			}
		}
		if cb.SaveTool != nil && toolRow(c, p, "Add a tool", "Add a tool", "", false) {
			d.editor = &ToolEditor{}
		}
	})
}

func renderToolEditor(c *ui.Context, s *State, b Bot, cb Callbacks, e *ToolEditor) {
	p := cb.Palette
	title, ok, source := "Add a tool", "Add tool", e.Source
	if e.Name != "" {
		title, ok, source = "Edit tool", "Save", e.Command
		if e.Remote {
			source = e.URL
		}
	}
	subtitle := "Only " + b.Name + " gets it, in addition to your own tools."
	if b.Agent == "omp" {
		subtitle += " Oh My Pi won’t use MCP tools until you switch agents."
	}
	open := !e.Saved
	disabled := e.Loading || e.Saving || strings.TrimSpace(source) == "" || cb.SaveTool == nil
	if uikit.Modal(c.Key("bot-tool-editor"), &open, p, uikit.ModalProps{Title: title, Subtitle: subtitle, OkText: ok, OkDisabled: disabled}, func() {
		if e.Saving {
			panelNote(c, "Saving…", p)
			return
		}
		if e.Loading {
			panelNote(c, "Reading tool details…", p)
			return
		}
		if e.Error != "" {
			ui.Text(c, e.Error).TextColor(p.Warning).FontSize(theme.FontSM).Wrap()
		}
		switch {
		case e.Name == "":
			uikit.Input(c.Key("tool-source"), &e.Source, p, uikit.InputProps{Label: "Tool command or URL", Placeholder: "https://… or npx …", AutoFocus: true})
		case e.Version == 0:
			return
		case e.Remote:
			uikit.Input(c.Key("tool-url"), &e.URL, p, uikit.InputProps{Label: "URL", Placeholder: "https://…", AutoFocus: true})
		default:
			uikit.Input(c.Key("tool-command"), &e.Command, p, uikit.InputProps{Label: "Command", Placeholder: "Command", AutoFocus: true})
			remove := -1
			for i := range e.Args {
				ui.Row(c.Key(fmt.Sprintf("arg-%d", i))).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
					uikit.Input(c.Key(fmt.Sprintf("value-%d", i)), &e.Args[i], p, uikit.InputProps{Label: fmt.Sprintf("Argument %d", i+1), Placeholder: "Argument", Grow: true})
					if panelIcon(c, fmt.Sprintf("Remove argument %d", i+1), icons.Close, p) {
						remove = i
					}
				})
			}
			if remove >= 0 {
				e.Args = append(e.Args[:remove], e.Args[remove+1:]...)
			}
			if action(c, "add-arg", "Add argument", p, e.Saving) {
				e.Args = append(e.Args, "")
			}
		}
	}) && !disabled {
		cb.SaveTool(b, e)
	}
	if !open {
		s.Panel.prefs.editor = nil
	}
}

func toolRow(c *ui.Context, p theme.Palette, label, title, detail string, expanded bool) bool {
	row := ui.ButtonBase(c.Key(label)).FillWidth().Padding(12).Label(label).Cursor(ui.CursorPointer)
	if row.Hovered() {
		row.Background(p.FillTertiary)
	}
	row.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			icon := icons.Hammer
			if label == "Add a tool" {
				icon = icons.Plus
			}
			ui.Box(c).Size(30, 30).Radius(6).Shrink(0).Background(p.FillTertiary).AlignItems(ui.Center).Justify(ui.Center).Children(func() { ui.Icon(c, icon).Size(16, 16).TextColor(p.TextSecondary) })
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, title).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Ellipsis("…")
				if detail != "" {
					ui.Text(c, detail).FontSize(theme.FontSM).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				}
			})
			if label != "Add a tool" {
				arrow := icons.ChevronRight
				if expanded {
					arrow = icons.ChevronDown
				}
				ui.Icon(c, arrow).Size(14, 14).Shrink(0).TextColor(p.TextMuted)
			}
		})
	})
	return row.Clicked()
}
