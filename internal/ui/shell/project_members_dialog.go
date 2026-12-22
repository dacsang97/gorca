package shell

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (d *projectMembersDialog) render(p theme.Palette, submit, browse, rescan func()) {
	title, subtitle, _, danger, _ := d.dialogPresentation()
	disabled := func() bool { _, _, _, _, off := d.dialogPresentation(); return off }
	confirm := func() {
		if submit != nil && !disabled() {
			submit()
		}
	}
	textField := func(label, hint, placeholder string, icon *ui.SVG, value *ui.Signal[string]) {
		uikit.Field(label, hint, nil, p, func() {
			uikit.Input(value, p, uikit.InputProps{Label: label, Placeholder: placeholder, Prefix: icon}).OnSubmit(confirm)
		})
	}
	uikit.Modal(d.open, p, uikit.ModalProps{
		Title:      title,
		Subtitle:   subtitle,
		Width:      620,
		OkTextFunc: func() string { _, _, okText, _, _ := d.dialogPresentation(); return okText },
		DangerOk:   danger,
		OkDisabled: disabled,
		OnOk:       confirm,
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			errText := func() string { d.rev.Track(); return d.errText }
			ui.Show(func() bool { return errText() != "" }, func() {
				uikit.Alert("Could not update project", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: errText})
			})
			inside := "Workspace folder created inside " + d.parent.Path + "."
			switch d.mode {
			case "initial", "add", "scan":
				d.renderRepositoryPicker(p, browse, rescan, confirm)
			case "manage":
				d.renderManage(p, rescan)
			case "rename":
				textField("Project name", "Shown in the Projects list.", "Project name", icons.Folder, d.name)
			case "create":
				textField("Folder name", inside, "new-project", icons.Folder, d.name)
				uikit.Checkbox(d.initGit, "Initialize a Git repository", d.isBusy, p, nil)
			case "clone":
				textField("Repository URL", "HTTPS or SSH clone URL.", "https://github.com/org/repository.git", icons.Branch, d.url)
				textField("Folder name", inside, "repository", icons.Folder, d.name)
			case "detach":
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
					ui.Text(projectMemberName(d.parent)).Style(s.FontSize(theme.FontBase), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
					ui.Text("This removes the workspace from its parent project. Its files stay on disk.").Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.Pretty(true))
					if d.parent.Path != "" {
						ui.Text(d.parent.Path).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.Pretty(true))
					}
				})
			}
		})
	})
}

func (d *projectMembersDialog) isBusy() bool { d.rev.Track(); return d.busy }

// dialogPresentation follows the dialog. Only okText and disabled change while it is open.
func (d *projectMembersDialog) dialogPresentation() (title, subtitle, okText string, danger, disabled bool) {
	d.rev.Track()
	subtitleParent := d.parent.Name
	if subtitleParent == "" {
		subtitleParent = projectMemberName(d.parent)
	}
	locked := d.busy || d.loading
	switch d.mode {
	case "initial":
		selected := d.selectedRepositoryCount()
		okText = "Add selected"
		if selected == 0 {
			okText = "Skip"
		}
		return "Add Workspaces", "Choose Git repositories under " + subtitleParent + " to add as workspaces. You can skip and add them later.", okText, false, locked
	case "add":
		return "Add Workspaces", "Choose repositories or enter a folder path to add workspaces under " + subtitleParent + ".", "Add Workspaces", false, locked || (d.selectedRepositoryCount() == 0 && strings.TrimSpace(d.path.Get()) == "")
	case "scan":
		return "Scan for Repositories", "Select scanned repositories or enter a folder path to add workspaces under " + subtitleParent + ".", "Add Workspaces", false, locked || (d.selectedRepositoryCount() == 0 && strings.TrimSpace(d.path.Get()) == "")
	case "manage":
		return "Manage Workspaces", "Reorder workspaces, mark any for removal, or add an available repository. Removed workspaces keep their files on disk.", "Save Changes", false, locked
	case "rename":
		return "Rename Project", "Change the name shown in the Projects list.", "Rename", false, locked || strings.TrimSpace(d.name.Get()) == ""
	case "create":
		return "Create Workspace", "Create a workspace folder inside " + subtitleParent + ".", "Create", false, locked || strings.TrimSpace(d.name.Get()) == ""
	case "clone":
		return "Clone Repository", "Clone a repository into a workspace folder under " + subtitleParent + ".", "Clone", false, locked || strings.TrimSpace(d.name.Get()) == "" || strings.TrimSpace(d.url.Get()) == ""
	case "detach":
		return "Remove from Project", "Remove this workspace from its parent project.", "Remove from Project", true, locked
	default:
		return "Manage Project", "", "Save Changes", false, true
	}
}

