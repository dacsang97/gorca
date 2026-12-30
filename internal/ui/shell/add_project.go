package shell

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/hostbrowser"
	"github.com/dacsang97/gorca/internal/ui/hostpicker"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// addProjectWait leaves time to connect to the machine first.
const addProjectWait = 45 * time.Second

// addProjectDialog adds a folder of any machine as a project. With a project it sets where that
// one is on a machine where it is not yet.
type addProjectDialog struct {
	open *ui.Signal[bool]
	path *ui.Signal[string]

	rev       rx.Rev // Of the fields below
	machineID string
	project   string // the project whose location is set, "" to add any folder
	placed    func(machineID string, project state.Project)
	busy      bool
	errText   string
	draft     int // tells a late answer from the form open now
}

func newAddProjectDialog() *addProjectDialog {
	return &addProjectDialog{open: ui.NewSignal(false), path: ui.NewSignal("")}
}

func (d *addProjectDialog) show(machineID, project string, placed func(machineID string, project state.Project)) {
	d.draft++
	d.machineID, d.project, d.placed = machineID, project, placed
	d.busy, d.errText = false, ""
	d.path.Set("")
	d.rev.Touch()
	d.open.Set(true)
}

func (d *addProjectDialog) close() {
	d.draft++
	d.open.Set(false)
}

func (d *addProjectDialog) fail(text string) {
	d.busy, d.errText = false, text
	d.rev.Touch()
}

// openAddProject offers the folders of every machine, starting with machineID. The project opens,
// or goes to placed where that is set.
func (a *App) openAddProject(machineID string, placed func(machineID string, project state.Project)) {
	a.addProject.show(machineID, "", placed)
	a.watchProjectHosts()
}

// setProjectLocation asks where project is on a machine, and gives placed the project it becomes there.
func (a *App) setProjectLocation(machineID, project string, placed func(machineID string, project state.Project)) {
	a.addProject.show(machineID, project, placed)
}

func (a *App) renderAddProject(p theme.Palette) {
	d := a.addProject
	read := func(fn func() string) func() string { return func() string { d.rev.Track(); return fn() } }
	host := func() hostpicker.Host {
		d.rev.Track()
		h, _ := hostpicker.Find(a.projectHosts(), d.machineID)
		return h
	}
	busy := func() bool { d.rev.Track(); return d.busy }
	submit := func() { a.saveAddProject() }
	uikit.Modal(d.open, p, uikit.ModalProps{
		TitleFunc: read(func() string {
			if d.project != "" {
				return "Set project location"
			}
			return "Add project"
		}),
		SubtitleFunc: func() string {
			d.rev.Track()
			if d.project != "" {
				return "Choose where " + d.project + " is on " + host().Name + "."
			}
			return "Open a Git repository or a folder on this computer or another host."
		},
		Width: 480,
		OkTextFunc: read(func() string {
			switch {
			case d.busy:
				return "Adding…"
			case d.project != "":
				return "Set location"
			}
			return "Add project"
		}),
		OkDisabled: func() bool { return busy() || strings.TrimSpace(d.path.Get()) == "" || !host().Ready },
		OnOk:       submit,
		OnClose:    func() { d.draft++ },
	}, func() {
		ui.Show(func() bool { d.rev.Track(); return d.project == "" }, func() {
			uikit.Field("Host", "", nil, p, func() {
				hostpicker.Field(p, hostpicker.Props{
					Label: "Host", Hosts: a.projectHosts, Disabled: busy,
					Selected: read(func() string { return d.machineID }),
					OnPick: func(h hostpicker.Host) {
						if h.MachineID != d.machineID {
							d.machineID, d.errText = h.MachineID, ""
							d.path.Set("") // It was a path of the other host.
							d.rev.Touch()
						}
					},
					OnConnect: a.connectProjectHost,
					OnManage: func(add bool) {
						d.close()
						a.openMachinesSettings(add)
					},
				})
			})
		})
		uikit.Field("Folder", "", read(func() string { return d.errText }), p, func() {
			a.hostPathField(p, hostPathProps{
				label: "Folder path", placeholder: "/path/to/project", value: d.path, submit: submit,
				disabled: func() bool { return busy() || !host().Ready },
				machine:  func() string { return d.machineID },
				current:  func() func() bool { draft := d.draft; return func() bool { return d.draft == draft } },
			})
		})
	})
}

