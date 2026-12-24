package bots

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (v *view) agentName() string { return agentNames[indexOf(agents, v.bot().Agent)] }

// toolSummary names what the bot can use, in one line.
func (v *view) toolSummary() string {
	data := v.detail()
	var names []string
	for _, t := range data.Tools {
		names = append(names, t.Name)
	}
	summary := strings.Join(names, ", ")
	if n := len(data.Inherited); n > 0 {
		if summary == "" {
			summary = fmt.Sprintf("%d from %s", n, v.agentName())
		} else {
			summary += fmt.Sprintf(" · %d more from %s", n, v.agentName())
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
	return summary
}

func (v *view) tools() {
	p, d, cb := v.p, v.prefs(), v.cb
	summary := ui.NewMemo(v.toolSummary)
	ui.Column().Style(fill, style.Gap(4)).Children(func() {
		ui.Text("Tools").Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary))
		ui.Show(func() bool { return summary.Get() != "" }, func() { v.note(summary) })
	})
	tools := rx.DeriveDeep(func() []Tool { return slices.Clone(v.detail().Tools) })
	// What was open for a tool that is gone goes with it.
	ui.Watch(v.read(func() bool {
		return d.tool != "" && !slices.ContainsFunc(tools.Get(), func(t Tool) bool { return t.Name == d.tool })
	}), func(gone, _ bool) {
		if gone {
			v.change(func() { d.tool, d.removeTool, d.signInTool, d.address = "", "", "", "" })
		}
	})
	v.inset("", func() {
		ui.Show(func() bool { return v.detail().HostServers != nil }, func() {
			ui.Column().Style(fill, style.Padding(6, 0)).Children(func() {
				v.prefRow(pref{icon: icons.Server, title: "Your MCP servers", control: v.hostServers})
			})
			theme.HDivider(p.BorderSubtle)
		})
		ui.ForStore(tools, func(t Tool) string { return t.Name }, func(row *ui.Store[Tool]) {
			name := row.Peek().Name
			open := v.read(func() bool { return d.tool == name })
			v.toolRow("Review "+name, rx.Const(name), func() string { return toolState(row.Get()) }, open, func() {
				d.tool = choose(d.tool == name, "", name)
				d.removeTool, d.signInTool, d.address = "", "", ""
			})
			ui.Show(open, func() { v.toolDetails(name, row.Get) })
			theme.HDivider(p.BorderSubtle)
		})
		ui.Show(func() bool { return len(v.detail().Inherited) > 0 }, v.inheritedTools)
		problem := func() string { return v.detail().ToolsError }
		ui.Show(func() bool { return problem() != "" }, func() {
			v.panelNote(problem)
			v.action("retry-tools", "Check again", v.read(func() bool { return v.s.Loading }), v.refresh)
		})
		if cb.SaveTool != nil {
			v.toolRow("Add a tool", rx.Const("Add a tool"), nil, nil, func() { d.editor = &ToolEditor{} })
		}
	})
}

func (v *view) refresh() {
	if v.cb.OnRefresh != nil {
		v.cb.OnRefresh()
	}
}

func (v *view) hostServers() {
	v.toggle(func() bool { on := v.detail().HostServers; return on != nil && *on }, func(on bool) { v.cb.OnHostMcp(v.bot(), on) }, uikit.SwitchProps{
		Label: "Your MCP servers", Size: theme.SizeSM,
		Disabled: func() bool {
			agent := v.bot().Agent
			return agent == "omp" || agent == "codex" || v.cb.OnHostMcp == nil
		},
	}).Key("host-mcp")
}

// inheritedTools are those the bot has from its agent, which are changed there.
func (v *view) inheritedTools() {
	d := v.prefs()
	inherited := rx.DeriveDeep(func() []InheritedTool { return slices.Clone(v.detail().Inherited) })
	open := v.read(func() bool { return d.inheritedOpen })
	v.toolRow("Inherited tools", func() string {
		return choose(open(), fmt.Sprintf("%d from your %s", len(inherited.Get()), v.agentName()), fmt.Sprintf("%d more from your %s", len(inherited.Get()), v.agentName()))
	}, func() string {
		if open() {
			return "Read-only here. Change them in " + v.agentName() + "."
		}
		var names []string
		for _, t := range inherited.Get() {
			names = append(names, t.Name)
		}
		return strings.Join(names, ", ")
	}, open, func() { d.inheritedOpen = !d.inheritedOpen })
	ui.Show(open, func() {
		ui.For(inherited, func(t InheritedTool) string { return t.Name }, func(t InheritedTool) {
			v.prefRow(pref{icon: icons.Server, title: t.Name, value: rx.Const(choose(t.Plugin, "Plugin", ""))})
		})
	})
	theme.HDivider(v.p.BorderSubtle)
}

func toolState(t Tool) string {
	switch {
	case t.Pending:
		return "Needs approval · " + t.Detail
	case t.Problem != "":
		return "Won’t start · " + t.Problem
	case t.SignIn && !t.SignedIn:
		return "Sign-in required · " + t.Detail
	}
	return t.Detail
}

