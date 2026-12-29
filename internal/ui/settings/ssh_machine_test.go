package settings

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestSSHHostRowTellsAndSteersTheConnection(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabHosts
	s.SavedRemotes = []orcarpc.SavedRemoteSummary{{ID: "m1", Name: "Build box (SSH)"}}
	host := func(t orcarpc.SSHTarget) {
		t.ID, t.Label, t.Host, t.Port, t.Username, t.MachineID = "ssh", "Build box", "10.0.0.2", 2222, "dev", "m1"
		s.SSHTargets = []orcarpc.SSHTarget{t}
	}
	host(orcarpc.SSHTarget{ConnectionStatus: orcarpc.SSHDisconnected})
	did := ""
	tt := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnConnectSSH: func(id string) { did = "connect " + id }, OnDisconnectSSH: func(id string) { did = "disconnect " + id },
			OnTestSSH: func(id string) { did = "test " + id }, OnUpdateSSH: func(t orcarpc.SSHTarget) { did = "update " + t.ID + " " + t.Address() },
			OnRemoveRemote: func(string) {}, OnRemoveSSH: func(string) {},
		})
	}, 820, 720)
	refresh(s, tt)
	if !tt.HasText("SSH · dev@10.0.0.2:2222") || !tt.HasText("Disconnected") || tt.HasText("Build box (SSH)") {
		t.Fatalf("a disconnected host shows %v", tt.Texts())
	}
	click := func(label, want string) {
		t.Helper()
		if err := tt.Click(label); err != nil || did != want {
			t.Fatalf("%s did %q, want %q (%v)", label, did, want, err)
		}
	}
	click("Connect Build box", "connect ssh")
	host(orcarpc.SSHTarget{ConnectionStatus: orcarpc.SSHConnecting, Phase: orcarpc.SSHPhaseDeploying, Progress: 42})
	refresh(s, tt)
	if !tt.HasText("Setting up GOrca on the host… 42%") {
		t.Fatalf("a host being set up shows %v", tt.Texts())
	}
	saveSettingsSnapshot(t, "ssh-setting-up", tt)
	click("Cancel Build box", "disconnect ssh")
	host(orcarpc.SSHTarget{ConnectionStatus: orcarpc.SSHAuthFailed, Error: "Check the key."})
	refresh(s, tt)
	if !tt.HasText("Auth failed") || !tt.HasText("Check the key.") {
		t.Fatalf("a refused host shows %v", tt.Texts())
	}
	saveSettingsSnapshot(t, "ssh-auth-failed", tt)
	host(orcarpc.SSHTarget{ConnectionStatus: orcarpc.SSHConnected, Connected: true})
	refresh(s, tt)
	click("Disconnect Build box", "disconnect ssh")
	if err := tt.Click("More actions for Build box"); err != nil {
		t.Fatal(err)
	}
	click("Test connection", "test ssh")
	if err := tt.Click("More actions for Build box"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Edit…"); err != nil {
		t.Fatal(err)
	}
	saveSettingsSnapshot(t, "ssh-edit", tt)
	click("Save", "update ssh dev@10.0.0.2:2222")
}

func TestSSHFormShowsWhatIsWrongWhereItIsTyped(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabHosts
	s.SSHConfigHosts = []orcarpc.SSHConfigHost{{Alias: "work", Host: "10.0.0.3", Username: "me"}}
	s.BeginAddMachine()
	s.addMachineSSH.Set(true)
	var added orcarpc.SSHTarget
	tt := newTester(t, true, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnAddRemoteLink: func(string) {}, OnAddSSH: func(t orcarpc.SSHTarget) { added = t },
		})
	}, 820, 880)
	refresh(s, tt)
	if err := tt.Click("Choose from ~/.ssh/config"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("work · me@10.0.0.3"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Advanced"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Add and connect"); err != nil || added.Destination() != "work" {
		t.Fatalf("added %+v, %v", added, err)
	}
	s.SSHHostRefused(false, "That SSH host is already in GOrca.")
	refresh(s, tt)
	if !tt.HasText("That SSH host is already in GOrca.") {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}
	saveSettingsSnapshot(t, "ssh-add", tt)
	s.SSHHostSaved()
	refresh(s, tt)
	if tt.HasText("Add and connect") {
		t.Fatal("the form stayed open after the host was saved")
	}
}

func TestSSHFormReadsWhatPeopleType(t *testing.T) {
	f := newSSHForm()
	if _, ok := f.read(); ok || f.problem.Peek() != "Host or SSH config alias is required." {
		t.Fatalf("an empty host gave %q", f.problem.Peek())
	}
	f.host.Set("dev@box:2222")
	f.split()
	if f.host.Peek() != "box" || f.username.Peek() != "dev" || f.port.Peek() != "2222" {
		t.Fatalf("split to %q %q %q", f.host.Peek(), f.username.Peek(), f.port.Peek())
	}
	f.port.Set("70000")
	if _, ok := f.read(); ok || f.problem.Peek() != "Port must be between 1 and 65535." {
		t.Fatalf("a wrong port gave %q", f.problem.Peek())
	}
	f.pick(orcarpc.SSHConfigHost{Alias: "work", Host: "10.0.0.3", Username: "me"})
	if got, ok := f.read(); !ok || got.Destination() != "work" || got.Label != "work" || got.Address() != "me@10.0.0.3" || !got.Reconnects() {
		t.Fatalf("a config host gave %+v", got)
	}
}
