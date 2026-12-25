package settings

import (
	"maps"
	"runtime"
	"strconv"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AgentsStatus is what Settings knows of the agent CLIs on this computer.
type AgentsStatus struct {
	Installed []orcarpc.InstalledAgent
	// Chat holds the agents this computer can run a chat with.
	Chat        map[string]bool
	Surfaces    orcarpc.AgentSurfaces
	Permissions orcarpc.AgentPermissions
}

// installOS is the system the install commands are shown for.
var installOS = runtime.GOOS

// agentDocs are the vendors' pages, by agent ID.
var agentDocs = func() map[string]string {
	docs := make(map[string]string, len(orcarpc.AgentGuides))
	for _, guide := range orcarpc.AgentGuides {
		docs[guide.ID] = guide.DocsURL
	}
	return docs
}()

// splitAgents returns the agents installed, those with a guide first and in
// the guides' order, and the guides of the others.
func splitAgents(all []orcarpc.InstalledAgent) (found []orcarpc.InstalledAgent, missing []orcarpc.AgentGuide) {
	installed := make(map[string]orcarpc.InstalledAgent, len(all))
	for _, agent := range all {
		installed[agent.ID] = agent
	}
	for _, guide := range orcarpc.AgentGuides {
		if agent, ok := installed[guide.ID]; ok {
			found = append(found, agent)
		} else {
			missing = append(missing, guide)
		}
	}
	for _, agent := range all {
		if _, ok := agentDocs[agent.ID]; !ok {
			found = append(found, agent)
		}
	}
	return found, missing
}

// agentsPage shows how agents open and which agent CLIs this computer has,
// with the way to install the others.
func (v *view) agentsPage() {
	known := follow(v, func() bool { return v.s.Agents != nil })
	ui.Show(known, v.knownAgents, v.unknownAgents)
}

func (v *view) refreshAgents() {
	if v.cb.OnRefreshAgents != nil && !v.s.AgentsBusy {
		v.cb.OnRefreshAgents()
	}
}

func (v *view) unknownAgents() {
	s, p := v.s, v.p
	uikit.SectionGroup("Agents", "", p, func() {
		ui.Show(v.connected, func() {
			ui.Show(follow(v, func() bool { return s.AgentsFailed }), func() {
				uikit.SettingRow("Couldn’t detect installed agents", "Check the local runtime and try again.", nil, p, func() {
					uikit.Button("Retry", p, uikit.ButtonProps{Size: theme.SizeSM, Icon: icons.Refresh, Loading: follow(v, func() bool { return s.AgentsBusy })}).
						OnClick(v.refreshAgents)
				})
			}, func() {
				uikit.SettingRow("Detecting installed agents…", "", nil, p, func() { uikit.Spinner(14, p.TextMuted) })
			})
		}, func() {
			uikit.SettingRow("Agents unavailable", "Connect to the local runtime to detect installed agents.", nil, p, nil)
		})
	})
}

func (v *view) knownAgents() {
	s, p, cb := v.s, v.p, v.cb
	surfaces := rx.DeriveDeep(func() orcarpc.AgentSurfaces {
		if s.Agents == nil {
			return orcarpc.AgentSurfaces{}
		}
		out := s.Agents.Surfaces
		out.PerAgent = maps.Clone(out.PerAgent)
		return out
	}, &s.Rev)
	permissions := rx.DeriveDeep(func() orcarpc.AgentPermissions {
		if s.Agents == nil {
			return orcarpc.AgentPermissions{Default: orcarpc.PermAsk}
		}
		out := s.Agents.Permissions.Clone()
		if !orcarpc.IsAgentPermissionChoice(out.Default) {
			out.Default = orcarpc.PermAsk
		}
		return out
	}, &s.Rev)
	type agentLists struct {
		found   []orcarpc.InstalledAgent
		missing []orcarpc.AgentGuide
	}
	lists := rx.DeriveDeep(func() (out agentLists) {
		if s.Agents != nil {
			out.found, out.missing = splitAgents(s.Agents.Installed)
		}
		return out
	}, &s.Rev)
	found := rx.DeriveDeep(func() []orcarpc.InstalledAgent { return lists.Get().found })
	missing := rx.DeriveDeep(func() []orcarpc.AgentGuide { return lists.Get().missing })

	uikit.SectionGroup("Open agents as", "The default for agents on this computer. An installed agent that can do both can be set apart below.", p, func() {
		ui.Row().Style(style.Width(style.Fill), style.Padding(12), style.Gap(10), style.Align(style.Stretch)).Children(func() {
			tile := func(value, title, detail string, icon *ui.SVG) {
				surfaceTile(title, detail, icon, func() bool { return surfaces.Get().Default == value }, p).OnClick(v.do(func() {
					next := surfaces.Peek()
					if next.Default != value && cb.OnSetAgentSurfaces != nil {
						next.Default = value
						cb.OnSetAgentSurfaces(next)
					}
				}))
			}
			tile("chat", "Chat", "Rich messages, visuals and images.", icons.MessageSquare)
			tile("terminal", "Terminal", "Each agent’s own CLI.", icons.Terminal)
		})
		theme.HDivider(p.Border)
		uikit.SettingRow("Default permissions", "Used by new chats and bots unless overridden per agent or bot.", icons.Shield, p, func() {
			defChoices := []uikit.Option[string]{
				{Value: orcarpc.PermAsk, Label: "Ask for approval"},
				{Value: orcarpc.PermAcceptEdits, Label: "Accept edits"},
				{Value: orcarpc.PermAuto, Label: "Approve for me"},
				{Value: orcarpc.PermFullAccess, Label: "Full access"},
				{Value: orcarpc.PermOwn, Label: "Own settings"},
			}
			sel, changed := choice(v, func() string { return permissions.Get().Default }, func(val string) {
				next := permissions.Peek().Clone()
				if next.Default != val && cb.OnSetAgentPermissions != nil {
					next.Default = val
					cb.OnSetAgentPermissions(next)
				}
			})
			uikit.Select(sel, rx.Const(defChoices), p, uikit.SelectProps[string]{
				Label: "Default permissions", Size: theme.SizeSM, OnChange: changed,
			}).Key("agent-default-permissions")
		})
	})

	uikit.SectionGroupWith("Installed", "", p, func() {
		uikit.StatusBadge(func() string { return strconv.Itoa(len(found.Get())) + " detected" }, uikit.ToneAccent, p)
		ui.Box().Style(style.Grow(1))
		uikit.Button("Refresh", p, uikit.ButtonProps{
			Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Refresh, Loading: follow(v, func() bool { return s.AgentsBusy }),
			Label: "Refresh installed agents", Tooltip: "Re-read your shell PATH and re-detect installed agents",
		}).OnClick(v.refreshAgents)
	}, func() {
		ui.Show(func() bool { return len(found.Get()) == 0 }, func() {
			uikit.SettingRow("No agents detected", "If one is installed, choose Refresh to read your shell PATH again.", nil, p, nil)
		})
		eachRow(found, func(a orcarpc.InstalledAgent) string { return a.ID }, p.Border, false, func(agent func() orcarpc.InstalledAgent) {
			v.installedAgentRow(ui.Untrack(agent).ID, agent, surfaces, permissions)
		})
	})

	ui.Show(func() bool { return len(missing.Get()) > 0 }, func() {
		uikit.SectionGroupWith("Available to install", "Run an install command in a terminal, then choose Refresh.", p, func() {
			uikit.StatusBadge(func() string { return strconv.Itoa(len(missing.Get())) + " agents" }, uikit.ToneNeutral, p)
		}, func() {
			eachRow(missing, func(g orcarpc.AgentGuide) string { return g.ID }, p.Border, false, func(guide func() orcarpc.AgentGuide) {
				v.missingAgentRow(ui.Untrack(guide))
			})
		})
	})
}

func (v *view) installedAgentRow(id string, agent func() orcarpc.InstalledAgent, surfaces *ui.Memo[orcarpc.AgentSurfaces], permissions *ui.Memo[orcarpc.AgentPermissions]) {
	s, p, cb := v.s, v.p, v.cb
	path := func() string { return agent().Path }
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(10, 16), style.Gap(12), style.Align(style.Center)).Children(func() {
		icons.RenderAgent(id, 18, p.TextSecondary)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(func() string { return agent().Name }).Style(style.FontSize(13.5), style.TextColor(p.TextPrimary), style.SingleLine(true))
			ui.Show(func() bool { return path() != "" }, func() {
				ui.Text(path).Style(style.Font("monospace"), style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true), style.Ellipsis("…"))
			})
		})
		ui.Row().Style(style.NoShrink(true), style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Show(follow(v, func() bool { return s.Agents != nil && s.Agents.Chat[id] }), func() {
				if orcarpc.ChatAsksNoApprovals(id) {
					uikit.StatusBadge(rx.Const("Full access"), uikit.ToneNeutral, p)
				} else {
					opts := rx.DeriveDeep(func() []uikit.Option[string] {
						defResolved := orcarpc.ResolveNewChatPermission(id, orcarpc.AgentPermissions{Default: permissions.Get().Default})
						out := []uikit.Option[string]{
							{Value: "", Label: "Default (" + orcarpc.PermissionModeLabel(defResolved.Choice) + ")"},
							{Value: orcarpc.PermOwn, Label: "Own settings"},
						}
						for _, mode := range orcarpc.AgentChatPermissionModes(id) {
							out = append(out, uikit.Option[string]{Value: mode, Label: orcarpc.PermissionModeLabel(mode)})
						}
						return out
					})
					permSel, permChanged := choice(v, func() string {
						return permissions.Get().PerAgent[id]
					}, func(val string) {
						if cb.OnSetAgentPermissions == nil {
							return
						}
						next := permissions.Peek().Clone()
						if next.PerAgent == nil {
							next.PerAgent = map[string]string{}
						}
						if val == "" {
							delete(next.PerAgent, id)
						} else {
							next.PerAgent[id] = val
						}
						cb.OnSetAgentPermissions(next)
					})
					uikit.Select(permSel, opts.Get, p, uikit.SelectProps[string]{
						Label: ui.Untrack(agent).Name + " permissions", Size: theme.SizeSM, OnChange: permChanged,
					}).Key("perm-override-" + id)
				}
				// Chat is first, so its index says whether a chat is chosen.
				shown, changed := choice(v, func() int {
					if surfaces.Get().PrefersChat(id) {
						return 0
					}
					return 1
				}, func(i int) {
					if cb.OnSetAgentSurfaces == nil {
						return
					}
					next := surfaces.Peek()
					next.PerAgent = maps.Clone(next.PerAgent)
					if next.PerAgent == nil {
						next.PerAgent = make(map[string]bool, 1)
					}
					next.PerAgent[id] = i == 0
					cb.OnSetAgentSurfaces(next)
				})
				ui.DynamicOn(func() string { return agent().Name }, func(name string) {
					uikit.Segmented(shown, []string{"Chat", "CLI"}, p, uikit.SegmentedProps{Size: theme.SizeSM, LabelPrefix: "Open " + name + " as ", OnChange: changed})
				})
			})
			if url := agentDocs[id]; url != "" {
				uikit.ActionIcon(icons.ExternalLink, p, uikit.ActionIconProps{
					Size: theme.SizeSM, TitleFunc: func() string { return agent().Name + " docs" }, Tooltip: "Docs",
				}).OnClick(func() { v.openURL(url) })
			}
		})
	})
}

