package shell

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/egoist/mygo/ui"
)

func (a *App) forkThreadTerminal(row sidebar.Thread) {
	ag := row.Agent
	a.prepareThreadTerminal(row, orcarpc.ChatTerminalFork{
		SessionID: ag.SessionID, WorktreeID: ag.WorktreeID,
		TabID: cmp.Or(row.HostTabID, ag.ChatTabID), Agent: ag.Provider,
	})
}

func (a *App) prepareThreadTerminal(row sidebar.Thread, source orcarpc.ChatTerminalFork) {
	key := row.Key()
	if row.Pending || row.Closed || key.Terminal != "" || key.Workspace == "" || key.Session == "" || source.TabID == "" ||
		orcarpc.TerminalForkPrefix(source.Agent) == "" || !a.threadPending(key, true) {
		return
	}
	current := a.beginThreadNavigation()
	a.InvalidateViews()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		var fork *orcarpc.ChatTerminalFork
		err := a.withMachineClient(ctx, key.Machine, func(ctx context.Context, cl *orcarpc.Client) error {
			var err error
			fork, err = cl.PrepareChatTerminalFork(ctx, source)
			return err
		})
		a.postUI(func() {
			a.threadPending(key, false)
			a.InvalidateViews()
			if !current() {
				return
			}
			if err != nil {
				a.PostToast("Could not copy chat: " + chatReason(err))
				return
			}
			launch := func() {
				if current() && a.threadPending(key, true) {
					a.InvalidateViews()
					go a.launchThreadTerminal(key, *fork, current)
				}
			}
			if n := len(fork.Queue); n > 0 {
				a.notify(ui.Toast{
					Title: "Continue with Terminal Agent?", Timeout: 30 * time.Second,
					Description: fmt.Sprintf("Queued prompts (%d) stay in the original chat and may still run there. They won’t be copied.", n),
					Action:      "Continue", OnAction: launch,
				})
				return
			}
			launch()
		})
	}()
}

func (a *App) launchThreadTerminal(key sidebar.ThreadKey, fork orcarpc.ChatTerminalFork, current func() bool) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	var info *orcarpc.TerminalInfo
	err := a.withMachineClient(ctx, key.Machine, func(ctx context.Context, cl *orcarpc.Client) error {
		var err error
		info, err = cl.ForkChatTerminal(ctx, fork)
		return err
	})
	a.postUI(func() {
		a.threadPending(key, false)
		a.InvalidateViews()
		if !current() {
			return
		}
		if err != nil {
			a.PostToast("Could not continue in terminal: " + chatReason(err))
			return
		}
		if info.Handle == "" || info.WorktreeID != key.Workspace {
			a.PostToast("The host did not return a terminal in this workspace")
			return
		}
		a.jumpToAgent(&state.AgentItem{
			MachineID: key.Machine, WorktreeID: key.Workspace, TerminalHandle: info.Handle,
			ID: info.Handle, Name: cmp.Or(info.Title, fork.Agent), Provider: fork.Agent,
		})
	})
}
