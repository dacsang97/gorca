package shell

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type workspaceHandoff struct {
	machine, computer string
	wt                state.Worktree
	agents            []string
	suggestedAgent    string
}

func (a *App) newWorkspaceHandoff(machine string, wt state.Worktree) *workspaceHandoff {
	h := &workspaceHandoff{machine: machine, wt: wt, agents: []string{}}
	snap := a.Store.Snapshot()
	agents := snap.Agents
	if machine != "" {
		h.computer = a.botMachineName(machine)
	}
	if !a.isActiveMachine(machine) {
		agents = nil
		for _, m := range a.machineCatalogsForSidebar(snap) {
			if m.ID == machine {
				agents = m.Agents
				break
			}
		}
	}
	for _, ag := range agents {
		if ag == nil || ag.WorktreeID != wt.ID || ag.ParentID != "" || ag.Role == "subagent" || ag.Provider == "" {
			continue
		}
		if h.suggestedAgent == "" && slices.Contains(orcarpc.BotAgents, ag.Provider) {
			h.suggestedAgent = ag.Provider
		}
		h.agents = append(h.agents, orcarpc.BotAgentLabel(ag.Provider))
		if len(h.agents) == 50 {
			break
		}
	}
	return h
}

func handoffBotDefaults(wt state.Worktree) (string, string) {
	words := func(s string) []string {
		s = strings.TrimRight(s, "/")
		return strings.FieldsFunc(s[strings.LastIndexByte(s, '/')+1:], func(r rune) bool { return unicode.IsSpace(r) || r == '-' || r == '_' || r == '.' })
	}
	capitalize := func(s string) string {
		if s == "" {
			return ""
		}
		r, n := utf8.DecodeRuneInString(s)
		return string(unicode.ToUpper(r)) + s[n:]
	}
	clip := func(s string, n int) string {
		for i := range s {
			if n == 0 {
				return s[:i]
			}
			n--
		}
		return s
	}
	name := words(wt.Name)
	if len(name) > 1 {
		switch strings.ToLower(name[0]) {
		case "fix", "feat", "feature", "chore", "refactor", "docs", "test", "perf", "build", "ci", "wip", "hotfix", "bugfix":
			name = name[1:]
		}
	}
	for i := range name {
		name[i] = capitalize(name[i])
	}
	purpose, _, _ := strings.Cut(strings.TrimSpace(wt.Comment), "\n")
	if purpose == "" {
		purpose = capitalize(strings.Join(words(wt.Branch), " "))
	}
	return clip(strings.Join(name, " "), 64), clip(strings.TrimSpace(purpose), 1000)
}

