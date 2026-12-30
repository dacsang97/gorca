package shell

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/hostbrowser"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/settings"
)

// projectHosts lists the computers projects can be on: the machines the sidebar shows, and the
// SSH hosts that have not become one yet.
func (a *App) projectHosts() []hostpicker.Host {
	a.rev.Track()
	overSSH := map[string]orcarpc.SSHTarget{}
	for _, t := range a.settings.SSHTargets {
		if t.MachineID != "" {
			overSSH[t.MachineID] = t
		}
	}
	var out []hostpicker.Host
	listed := map[string]bool{}
	for _, m := range a.machineCatalogsForSidebar(a.snapshot()) {
		listed[m.ID] = true
		h := hostpicker.Host{MachineID: m.ID, Local: m.ID == "", Name: m.Name}
		switch m.Status {
		case "", "Connected":
			h.Ready = true
		case "Offline":
			h.Status = "Offline"
		case "Unavailable":
			h.Status, h.Unusable = "Unavailable", true
		default:
			h.Busy, h.Status = true, m.Status
		}
		if t, ok := overSSH[m.ID]; ok && !h.Local {
			h.SSHID = t.ID
			if !t.Connected {
				followSSH(&h, t)
			}
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		out = append(out, hostpicker.Host{Name: "This computer", Local: true, Ready: true})
	}
	for _, t := range a.settings.SSHTargets {
		if t.MachineID != "" && listed[t.MachineID] {
			continue
		}
		h := hostpicker.Host{MachineID: t.MachineID, SSHID: t.ID, Name: t.Label}
		if h.Name == "" {
			h.Name = t.Host
		}
		followSSH(&h, t)
		out = append(out, h)
	}
	return out
}

// followSSH tells how the connection of an SSH host that is not a usable machine now does.
func followSSH(h *hostpicker.Host, t orcarpc.SSHTarget) {
	h.Ready, h.Busy, h.Failed, h.Unusable, h.Status = false, false, false, false, ""
	switch {
	case t.Connected:
		h.Busy, h.Status = true, "Loading…"
	case t.Busy():
		h.Busy, h.Status = true, settings.SSHPhase(t)
	case t.Error != "":
		h.Failed, h.Status = true, t.Error
	}
}

// watchProjectHosts reads the SSH hosts again for a dialog that offers them.
func (a *App) watchProjectHosts() {
	if a.ConnectMachine != nil {
		a.followSSHHosts()
	}
}

func (a *App) connectProjectHost(h hostpicker.Host) {
	connected := false
	for _, t := range a.settings.SSHTargets {
		connected = connected || t.ID == h.SSHID && t.Connected
	}
	if h.SSHID != "" && !connected {
		go a.connectSSHTarget(h.SSHID)
		return
	}
	a.retryMachineConnection(h.MachineID)
}

func (a *App) hostName(machineID string) string {
	h, _ := hostpicker.Find(a.projectHosts(), machineID)
	return h.Name
}

// chooseHostFolder asks for a folder of a machine: in the system's own chooser on this computer,
// in the host browser on any other.
func (a *App) chooseHostFolder(machineID, start string, picked func(path string)) {
	if machineID == "" && a.BrowseFolder != nil {
		browse := a.BrowseFolder
		go func() {
			path, err := browse()
			a.postUI(func() {
				if err != nil {
					a.PostToast("Browse folder failed: " + err.Error())
				} else if path != "" {
					picked(path)
				}
			})
		}()
		return
	}
	link := newHostLink(a, machineID)
	a.hostBrowser.Open(hostbrowser.Request{
		Host: a.hostName(machineID), Start: start, OnSelect: picked, OnClose: link.close,
		List: func(path string, done func(hostbrowser.Listing, error)) {
			go func() {
				listing, err := link.list(path)
				a.postUI(func() { done(listing, err) })
			}()
		},
	})
}

// hostLink keeps one connection to a machine for as long as a dialog reads from it, so that each
// folder opened does not connect again.
type hostLink struct {
	app       *App
	machineID string
	ctx       context.Context
	end       context.CancelFunc
	mu        sync.Mutex
	own       *orcarpc.Client
}

func newHostLink(a *App, machineID string) *hostLink {
	ctx, end := context.WithCancel(context.Background())
	return &hostLink{app: a, machineID: machineID, ctx: ctx, end: end}
}

func (l *hostLink) close() {
	l.end()
	go func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.drop()
	}()
}

func (l *hostLink) drop() {
	if l.own != nil {
		_ = l.own.Close()
		l.own = nil
	}
}

func (l *hostLink) list(path string) (hostbrowser.Listing, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ctx, cancel := context.WithTimeout(l.ctx, machineActionTimeout)
	defer cancel()
	for {
		reused := l.own != nil
		dir, err := l.browse(ctx, path)
		if err == nil {
			return folderListing(dir), nil
		}
		var refused *orcarpc.RPCError
		if errors.As(err, &refused) {
			return hostbrowser.Listing{}, errors.New(refused.Message)
		}
		l.drop()
		if !reused || ctx.Err() != nil {
			return hostbrowser.Listing{}, err
		}
		// The connection kept from the last folder was gone; a new one may do.
	}
}

func (l *hostLink) browse(ctx context.Context, path string) (*orcarpc.HostDir, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if l.app.isActiveMachine(l.machineID) {
		if cl := l.app.Client(); cl != nil {
			return cl.BrowseServerDir(ctx, path)
		}
	}
	if l.own == nil {
		if l.app.ConnectMachine == nil {
			return nil, errors.New("this machine cannot be reached from here")
		}
		own, err := l.app.ConnectMachine(ctx, l.machineID)
		if err != nil {
			return nil, err
		}
		l.own = own
	}
	return l.own.BrowseServerDir(ctx, path)
}

// olderHostLimit is where hosts that do not tell so cut a listing off.
const olderHostLimit = 500

func folderListing(dir *orcarpc.HostDir) hostbrowser.Listing {
	out := hostbrowser.Listing{Path: dir.Path, Truncated: dir.Truncated || len(dir.Entries) >= olderHostLimit}
	for _, e := range dir.Entries {
		if e.IsDirectory {
			out.Folders = append(out.Folders, hostbrowser.Folder{Name: e.Name, Path: e.Path, Repo: e.IsGitRepo})
		}
	}
	return out
}
