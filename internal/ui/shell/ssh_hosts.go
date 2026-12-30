package shell

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sshBusyInterval = 500 * time.Millisecond
	sshIdleInterval = 3 * time.Second
	// sshTestTimeout leaves the user time to answer what ssh asks.
	sshTestTimeout = 6 * time.Minute
)

// sshHostsState follows this computer's SSH hosts while Settings shows them, and until a
// connection under way is made: ssh may still ask for a password after Settings is left.
type sshHostsState struct {
	mu       sync.Mutex
	watching bool
	settings bool // Settings is open
	nudge    chan struct{}

	// The question on screen. UI thread only.
	open     *ui.Signal[bool]
	answer   *ui.Signal[string]
	prompt   *ui.Signal[orcarpc.SSHPrompt]
	targetID string
	address  string
	answered string // the prompt last answered
}

func newSSHHostsState() *sshHostsState {
	return &sshHostsState{
		nudge: make(chan struct{}, 1), open: ui.NewSignal(false), answer: ui.NewSignal(""), prompt: ui.NewSignal(orcarpc.SSHPrompt{}),
	}
}

func (a *App) watchSSHHosts() {
	h := a.sshHosts
	h.mu.Lock()
	defer h.mu.Unlock()
	h.settings = true
	a.followSSHHostsLocked()
}

func (a *App) unwatchSSHHosts() {
	h := a.sshHosts
	h.mu.Lock()
	defer h.mu.Unlock()
	h.settings = false
}

// followSSHHosts reads the hosts now, and goes on until none is being connected.
func (a *App) followSSHHosts() {
	h := a.sshHosts
	h.mu.Lock()
	defer h.mu.Unlock()
	a.followSSHHostsLocked()
}

func (a *App) followSSHHostsLocked() {
	h := a.sshHosts
	select {
	case h.nudge <- struct{}{}:
	default:
	}
	if !h.watching {
		h.watching = true
		go a.runSSHHostsWatch()
	}
}

func (a *App) runSSHHostsWatch() {
	h := a.sshHosts
	select {
	case <-h.nudge:
	default:
	}
	var before []orcarpc.SSHTarget
	for {
		targets, err := a.readSSHHosts()
		busy := false
		if err == nil {
			for _, t := range targets {
				busy = busy || t.Busy() || t.Prompt != nil
			}
			a.showSSHHosts(targets, newlyConnected(before, targets))
			before = targets
		}
		wait := sshIdleInterval
		if busy {
			wait = sshBusyInterval
		}
		h.mu.Lock()
		if !h.settings && !busy && len(h.nudge) == 0 {
			h.watching = false
			h.mu.Unlock()
			return
		}
		h.mu.Unlock()
		select {
		case <-h.nudge:
		case <-time.After(wait):
		}
	}
}

// newlyConnected are the machines hosts became since before was read.
func newlyConnected(before, now []orcarpc.SSHTarget) []string {
	was := map[string]bool{}
	for _, t := range before {
		was[t.ID] = t.Connected
	}
	var out []string
	for _, t := range now {
		if t.Connected && t.MachineID != "" && !was[t.ID] {
			out = append(out, t.MachineID)
		}
	}
	return out
}

func (a *App) readSSHHosts() (targets []orcarpc.SSHTarget, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error {
		targets, err = cl.SSHListEditableTargets(ctx)
		return err
	})
	return targets, err
}

func (a *App) showSSHHosts(targets []orcarpc.SSHTarget, connected []string) {
	a.postUI(func() {
		if !reflect.DeepEqual(a.settings.SSHTargets, targets) {
			a.settings.SSHTargets = targets
			a.InvalidateViews() // Settings and the host pickers show them.
		}
		a.showSSHPrompt(targets)
		if len(connected) > 0 {
			go a.refreshRemoteServers()
			for _, id := range connected {
				// Each watch first finds the hosts that were connected all along. Connecting
				// again to the one in use would drop its terminals.
				if !a.isActiveMachine(id) || !a.Store.Snapshot().Runtime.Connected {
					a.retryMachineConnection(id)
				}
			}
		}
	})
}

// showSSHPrompt asks what the ssh of a host asks, and stops when it no longer waits.
func (a *App) showSSHPrompt(targets []orcarpc.SSHTarget) {
	h := a.sshHosts
	for _, t := range targets {
		if t.Prompt == nil || t.Prompt.ID == h.answered {
			continue
		}
		if h.open.Peek() && h.prompt.Peek().ID == t.Prompt.ID {
			return
		}
		h.targetID, h.address = t.ID, t.Label+" ("+t.Address()+")"
		h.prompt.Set(*t.Prompt)
		h.answer.Set("")
		h.open.Set(true)
		return
	}
	if h.open.Peek() {
		h.answered = h.prompt.Peek().ID
		h.open.Set(false)
	}
}