func (a *App) renderHandToBot(p theme.Palette, request *ui.Signal[*workspaceHandoff]) {
	ui.DynamicOn(request.Get, func(h *workspaceHandoff) {
		if h == nil {
			return
		}
		open, busy := ui.NewSignal(true), ui.NewSignal(false)
		goal, failure := ui.NewSignal(""), ui.NewSignal("")
		// The choice includes the machine: a copy on another computer can
		// have the very same bot id. An empty id means create on that host.
		type choice struct{ machine, id string }
		var initial choice
		choices := []uikit.Option[choice]{{Label: "New bot on this computer…"}}
		if h.machine != "" {
			choices = append(choices, uikit.Option[choice]{Value: choice{machine: h.machine}, Label: "New bot on " + h.computer + "…"})
		}
		var owner string
		byKey := map[choice]bots.Bot{}
		add := func(b bots.Bot) choice {
			key := choice{b.MachineID, b.ID}
			byKey[key] = b
			label := b.Name
			if h.machine != "" {
				label += " · " + a.botMachineName(b.MachineID)
			}
			choices = append(choices, uikit.Option[choice]{Value: key, Label: label})
			return key
		}
		for _, b := range a.Bots.Bots {
			if b.MachineID != "" && b.MachineID != h.machine || b.WorkspaceID == "" || b.Status == "home_missing" || b.Status == "imported" {
				continue
			}
			if b.MachineID == h.machine && b.WorkspaceID == h.wt.ParentWorktreeID || h.wt.BotID != "" && b.ID == h.wt.BotID {
				owner = b.Name
				continue
			}
			key := add(b)
			if initial.id == "" {
				initial = key
			}
		}
		pick := ui.NewSignal(initial)
		var made choice
		send := func(b bots.Bot, chat string) {
			busy.Set(true)
			failure.Set("")
			words := strings.TrimSpace(goal.Peek())
			go func() {
				sid, err := a.handToBot(h, b, chat, words)
				a.postUI(func() {
					if request.Peek() != h {
						return
					}
					busy.Set(false)
					if err != nil {
						failure.Set(err.Error())
						return
					}
					open.Set(false)
					a.Bots.Page, a.Bots.Search = "", ""
					a.selectBot(b.ID)
					if chat == "new" {
						a.Bots.ChatID = sid
					}
					a.SetActiveSection(apprail.SectionBots)
					a.touchBots()
					go a.refreshBots(false, b.ID)
				})
				if a.isActiveMachine(h.machine) {
					a.RefreshInitialData(context.Background())
				} else {
					a.requestMachineCatalogRefresh()
				}
			}()
		}
		tooLong := func() bool {
			n := 0
			for _, r := range goal.Get() {
				n += utf16.RuneLen(r)
				if n > 4000 {
					return true
				}
			}
			return false
		}
		submit := func() {
			if busy.Peek() || !open.Peek() || tooLong() || a.Bots.NewBot != nil {
				return
			}
			key := pick.Peek()
			if key.id == "" {
				a.Bots.StartNewBot()
				d := a.Bots.NewBot
				if d == nil {
					return
				}
				name, purpose := handoffBotDefaults(h.wt)
				d.Name, d.TakeOverMachine = name, key.machine
				d.Purpose.Set(purpose)
				if index := slices.Index(orcarpc.BotAgents, h.suggestedAgent); index >= 0 {
					d.Agent, d.PickedAgent = index, true
				}
				d.OnTakeOver = func(b bots.Bot) {
					made = add(b)
					pick.Set(made)
					send(b, "home")
				}
				if a.cachedBotClient(key.machine) == nil {
					a.ensureBotClientAsync(key.machine)
				}
				a.touchBots()
				return
			}
			chat := "new"
			if key == made {
				chat = "home"
			}
			send(byKey[key], chat)
		}
		uikit.Modal(open, p, uikit.ModalProps{
			Title: "Hand to bot", Subtitle: h.wt.Name, Width: 430,
			OkTextFunc: func() string {
				if busy.Get() {
					return "Handing over…"
				}
				if pick.Get().id == "" {
					return "New bot…"
				}
				return "Hand over"
			},
			OkDisabled: func() bool { return busy.Get() || tooLong() }, OnOk: submit,
			OnClose: func() {
				if busy.Peek() {
					open.Set(true)
				} else if request.Peek() == h {
					request.Set(nil)
				}
			},
		}, func() {
			uikit.Select(pick, func() []uikit.Option[choice] { return choices }, p, uikit.SelectProps[choice]{Label: "Bot", Block: true, Disabled: busy.Get})
			note := "Open agents keep running and work for the bot."
			if owner != "" {
				note = owner + " has this workspace now. Handing it over moves it and its agents to the new bot."
			}
			ui.Text(note).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
			ui.Text("What should it do with this? (optional)").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextPrimary))
			uikit.Input(goal, p, uikit.InputProps{Label: "Goal", Placeholder: "e.g. get it merged by Friday", Disabled: busy.Get, Invalid: tooLong}).OnSubmit(submit)
			ui.Show(func() bool { return tooLong() || failure.Get() != "" }, func() {
				ui.Text(func() string {
					if tooLong() {
						return "Use 4,000 characters or fewer."
					}
					return failure.Get()
				}).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger))
			})
		})
	})
}

