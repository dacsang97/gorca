package shell

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const threadLauncherSection = "new-thread"

type threadLauncher struct {
	machine, workspace string
	prompt             ui.TextBuffer
}

type threadContact struct {
	agent, bot string
}

func (a *App) showThreadLauncher(machineID, worktreeID string) {
	a.cancelMachineSwitch()
	a.threads.openSequence++
	a.threads.launcher = &threadLauncher{machine: machineID, workspace: worktreeID}
	a.SetActiveSection(threadLauncherSection)
}

func (a *App) threadHosts() []sidebar.MachineCatalog {
	snap := a.snapshot()
	if hosts := a.machineCatalogsForSidebar(snap); len(hosts) > 0 {
		return hosts
	}
	return []sidebar.MachineCatalog{{ID: a.currentActiveMachineID(), Name: firstNonEmptyString(snap.Runtime.BindHost, "This computer"), Spaces: snap.Worktrees}}
}

func threadProjects(host sidebar.MachineCatalog, homes map[string]bool) []uikit.Option[string] {
	var spaces []state.Worktree
	for _, w := range host.Spaces {
		if w.ID == "" || w.Archived || w.CreatedByAutomation || w.BotID != "" || homes[sidebar.BotHomeKey(host.ID, w.ID)] || sidebar.IsThreadHome(w) {
			continue
		}
		spaces = append(spaces, w)
	}
	slices.SortStableFunc(spaces, func(x, y state.Worktree) int { return cmp.Compare(y.LastActivityAt, x.LastActivityAt) })
	options := make([]uikit.Option[string], 1, len(spaces)+1)
	options[0].Label = "Chat · No project"
	for _, w := range spaces {
		label := firstNonEmptyString(w.Name, w.RepoName, w.Path, w.ID)
		if w.RepoName != "" && w.RepoName != label {
			label = w.RepoName + " / " + label
		}
		options = append(options, uikit.Option[string]{Value: w.ID, Label: label})
	}
	return options
}