type hostPathProps struct {
	label, placeholder string
	value              *ui.Signal[string]
	disabled           func() bool
	machine            func() string
	submit             func()
	// current starts watching the form, and reports whether it is still the one open.
	current func() (still func() bool)
}

// hostPathField is a folder path of a machine, typed or picked.
func (a *App) hostPathField(p theme.Palette, props hostPathProps) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		uikit.Input(props.value, p, uikit.InputProps{Label: props.label, Placeholder: props.placeholder, Prefix: icons.Folder, Disabled: props.disabled, Grow: true}).OnSubmit(props.submit)
		uikit.Button("Browse…", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Disabled: props.disabled}).OnClick(func() {
			machineID, still := props.machine(), props.current()
			a.chooseHostFolder(machineID, strings.TrimSpace(props.value.Peek()), func(path string) {
				if still() && props.machine() == machineID {
					props.value.Set(path)
				}
			})
		})
	})
}

func (a *App) saveAddProject() {
	d := a.addProject
	dir := strings.TrimSpace(d.path.Peek())
	if dir == "" || d.busy || !d.open.Peek() {
		return
	}
	if h, ok := hostpicker.Find(ui.Untrack(a.projectHosts), d.machineID); !ok || !h.Ready {
		d.fail("Connect to the host first.")
		return
	}
	d.busy, d.errText = true, ""
	d.rev.Touch()
	draft, machineID, project := d.draft, d.machineID, d.project
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), addProjectWait)
		defer cancel()
		var repo *orcarpc.RepoInfo
		var checkout state.Worktree
		err := a.withMachineClient(ctx, machineID, func(ctx context.Context, cl *orcarpc.Client) (err error) {
			repo, checkout, err = a.placeProject(ctx, cl, dir, project)
			return err
		})
		a.postUI(func() {
			current := d.draft == draft
			if err != nil {
				if current {
					d.fail(rpcErrorText(err))
				} else {
					a.PostToast("Add project failed: " + rpcErrorText(err))
				}
				return
			}
			if a.isActiveMachine(machineID) {
				a.requestActiveCatalogRefresh()
			} else {
				a.requestMachineCatalogRefresh()
			}
			if !current {
				return // Closed meanwhile: the project is added, but nothing is opened over what the user does now.
			}
			placed := d.placed
			d.close()
			if placed != nil {
				placed(machineID, sidebarProject(*repo))
				return
			}
			a.openPlacedProject(machineID, *repo, checkout)
		})
	}()
}

// placeProject adds dir as a project of cl's host, and finds the workspace that is its folder. A
// project new to the host takes name, so that it is known as the same one on every host.
func (a *App) placeProject(ctx context.Context, cl *orcarpc.Client, dir, name string) (*orcarpc.RepoInfo, state.Worktree, error) {
	if strings.HasPrefix(dir, "~") {
		home, err := cl.BrowseServerDir(ctx, "")
		if err != nil {
			return nil, state.Worktree{}, err
		}
		dir = hostbrowser.ExpandHome(dir, home.Path)
	}
	before, err := cl.RepoList(ctx)
	if err != nil {
		return nil, state.Worktree{}, err
	}
	repo, err := cl.RepoAdd(ctx, dir)
	if err != nil {
		return nil, state.Worktree{}, err
	}
	known := slices.ContainsFunc(before, func(r orcarpc.RepoInfo) bool { return r.ID == repo.ID })
	if name != "" && !known && repo.Label() != name {
		if err := cl.RenameProject(ctx, repo.ID, name); err != nil {
			a.PostToast("The project was added, but could not be named " + name + ": " + err.Error())
		} else {
			repo.DisplayName = name
		}
	}
	var rows []state.Worktree
	if spaces, err := cl.WorktreeList(ctx); err == nil {
		for _, w := range spaces {
			rows = append(rows, sidebarSpace(w, repo.Label()))
		}
	}
	return repo, projectCheckout(rows, repo.ID, repo.Path), nil
}

// openPlacedProject shows a project just added, on the machine that holds it.
func (a *App) openPlacedProject(machineID string, repo orcarpc.RepoInfo, checkout state.Worktree) {
	show := func() {
		if a.isActiveMachine(machineID) {
			a.showAddedProject(repo, checkout)
		}
	}
	if a.isActiveMachine(machineID) {
		show()
	} else if a.OnActivateMachine != nil {
		a.OnActivateMachine(MachineActivation{MachineID: machineID, SpaceID: checkout.ID, After: show})
	}
}