// handToBot keeps the owning connection for both writes, even when the user
// changes machines while the new chat opens. A rollback compares and writes
// on that machine in one step; it must never undo a subsequent move.
func (a *App) handToBot(h *workspaceHandoff, b bots.Bot, chat, goal string) (string, error) {
	if b.ID == "" || !strings.HasPrefix(b.WorkspaceID, "folder:") || b.MachineID != "" && b.MachineID != h.machine {
		return "", errors.New("Choose a bot with a home on this computer or the workspace's computer")
	}
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	var result struct {
		SessionID string `json:"sessionId"`
	}
	err := a.withMachineClient(ctx, h.machine, func(ctx context.Context, c *orcarpc.Client) error {
		wt, err := c.WorktreeShow(ctx, h.wt.ID)
		if err != nil {
			return err
		}
		if wt.ID != h.wt.ID || wt.ArchivedFlag() {
			return errors.New("The workspace is no longer available")
		}
		selector := orcarpc.WorktreeSelector(wt.ID)
		move := map[string]any{"worktree": selector}
		restore := map[string]any{"worktree": selector, "ifParentWorkspace": b.WorkspaceID}
		switch {
		case wt.CrossStoreParent != nil:
			move["ifParentWorkspace"] = wt.CrossStoreParent.WorkspaceKey
			restore["crossStoreParent"] = wt.CrossStoreParent
		case wt.ParentWorktreeID != "":
			key := wt.ParentWorktreeID
			if !strings.HasPrefix(key, "folder:") {
				key = "worktree:" + key
			}
			move["ifParentWorkspace"] = key
			restore["parentWorktree"] = orcarpc.WorktreeSelector(wt.ParentWorktreeID)
		default:
			move["ifParentWorkspace"] = ""
			restore["noParent"] = true
		}
		target := map[string]string{"id": wt.ID, "name": wt.Label()}
		if wt.RepoName != "" {
			target["project"] = wt.RepoName
		}
		if h.machine == b.MachineID {
			move["parentWorktree"] = orcarpc.WorktreeSelector(b.WorkspaceID)
		} else {
			var host orcarpc.StatusResult
			if err := a.callBotRPCOn(ctx, b.MachineID, "status.get", map[string]any{}, &host); err != nil {
				return err
			}
			if host.HostDescriptor == nil || host.HostDescriptor.InstallationID == "" {
				return errors.New("Could not confirm the bot's computer")
			}
			move["crossStoreParent"] = orcarpc.WorktreeParentRef{InstallationID: host.HostDescriptor.InstallationID, WorkspaceKey: b.WorkspaceID, InstanceID: strings.TrimPrefix(b.WorkspaceID, "folder:"), BotOwned: true}
			move["crossStoreParentIsBotHome"] = true
			target["environment"] = h.machine
			if h.computer != "" {
				target["computer"] = h.computer
			}
		}
		if err := c.Call(ctx, "worktree.set", move, nil); err != nil {
			return err
		}
		takeOver := map[string]any{"workspace": target, "agents": h.agents}
		if goal != "" {
			takeOver["goal"] = goal
		}
		err = a.callBotRPCOn(ctx, b.MachineID, "bots.takeOver", map[string]any{"botId": b.ID, "chat": chat, "takeOver": takeOver}, &result)
		if err == nil && result.SessionID != "" {
			return nil
		}
		if err == nil {
			err = errors.New("The bot did not return a chat")
		}
		undo, stop := context.WithTimeout(context.WithoutCancel(ctx), machineActionTimeout)
		defer stop()
		if fail := c.Call(undo, "worktree.set", restore, nil); fail != nil {
			if strings.Contains(fail.Error(), "lineage_parent_changed") {
				return fmt.Errorf("%w. The workspace stays where you moved it.", err)
			}
			return fmt.Errorf("%w. Could not move %s back from %s: %v", err, wt.Label(), b.Name, fail)
		}
		return fmt.Errorf("%w. %s stayed where it was.", err, wt.Label())
	})
	return result.SessionID, err
}