func (a *App) renderThreadLauncher(l *threadLauncher, p theme.Palette) {
	machine, workspace := ui.NewSignal(l.machine), ui.NewSignal(l.workspace)
	contact := ui.NewSignal(threadContact{})
	agents := ui.NewSignalFunc([]orcarpc.RegisteredAgent(nil), nil)
	note := ui.NewSignal("")
	busy := func() bool { a.rev.Track(); return a.threads.starting.Load() }
	ui.DynamicOn(machine.Get, func(id string) {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		ui.OnCleanup(cancel)
		go func() {
			var list []orcarpc.RegisteredAgent
			var preferred string
			err := a.withMachineClient(ctx, id, func(ctx context.Context, cl *orcarpc.Client) error {
				var err error
				list, preferred, err = threadAgents(ctx, cl)
				return err
			})
			a.postUI(func() {
				if ctx.Err() == context.Canceled || machine.Peek() != id {
					return
				}
				if err != nil {
					note.Set(chatReason(err))
					return
				}
				agents.Set(list)
				if contact.Peek().bot == "" {
					contact.Set(threadContact{agent: preferred})
				}
			})
		}()
	})
	hosts := rx.DeriveDeep(func() []uikit.Option[string] {
		var options []uikit.Option[string]
		for _, h := range a.threadHosts() {
			options = append(options, uikit.Option[string]{Value: h.ID, Label: firstNonEmptyString(h.Name, h.ID)})
		}
		return options
	})
	projects := rx.DeriveDeep(func() []uikit.Option[string] {
		id := machine.Get()
		for _, h := range a.threadHosts() {
			if h.ID == id {
				return threadProjects(h, a.botHomeIDs())
			}
		}
		return nil
	})
	contacts := func() []uikit.Option[threadContact] {
		var items []uikit.Option[threadContact]
		for _, ag := range agents.Get() {
			key := ag.Key()
			items = append(items, uikit.Option[threadContact]{Value: threadContact{agent: key}, Label: firstNonEmptyString(ag.Name, key), Leading: func() { icons.RenderAgent(key, 16, p.TextPrimary) }})
		}
		a.Bots.Rev.Track()
		id := machine.Get()
		for _, b := range a.Bots.Bots {
			if b.MachineID == id && b.Status != "home_missing" {
				items = append(items, uikit.Option[threadContact]{Value: threadContact{bot: b.ID}, Label: b.Name, Leading: func() { bots.RenderFace(a.Bots, b, 16, p) }})
			}
		}
		return items
	}
	file := ui.NewSignal(false)
	name := ui.NewSignal("")
	closePage := func() { a.SetActiveSection(apprail.SectionWorkspaces) }
	bot := func() bool { return contact.Get().bot != "" }
	unavailable := func() bool {
		id := workspace.Get()
		return busy() || !slices.ContainsFunc(projects.Get(), func(o uikit.Option[string]) bool { return o.Value == id })
	}
	blocked := func() bool { return busy() || !bot() && (contact.Get().agent == "" || unavailable()) }
	submit := func() {
		if blocked() {
			return
		}
		to, prompt := contact.Peek(), strings.TrimSpace(l.prompt.String())
		if to.bot != "" {
			a.startBotThread(machine.Peek(), to.bot, prompt)
		} else {
			a.startThreadChat(machine.Peek(), workspace.Peek(), to.agent, prompt)
		}
	}
	quick := func(kind string) { a.startThreadTool(machine.Peek(), workspace.Peek(), kind, strings.TrimSpace(name.Peek())) }
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key != ui.KeyEscape || ev.Mods != 0 {
			return false
		}
		if file.Peek() {
			file.Set(false)
		} else {
			closePage()
		}
		return true
	}).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Text("New thread").Style(s.FontSize(theme.FontMD), s.TextColor(p.TextPrimary))
			ui.Box().Style(s.Grow(1))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close new thread"}).OnClick(closePage)
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.Padding(20), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Column().Style(s.Width(680), s.MaxWidth(s.Percent(100)), s.Gap(14)).Children(func() {
				ui.Text(func() string {
					if bot() {
						for _, option := range contacts() {
							if option.Value == contact.Get() {
								return "Chat with " + option.Label
							}
						}
					}
					return "What should we work on?"
				}).Style(s.FontSize(24), s.TextColor(p.TextPrimary), s.FontWeight(s.Weight(theme.WeightMedium)))
				ui.Show(rx.Not(bot), func() {
					renderRecentThreadProjects(projects.Get, workspace, busy, p, func(id string) {
						l.workspace = id
						workspace.Set(id)
					})
				})
				ui.Column().Style(s.Width(s.Fill), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.InputBorder), s.Radius(12), s.Padding(10), s.Gap(8)).Children(func() {
					field := uikit.TextAreaBuffer(&l.prompt, p, uikit.TextAreaProps{Label: "Message", Placeholder: "Describe a task", Height: 90, Variant: uikit.FieldBorderless, Disabled: busy})
					field.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEnter && k.Mods == 0 {
							submit()
							return true
						}
						return false
					}).AutoFocus()
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						uikit.Select(contact, contacts, p, uikit.SelectProps[threadContact]{Label: "Agent or bot", Size: theme.SizeSM, Disabled: busy, Text: func() string {
							for _, o := range contacts() {
								if o.Value == contact.Get() {
									return o.Label
								}
							}
							return "Agent or bot"
						}, OnChange: func(threadContact) { file.Set(false) }})
						ui.Box().Style(s.Grow(1))
						uikit.Button("", p, uikit.ButtonProps{Icon: icons.ArrowUp, Label: "Send", Tooltip: "Send", Variant: uikit.BtnPrimary, Disabled: blocked, Loading: busy}).Style(s.Radius(20)).OnClick(submit)
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(180)).Children(func() {
						uikit.Select(machine, hosts.Get, p, uikit.SelectProps[string]{Label: "Host", Size: theme.SizeSM, Block: true, Disabled: busy, OnChange: func(id string) {
							if id != l.machine {
								l.machine, l.workspace = id, ""
								workspace.Set("")
								agents.Set(nil)
								contact.Set(threadContact{})
								note.Set("")
								file.Set(false)
							}
						}})
					})
					ui.Show(rx.Not(bot), func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
							uikit.Select(workspace, projects.Get, p, uikit.SelectProps[string]{Label: "Recent projects", Size: theme.SizeSM, Block: true, Disabled: busy, OnChange: func(id string) { l.workspace = id }})
						})
						for _, item := range []struct {
							label string
							icon  *ui.SVG
						}{{"Open terminal", icons.Terminal}, {"Open browser", icons.Globe}, {"New file", icons.FilePlus}} {
							uikit.ActionIcon(item.icon, p, uikit.ActionIconProps{Title: item.label, Disabled: unavailable}).OnClick(func() {
								if item.icon == icons.FilePlus {
									file.Set(!file.Peek())
								} else {
									quick(item.label)
								}
							})
						}
					})
				})
				ui.Show(file.Get, func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						invalid := func() bool {
							path := strings.TrimSpace(name.Get())
							return unavailable() || path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\\x00")
						}
						create := func() {
							if !invalid() {
								quick("New file")
							}
						}
						uikit.Input(name, p, uikit.InputProps{Label: "File name", Placeholder: "File name", AutoFocus: true, Grow: true, Disabled: busy}).OnSubmit(create)
						uikit.Button("Create", p, uikit.ButtonProps{Disabled: invalid}).OnClick(create)
					})
				})
				ui.Show(func() bool { return !bot() && note.Get() != "" }, func() {
					ui.Text(note.Get).Style(s.TextColor(p.TextMuted), s.FontSize(theme.FontSM))
				})
			})
		})
	})
}

