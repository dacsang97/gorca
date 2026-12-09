package shell

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo"
)

// configureDeveloper changes Developer Mode and the MCP debug server of this
// computer's runtime, whichever machine's workspace is open.
func (a *App) configureDeveloper(patch orcarpc.DeveloperPatch) {
	if a.settings.DeveloperBusy {
		return
	}
	a.settings.DeveloperBusy = true
	a.invalidateSettings()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var st *orcarpc.DeveloperStatus
		err := a.withMachineClient(ctx, "", func(ctx context.Context, cl *orcarpc.Client) error {
			if cl.Local == nil {
				return errors.New("this computer's runtime is not reachable")
			}
			var err error
			st, err = cl.Local.ConfigureDeveloper(ctx, patch)
			return err
		})
		mygo.RunOnMain(func() {
			a.settings.DeveloperBusy = false
			switch {
			case err != nil:
				a.PostToast("Developer settings: " + err.Error())
			case st != nil:
				a.settings.Developer = st
				if patch.RotateToken {
					a.PostToast("New MCP access token created. Reconnect your agents with it.")
				}
			}
			a.InvalidateViews()
		})
	}()
}

func (a *App) copyDeveloperText(what, text string) {
	if a.CopyText == nil || text == "" {
		return
	}
	a.CopyText(text)
	a.PostToast("Copied " + what)
}

func developerStatusEqual(a, b *orcarpc.DeveloperStatus) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.DeepEqual(*a, *b)
}
