package orcadserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/sshhost"
)

// sshReconnectDelays are the pauses before each try to get a dropped connection back.
var sshReconnectDelays = []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 5 * time.Second, 10 * time.Second, 10 * time.Second, 10 * time.Second, 30 * time.Second, 30 * time.Second, time.Minute, time.Minute, time.Minute}

// sshPromptTimeout is how long a sign-in waits for the user's answer.
const sshPromptTimeout = 3 * time.Minute

// sshHosts keeps the connections to the saved SSH hosts. A connected host is a saved machine
// like any other, reached through a tunnel on this computer's loopback.
type sshHosts struct {
	s       *runtimeServer
	servers sshhost.Servers

	saving sync.Mutex // held over a change of the saved hosts

	mu    sync.Mutex
	ctx   context.Context // nil before start and after stop
	hosts map[string]*sshHost
	work  sync.WaitGroup
}

// sshHost is what is known of one host while this runtime runs. sshHosts.mu guards it.
type sshHost struct {
	status, phase, err, notice string
	progress                   int
	prompt                     *orcarpc.SSHPrompt
	answer                     chan sshAnswer
	secrets                    sshhost.Secrets
	// attempt is the connection, or the way to one; nil when none is wanted.
	attempt *sshAttempt
}

type sshAnswer struct {
	text string
	ok   bool
}

type sshAttempt struct {
	cancel  context.CancelFunc
	settled chan struct{} // closed when it first connected or failed
	ended   chan struct{}
	once    sync.Once
}

func (a *sshAttempt) settle() { a.once.Do(func() { close(a.settled) }) }

func newSSHHosts(s *runtimeServer) *sshHosts {
	return &sshHosts{s: s, servers: sshhost.Servers{Dir: filepath.Join(s.root, "ssh-servers")}, hosts: map[string]*sshHost{}}
}

// start connects the hosts that were connected when the runtime last ended.
func (h *sshHosts) start(ctx context.Context) {
	h.mu.Lock()
	h.ctx = ctx
	h.mu.Unlock()
	for _, t := range h.s.loadSSHDomain(ctx).Targets {
		if t.KeepConnected && t.Reconnects() {
			_, _ = h.connect(t.ID, false)
		}
	}
}

func (h *sshHosts) stop() {
	h.mu.Lock()
	h.ctx = nil
	for _, host := range h.hosts {
		if host.attempt != nil {
			host.attempt.cancel()
		}
	}
	h.mu.Unlock()
	h.work.Wait()
}

func (h *sshHosts) host(id string) *sshHost {
	host := h.hosts[id]
	if host == nil {
		host = &sshHost{status: orcarpc.SSHDisconnected}
		h.hosts[id] = host
	}
	return host
}

// describe adds to a saved host how its connection does.
func (h *sshHosts) describe(t orcarpc.SSHTarget) orcarpc.SSHTarget {
	h.mu.Lock()
	defer h.mu.Unlock()
	t.ConnectionStatus = orcarpc.SSHDisconnected
	if host := h.hosts[t.ID]; host != nil {
		t.ConnectionStatus, t.Phase, t.Progress, t.Error, t.Notice, t.Prompt = host.status, host.phase, host.progress, host.err, host.notice, host.prompt
	}
	t.Connected = t.ConnectionStatus == orcarpc.SSHConnected
	return t
}

func (h *sshHosts) set(id string, change func(*sshHost)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change(h.host(id))
}

// change edits one saved host.
func (h *sshHosts) change(id string, edit func(*savedSSHTarget)) error {
	// The answer of a host is worth keeping though the request that wanted it is gone.
	ctx := context.Background()
	h.saving.Lock()
	defer h.saving.Unlock()
	dom := h.s.loadSSHDomain(ctx)
	i := slices.IndexFunc(dom.Targets, func(t savedSSHTarget) bool { return t.ID == id })
	if i < 0 {
		return errors.New("SSH host not found")
	}
	edit(&dom.Targets[i])
	if rpcErr := h.s.saveSSHDomain(ctx, dom); rpcErr != nil {
		return rpcErr
	}
	return nil
}