// Keep the complete host-scoped picker below the composer for older projects.
func renderRecentThreadProjects(projects func() []uikit.Option[string], workspace *ui.Signal[string], busy func() bool, p theme.Palette, pick func(string)) {
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
		uikit.Button("Chat", p, uikit.ButtonProps{
			Icon: icons.MessageSquare, Tooltip: "No project", Variant: uikit.BtnGhost, Size: theme.SizeSM,
			Active: func() bool { return workspace.Get() == "" }, Disabled: busy,
		}).OnClick(func() { pick("") })
		ui.Show(func() bool { return len(projects()) > 1 }, func() {
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.BorderSubtle))
		})
		recent := func() []uikit.Option[string] {
			items := projects()
			if len(items) < 2 {
				return nil
			}
			return items[1:min(4, len(items))]
		}
		ui.For(recent, func(o uikit.Option[string]) string { return o.Value + "\x00" + o.Label }, func(o uikit.Option[string]) {
			active := func() bool { return workspace.Get() == o.Value }
			ui.Column().Style(s.MinWidth(0), s.MaxWidth(s.Percent(24))).Children(func() {
				uikit.Button(o.Label, p, uikit.ButtonProps{
					Icon: icons.Folder, Variant: uikit.BtnGhost, Size: theme.SizeSM, Tooltip: o.Label,
					Block: true, Active: active, Disabled: busy,
				}).OnClick(func() {
					if active() {
						pick("")
					} else {
						pick(o.Value)
					}
				})
			})
		})
	})
}

func (a *App) startBotThread(machine, botID, prompt string) {
	if !a.threads.starting.CompareAndSwap(false, true) {
		return
	}
	current := a.beginThreadNavigation()
	a.InvalidateViews()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		var out struct {
			SessionID string `json:"sessionId"`
		}
		err := a.withMachineClient(ctx, machine, func(ctx context.Context, cl *orcarpc.Client) error {
			if err := cl.Call(ctx, "bots.session.start", map[string]string{"botId": botID}, &out); err != nil {
				return err
			}
			if out.SessionID == "" {
				return errors.New("the host did not return a bot chat")
			}
			if prompt == "" {
				return nil
			}
			_, err := cl.AgentSessionSend(ctx, out.SessionID, a.chatFence(out.SessionID), orcarpc.NewChatMessageID(), prompt, nil)
			return err
		})
		a.postUI(func() {
			a.threads.starting.Store(false)
			a.InvalidateViews()
			if err != nil {
				a.PostToast("Could not start bot thread: " + chatReason(err))
				return
			}
			if current() {
				a.selectBot(botID)
				a.Bots.ChatID = out.SessionID
				a.SetActiveSection(apprail.SectionBots)
				a.touchBots()
				go a.refreshBots(false, botID)
			}
		})
	}()
}

func (a *App) startThreadTool(machine, workspace, tool, name string) {
	if !a.threads.starting.CompareAndSwap(false, true) {
		return
	}
	current := a.beginThreadNavigation()
	a.InvalidateViews()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		err := a.withMachineClient(ctx, machine, func(ctx context.Context, cl *orcarpc.Client) error {
			if workspace == "" {
				var err error
				workspace, err = cl.ThreadHome(ctx)
				if err != nil {
					return err
				}
			}
			if tool == "New file" {
				return cl.FilesCreateFile(ctx, workspace, name, "")
			}
			return nil
		})
		a.postUI(func() {
			a.threads.starting.Store(false)
			a.InvalidateViews()
			if err != nil {
				a.PostToast(tool + ": " + err.Error())
				return
			}
			if !current() {
				return
			}
			open := func() {
				a.SetActiveSection(apprail.SectionWorkspaces)
				pane := a.Layout.FocusedPaneID
				switch tool {
				case "Open terminal":
					a.createTerminalTabAsync(pane, workspace)
				case "Open browser":
					a.createBrowserTabAsync(pane, workspace, "about:blank")
				case "New file":
					a.openFileAsync(workspace, name, 0, 0)
				}
			}
			if a.isActiveMachine(machine) {
				a.activateWorktree(workspace)
				open()
			} else if a.OnActivateMachine != nil {
				a.OnActivateMachine(MachineActivation{MachineID: machine, SpaceID: workspace, After: open})
			}
		})
	}()
}
