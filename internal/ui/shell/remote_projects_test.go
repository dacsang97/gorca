package shell

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// remoteHost is a machine with one project, known at /root/known.
type remoteHost struct {
	mu      sync.Mutex
	repos   []map[string]any
	renamed string
	created map[string]any
	browsed []string
}

func (h *remoteHost) serve(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var p map[string]any
	_ = json.Unmarshal(req.Params, &p)
	switch req.Method {
	case "repo.list":
		return map[string]any{"repos": h.repos}, nil
	case "repo.add":
		for _, r := range h.repos {
			if r["path"] == p["path"] {
				return map[string]any{"repo": r}, nil
			}
		}
		repo := map[string]any{"id": "added", "displayName": "checkout", "path": p["path"], "kind": "git"}
		h.repos = append(h.repos, repo)
		return map[string]any{"repo": repo}, nil
	case "worktree.list":
		return map[string]any{"worktrees": []map[string]any{{"id": "added-main", "repoId": "added", "path": "/root/checkout", "isMainWorktree": true}}}, nil
	case "worktree.create":
		h.created = p
		return map[string]any{"worktree": map[string]any{"id": "space", "repoId": "added", "displayName": p["name"]}}, nil
	case "files.browseServerDir":
		h.browsed = append(h.browsed, p["path"].(string))
		if p["path"] == "/secret" {
			return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "permission_denied"}
		}
		if p["path"] == "/root/checkout" {
			return map[string]any{"path": "/root/checkout", "entries": []any{}}, nil
		}
		return map[string]any{"path": "/root", "entries": []map[string]any{{"name": "checkout", "path": "/root/checkout", "isDirectory": true, "isGitRepo": true}, {"name": "x.txt", "path": "/root/x.txt"}}}, nil
	}
	if p["displayName"] != nil || p["updates"] != nil {
		h.renamed = string(req.Params)
		return map[string]any{}, nil
	}
	return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
}

// remoteApp is an app on this computer that knows the SSH host n8n as the machine "server".
func remoteApp(t *testing.T) (app *App, host *remoteHost, ran func(what string, done func() bool), activated *MachineActivation) {
	t.Helper()
	host = &remoteHost{repos: []map[string]any{{"id": "known", "displayName": "Known", "path": "/root/known", "kind": "git"}}}
	app = NewApp(state.NewStore(nil), nil, "")
	work := make(chan func(), 64)
	app.PostUI = func(fn func()) { work <- fn }
	here := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	app.mu.Lock()
	app.client = here
	app.machineOrder = []string{"", "server"}
	app.mu.Unlock()
	app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) { return newTestLocalClient(t, host.serve), nil }
	activated = &MachineActivation{}
	app.OnActivateMachine = func(request MachineActivation) { *activated = request }
	app.settings.SSHTargets = []orcarpc.SSHTarget{{ID: "ssh-1", Label: "n8n", MachineID: "server", Connected: true}, {ID: "ssh-2", Host: "staging", Error: "refused"}}
	ran = func(what string, done func() bool) {
		t.Helper()
		late := time.After(10 * time.Second)
		for !done() {
			select {
			case fn := <-work:
				fn()
			case <-late:
				t.Fatal("timed out: " + what)
			}
		}
	}
	return app, host, ran, activated
}

// readyMachine lists id as a machine that answers.
func readyMachine(app *App, id, name string) {
	app.mu.Lock()
	app.machineCatalogs = map[string]sidebar.MachineCatalog{id: {ID: id, Name: name, Status: "Connected"}}
	app.mu.Unlock()
	app.touch()
}

func TestAddProjectOnAnotherMachineOpensItThere(t *testing.T) {
	app, host, ran, activated := remoteApp(t)
	app.addProject.show("server", "", nil)
	app.addProject.path.Set("/root/checkout")
	app.saveAddProject()
	if app.addProject.errText == "" {
		t.Fatal("a machine that is not ready was used")
	}
	readyMachine(app, "server", "n8n")
	app.saveAddProject()
	ran("adding the project", func() bool { return !app.addProject.open.Peek() })
	if activated.MachineID != "server" || activated.SpaceID != "added-main" || host.renamed != "" {
		t.Fatalf("activated %+v, renamed %q", *activated, host.renamed)
	}
}

func TestSetProjectLocationKeepsTheProjectsName(t *testing.T) {
	for _, tt := range []struct {
		dir     string
		renamed bool
	}{{"/root/checkout", true}, {"/root/known", false}} {
		app, host, ran, activated := remoteApp(t)
		readyMachine(app, "server", "n8n")
		var placed state.Project
		app.setProjectLocation("server", "Orca", func(_ string, project state.Project) { placed = project })
		app.addProject.path.Set(tt.dir)
		app.saveAddProject()
		ran("setting the location", func() bool { return placed.ID != "" })
		if placed.Path != tt.dir || (host.renamed != "") != tt.renamed || (placed.Name == "Orca") != tt.renamed {
			t.Fatalf("%s became %+v, renamed %q", tt.dir, placed, host.renamed)
		}
		if activated.MachineID != "" {
			t.Fatal("setting a location left the form for the machine")
		}
	}
}