// repositoryHeader heads a list of repositories with its count and the button that scans again.
func (d *projectMembersDialog) repositoryHeader(title string, caption func() string, p theme.Palette, rescan func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0))
		ui.Text(caption).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.SingleLine(true))
		if rescan != nil {
			uikit.Button("Rescan", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: d.isBusy,
				Loading: func() bool { d.rev.Track(); return d.loading },
			}).OnClick(func() {
				if !d.busy && !d.loading {
					rescan()
				}
			})
		}
	})
}

// repositoryList shows rows under a search field, or what empty says when there are none.
func (d *projectMembersDialog) repositoryList(label, placeholder string, rows *ui.Memo[[]orcarpc.RepoInfo], maxHeight float32, empty func() string, p theme.Palette) {
	uikit.Input(d.query, p, uikit.InputProps{
		Label:       label,
		Placeholder: placeholder,
		Prefix:      icons.Search,
		Clearable:   true,
		Disabled:    d.isBusy,
	})
	ui.ScrollView().Style(s.Width(s.Fill), s.Height(func() float32 { return projectMemberListHeight(len(rows.Get()), 48, maxHeight) })).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			scanning := func() bool { d.rev.Track(); return d.loading && len(d.repos) == 0 }
			ui.Show(func() bool { return scanning() || len(rows.Get()) == 0 }, func() {
				ui.DynamicOn(scanning, func(loading bool) {
					if loading {
						projectMembersEmpty(rx.Const("Scanning for repositories…"), true, p)
					} else {
						projectMembersEmpty(empty, false, p)
					}
				})
			}, func() {
				ui.For(rows, func(repo orcarpc.RepoInfo) string { return repo.ID + "\x00" + repo.Path }, func(repo orcarpc.RepoInfo) { d.renderRepositoryChoice(repo, p) })
			})
		})
	})
}

func (d *projectMembersDialog) renderRepositoryPicker(p theme.Palette, browse, rescan, confirm func()) {
	rows := rx.DeriveDeep(d.visibleRepositories, &d.rev)
	d.repositoryHeader("Repositories", func() string {
		d.rev.Track()
		caption := pluralCount(len(rows.Get()), "repository")
		if selected := d.selectedRepositoryCount(); selected > 0 {
			caption = strconv.Itoa(selected) + " selected · " + caption
		}
		return caption
	}, p, rescan)
	d.repositoryList("Search repositories by name or path", "Search repositories…", rows, 248, func() string {
		if d.rev.Track(); len(d.repos) == 0 {
			return "No repositories found under this project."
		}
		return "No repositories match your search."
	}, p)

	if d.mode == "add" || d.mode == "scan" {
		uikit.Field("Folder path", "Enter a repository or folder path to add it directly.", nil, p, func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
				uikit.Input(d.path, p, uikit.InputProps{
					Label:       "Folder path",
					Placeholder: "/path/to/folder",
					Prefix:      icons.Folder,
					Disabled:    d.isBusy,
					Grow:        true,
				}).OnSubmit(confirm)
				if d.canBrowse && browse != nil {
					uikit.Button("Browse…", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Disabled: d.isBusy}).OnClick(func() {
						if !d.busy {
							browse()
						}
					})
				}
			})
		})
	}
}