// answerSSHPrompt ends the question on screen; closing it any other way than by an answer gives up.
func (a *App) answerSSHPrompt(cancelled bool) {
	h := a.sshHosts
	prompt, target, answer := h.prompt.Peek(), h.targetID, h.answer.Peek()
	if prompt.ID == "" || prompt.ID == h.answered {
		return
	}
	h.answered = prompt.ID
	h.answer.Set("")
	h.open.Set(false)
	go func() {
		a.sshAction("Could not sign in", func(ctx context.Context, cl *orcarpc.Client) error {
			return cl.SSHAnswerPrompt(ctx, target, prompt.ID, answer, cancelled)
		})
	}()
}

func (a *App) renderSSHPrompt(p theme.Palette) {
	h := a.sshHosts
	submit := func() { a.answerSSHPrompt(false) }
	words := func() (title, field, ok string) {
		switch h.prompt.Get().Kind {
		case "password":
			return "SSH Password", "Password", "Connect"
		case "passphrase":
			return "SSH Key Passphrase", "Passphrase", "Unlock"
		}
		return "SSH Verification", "Response", "Continue"
	}
	uikit.Modal(h.open, p, uikit.ModalProps{
		TitleFunc:    func() string { title, _, _ := words(); return title },
		SubtitleFunc: func() string { h.prompt.Get(); return h.address },
		OkTextFunc:   func() string { _, _, ok := words(); return ok },
		OnOk:         submit,
		OnClose:      func() { a.answerSSHPrompt(true) },
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Text(func() string { return h.prompt.Get().Text }).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.Pretty(true))
			_, field, _ := words()
			uikit.Input(h.answer, p, uikit.InputProps{Label: field, Placeholder: field}).Password(true).OnSubmit(submit).AutoFocus()
			ui.Text("Kept only in memory until GOrca’s runtime ends.").Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted))
		})
	})
}

// sshAction asks this computer's runtime for something and shows the outcome.
func (a *App) sshAction(failed string, do func(context.Context, *orcarpc.Client) error) bool {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withHostOwnerClient(ctx, do)
	if err != nil {
		a.PostToast(failed + ": " + rpcErrorText(err))
	}
	a.followSSHHosts()
	return err == nil
}

func (a *App) addSSHTarget(t orcarpc.SSHTarget) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	var added *orcarpc.SSHTarget
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) (err error) {
		added, err = cl.SSHAddTarget(ctx, t)
		return err
	})
	mygo.RunOnMain(func() {
		if err != nil {
			a.settings.SSHHostRefused(false, rpcErrorText(err))
		} else {
			a.settings.SSHHostSaved()
			a.PostToast("SSH host added.")
		}
		a.invalidateSettings()
	})
	if err == nil && added != nil {
		a.connectSSHTarget(added.ID)
	}
}

func (a *App) updateSSHTarget(t orcarpc.SSHTarget) {
	ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
	defer cancel()
	err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error { return cl.SSHUpdateTarget(ctx, t) })
	mygo.RunOnMain(func() {
		if err != nil {
			a.settings.SSHHostRefused(true, rpcErrorText(err))
		} else {
			a.settings.SSHHostSaved()
			a.PostToast("SSH host updated.")
		}
		a.invalidateSettings()
	})
	a.followSSHHosts()
}

func (a *App) connectSSHTarget(id string) {
	a.sshAction("Could not connect", func(ctx context.Context, cl *orcarpc.Client) error { return cl.SSHConnect(ctx, id) })
}

func (a *App) disconnectSSHTarget(id string) {
	a.sshAction("Could not disconnect", func(ctx context.Context, cl *orcarpc.Client) error { return cl.SSHDisconnect(ctx, id) })
}

func (a *App) testSSHTarget(id string) {
	if a.settings.SSHTesting != "" {
		return
	}
	a.settings.SSHTesting = id
	a.invalidateSettings()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sshTestTimeout)
		defer cancel()
		a.followSSHHosts()
		err := a.withHostOwnerClient(ctx, func(ctx context.Context, cl *orcarpc.Client) error { return cl.SSHTest(ctx, id) })
		mygo.RunOnMain(func() {
			a.settings.SSHTesting = ""
			if err != nil {
				a.PostToast("Connection failed: " + rpcErrorText(err))
			} else {
				a.PostToast("Connection successful")
			}
			a.invalidateSettings()
		})
	}()
}

// removeSSHTarget forgets a host and the machine it became; that one's workspace is left first.
func (a *App) removeSSHTarget(id string) {
	machine := ""
	for _, t := range a.settings.SSHTargets {
		if t.ID == id {
			machine = t.MachineID
		}
	}
	remove := func() {
		go func() {
			if a.sshAction("Could not remove the SSH host", func(ctx context.Context, cl *orcarpc.Client) error { return cl.SSHRemoveTarget(ctx, id) }) {
				a.PostToast("SSH host removed.")
				a.refreshRemoteServers()
			}
		}()
	}
	if machine != "" && machine == a.settings.ActiveRemoteID {
		if a.OnActivateMachine != nil {
			a.OnActivateMachine(MachineActivation{After: remove})
		}
		return
	}
	remove()
}

// rpcErrorText is what the runtime said, without its code.
func rpcErrorText(err error) string {
	var rpcErr *orcarpc.RPCError
	if errors.As(err, &rpcErr) {
		return rpcErr.Message
	}
	return err.Error()
}