func (v *view) openURL(url string) {
	if v.cb.OnOpenURL != nil {
		v.cb.OnOpenURL(url)
	}
}

func (v *view) copyText(what, text string) {
	if v.cb.OnCopyText != nil && text != "" {
		v.cb.OnCopyText(what, text)
	}
}

func (v *view) missingAgentRow(guide orcarpc.AgentGuide) {
	p := v.p
	name := orcarpc.AgentCLIName(guide.ID)
	command := guide.InstallCommand(installOS)
	ui.Column().Style(style.Width(style.Fill), style.Padding(10, 16), style.Gap(8)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.MinHeight(30), style.Gap(12), style.Align(style.Center)).Children(func() {
			icons.RenderAgentWithOpacity(guide.ID, 18, p.TextSecondary, 0.7)
			ui.Text(name).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13.5), style.TextColor(p.TextSecondary), style.SingleLine(true))
			uikit.Button("Install guide", p, uikit.ButtonProps{
				Size: theme.SizeSM, TrailingIcon: icons.ExternalLink, Label: name + " install guide",
			}).OnClick(func() { v.openURL(guide.DocsURL) })
		})
		if command == "" {
			return
		}
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(30), style.Padding(6, 10), style.Radius(theme.RadiusMD),
				style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Align(style.Center)).Children(func() {
				ui.Text(command).Style(style.Font("monospace"), style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextPrimary))
			})
			uikit.ActionIcon(icons.Copy, p, uikit.ActionIconProps{
				Size: theme.SizeSM, Title: "Copy " + name + " install command", Tooltip: "Copy command",
			}).OnClick(func() { v.copyText(name+" install command", command) })
		})
	})
}

