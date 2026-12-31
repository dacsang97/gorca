package shell

import (
	"context"
	"fmt"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

const (
	diskCheckInterval = 5 * time.Minute
	// diskNoticeEvery is how often one machine's disk is worth a notice.
	diskNoticeEvery = 24 * time.Hour
)

// WatchDiskSpace tells the user, until ctx ends, when the disk of this computer or of a saved
// machine is almost full: agents there stop, and chats are not saved, once it is.
func (a *App) WatchDiskSpace(ctx context.Context) {
	told := map[string]time.Time{}
	// The machines are not known yet right after launch.
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		a.checkDiskSpace(ctx, told, time.Now())
		timer.Reset(diskCheckInterval)
	}
}

// checkDiskSpace looks at every machine that was not told about lately; told keeps when each was.
func (a *App) checkDiskSpace(ctx context.Context, told map[string]time.Time, now time.Time) {
	for _, id := range a.reachableMachines() {
		if at, ok := told[id]; ok && now.Sub(at) < diskNoticeEvery {
			continue
		}
		disk := a.machineDisk(ctx, id)
		if disk == nil || !disk.AlmostFull() {
			continue
		}
		told[id] = now
		a.notify(diskNotice(id, a.botMachineName(id), *disk))
	}
}

// reachableMachines are the machines whose last look worked, this computer ("") included.
func (a *App) reachableMachines() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var out []string
	for _, id := range a.machineOrder {
		status := a.machineCatalogs[id].Status
		if (id == a.activeMachineID && a.client != nil) || status == "" || status == "Connected" {
			out = append(out, id)
		}
	}
	return out
}

// machineDisk is the disk machine id reports, or nil: an older GOrca, and Orca, report none.
func (a *App) machineDisk(ctx context.Context, id string) *orcarpc.DiskSpace {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out struct {
		Disk *orcarpc.DiskSpace `json:"disk"`
	}
	if err := a.withMachineClient(ctx, id, func(ctx context.Context, cl *orcarpc.Client) error {
		return cl.Call(ctx, "diagnostics.memory", nil, &out)
	}); err != nil {
		return nil
	}
	return out.Disk
}

func diskNotice(id, name string, disk orcarpc.DiskSpace) ui.Toast {
	title := "The disk on " + name + " is almost full"
	if id == "" {
		title = "This computer's disk is almost full"
	}
	return ui.Toast{
		ID: "disk-almost-full:" + id, Type: "warning", Title: title, Timeout: -1,
		Description: diskSizeText(disk.FreeBytes) + " left. Once it is full, agents there stop and chats can't be saved. Free up space on that disk.",
	}
}

func diskSizeText(bytes uint64) string {
	if bytes < 1<<30 {
		return fmt.Sprintf("%d MB", bytes>>20)
	}
	return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
}