// toolRow is a row of the tools. expanded is nil for one that adds rather than unfolds.
func (v *view) toolRow(label string, title, detail func() string, expanded func() bool, run func()) {
	p := v.p
	ui.ButtonBase().Key(label).Label(label).
		Style(fill, style.Padding(12), style.Cursor(style.CursorPointer), v.hoverFill()).
		OnClick(func() { v.change(run) }).
		Children(func() {
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(10)).Children(func() {
				ui.Box().Style(square(30), centered, style.Radius(6), style.Background(p.FillTertiary)).Children(func() {
					ui.Icon(choose(expanded == nil, icons.Plus, icons.Hammer)).Style(style.Width(16), style.Height(16), style.TextColor(p.TextSecondary))
				})
				ui.Column().Style(grow, style.Gap(3)).Children(func() {
					ui.Text(title).Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), oneLine)
					if detail != nil {
						ui.Show(func() bool { return detail() != "" }, func() { ui.Text(detail).Style(v.small(p.TextMuted), oneLine) })
					}
				})
				if expanded != nil {
					ui.Icon(chevron(expanded)).Style(square(14), style.TextColor(p.TextMuted))
				}
			})
		})
}

func (v *view) toolDetails(name string, tool func() Tool) {
	s, d, p, cb := v.s, v.prefs(), v.p, v.cb
	ui.Column().Style(fill, style.Padding(0, 10, 10, 10), style.Gap(6)).Children(func() {
		ui.Column().Style(fill, style.Padding(theme.Space3), style.Gap(theme.Space2)).Children(func() {
			ui.Text(func() string { return tool().Detail }).Style(style.Font("monospace"), v.small(p.TextPrimary)).Selectable()
			ui.Show(func() bool { return len(tool().Env) > 0 }, func() {
				ui.Text(func() string { return "Environment variables · " + strings.Join(tool().Env, ", ") }).Style(v.small(p.TextSecondary))
			})
			ui.Show(func() bool { return tool().Remote && tool().SignIn }, func() { v.toolSignIn(name, tool) })
			if cb.OnRefresh != nil {
				ui.Show(func() bool { return tool().Problem != "" }, func() {
					v.action("recheck", "Check again", v.read(func() bool { return s.Loading }), cb.OnRefresh)
				})
			}
			if cb.LoadTool != nil {
				v.action("edit-tool", "Edit tool", nil, func() {
					e := &ToolEditor{Name: name, Remote: tool().Remote, Loading: true}
					d.editor = e
					cb.LoadTool(v.bot(), e)
				})
			}
			ui.Show(func() bool { return tool().Pending }, func() {
				key := "approve-" + v.botID + "-" + name
				desktop := v.read(func() bool { return s.BotIsDesktop(v.bot()) })
				ui.Show(rx.Not(desktop), func() { v.panelNote(NoDesktopNote) })
				uikit.Button("Approve", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Disabled: v.read(func() bool { return !desktop() || s.Busy[key] || cb.OnApproveTool == nil })}).
					Key(key).OnClick(func() {
					v.change(func() {
						s.Busy[key] = true
						cb.OnApproveTool(v.bot(), tool())
					})
				})
			}, func() {
				ui.Show(func() bool { return tool().Problem == "" && !tool().SignIn && v.bot().Agent != "omp" }, func() {
					uikit.Tag("On", p, uikit.TagProps{Tone: uikit.ToneSuccess})
				})
			})
		})
		ui.Show(v.read(func() bool { return d.removeTool == name }), func() {
			v.panelNote(func() string { return "Remove " + name + " from " + v.bot().Name + "?" })
			ui.Row().Style(style.Gap(theme.Space2)).Children(func() {
				v.action("keep-tool", "Cancel", nil, func() { d.removeTool = "" })
				uikit.Button("Remove tool", p, uikit.ButtonProps{Variant: uikit.BtnDanger}).Key("confirm-tool").OnClick(func() {
					if cb.OnRemoveTool != nil {
						v.change(func() {
							cb.OnRemoveTool(v.bot(), tool())
							d.removeTool, d.tool = "", ""
						})
					}
				})
			})
		}, func() {
			v.action("remove-tool", "Remove tool…", nil, func() { d.removeTool = name })
		})
	})
}

// toolSignIn signs in to a remote tool, by the address the browser landed on if need be.
func (v *view) toolSignIn(name string, tool func() Tool) {
	d, cb := v.prefs(), v.cb
	signedIn := func() bool { return tool().SignedIn }
	ui.Text(func() string { return choose(signedIn(), "Signed in", "Sign-in required") }).Style(v.small(v.p.TextSecondary))
	waiting := v.read(func() bool { return d.signInTool == name })
	ui.Watch(func() bool { return waiting() && (signedIn() || cb.OnToolSignIn == nil) }, func(done, _ bool) {
		if done {
			v.change(func() { d.signInTool, d.address = "", "" })
		}
	})
	ui.Show(func() bool { return !signedIn() && cb.OnToolSignIn != nil }, func() {
		busy := v.busy("sign-in-" + v.botID + "-" + name)
		v.action("tool-sign-in", "Sign in", busy, func() {
			d.signInTool, d.address = name, ""
			cb.OnToolSignIn(v.bot(), tool(), "")
		})
		ui.Show(waiting, func() {
			v.panelNote("If sign-in doesn’t finish, paste the address your browser landed on.")
			address := v.read(func() string { return strings.TrimSpace(d.address) })
			v.input(func() string { return d.address }, func(text string) { d.address = text }, uikit.InputProps{Label: "Sign-in address", Placeholder: "Sign-in address"}).Key("tool-callback")
			v.action("finish-sign-in", "Finish sign-in", func() bool { return busy() || address() == "" }, func() {
				cb.OnToolSignIn(v.bot(), tool(), address())
				d.address = ""
			})
		})
	})
}