func (h *sshHosts) saved(id string) (savedSSHTarget, bool) {
	for _, t := range h.s.loadSSHDomain(context.Background()).Targets {
		if t.ID == id {
			return t, true
		}
	}
	return savedSSHTarget{}, false
}

// connect begins to connect a host, or finds the attempt under way. Only an interactive one asks
// the user for what ssh wants to know.
func (h *sshHosts) connect(id string, interactive bool) (*sshAttempt, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx == nil {
		return nil, errors.New("the runtime is closing")
	}
	host := h.host(id)
	if host.attempt != nil {
		if !interactive || host.status != orcarpc.SSHReconnecting {
			return host.attempt, nil
		}
		// The user does not wait for the next try.
		host.attempt.cancel()
	}
	previous := host.attempt
	ctx, cancel := context.WithCancel(h.ctx)
	attempt := &sshAttempt{cancel: cancel, settled: make(chan struct{}), ended: make(chan struct{})}
	host.attempt = attempt
	host.status, host.phase, host.err, host.notice = orcarpc.SSHConnecting, orcarpc.SSHPhaseConnecting, "", ""
	h.work.Go(func() {
		defer cancel()
		defer close(attempt.ended)
		defer attempt.settle()
		if previous != nil {
			<-previous.ended
		}
		h.keep(ctx, id, attempt, interactive)
	})
	return attempt, nil
}

// keep connects a host and gets the connection back when it drops, until ctx ends or that fails.
func (h *sshHosts) keep(ctx context.Context, id string, attempt *sshAttempt, interactive bool) {
	finish := func(status, text string) {
		h.set(id, func(host *sshHost) {
			if host.attempt == attempt {
				host.attempt, host.status, host.phase, host.err, host.notice = nil, status, "", text, ""
			}
		})
	}
	connected, tries := false, 0
	for {
		session, err := h.open(ctx, id, interactive && !connected)
		if err == nil {
			connected, tries = true, 0
			attempt.settle()
			select {
			case <-ctx.Done():
			case <-session.Done():
				err = session.Err()
			}
			session.Close()
		}
		if ctx.Err() != nil {
			finish(orcarpc.SSHDisconnected, "")
			return
		}
		failure := sshhost.AsFailure(err)
		switch {
		case failure.Auth:
			finish(orcarpc.SSHAuthFailed, failure.Text)
			return
		case failure.Permanent || interactive && !connected:
			finish(orcarpc.SSHError, failure.Text)
			return
		case tries == len(sshReconnectDelays):
			finish(orcarpc.SSHReconnectionFailed, failure.Text)
			return
		}
		h.set(id, func(host *sshHost) {
			if host.attempt == attempt {
				host.status, host.phase, host.err = orcarpc.SSHReconnecting, "", failure.Text
			}
		})
		attempt.settle()
		select {
		case <-ctx.Done():
		case <-time.After(sshReconnectDelays[tries]):
		}
		tries++
	}
}

// open signs in, sees to the server and to its place among the saved machines.
func (h *sshHosts) open(ctx context.Context, id string, interactive bool) (*sshhost.Session, error) {
	t, ok := h.saved(id)
	if !ok {
		return nil, &sshhost.Failure{Text: "This SSH host was removed.", Permanent: true}
	}
	phase := func(name string, percent int) {
		h.set(id, func(host *sshHost) { host.phase, host.progress = name, percent })
	}
	// The host may answer from another port than the one the tunnel was made for: once then again.
	for try := 0; ; try++ {
		if err := h.choosePorts(&t); err != nil {
			return nil, err
		}
		phase(orcarpc.SSHPhaseConnecting, 0)
		session, err := sshhost.Open(ctx, t.SSHTarget, h.asker(id, interactive), t.LocalPort, t.RemotePort)
		if err != nil {
			return nil, err
		}
		device := h.pairedDevice(t.MachineID)
		served, err := session.Deploy(ctx, &h.servers, t.RemotePort, device, sshhost.Steps{
			Deploying: func(percent int) { phase(orcarpc.SSHPhaseDeploying, percent) },
			Starting:  func() { phase(orcarpc.SSHPhaseStarting, 0) },
		})
		if err != nil {
			session.Close()
			return nil, err
		}
		if served.Port != t.RemotePort {
			session.Close()
			if try == 2 {
				return nil, errors.New("GOrca’s server on the host keeps changing its port")
			}
			t.RemotePort = served.Port
			if err := h.change(id, func(saved *savedSSHTarget) { saved.RemotePort = served.Port }); err != nil {
				return nil, err
			}
			continue
		}
		phase(orcarpc.SSHPhasePairing, 0)
		machine, err := h.machine(ctx, t, served.Link)
		if err != nil {
			session.Close()
			return nil, err
		}
		if err := h.change(id, func(saved *savedSSHTarget) { saved.MachineID, saved.KeepConnected = machine, true }); err != nil {
			session.Close()
			return nil, err
		}
		h.set(id, func(host *sshHost) {
			host.status, host.phase, host.err, host.notice = orcarpc.SSHConnected, "", "", ""
			if served.UpdateWaiting != "" {
				host.notice = "An older GOrca server keeps running on this host: " + served.UpdateWaiting + " Connect again later to update it."
			}
		})
		return session, nil
	}
}

