package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func (a *App) loadResources(cleanup bool, done func(sidebar.ResourceSnapshot, error)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		var out sidebar.ResourceSnapshot
		err := a.withHostOwner(ctx, func(cl *orcarpc.LocalClient) error {
			usageErr := cl.Call(ctx, "gorca.resources.snapshot", nil, &out.ResourceUsage)
			if cleanup {
				out.WorkspaceErr = cl.Call(ctx, "gorca.resources.worktrees", nil, &out.Worktrees)
			}
			return usageErr
		})
		a.postUI(func() { done(out, err); a.InvalidateViews() })
	}()
}

func (a *App) runResourceAction(action, id string, ptys orcarpc.EndResourcePTYs, done func(error)) {
	go func() {
		var err error
		if action == "restart" {
			mode := orcad.BindModeAuto
			if a.Supervisor != nil {
				if info := a.Supervisor.Info(); info != nil && info.BindMode != "" {
					mode = info.BindMode
				}
			}
			err = a.restartLocalRuntime(mode)
		} else {
			wait := machineActionTimeout
			if action == "remove" {
				wait = worktreeRemoveWait
			}
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			err = a.withHostOwner(ctx, func(cl *orcarpc.LocalClient) error {
				switch action {
				case "remove":
					return cl.Call(ctx, "gorca.resources.removeWorktree", map[string]string{"id": id}, nil)
				case "all", "end", "orphans":
					return cl.Call(ctx, "gorca.resources.end", ptys, nil)
				default:
					return errors.New("Unknown resource action")
				}
			})
			cancel()
			if action == "remove" {
				a.requestMachineCatalogRefresh()
				if a.isActiveMachine("") {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					a.RefreshInitialData(ctx)
					cancel()
				}
			}
		}
		a.postUI(func() { done(err); a.InvalidateViews() })
	}()
}