// surfaceTile draws one choice of the default surface.
func surfaceTile(title, detail string, icon *ui.SVG, selected func() bool, p theme.Palette) ui.Element {
	lit := style.Background(p.FillTertiary)
	tile := ui.ButtonBase().Label("Open agents as "+title).Description(detail).Role(ui.RoleRadio).Checked(selected).Style(
		style.Grow(1), style.Basis(0), style.MinWidth(0), style.Padding(12), style.Radius(theme.RadiusMD), style.Cursor(style.CursorPointer),
		theme.ButtonTransition, style.BorderWidth(1), style.BorderColor(p.Border), style.Hover(lit), style.Focused(lit),
		style.Checked(style.Background(p.AccentSoft), style.BorderColor(p.Accent)))
	return tile.Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
				ui.Icon(icon).Style(style.Width(15), style.Height(15), style.NoShrink(true), style.TextColor(p.TextSecondary))
				ui.Text(title).Style(style.Grow(1), style.MinWidth(0), style.FontSize(13.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true))
				ui.Box().Style(style.Width(14), style.Height(14), style.NoShrink(true), style.Radius(theme.RadiusPill), style.Align(style.Center), style.Justify(style.Center),
					style.BorderWidth(1.5), style.BorderColor(p.BorderStrong), style.When(selected, style.BorderColor(p.Accent))).Children(func() {
					ui.Box().Style(style.Width(6), style.Height(6), style.Radius(theme.RadiusPill), style.When(selected, style.Background(p.Accent)))
				})
			})
			ui.Text(detail).Style(style.FontSize(12), style.TextColor(p.TextMuted), style.Pretty(true))
		})
	})
}