func TestCreateSpaceOnAnotherMachine(t *testing.T) {
	app, host, ran, activated := remoteApp(t)
	finished := false
	go app.createSpace(sidebar.NewSpace{MachineID: "server", RepoID: "added", Name: "review", BaseBranch: "main", GitWorktree: true}, func(err error) bool {
		if err != nil {
			t.Error(err)
		}
		finished = true
		return true
	})
	ran("creating the workspace", func() bool { return finished })
	if host.created["name"] != "review" || activated.MachineID != "server" || activated.SpaceID != "space" {
		t.Fatalf("created %v, activated %+v", host.created, *activated)
	}
}

func TestBrowsingAnotherMachineConnectsOnce(t *testing.T) {
	app, host, _, _ := remoteApp(t)
	connect, connections := app.ConnectMachine, 0
	app.ConnectMachine = func(ctx context.Context, id string) (*orcarpc.Client, error) {
		connections++
		return connect(ctx, id)
	}
	link := newHostLink(app, "server")
	defer link.close()
	listing, err := link.list("")
	if err != nil || listing.Path != "/root" || len(listing.Folders) != 1 || !listing.Folders[0].Repo {
		t.Fatalf("listed %+v, %v", listing, err)
	}
	if _, err := link.list("/secret"); err == nil || err.Error() != "permission_denied" {
		t.Fatalf("refusal = %v", err)
	}
	if _, err := link.list("/root"); err != nil || connections != 1 || len(host.browsed) != 3 {
		t.Fatalf("%d connections, browsed %v, %v", connections, host.browsed, err)
	}
}

func TestProjectHostsJoinMachinesAndSSH(t *testing.T) {
	app, _, _, _ := remoteApp(t)
	hosts := func() []hostpicker.Host { return ui.Untrack(app.projectHosts) }
	got := hosts()
	if len(got) != 3 || !got[0].Local || got[1].Ready || !got[1].Busy || got[2].Name != "staging" || !got[2].Failed || got[2].Status != "refused" {
		t.Fatalf("hosts %+v", got)
	}
	readyMachine(app, "server", "n8n")
	got = hosts()
	if len(got) != 3 || !got[1].Ready || got[1].SSHID != "ssh-1" || got[1].MachineID != "server" {
		t.Fatalf("hosts once connected %+v", got)
	}
}

func TestAddProjectBrowsesTheHost(t *testing.T) {
	app, _, ran, _ := remoteApp(t)
	readyMachine(app, "server", "n8n")
	app.addProject.show("server", "", nil)
	tester := newAppTester(app, func() {
		app.renderAddProject(theme.Dark)
		app.hostBrowser.Render(theme.Dark)
	}, 720, 700)
	tester.Frame()
	if err := tester.Click("Browse…"); err != nil {
		t.Fatalf("%v %v", err, tester.Texts())
	}
	ran("listing the home folder", func() bool { tester.Frame(); return tester.HasText("checkout") })
	if err := tester.Click("Open folder checkout"); err != nil {
		t.Fatal(err)
	}
	ran("opening a folder", func() bool {
		tester.Frame()
		return tester.HasText("Opens as a project on this host · /root/checkout")
	})
	if err := tester.Click("Select folder"); err != nil {
		t.Fatal(err)
	}
	if got := app.addProject.path.Peek(); got != "/root/checkout" {
		t.Fatalf("path = %q", got)
	}
}

func TestReadingHostsKeepsTheMachineInUse(t *testing.T) {
	app, _, ran, _ := remoteApp(t)
	app.mu.Lock()
	app.activeMachineID = "server"
	app.mu.Unlock()
	app.settings.ActiveRemoteID = "server"
	switched := 0
	app.OnSwitchRemote = func(string) { switched++ }
	read := func() {
		done := false
		app.showSSHHosts(app.settings.SSHTargets, []string{"server"})
		app.postUI(func() { done = true })
		ran("showing the hosts", func() bool { return done })
	}
	app.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: state.RuntimeStatus{Connected: true}})
	app.Store.Drain()
	read()
	if switched != 0 {
		t.Fatal("the connected machine in use was connected again")
	}
	app.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus})
	app.Store.Drain()
	read()
	if switched != 1 {
		t.Fatal("a machine that was lost did not come back with its host")
	}
}

func TestAddProjectExpandsHome(t *testing.T) {
	app, host, ran, _ := remoteApp(t)
	readyMachine(app, "server", "n8n")
	app.addProject.show("server", "", nil)
	app.addProject.path.Set("~/checkout")
	app.saveAddProject()
	ran("adding the project", func() bool { return !app.addProject.open.Peek() })
	if got := host.repos[len(host.repos)-1]["path"]; got != "/root/checkout" {
		t.Fatalf("added %v", got)
	}
}