func (h *sshHosts) asker(id string, interactive bool) sshhost.AskFunc {
	h.mu.Lock()
	secrets := &h.host(id).secrets
	h.mu.Unlock()
	if !interactive {
		return secrets.Asker(nil)
	}
	return secrets.Asker(func(ctx context.Context, prompt orcarpc.SSHPrompt) (string, bool) {
		answer := make(chan sshAnswer, 1)
		h.set(id, func(host *sshHost) { host.prompt, host.answer = &prompt, answer })
		defer h.set(id, func(host *sshHost) {
			if host.prompt != nil && host.prompt.ID == prompt.ID {
				host.prompt, host.answer = nil, nil
			}
		})
		select {
		case a := <-answer:
			return a.text, a.ok
		case <-ctx.Done():
		case <-time.After(sshPromptTimeout):
		}
		return "", false
	})
}

// answerPrompt gives the user's answer to the prompt they saw. Giving up ends the attempt.
func (h *sshHosts) answerPrompt(id, promptID, text string, ok bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	host := h.hosts[id]
	if host == nil || host.prompt == nil || host.prompt.ID != promptID {
		return errors.New("This sign-in is no longer waiting for an answer.")
	}
	host.answer <- sshAnswer{text: text, ok: ok}
	host.prompt, host.answer = nil, nil
	if !ok && host.attempt != nil {
		host.attempt.cancel()
	}
	return nil
}

// disconnect ends a host's connection and waits for its end. With forget, it is not connected
// again when the runtime starts, and its remembered password is dropped.
func (h *sshHosts) disconnect(id string, forget bool) {
	h.mu.Lock()
	host := h.host(id)
	attempt := host.attempt
	if attempt != nil {
		attempt.cancel()
	} else {
		host.status, host.err, host.notice = orcarpc.SSHDisconnected, "", ""
	}
	h.mu.Unlock()
	if attempt != nil {
		<-attempt.ended
	}
	if forget {
		host.secrets.Forget()
		_ = h.change(id, func(t *savedSSHTarget) { t.KeepConnected = false })
	}
}

// remove ends a host's connection and forgets the machine it became.
func (h *sshHosts) remove(t savedSSHTarget) {
	h.disconnect(t.ID, true)
	h.mu.Lock()
	delete(h.hosts, t.ID)
	h.mu.Unlock()
	if t.MachineID != "" {
		_ = orcarpc.ForgetSavedRemote(h.s.root, t.MachineID)
	}
}

// test signs in to a host and out again.
func (h *sshHosts) test(ctx context.Context, t orcarpc.SSHTarget) error {
	session, err := sshhost.Open(ctx, t, h.asker(t.ID, true), 0, 0)
	if err != nil {
		return err
	}
	session.Close()
	return nil
}