func (d *projectMembersDialog) renderManage(p theme.Palette, rescan func()) {
	members := rx.DeriveDeep(func() []state.Project { return slices.Clone(d.members) }, &d.rev)
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Text("Workspaces").Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0))
		ui.Text(func() string { return pluralCount(len(members.Get()), "workspace") }).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.SingleLine(true))
	})
	ui.Show(func() bool { return len(members.Get()) == 0 }, func() {
		projectMembersEmpty(rx.Const("No workspaces in this project yet."), false, p)
	}, func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(func() float32 { return projectMemberListHeight(len(members.Get()), 62, 232) })).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(3)).Children(func() {
				ui.For(members, func(member state.Project) string { return member.ID }, func(member state.Project) { d.renderMemberRow(member, p) })
			})
		})
	})

	rows := rx.DeriveDeep(d.availableRepositories, &d.rev)
	d.repositoryHeader("Available repositories", func() string { return pluralCount(len(rows.Get()), "repository") }, p, rescan)
	d.repositoryList("Search available repositories by name or path", "Search available repositories…", rows, 200, func() string {
		if strings.TrimSpace(d.query.Get()) != "" {
			return "No repositories match your search."
		}
		return "No available repositories found under this project."
	}, p)
}

func (d *projectMembersDialog) renderRepositoryChoice(repo orcarpc.RepoInfo, p theme.Palette) {
	name := repo.Label()
	if name == "" {
		name = filepath.Base(repo.Path)
	}
	key := "repo-" + repo.Path
	if key == "repo-" {
		key += repo.ID + name
	}
	member := func() bool { d.rev.Track(); return d.repositoryIsMember(repo) }
	projectRepositoryChoice(p, repositoryChoice{
		key: key, name: name, path: repo.Path,
		checked: func() bool { d.rev.Track(); return d.selected[repo.Path] },
		status: func() string {
			switch {
			case member():
				return "Already added"
			case repo.ProjectGroupID != "":
				return "In a project group"
			}
			return ""
		},
		disabled: func() bool { return d.isBusy() || repo.ProjectGroupID != "" || member() },
		toggle: func() {
			d.selected[repo.Path] = !d.selected[repo.Path]
			d.rev.Touch()
		},
	})
}

func (d *projectMembersDialog) renderMemberRow(member state.Project, p theme.Palette) {
	name := projectMemberName(member)
	index := func() int {
		d.rev.Track()
		return slices.IndexFunc(d.members, func(m state.Project) bool { return m.ID == member.ID })
	}
	pending := func() bool { d.rev.Track(); return d.detached[member.ID] }
	move := func(by int) func() {
		return func() {
			if from := index(); !d.busy && from >= 0 {
				moveProjectMember(d.members, from, from+by)
				d.rev.Touch()
			}
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.MinHeight(58), s.Padding(8, 10), s.Gap(8), s.Align(s.Center), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(7), s.Align(s.Center)).Children(func() {
				ui.Text(name).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary), s.Grow(1), s.MinWidth(0))
				ui.Show(pending, func() { uikit.Tag("Pending detach", p, uikit.TagProps{Tone: uikit.ToneDanger}) })
			})
			if member.Path != "" {
				ui.Text(member.Path).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.Pretty(true))
			}
		})
		uikit.ActionIcon(icons.ChevronUp, p, uikit.ActionIconProps{
			BoxSize: 23, GlyphSize: 12, Title: "Move " + name + " up", Disabled: func() bool { return d.isBusy() || index() <= 0 },
		}).OnClick(move(-1))
		uikit.ActionIcon(icons.ChevronDown, p, uikit.ActionIconProps{
			BoxSize: 23, GlyphSize: 12, Title: "Move " + name + " down", Disabled: func() bool { return d.isBusy() || index() == len(d.members)-1 },
		}).OnClick(move(1))
		toggled := false
		ui.DynamicOn(pending, func(pending bool) {
			label, accessible, variant := "Remove", "Mark "+name+" for removal", uikit.BtnDefault
			if pending {
				label, accessible, variant = "Undo", "Keep "+name+" in this project", uikit.BtnDanger
			}
			b := uikit.Button(label, p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Disabled: d.isBusy, Label: accessible}).OnClick(func() {
				if !d.busy {
					toggled = true
					d.detached[member.ID] = !pending
					d.rev.Touch()
				}
			})
			if toggled {
				b.AutoFocus() // It takes the place of the button just used.
			}
		})
	})
}

type repositoryChoice struct {
	key, name, path   string
	checked, disabled func() bool
	status            func() string // Shown while the choice is disabled
	toggle            func()
}

