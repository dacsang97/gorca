package shell

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strconv"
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
	terminal   bool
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
	return []sidebar.MachineCatalog{{ID: a.currentActiveMachineID(), Name: firstNonEmptyString(snap.Runtime.BindHost, "This computer"), Projects: snap.Projects, Spaces: snap.Worktrees}}
}

type threadProjectChoices struct {
	all, recent []uikit.Option[string]
}

func threadProjects(host sidebar.MachineCatalog, homes map[string]bool, selected string) threadProjectChoices {
	var spaces []state.Worktree
	for _, w := range host.Spaces {
		if w.ID == "" || w.Archived || w.CreatedByAutomation || w.BotID != "" || homes[sidebar.BotHomeKey(host.ID, w.ID)] || sidebar.IsThreadHome(w) {
			continue
		}
		spaces = append(spaces, w)
	}
	slices.SortStableFunc(spaces, func(x, y state.Worktree) int { return cmp.Compare(y.LastActivityAt, x.LastActivityAt) })
	options := threadProjectChoices{all: make([]uikit.Option[string], 1, len(spaces)+1)}
	options.all[0].Label = "Chat · No project"
	byRepo := make(map[string]int)
	for _, w := range spaces {
		label := firstNonEmptyString(w.Name, w.RepoName, w.Path, w.ID)
		if w.RepoName != "" && w.RepoName != label {
			label = w.RepoName + " / " + label
		}
		options.all = append(options.all, uikit.Option[string]{Value: w.ID, Label: label})
		if w.RepoID != "" {
			if at, ok := byRepo[w.RepoID]; ok {
				if w.ID == selected {
					options.recent[at].Value = selected
				}
				continue
			}
			byRepo[w.RepoID] = len(options.recent)
			label = firstNonEmptyString(w.RepoName, label)
		}
		options.recent = append(options.recent, uikit.Option[string]{Value: w.ID, Label: label})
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
				if contact.Peek() == (threadContact{}) {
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
	choices := rx.DeriveDeep(func() threadProjectChoices {
		id := machine.Get()
		for _, h := range a.threadHosts() {
			if h.ID == id {
				return threadProjects(h, a.botHomeIDs(), workspace.Get())
			}
		}
		return threadProjectChoices{}
	})
	projects := func() []uikit.Option[string] { return choices.Get().all }
	contacts := func() []uikit.Option[threadContact] {
		var items []uikit.Option[threadContact]
		for _, ag := range agents.Get() {
			key := ag.Key()
			items = append(items, uikit.Option[threadContact]{Value: threadContact{agent: key}, Label: firstNonEmptyString(ag.Name, key), Leading: func() { icons.RenderAgent(key, 16, p.TextPrimary) }})
		}
		items = append(items, uikit.Option[threadContact]{Value: threadContact{terminal: true}, Label: "Terminal", Leading: func() {
			ui.Icon(icons.Terminal).Style(s.Width(16), s.Height(16), s.TextColor(p.TextPrimary))
		}})
		a.Bots.Rev.Track()
		id := machine.Get()
		for _, b := range a.Bots.Bots {
			if b.MachineID == id && b.Status != "home_missing" {
				items = append(items, uikit.Option[threadContact]{Value: threadContact{bot: b.ID}, Label: b.Name, Leading: func() { bots.RenderFace(a.Bots, b, 16, p) }})
			}
		}
		return items
	}
	command := ui.NewSignal("")
	terminal := func() bool { return contact.Get().terminal }
	source := ui.NewSignal("")
	linking := ui.NewSignal(false)
	newRepoID := ui.NewSignal("")
	baseBranch := ui.NewSignal("")
	pick := func(id string) {
		newRepoID.Set("")
		baseBranch.Set("")
		if id != l.workspace {
			source.Set("")
			linking.Set(false)
			l.workspace = id
			workspace.Set(id)
		}
	}
	pickRecent := func(id string) {
		if id == "" {
			pick("")
			return
		}
		target, repo := a.recentThreadTarget(machine.Peek(), id)
		pick(target)
		newRepoID.Set(repo)
	}
	file := ui.NewSignal(false)
	name := ui.NewSignal("")
	closePage := func() { a.SetActiveSection(apprail.SectionWorkspaces) }
	bot := func() bool { return contact.Get().bot != "" }
	unavailable := func() bool {
		id := workspace.Get()
		return busy() || !slices.ContainsFunc(projects(), func(o uikit.Option[string]) bool { return o.Value == id })
	}
	blocked := func() bool { return busy() || !bot() && (!terminal() && contact.Get().agent == "" || unavailable()) }
	submit := func() {
		if blocked() {
			return
		}
		to := contact.Peek()
		if to.terminal {
			a.startThreadTool(machine.Peek(), workspace.Peek(), "Open terminal", strings.TrimSpace(command.Peek()))
			return
		}
		prompt := strings.TrimSpace(l.prompt.String())
		if to.bot != "" {
			a.startBotThread(machine.Peek(), to.bot, prompt)
		} else {
			if ref := strings.TrimSpace(source.Peek()); ref != "" {
				prompt = strings.TrimSpace("Source: " + ref + "\n\n" + prompt)
			}
			a.startBranchThreadChat(machine.Peek(), workspace.Peek(), to.agent, prompt, newRepoID.Peek(), baseBranch.Peek())
		}
	}
	quick := func(kind string) { a.startThreadTool(machine.Peek(), workspace.Peek(), kind, "") }
	win := ui.Current().Size()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key != ui.KeyEscape || ev.Mods != 0 {
			return false
		}
		if linking.Peek() && !terminal() && !bot() {
			linking.Set(false)
			source.Set("")
		} else if file.Peek() {
			file.Set(false)
		} else {
			closePage()
		}
		return true
	}).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(8), s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Box().Style(s.Grow(1))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Close new thread"}).OnClick(closePage)
		})
		scroll := ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(0, 0, 24, 0), s.Align(s.Center))
		viewport := scroll.Size()
		scroll.Children(func() {
			ui.Box().Style(s.Height(func() float32 {
				h := viewport.Get().Height
				return max(0, min(h*.3-20, h-370))
			}))
			form := ui.Column().Style(s.Width(s.Percent(80)), s.MaxWidth(677), s.Gap(8), s.NoShrink(true))
			form.Children(func() {
				ui.Text(func() string {
					if bot() {
						for _, option := range contacts() {
							if option.Value == contact.Get() {
								return "Chat with " + option.Label
							}
						}
					}
					return "What should we work on?"
				}).Style(s.Width(s.Fill), s.TextAlign(s.Center), s.Balance(true), s.FontSize(24), s.When(func() bool { return win.Get().Width >= 768 }, s.FontSize(28)), s.TextColor(p.TextPrimary), s.FontWeight(s.Weight(theme.WeightSemibold)), s.MarginBottom(32))
				ui.Show(rx.Not(bot), func() {
					renderRecentThreadProjects(choices.Get, workspace, busy, p, pickRecent, pick, func() { a.openAddProject(machine.Peek(), nil) })
				})
				ui.Column().Style(s.Width(s.Fill), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.InputBorder), s.Radius(12), s.Padding(6), s.Gap(6), s.MarginBottom(8)).Children(func() {
					ui.Show(terminal, func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8), s.Align(s.Center)).Children(func() {
							ui.Text("$").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary))
							uikit.Input(command, p, uikit.InputProps{Label: "Command to run", Placeholder: "Command to run (optional)", Variant: uikit.FieldBorderless, Grow: true, AutoFocus: true, Size: theme.SizeSM, Disabled: busy}).OnSubmit(submit)
						})
					})
					ui.Show(rx.Not(terminal), func() {
						ui.Show(func() bool { return linking.Get() && !bot() }, func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
								uikit.Input(source, p, uikit.InputProps{Label: "Source", Placeholder: "Issue, PR or branch", Variant: uikit.FieldBorderless, Grow: true, AutoFocus: true, Disabled: busy})
								uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Remove source", Disabled: busy}).OnClick(func() { linking.Set(false); source.Set("") })
							})
						})
						field := uikit.TextAreaBuffer(&l.prompt, p, uikit.TextAreaProps{Label: "Message", Placeholder: "Describe a task", Height: 72, Variant: uikit.FieldBorderless, Disabled: busy})
						field.OnTextKey(func(k ui.TextKey) bool {
							if k.Key == ui.KeyEnter && k.Mods == 0 {
								submit()
								return true
							}
							return false
						}).AutoFocus().Style(s.Padding(6, 8))
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
						ui.Show(func() bool { return workspace.Get() != "" && !bot() && !terminal() && !linking.Get() }, func() {
							uikit.ActionIcon(icons.Plus, p, uikit.ActionIconProps{Title: "From an issue, PR or branch", Disabled: busy}).OnClick(func() { linking.Set(true) })
						})
						ui.Box().Style(s.Grow(1))
						uikit.Select(contact, contacts, p, uikit.SelectProps[threadContact]{Label: "Agent or bot", Size: theme.SizeSM, Disabled: busy, Text: func() string {
							for _, o := range contacts() {
								if o.Value == contact.Get() {
									return o.Label
								}
							}
							return "Agent or bot"
						}, OnChange: func(threadContact) { file.Set(false) }}).Style(s.MaxWidth(s.Percent(65)), s.BorderWidth(0), s.Background(s.Transparent))
						uikit.Button("", p, uikit.ButtonProps{Icon: icons.ArrowUp, Label: "Send", Tooltip: "Send", Variant: uikit.BtnPrimary, Disabled: blocked, Loading: busy}).Style(s.Radius(20)).OnClick(submit)
					})
				})
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(6)).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(180)).Children(func() {
						uikit.Select(machine, hosts.Get, p, uikit.SelectProps[string]{Label: "Host", Size: theme.SizeSM, Block: true, Disabled: busy, OnChange: func(id string) {
							if id != l.machine {
								l.machine = id
								pick("")
								agents.Set(nil)
								contact.Set(threadContact{})
								note.Set("")
								file.Set(false)
							}
						}}).Style(s.BorderWidth(0), s.Background(s.Transparent))
					})
					ui.Show(rx.Not(bot), func() {
						ui.Box().Style(s.Grow(1))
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
				ui.DynamicOn(func() string {
					if newRepoID.Get() == "" || bot() || terminal() {
						return ""
					}
					return workspace.Get()
				}, func(id string) {
					if id != "" {
						a.threadBaseBranch(machine.Peek(), id, baseBranch, busy, p)
					}
				})
				ui.Show(file.Get, func() {
					ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
						invalid := func() bool {
							path := strings.TrimSpace(name.Get())
							return unavailable() || path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\\x00")
						}
						create := func() {
							if !invalid() {
								a.startThreadTool(machine.Peek(), workspace.Peek(), "New file", strings.TrimSpace(name.Peek()))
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

func renderRecentThreadProjects(choices func() threadProjectChoices, workspace *ui.Signal[string], busy func() bool, p theme.Palette, pick, explicit func(string), add func()) {
	projects := func() []uikit.Option[string] { return choices().all }
	row := ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.MarginBottom(8))
	width := row.Size()
	stacked := func() bool { return width.Get().Width < 388 && len(projects()) > 1 }
	row.Style(s.When(stacked, s.Direction(s.Vertical))).Children(func() {
		uikit.Button("Chat", p, uikit.ButtonProps{
			Icon: icons.MessageSquare, Tooltip: "No project", Variant: uikit.BtnGhost, Size: theme.SizeSM,
			Active: func() bool { return workspace.Get() == "" }, Disabled: busy,
		}).OnClick(func() { pick("") })
		ui.Show(func() bool { return len(projects()) > 1 && !stacked() }, func() {
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.BorderSubtle))
		})
		capacity := func() int { return max(1, (int(width.Get().Width)-268)/120) }
		renderThreadProjectSlots(choices, workspace, capacity, busy, p, pick, explicit, add)
	})
}

func renderThreadProjectSlots(choices func() threadProjectChoices, workspace *ui.Signal[string], capacity func() int, busy func() bool, p theme.Palette, pick, explicit func(string), add func()) {
	projects := func() []uikit.Option[string] { return choices().all }
	ui.Row().Style(s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(6), s.Align(s.Center)).Children(func() {
		recent := func() []uikit.Option[string] {
			items := choices().recent
			slots := items[:min(capacity(), len(items))]
			for _, other := range items[len(slots):] {
				if other.Value == workspace.Get() {
					slots = slices.Clone(slots)
					slots[len(slots)-1] = other
					break
				}
			}
			return slots
		}
		ui.For(recent, func(o uikit.Option[string]) string { return o.Value + "\x00" + o.Label }, func(o uikit.Option[string]) {
			active := func() bool { return workspace.Get() == o.Value }
			ui.Column().Style(s.MinWidth(0), s.MaxWidth(140), s.Shrink(1)).Children(func() {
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
		ui.Show(func() bool { return len(projects()) > 1 }, func() {
			uikit.Select(workspace, projects, p, uikit.SelectProps[string]{Label: "Recent projects", Size: theme.SizeSM, Disabled: busy, OnChange: explicit, Text: func() string {
				if hidden := len(choices().recent) - capacity(); hidden > 0 {
					return "+" + strconv.Itoa(hidden) + " more"
				}
				return "More"
			}}).Style(s.BorderWidth(0), s.Background(s.Transparent))
		})
		ui.Show(func() bool { return len(projects()) <= 1 }, func() {
			uikit.Button("Add project", p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: busy}).OnClick(add)
		})
	})
}

func (a *App) threadBaseBranch(machine, workspace string, branch *ui.Signal[string], busy func() bool, p theme.Palette) {
	options := ui.NewSignalFunc([]uikit.Option[string](nil), nil)
	note := ui.NewSignal("Loading branches…")
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	ui.OnCleanup(cancel)
	go func() {
		var branches []string
		err := a.withMachineClient(ctx, machine, func(ctx context.Context, cl *orcarpc.Client) error {
			var err error
			branches, err = cl.GitLocalBranches(ctx, workspace)
			return err
		})
		a.postUI(func() {
			defer cancel()
			if ctx.Err() == context.Canceled {
				return
			}
			if err != nil || len(branches) == 0 {
				note.Set("No local branches available")
				return
			}
			items := make([]uikit.Option[string], 1, len(branches)+1)
			items[0].Label = "Default branch"
			for _, name := range branches {
				items = append(items, uikit.Option[string]{Value: name, Label: name})
			}
			if !slices.Contains(branches, branch.Peek()) {
				branch.Set("")
			}
			options.Set(items)
			note.Set("")
		})
	}()
	ui.Row().Style(s.Width(s.Fill), s.PaddingX(8), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text("New workspace").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted))
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MaxWidth(220)).Children(func() {
			uikit.Select(branch, options.Get, p, uikit.SelectProps[string]{
				Label: "Base branch", Size: theme.SizeSM, Block: true, Disabled: busy,
				Text: func() string { return firstNonEmptyString(branch.Get(), note.Get(), "Default branch") },
			}).Style(s.BorderWidth(0), s.Background(s.Transparent))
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
			if tool == "Open terminal" && name != "" {
				return cl.Call(ctx, "session.tabs.createTerminal", map[string]any{
					"worktree": orcarpc.WorktreeSelector(workspace), "command": name, "activate": true, "select": true,
				}, nil)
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
					if name == "" {
						a.createTerminalTabAsync(pane, workspace)
					} else {
						go a.syncWorktreeSessionTabs(context.Background(), a.Client(), workspace)
					}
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