// choosePorts gives a host the port its tunnel has on this computer, which stays the same as long
// as it is free, and the port to prefer on the host.
func (h *sshHosts) choosePorts(t *savedSSHTarget) error {
	local, remote := t.LocalPort, t.RemotePort
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(local)))
	if err != nil && local != 0 {
		listener, err = net.Listen("tcp4", "127.0.0.1:0")
	}
	if err != nil {
		return err
	}
	t.LocalPort = listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	if t.RemotePort == 0 {
		t.RemotePort = 41000 + rand.IntN(8000)
	}
	if t.LocalPort == local && t.RemotePort == remote {
		return nil
	}
	if t.LocalPort != local && h.pairedDevice(t.MachineID) != "" {
		if err := orcarpc.SetSavedRemoteEndpoint(h.s.root, t.MachineID, tunnelEndpoint(t.LocalPort)); err != nil {
			return err
		}
	}
	return h.change(t.ID, func(saved *savedSSHTarget) { saved.LocalPort, saved.RemotePort = t.LocalPort, t.RemotePort })
}

func tunnelEndpoint(port int) string { return fmt.Sprintf("ws://127.0.0.1:%d", port) }

func (h *sshHosts) resolve(machineID string) (orcarpc.ResolvedRemoteEnvironment, error) {
	catalog, err := orcarpc.ReadSavedRemoteCatalog(h.s.root)
	if err != nil {
		return orcarpc.ResolvedRemoteEnvironment{}, err
	}
	return catalog.Resolve(machineID)
}

// pairedDevice is what the host knows this computer as, or "" when they are not paired.
func (h *sshHosts) pairedDevice(machineID string) string {
	if machineID == "" {
		return ""
	}
	saved, err := h.resolve(machineID)
	if err != nil {
		return ""
	}
	return saved.PairedDeviceID
}

// machine returns the saved machine a host is, after a try that it answers through the tunnel. A link
// means the two are not paired, or no longer.
func (h *sshHosts) machine(ctx context.Context, t savedSSHTarget, link string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	unreachable := func(err error) error {
		return fmt.Errorf("Signed in, but GOrca’s server on the host did not answer through the tunnel. Check that sshd on the host allows TCP forwarding. (%w)", err)
	}
	if link == "" {
		saved, err := h.resolve(t.MachineID)
		if err != nil {
			return "", err
		}
		ws := orcarpc.NewWSClient(orcarpc.WSClientConfig{Endpoint: saved.URL, DeviceToken: saved.DeviceToken, PinnedDesktopPub: saved.PinnedDesktopPub})
		defer ws.Close()
		if err := ws.Connect(ctx); err != nil {
			return "", unreachable(err)
		}
		return t.MachineID, nil
	}
	if t.MachineID != "" {
		_ = orcarpc.ForgetSavedRemote(h.s.root, t.MachineID)
	}
	name := t.Label
	for n := 1; ; n++ {
		saved, err := orcarpc.AddTunneledRemote(ctx, h.s.root, link, name, tunnelEndpoint(t.LocalPort))
		var already *orcarpc.RemoteAlreadySavedError
		switch {
		case errors.As(err, &already):
			for _, other := range h.s.loadSSHDomain(ctx).Targets {
				if other.ID != t.ID && other.MachineID == already.ID {
					return "", &sshhost.Failure{Text: "This host is already added as " + other.Label + ".", Permanent: true}
				}
			}
			// Left from a pairing that was not finished.
			if err := orcarpc.ForgetSavedRemote(h.s.root, already.ID); err != nil {
				return "", err
			}
			if n > 3 {
				return "", err
			}
		case errors.Is(err, orcarpc.ErrRemoteNameTaken) && n < 20:
			name = t.Label + " (SSH)"
			if n > 1 {
				name = fmt.Sprintf("%s (SSH %d)", t.Label, n)
			}
		case err != nil && saved.ID == "":
			return "", unreachable(err)
		case err != nil:
			_ = orcarpc.ForgetSavedRemote(h.s.root, saved.ID)
			return "", err
		default:
			return saved.ID, nil
		}
	}
}

// findSSHTarget is the saved host a caller names by its ID, label or address.
func findSSHTarget(dom persistedSSHDomain, names ...string) (savedSSHTarget, bool) {
	name := cmp.Or(names...)
	for _, by := range []func(savedSSHTarget) string{
		func(t savedSSHTarget) string { return t.ID }, func(t savedSSHTarget) string { return t.Label }, func(t savedSSHTarget) string { return t.Host },
	} {
		for _, t := range dom.Targets {
			if name != "" && by(t) == name {
				return t, true
			}
		}
	}
	return savedSSHTarget{}, false
}
