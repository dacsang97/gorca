package orcadserver

import (
	"context"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func (t *terminals) resourceSnapshot(ctx context.Context, sessions []ptyhost.Session, params orcarpc.ResourceSnapshotParams) orcarpc.ResourceUsage {
	rows := make([]orcarpc.ResourcePTY, 0, len(sessions))
	for _, sess := range sessions {
		if !sess.IsAlive {
			continue
		}
		row := orcarpc.ResourcePTY{ID: sess.SessionID, Incarnation: sess.IncarnationID, PID: sess.PID,
			Title: sess.LastTitle, Process: sess.ForegroundProcess, Cwd: sess.CWD}
		rec, ok := t.liveRecord(sess)
		if ok {
			row.Title, row.WorktreeID = rec.Title, rec.WorktreeID
			row.Orphan = resourceOrphan(sess, rec)
		}
		row.Agent = t.resourceAgent(sess, rec)
		rows = append(rows, row)
	}

	processes := readResourceProcesses(ctx)
	var desktop uint32
	// Orcad normally runs as a detached service. Trust only the explicit local
	// owner's desktop identity, never a name match against unrelated processes.
	if pid := params.DesktopPID; pid > 0 && int(uint32(pid)) == pid && params.DesktopStartedAtMS > 0 {
		if started, ok := orcad.ProcessStartTimeMS(pid); ok && started == params.DesktopStartedAtMS {
			desktop = uint32(pid)
		}
	}
	hosts := make(map[uint32]struct{}, 1)
	addHost := func(client *ptyhost.Client) {
		id := client.Identity()
		pid := uint32(id.PID)
		if _, ok := hosts[pid]; !ok && orcad.IsSameLiveProcess(id.PID, int64(id.StartedAtMS)) {
			hosts[pid] = struct{}{}
		}
	}
	if t.host != nil {
		addHost(t.host)
		for i := range rows {
			owner := t.host.ForSession(rows[i].ID)
			if owner != t.host {
				addHost(owner)
			}
			if pid := owner.Identity().PID; pid > 0 {
				if _, ok := hosts[uint32(pid)]; ok {
					rows[i].HostPID, rows[i].HostDraining = pid, owner != t.host
				}
			}
		}
	}
	usage := processes.usage(rows, uint32(os.Getpid()), desktop, hosts)
	usage.TotalMemoryKiB = resourceTotalMemoryKiB()
	for i := range usage.Processes {
		if usage.Processes[i].Title == "Orcad" {
			usage.Processes[i].Title = fmt.Sprintf("Orcad · PID %d", os.Getpid())
		}
	}
	return usage
}

func (t *terminals) resourceAgent(sess ptyhost.Session, rec orcarpc.TerminalInfo) string {
	if sess.AtPrompt || terminalAtShellPrompt(sess, rec) {
		return ""
	}
	launch := normalizeAgentSlug(firstNonempty(rec.LaunchAgent, rec.AgentIdentity))
	if launch == "unknown" {
		launch = ""
	}
	pid := derefUint32(sess.PID)
	fg := classifyAgentBinaryToken(sess.ForegroundProcess)
	if fg == "" {
		fg = detectForegroundProcessAgent(pid, sess.FgPgid)
	}
	if fg != "" {
		// The Pi binary also runs OMP's TUI; keep the known wrapper identity.
		if agentMatchesProcess(launch, fg) {
			return launch
		}
		return fg
	}
	if t.server != nil && t.server.agentHooks != nil {
		if hooked := t.server.agentHooks.LookupStatus(sess); hooked != nil {
			return hooked.AgentType
		}
	}
	// Keep explicit launch/record identity, but don't treat an opaque owner,
	// a terminal title, or an arbitrary background job as a known provider.
	if launch != "" {
		return launch
	}
	if pid > 0 && (sess.FgPgid <= 0 || uint32(sess.FgPgid) == pid) {
		if self, ok := readSingleProcess(int(pid)); ok {
			return classifyAgentBinaryToken(self.comm)
		}
	}
	return ""
}

type resourceProcessEntry struct {
	parent       uint32
	rssKiB       uint64
	start        uint64
	cpuTicks     uint64
	cpuPercent   float64
	cpuAvailable bool
}

type resourceProcessTable map[uint32]resourceProcessEntry

// usage partitions PTY trees at each known PTY/app root.
// Application and host rows count their identified processes, not descendants.
func (table resourceProcessTable) usage(rows []orcarpc.ResourcePTY, daemon, desktop uint32, hosts map[uint32]struct{}) orcarpc.ResourceUsage {
	out := orcarpc.ResourceUsage{Processes: make([]orcarpc.ResourceProcess, 0, 3), PTYs: rows}
	reserved := make(map[uint32]struct{}, len(rows)+len(hosts)+2)
	for i := range rows {
		if pid := derefUint32(rows[i].PID); pid != 0 {
			reserved[pid] = struct{}{}
		}
	}
	claimed := make(map[uint32]struct{}, len(rows)+len(hosts)+2)
	addApp := func(pid uint32, title string) {
		if _, seen := claimed[pid]; seen || pid == 0 {
			return
		}
		claimed[pid] = struct{}{}
		if p, ok := table[pid]; ok {
			var total resourceProcessTotal
			total.add(p)
			out.Processes = append(out.Processes, total.row(title))
		}
	}
	_, desktopIsHost := hosts[desktop]
	_, desktopIsPTY := reserved[desktop]
	if desktop != daemon && !desktopIsHost && !desktopIsPTY {
		addApp(desktop, "GOrca Desktop")
	}
	addApp(daemon, "Orcad")
	out.DaemonRSSKiB = table[daemon].rssKiB
	hostPIDs := make([]uint32, 0, len(hosts))
	for pid := range hosts {
		hostPIDs = append(hostPIDs, pid)
	}
	slices.Sort(hostPIDs)
	for _, pid := range hostPIDs {
		if _, seen := claimed[pid]; seen {
			continue
		}
		claimed[pid] = struct{}{}
		if p, ok := table[pid]; ok {
			var hostUsage resourceProcessTotal
			hostUsage.add(p)
			out.Processes = append(out.Processes, hostUsage.row(fmt.Sprintf("PTY Host · PID %d", pid)))
		}
	}
	if len(rows) == 0 {
		return out
	}
	for pid := range claimed {
		reserved[pid] = struct{}{}
	}
	children := make(map[uint32][]uint32)
	for pid, p := range table {
		if _, root := reserved[pid]; root || p.parent == pid {
			continue
		}
		// Windows can retain a parent PID after that parent exits. A newer
		// process with the recycled PID does not own the child's resources.
		if parent, ok := table[p.parent]; ok && parent.start <= p.start {
			children[p.parent] = append(children[p.parent], pid)
		}
	}
	var addTree func(uint32, *resourceProcessTotal)
	addTree = func(pid uint32, total *resourceProcessTotal) {
		p, ok := table[pid]
		if _, seen := claimed[pid]; seen || !ok {
			return
		}
		claimed[pid] = struct{}{}
		total.add(p)
		for _, child := range children[pid] {
			addTree(child, total)
		}
	}
	for i := range rows {
		var total resourceProcessTotal
		addTree(derefUint32(rows[i].PID), &total)
		rows[i].RSSKiB, rows[i].CPUPercent = total.rssKiB, total.cpu()
	}
	return out
}

type resourceProcessTotal struct {
	rssKiB     uint64
	cpuPercent float64
	count      int
	missingCPU bool
}

func (total *resourceProcessTotal) add(p resourceProcessEntry) {
	total.rssKiB += p.rssKiB
	total.cpuPercent += p.cpuPercent
	total.missingCPU = total.missingCPU || !p.cpuAvailable
	total.count++
}

func (total resourceProcessTotal) cpu() *float64 {
	if total.count == 0 || total.missingCPU {
		return nil
	}
	percent := total.cpuPercent
	return &percent
}

func (total resourceProcessTotal) row(title string) orcarpc.ResourceProcess {
	return orcarpc.ResourceProcess{Title: title, RSSKiB: total.rssKiB, CPUPercent: total.cpu()}
}

// A counter sample's clock is advanced by every CPU counted in cores. Process
// counters and the clock use the same unit, which can differ by OS.
type resourceCounterSample struct {
	processes resourceProcessTable
	clock     uint64
	cores     int
}

func sampleResourceCounters(ctx context.Context, read func() resourceCounterSample) resourceProcessTable {
	first := read()
	if first.cores <= 0 || len(first.processes) == 0 {
		return first.processes
	}
	// CPU display is based on an interval, not averaged since launch. Leave
	// enough time between reads for OS counters with coarse tick resolution.
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return first.processes
	case <-timer.C:
	}
	last := read()
	if last.processes == nil {
		return first.processes
	}
	return resourceCounterDelta(first, last)
}

func resourceCounterDelta(first, last resourceCounterSample) resourceProcessTable {
	if first.cores != last.cores || last.cores <= 0 || first.clock >= last.clock {
		return last.processes
	}
	perTick := 100 * float64(last.cores) / float64(last.clock-first.clock)
	for pid, p := range last.processes {
		if prev, ok := first.processes[pid]; ok && prev.start == p.start && prev.cpuTicks <= p.cpuTicks {
			p.cpuPercent = float64(p.cpuTicks-prev.cpuTicks) * perTick
			p.cpuAvailable = true
			last.processes[pid] = p
		}
	}
	return last.processes
}
