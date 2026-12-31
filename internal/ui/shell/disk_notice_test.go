package shell

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func TestDiskNoticeNamesTheMachineOnceADay(t *testing.T) {
	const gb = 1 << 30
	disks := map[string]any{
		"":       map[string]any{"disk": orcarpc.DiskSpace{FreeBytes: 200 * gb, TotalBytes: 500 * gb}},
		"studio": map[string]any{"disk": orcarpc.DiskSpace{FreeBytes: 109 << 20, TotalBytes: 460 * gb}},
		"old":    map[string]any{"pid": 1}, // a GOrca from before disks were reported
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.machineOrder = []string{"", "studio", "old", "away"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{
		"": {Name: "This computer"}, "studio": {ID: "studio", Name: "Studio"}, "old": {ID: "old", Name: "Old"},
		"away": {ID: "away", Name: "Away", Status: "Offline"},
	}
	app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
		if id == "away" {
			t.Error("an offline machine was called")
		}
		return newTestLocalClient(t, func(context.Context, localrpc.Request) (any, *orcarpc.RPCError) { return disks[id], nil }), nil
	}
	told, now := map[string]time.Time{}, time.Now()
	check := func(at time.Time) int {
		app.checkDiskSpace(t.Context(), told, at)
		app.mu.Lock()
		defer app.mu.Unlock()
		n := len(app.pendingNotices)
		for _, toast := range app.pendingNotices {
			if toast.Title != "The disk on Studio is almost full" || !strings.HasPrefix(toast.Description, "109 MB left.") {
				t.Errorf("notice: %+v", toast)
			}
		}
		app.pendingNotices = nil
		return n
	}
	for i, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {time.Hour, 0}, {25 * time.Hour, 1}} {
		if got := check(now.Add(step.after)); got != step.want {
			t.Fatalf("check %d gave %d notices, want %d", i, got, step.want)
		}
	}
}
