package shell

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"runtime"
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
	machine, workspace   string
	prompt               ui.TextBuffer
	parked               bool
	repo, branch, source string
	linked               threadSourceRow
	agent                string
}

type threadContact struct {
	agent, bot string
	terminal   bool
}

func (a *App) showThreadLauncher(machineID, worktreeID string) {
	a.cancelMachineSwitch()
	a.threads.openSequence++
	if previous := a.threads.launcher; previous != nil && previous.parked && previous.machine == machineID && (worktreeID == "" || previous.workspace == worktreeID) {
		previous.parked = false
	} else {
		a.threads.launcher = &threadLauncher{machine: machineID, workspace: worktreeID}
	}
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
	repo        string
	git         bool
	places      []threadPlace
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
	for _, w := range spaces {
		if w.ID == selected && w.RepoID != "" {
			options.repo = w.RepoID
			options.git = slices.ContainsFunc(host.Projects, func(project state.Project) bool { return project.ID == w.RepoID && project.Kind == "git" })
			break
		}
	}
	byRepo := make(map[string]int)
	for _, w := range spaces {
		label := firstNonEmptyString(w.Name, w.RepoName, w.Path, w.ID)
		if w.RepoName != "" && w.RepoName != label {
			label = w.RepoName + " / " + label
		}
		options.all = append(options.all, uikit.Option[string]{Value: w.ID, Label: label})
		if w.RepoID != "" {
			if w.RepoID == options.repo {
				options.places = append(options.places, placeForThread(w, options.git))
			}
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
					if slices.ContainsFunc(list, func(ag orcarpc.RegisteredAgent) bool { return ag.Key() == l.agent }) {
						preferred = l.agent
					}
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
	source := ui.NewSignal(l.source)
	linking := ui.NewSignal(l.source != "")
	newRepoID := ui.NewSignal(l.repo)
	baseBranch := ui.NewSignal(l.branch)
	picker := &threadSourcePicker{
		app: a, machine: machine, workspace: workspace, prompt: &l.prompt,
		source: source, linking: linking, repo: newRepoID, branch: baseBranch, linked: ui.NewSignal(l.linked),
		add: ui.NewSignal(false), typed: ui.NewSignal(false), dismissed: -1,
	}
	pick := func(id string) {
		newRepoID.Set("")
		baseBranch.Set("")
		if id != l.workspace {
			picker.reset()
			picker.unlink()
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
	saveDraft := func() {
		l.repo, l.branch, l.source, l.linked, l.agent = newRepoID.Peek(), baseBranch.Peek(), source.Peek(), picker.linked.Peek(), contact.Peek().agent
	}
	submit := func() {
		if blocked() {
			return
		}
		to := contact.Peek()
		if to.terminal {
			saveDraft()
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
	quick := func(kind, name string) {
		if busy() {
			return
		}
		saveDraft()
		// Quick tabs use the project's host, never its checkout or pending branch.
		a.startThreadTool(machine.Peek(), "", kind, name)
	}
	ui.Shortcut(ui.Cmd, ui.KeyW, closePage)
	win := ui.Current().Size()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).OnKey(func(ev ui.KeyEvent) bool {
		if ev.Key != ui.KeyEscape || ev.Mods != 0 {
			return false
		}
		if picker.typed.Peek() {
			// The # list leaves focus in the editor, so Escape reaches the page first.
			picker.typed.Set(false)
		} else if linking.Peek() && !terminal() && !bot() {
			picker.unlink()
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
			form := ui.Column().Style(s.Width(func() float32 {
				return max(0, min(704, viewport.Get().Width-64))
			}), s.Gap(8), s.NoShrink(true))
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
				var focusComposer func()
				ui.Show(rx.Not(bot), func() {
					focusAfter := func(selectID func(string)) func(string) {
						return func(id string) {
							selectID(id)
							focusComposer()
						}
					}
					actions := threadProjectActions{
						pick: focusAfter(pickRecent), explicit: focusAfter(pick),
						add: func() { a.openAddProject(machine.Peek(), nil) },
						manage: func() {
							saveDraft()
							a.Sidebar.ThreadsView, a.Sidebar.ProjectsFolded = false, false
							a.Sidebar.SetActivity(false)
							a.Sidebar.Rev.Touch()
							closePage()
							a.setSidebarCollapsed(false)
						},
					}
					renderRecentThreadProjects(choices.Get, workspace, busy, p, actions)
				})
				picker.anchor = ui.Column().Style(s.Width(s.Fill), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.InputBorder), s.Radius(12), s.Padding(6), s.MarginBottom(8))
				picker.anchor.Children(func() {
					ui.Show(terminal, func() {
						ui.Row().Style(s.Width(s.Fill), s.Padding(4, 8, 8, 8), s.Align(s.Center)).Children(func() {
							ui.Text("$").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary))
							cmd := uikit.Input(command, p, uikit.InputProps{Label: "Command to run", Placeholder: "Command to run (optional)", Variant: uikit.FieldBorderless, Grow: true, AutoFocus: true, Size: theme.SizeSM, Disabled: busy})
							cmd.OnKey(func(k ui.KeyEvent) bool {
								if k.Key != ui.KeyEnter || k.Mods&ui.Shift != 0 || cmd.Composing() {
									return false
								}
								if !k.Repeat {
									submit()
								}
								return true
							})
							focusComposer = func() { cmd.Focus() }
						})
					})
					ui.Show(rx.Not(terminal), func() {
						ui.Show(func() bool { return linking.Get() && !bot() }, func() {
							ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.MarginBottom(6)).Children(func() {
								ui.DynamicOn(picker.linked.Get, func(item threadSourceRow) {
									if item.token == "" {
										uikit.Input(source, p, uikit.InputProps{Label: "Source", Placeholder: "Issue, PR or branch", Variant: uikit.FieldBorderless, Grow: true, AutoFocus: true, Disabled: busy})
										return
									}
									ui.Icon(icons.GitHub).Style(s.Width(14), s.Height(14), s.TextColor(p.TextMuted), s.MarginLeft(8))
									ui.Text(item.token+" "+item.label).Style(s.Grow(1), s.MinWidth(0), s.PaddingX(8), s.SingleLine(true), s.Ellipsis("…"), s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary)).Tooltip(item.url)
								})
								uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Remove source", Disabled: busy}).OnClick(picker.unlink)
							})
						})
						field := ui.TextAreaBufferBase(&l.prompt).Placeholder("Describe a task").Lines(1, 10)
						field.Label("Message").AutoFocus().FocusRing(false).Disabled(busy).Style(
							s.Width(s.Fill), s.MinHeight(64), s.Padding(4, 8), s.FontSize(theme.FontMD), s.LineHeight(20/theme.FontMD),
							s.TextColor(p.TextPrimary), s.PlaceholderColor(p.TextMuted),
						)
						picker.field = field
						focusComposer = func() { field.Focus() }
						picker.renderTyped(p, bot, busy)
						field.OnChange(picker.edited).OnTextKey(func(k ui.TextKey) bool {
							if picker.typed.Peek() && picker.key != nil && picker.key(k) {
								return true
							}
							if uikit.InsertAltNewline(field, k) {
								return true
							}
							if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd) {
								submit()
								return true
							}
							return false
						}).OnKey(func(k ui.KeyEvent) bool {
							// Holding Enter to choose a source must not also send it.
							return k.Repeat && k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd)
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8), s.When(rx.Not(terminal), s.PaddingTop(2))).Children(func() {
						ui.Show(func() bool { return workspace.Get() != "" && !bot() && !terminal() && !linking.Get() }, func() {
							picker.renderAdd(p, busy)
						})
						ui.Box().Style(s.Grow(1))
						uikit.Select(contact, contacts, p, uikit.SelectProps[threadContact]{Label: "Agent or bot", Size: theme.SizeSM, Block: true, Disabled: busy, Text: func() string {
							for _, o := range contacts() {
								if o.Value == contact.Get() {
									return o.Label
								}
							}
							return "Agent or bot"
						}, OnChange: func(threadContact) {
							picker.reset()
							file.Set(false)
							focusComposer()
						}}).Style(s.Width(s.Auto), s.MaxWidth(s.Percent(65)), s.Shrink(1), s.BorderWidth(0), s.Background(s.Transparent))
						uikit.Button("", p, uikit.ButtonProps{Size: theme.SizeForm, Icon: icons.ArrowUp, Label: "Send", Tooltip: "Send", Variant: uikit.BtnPrimary, Disabled: blocked, Loading: busy}).
							Style(s.Radius(theme.RadiusPill), s.NoShrink(true), s.When(rx.Not(terminal), s.MarginLeft(4))).OnClick(submit)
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
						ui.Show(func() bool { c := choices.Get(); return !terminal() && (c.git || len(c.places) > 1) }, func() {
							picker.placement(choices.Get, pick, busy, p)
						})
						ui.Box().Style(s.Grow(1))
						for _, item := range []struct {
							label string
							icon  *ui.SVG
						}{{"Open terminal", icons.Terminal}, {"Open browser", icons.Globe}, {"New file", icons.FilePlus}} {
							uikit.ActionIcon(item.icon, p, uikit.ActionIconProps{Title: item.label, Disabled: unavailable}).OnClick(func() {
								if item.icon == icons.FilePlus {
									file.Set(!file.Peek())
								} else {
									quick(item.label, "")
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
								quick("New file", strings.TrimSpace(name.Peek()))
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

func renderRecentThreadProjects(choices func() threadProjectChoices, workspace *ui.Signal[string], busy func() bool, p theme.Palette, actions threadProjectActions) {
	pick := actions.pick
	projects := func() []uikit.Option[string] { return choices().all }
	row := ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6), s.MarginBottom(8))
	width := row.Size()
	reserved, slot := 328, 140
	if runtime.GOOS == "darwin" {
		reserved, slot = 268, 120
	}
	stacked := func() bool { return int(width.Get().Width) < reserved+slot && len(projects()) > 1 }
	row.Style(s.When(stacked, s.Direction(s.Vertical))).Children(func() {
		mod := ui.Ctrl
		if runtime.GOOS == "darwin" {
			mod = ui.Cmd
		}
		ui.Shortcut(mod|ui.Shift, ui.KeyN, func() {
			if !busy() {
				pick("")
			}
		})
		chat := uikit.Button("Chat", p, uikit.ButtonProps{
			Icon: icons.MessageSquare, Tooltip: "No project", Variant: uikit.BtnGhost, Size: theme.SizeSM, Hotkey: "mod+shift+n",
			Active: func() bool { return workspace.Get() == "" }, Disabled: busy,
		}).OnClick(func() { pick("") })
		ui.Show(func() bool { return len(projects()) > 1 && !stacked() }, func() {
			ui.Box().Style(s.Width(1), s.Height(16), s.Background(p.BorderSubtle))
		})
		capacity := func() int { return max(1, (int(width.Get().Width)-reserved)/slot) }
		renderThreadProjectSlots(choices, workspace, capacity, busy, p, actions, mod, chat, stacked)
	})
}

func renderThreadProjectSlots(choices func() threadProjectChoices, workspace *ui.Signal[string], capacity func() int, busy func() bool, p theme.Palette, actions threadProjectActions, mod ui.Modifiers, chat ui.Element, stacked func() bool) {
	pick := actions.pick
	projects := func() []uikit.Option[string] { return choices().all }
	ui.Row().Style(s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Gap(6), s.Align(s.Center)).Children(func() {
		keys := [...]ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5}
		recent := func() []uikit.Option[string] {
			items := choices().recent
			slots := items[:min(capacity(), len(items), len(keys))]
			for _, other := range items[len(slots):] {
				if other.Value == workspace.Get() {
					slots = slices.Clone(slots)
					slots[len(slots)-1] = other
					break
				}
			}
			return slots
		}
		buttons := make(map[string]ui.Element)
		var more ui.Element
		navigate := func(ev ui.KeyEvent) bool {
			if ev.Mods != 0 || busy() {
				return false
			}
			var targets [len(keys) + 2]ui.Element
			targets[0] = chat
			n := 1
			for _, o := range recent() {
				targets[n] = buttons[o.Value]
				n++
			}
			targets[n] = more
			for i, target := range targets[:n+1] {
				if !target.Focused() {
					continue
				}
				switch {
				case ev.Key == ui.KeyRight:
					targets[(i+1)%(n+1)].Focus()
				case ev.Key == ui.KeyLeft:
					targets[(i+n)%(n+1)].Focus()
				case stacked() && i > 0 && ev.Key == ui.KeyUp:
					chat.Focus()
				case stacked() && i == 0 && ev.Key == ui.KeyDown:
					targets[1].Focus()
				default:
					return false
				}
				return true
			}
			return false
		}
		chat.OnKey(navigate)
		toggle := func(id string) {
			if busy() {
				return
			}
			if workspace.Peek() == id {
				pick("")
			} else {
				pick(id)
			}
		}
		ui.DynamicOn(func() int { return min(len(choices().recent), len(keys)) }, func(n int) {
			for i, key := range keys[:n] {
				ui.Shortcut(mod, key, func() {
					if ranked := choices().recent; !busy() && i < len(ranked) && workspace.Peek() != ranked[i].Value {
						pick(ranked[i].Value)
					}
				})
			}
		})
		ui.For(recent, func(o uikit.Option[string]) string { return o.Value + "\x00" + o.Label }, func(o uikit.Option[string]) {
			active := func() bool { return workspace.Get() == o.Value }
			index := func() int {
				return slices.IndexFunc(choices().recent, func(item uikit.Option[string]) bool { return item.Value == o.Value })
			}
			ui.OnCleanup(func() { delete(buttons, o.Value) })
			buttons[o.Value] = ui.ButtonBase().Label(o.Label).Tooltip(o.Label).Selected(active).Disabled(busy).OnKey(navigate).
				Style(s.Height(28), s.MinWidth(0), s.MaxWidth(154), s.Shrink(1), s.PaddingX(8), s.Gap(8), s.Radius(theme.RadiusMD), s.BorderWidth(1), s.BorderColor(p.BorderSubtle), s.Cursor(s.CursorPointer), s.Align(s.Center), s.Hover(s.Background(p.BgHover)), s.Checked(s.Background(p.BgSidebarActive), s.TextColor(p.TextPrimary), s.BorderColor(p.InputBorder))).
				OnClick(func() { toggle(o.Value) }).Children(func() {
				letters := []rune(strings.ToUpper(o.Label))
				ui.DynamicOn(index, func(i int) {
					ink := theme.SpaceColor(max(0, i))
					ui.Box().Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Radius(4), s.Background(ink.Alpha(.22)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(string(letters[:min(len(letters), 2)])).Style(s.FontSize(9), s.TextColor(ink))
					})
				})
				ui.Text(o.Label).Style(s.Shrink(1), s.MinWidth(0), s.FontSize(theme.FontSM), s.SingleLine(true), s.Ellipsis("…"), s.TextColor(p.TextPrimary))
				ui.Show(active, func() {
					ui.Icon(icons.Close).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(p.TextPrimary))
				}, func() {
					ui.DynamicOn(index, func(i int) {
						if i >= 0 && i < len(keys) {
							uikit.Hotkey("mod+"+strconv.Itoa(i+1), true, p)
						}
					})
				})
			})
		})
		ui.Show(func() bool { return len(projects()) > 1 }, func() {
			label := func() string {
				if hidden := len(choices().recent) - min(capacity(), len(keys)); hidden > 0 {
					return "+" + strconv.Itoa(hidden) + " more"
				}
				return "More"
			}
			open := ui.NewSignal(false)
			show := func() {
				if !busy() {
					open.Set(true)
				}
			}
			more = uikit.Button(label, p, uikit.ButtonProps{Label: "Recent projects", TrailingIcon: icons.ChevronDown, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: busy}).
				OnClick(show).OnKey(func(ev ui.KeyEvent) bool {
				if ev.Key == ui.KeyDown && ev.Mods == 0 {
					show()
					return true
				}
				return navigate(ev)
			})
			ui.Shortcut(mod, ui.KeyN, show)
			threadProjectMenu(more, open, choices, workspace, busy, p, actions)
		})
		ui.Show(func() bool { return len(projects()) <= 1 }, func() {
			more = uikit.Button("Add project", p, uikit.ButtonProps{Icon: icons.Plus, Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: busy}).OnClick(actions.add).OnKey(navigate)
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
			if l := a.threads.launcher; l != nil && l.machine == machine && l.prompt.Len() > 0 {
				l.parked = true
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