func projectRepositoryChoice(p theme.Palette, c repositoryChoice) {
	label := c.name
	if c.path != "" {
		label += " — " + c.path
	}
	hint := s.Background(p.FillTertiary)
	ui.ButtonBase().Key("project-member-"+c.key).
		Style(s.Width(s.Fill), s.MinHeight(49), s.Padding(9, 10), s.Radius(theme.RadiusMD), s.Cursor(s.CursorPointer), theme.ButtonTransition,
			s.Hover(hint), s.Focused(hint), s.Disabled(s.Opacity(.55), s.Cursor(s.CursorNotAllowed), s.Background(s.Transparent))).
		Role(ui.RoleCheckBox).Label(label).Checked(c.checked).Disabled(c.disabled).OnClick(c.toggle).
		Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center)).Children(func() {
				ui.Row().Style(s.Width(16), s.Height(16), s.Radius(theme.RadiusXS), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center),
					s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderStrong), s.When(c.checked, s.Background(p.Solid), s.BorderColor(p.Solid))).Children(func() {
					ui.Show(c.checked, func() {
						ui.Icon(icons.Check).Style(s.Width(11), s.Height(11), s.TextColor(p.SolidText))
					})
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(c.name).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary))
					if c.path != "" {
						ui.Text(c.path).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.Pretty(true))
					}
				})
				ui.Show(func() bool { return c.status() != "" }, func() {
					uikit.Tag(c.status, p, uikit.TagProps{Tone: uikit.ToneNeutral})
				})
			})
		})
}

func (d *projectMembersDialog) visibleRepositories() []orcarpc.RepoInfo {
	query := strings.ToLower(strings.TrimSpace(d.query.Get()))
	rows := make([]orcarpc.RepoInfo, 0, len(d.repos))
	for _, repo := range d.repos {
		if query == "" || strings.Contains(strings.ToLower(repo.Label()), query) || strings.Contains(strings.ToLower(repo.Path), query) {
			rows = append(rows, repo)
		}
	}
	return rows
}

func (d *projectMembersDialog) availableRepositories() []orcarpc.RepoInfo {
	query := strings.ToLower(strings.TrimSpace(d.query.Get()))
	rows := make([]orcarpc.RepoInfo, 0, len(d.repos))
	for _, repo := range d.repos {
		if repo.ProjectGroupID != "" || d.repositoryIsMember(repo) {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(repo.Label()), query) || strings.Contains(strings.ToLower(repo.Path), query) {
			rows = append(rows, repo)
		}
	}
	return rows
}

func (d *projectMembersDialog) repositoryIsMember(repo orcarpc.RepoInfo) bool {
	for _, member := range d.members {
		if repo.ID != "" && member.ID == repo.ID {
			return true
		}
	}
	return false
}

func (d *projectMembersDialog) selectedRepositoryCount() int {
	count := 0
	for _, repo := range d.repos {
		if d.selected[repo.Path] && repo.ProjectGroupID == "" && !d.repositoryIsMember(repo) {
			count++
		}
	}
	return count
}

func projectMemberName(project state.Project) string {
	if project.Name != "" {
		return project.Name
	}
	if project.Path != "" {
		base := filepath.Base(project.Path)
		if base != "." && base != string(filepath.Separator) {
			return base
		}
		return project.Path
	}
	return project.ID
}

func projectMemberListHeight(count, rowHeight int, maxHeight float32) float32 {
	if count < 1 {
		count = 1
	}
	height := float32(count*rowHeight + max(0, count-1)*3)
	if height < 54 {
		height = 54
	}
	if height > maxHeight {
		return maxHeight
	}
	return height
}

func projectMembersEmpty(message func() string, loading bool, p theme.Palette) {
	ui.Row().Style(s.Width(s.Fill), s.Height(54), s.Padding(0, 12, 0, 12), s.Gap(8), s.Align(s.Center), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle)).Children(func() {
		if loading {
			uikit.Spinner(14, p.TextMuted)
		}
		ui.Text(message).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextMuted))
	})
}

func moveProjectMember(members []state.Project, from, to int) {
	if from < 0 || from >= len(members) || to < 0 || to >= len(members) || from == to {
		return
	}
	member := members[from]
	if from < to {
		copy(members[from:to], members[from+1:to+1])
	} else {
		copy(members[to+1:from+1], members[to:from])
	}
	members[to] = member
}

func pluralCount(count int, noun string) string {
	label := noun
	if count != 1 {
		label += "s"
	}
	return strconv.Itoa(count) + " " + label
}
