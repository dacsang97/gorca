package shell

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Switching hosts drops what the last one said, which must not crash a read still on its way.
func TestAgentPermissionsArriveAfterAHostSwitch(t *testing.T) {
	app := sampleBotsApp(t)
	asked, answer := make(chan struct{}), make(chan struct{})
	app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) {
		close(asked)
		<-answer
		return nil, errors.New("offline")
	}
	app.hostAgentPermissions("studio")
	<-asked
	app.replaceClient(&orcarpc.Client{})
	close(answer)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		app.mu.Lock()
		entry := app.launcher.surfaces.permissions["studio"]
		app.mu.Unlock()
		if !entry.checked.IsZero() {
			if entry.loading || entry.ready {
				t.Fatalf("a failed read left loading %v, ready %v", entry.loading, entry.ready)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the read never ended")
		}
	}
}
