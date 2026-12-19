package shell

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (d *projectMembersDialog) render(c *ui.Context, p theme.Palette, submit, browse, rescan func()) {
	if d == nil || !d.open {
		return
	}
	if d.selected == nil {
		d.selected = make(map[string]bool)
	}
	if d.detached == nil {
		d.detached = make(map[string]bool)
	}

	title, subtitle, okText, danger, disabled := d.dialogPresentation()
	var submitted bool
	confirmed := uikit.Modal(c, &d.open, p, uikit.ModalProps{
		Title:      title,
		Subtitle:   subtitle,
		Width:      620,
		OkText:     okText,
		DangerOk:   danger,
		OkDisabled: disabled,
	}, func() {
		ui.Column(c).FillWidth().Gap(12).Children(func() {
			if d.errText != "" {
				uikit.Alert(c, "Could not update project", p, uikit.AlertProps{
					Tone:        uikit.ToneDanger,
					Description: d.errText,
				})
			}
			switch d.mode {
			case "initial", "add", "scan":
				d.renderRepositoryPicker(c, p, browse, rescan, &submitted)
			case "manage":
				d.renderManage(c, p, rescan)
			case "rename":
				uikit.Field(c, "Project name", "Shown in the Projects list.", "", p, func() {
					input := uikit.Input(c, &d.name, p, uikit.InputProps{
						Label:       "Project name",
						Placeholder: "Project name",
						Prefix:      icons.Folder,
					})
					submitted = submitted || input.Submitted()
				})
			case "create":
				uikit.Field(c, "Folder name", "Workspace folder created inside "+d.parent.Path+".", "", p, func() {
					input := uikit.Input(c, &d.name, p, uikit.InputProps{
						Label:       "Folder name",
						Placeholder: "new-project",
						Prefix:      icons.Folder,
					})
					submitted = submitted || input.Submitted()
				})
				uikit.Checkbox(c, &d.initGit, "Initialize a Git repository", d.busy, p)
			case "clone":
				uikit.Field(c, "Repository URL", "HTTPS or SSH clone URL.", "", p, func() {
					input := uikit.Input(c, &d.url, p, uikit.InputProps{
						Label:       "Repository URL",
						Placeholder: "https://github.com/org/repository.git",
						Prefix:      icons.Branch,
					})
					submitted = submitted || input.Submitted()
				})
				uikit.Field(c, "Folder name", "Workspace folder created inside "+d.parent.Path+".", "", p, func() {
					input := uikit.Input(c, &d.name, p, uikit.InputProps{
						Label:       "Folder name",
						Placeholder: "repository",
						Prefix:      icons.Folder,
					})
					submitted = submitted || input.Submitted()
				})
			case "detach":
				ui.Column(c).FillWidth().Gap(6).Children(func() {
					ui.Text(c, projectMemberName(d.parent)).FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
					ui.Text(c, "This removes the workspace from its parent project. Its files stay on disk.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap().Pretty()
					if d.parent.Path != "" {
						ui.Text(c, d.parent.Path).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap().Pretty()
					}
				})
			}
		})
	})

	if (confirmed || submitted) && !disabled && submit != nil {
		submit()
	}
}

func (d *projectMembersDialog) dialogPresentation() (title, subtitle, okText string, danger, disabled bool) {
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
		return "Add Workspaces", "Choose repositories or enter a folder path to add workspaces under " + subtitleParent + ".", "Add Workspaces", false, locked || (d.selectedRepositoryCount() == 0 && strings.TrimSpace(d.path) == "")
	case "scan":
		return "Scan for Repositories", "Select scanned repositories or enter a folder path to add workspaces under " + subtitleParent + ".", "Add Workspaces", false, locked || (d.selectedRepositoryCount() == 0 && strings.TrimSpace(d.path) == "")
	case "manage":
		return "Manage Workspaces", "Reorder workspaces, mark any for removal, or add an available repository. Removed workspaces keep their files on disk.", "Save Changes", false, locked
	case "rename":
		return "Rename Project", "Change the name shown in the Projects list.", "Rename", false, locked || strings.TrimSpace(d.name) == ""
	case "create":
		return "Create Workspace", "Create a workspace folder inside " + subtitleParent + ".", "Create", false, locked || strings.TrimSpace(d.name) == ""
	case "clone":
		return "Clone Repository", "Clone a repository into a workspace folder under " + subtitleParent + ".", "Clone", false, locked || strings.TrimSpace(d.name) == "" || strings.TrimSpace(d.url) == ""
	case "detach":
		return "Remove from Project", "Remove this workspace from its parent project.", "Remove from Project", true, locked
	default:
		return "Manage Project", "", "Save Changes", false, true
	}
}

func (d *projectMembersDialog) renderRepositoryPicker(c *ui.Context, p theme.Palette, browse, rescan func(), submitted *bool) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Repositories").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
		count := len(d.visibleRepositories())
		caption := pluralCount(count, "repository")
		if selected := d.selectedRepositoryCount(); selected > 0 {
			caption = strconv.Itoa(selected) + " selected · " + caption
		}
		ui.Text(c, caption).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
		if rescan != nil {
			if uikit.Button(c, "Rescan", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: d.busy, Loading: d.loading,
			}).Clicked() && !d.busy && !d.loading {
				rescan()
			}
		}
	})

	uikit.Input(c, &d.query, p, uikit.InputProps{
		Label:       "Search repositories by name or path",
		Placeholder: "Search repositories…",
		Prefix:      icons.Search,
		Clearable:   true,
		Disabled:    d.busy,
	})

	rows := d.visibleRepositories()
	ui.Scroll(c).FillWidth().Height(projectMemberListHeight(len(rows), 48, 248)).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			if d.loading && len(d.repos) == 0 {
				projectMembersEmpty(c, "Scanning for repositories…", true, p)
				return
			}
			if len(d.repos) == 0 {
				projectMembersEmpty(c, "No repositories found under this project.", false, p)
				return
			}
			if len(rows) == 0 {
				projectMembersEmpty(c, "No repositories match your search.", false, p)
				return
			}
			for _, repo := range rows {
				d.renderRepositoryChoice(c, repo, p)
			}
		})
	})

	if d.mode == "add" || d.mode == "scan" {
		uikit.Field(c, "Folder path", "Enter a repository or folder path to add it directly.", "", p, func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				input := uikit.Input(c, &d.path, p, uikit.InputProps{
					Label:       "Folder path",
					Placeholder: "/path/to/folder",
					Prefix:      icons.Folder,
					Disabled:    d.busy,
					Grow:        true,
				})
				*submitted = *submitted || input.Submitted()
				if d.canBrowse && browse != nil {
					if uikit.Button(c, "Browse…", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault, Disabled: d.busy,
					}).Clicked() && !d.busy {
						browse()
					}
				}
			})
		})
	}
}

func (d *projectMembersDialog) renderManage(c *ui.Context, p theme.Palette, rescan func()) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Workspaces").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
		ui.Text(c, pluralCount(len(d.members), "workspace")).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
	})
	if len(d.members) == 0 {
		projectMembersEmpty(c, "No workspaces in this project yet.", false, p)
	} else {
		ui.Scroll(c).FillWidth().Height(projectMemberListHeight(len(d.members), 62, 232)).Children(func() {
			ui.Column(c).FillWidth().Gap(3).Children(func() {
				for i, member := range d.members {
					d.renderMemberRow(c, i, member, p)
				}
			})
		})
	}

	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Available repositories").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Grow(1).MinWidth(0)
		ui.Text(c, pluralCount(len(d.availableRepositories()), "repository")).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine()
		if rescan != nil {
			if uikit.Button(c, "Rescan", p, uikit.ButtonProps{
				Variant: uikit.BtnDefault, Size: theme.SizeSM, Disabled: d.busy, Loading: d.loading,
			}).Clicked() && !d.busy && !d.loading {
				rescan()
			}
		}
	})
	uikit.Input(c, &d.query, p, uikit.InputProps{
		Label:       "Search available repositories by name or path",
		Placeholder: "Search available repositories…",
		Prefix:      icons.Search,
		Clearable:   true,
		Disabled:    d.busy,
	})
	rows := d.availableRepositories()
	ui.Scroll(c).FillWidth().Height(projectMemberListHeight(len(rows), 48, 200)).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			if d.loading && len(d.repos) == 0 {
				projectMembersEmpty(c, "Scanning for repositories…", true, p)
				return
			}
			if len(rows) == 0 {
				message := "No available repositories found under this project."
				if strings.TrimSpace(d.query) != "" {
					message = "No repositories match your search."
				}
				projectMembersEmpty(c, message, false, p)
				return
			}
			for _, repo := range rows {
				d.renderRepositoryChoice(c, repo, p)
			}
		})
	})
}

func (d *projectMembersDialog) renderRepositoryChoice(c *ui.Context, repo orcarpc.RepoInfo, p theme.Palette) {
	name := repo.Label()
	if name == "" {
		name = filepath.Base(repo.Path)
	}
	checked := d.selected[repo.Path]
	disabled := d.busy || repo.ProjectGroupID != "" || d.repositoryIsMember(repo)
	key := "repo-" + repo.Path
	if key == "repo-" {
		key += repo.ID + name
	}
	status := ""
	if repo.ProjectGroupID != "" {
		status = "In a project group"
	}
	if d.repositoryIsMember(repo) {
		status = "Already added"
	}
	if projectRepositoryChoice(c, p, key, name, repo.Path, &checked, status, disabled) {
		d.selected[repo.Path] = checked
	}
}

func (d *projectMembersDialog) renderMemberRow(c *ui.Context, index int, member state.Project, p theme.Palette) {
	name := projectMemberName(member)
	pending := d.detached[member.ID]
	ui.Row(c).FillWidth().MinHeight(58).Padding(8, 10).Gap(8).AlignItems(ui.Center).
		Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Text(c, name).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
				if pending {
					uikit.Tag(c, "Pending detach", p, uikit.TagProps{Tone: uikit.ToneDanger})
				}
			})
			if member.Path != "" {
				ui.Text(c, member.Path).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap().Pretty()
			}
		})
		if uikit.ActionIcon(c, icons.ChevronUp, p, uikit.ActionIconProps{
			BoxSize: 23, GlyphSize: 12, Title: "Move " + name + " up", Disabled: d.busy || index == 0,
		}).Clicked() && !d.busy && index > 0 {
			moveProjectMember(d.members, index, index-1)
		}
		if uikit.ActionIcon(c, icons.ChevronDown, p, uikit.ActionIconProps{
			BoxSize: 23, GlyphSize: 12, Title: "Move " + name + " down", Disabled: d.busy || index == len(d.members)-1,
		}).Clicked() && !d.busy && index < len(d.members)-1 {
			moveProjectMember(d.members, index, index+1)
		}
		label := "Remove"
		accessible := "Mark " + name + " for removal"
		variant := uikit.BtnDefault
		if pending {
			label, accessible, variant = "Undo", "Keep "+name+" in this project", uikit.BtnDanger
		}
		if uikit.Button(c, label, p, uikit.ButtonProps{
			Variant: variant, Size: theme.SizeSM, Disabled: d.busy, Label: accessible,
		}).Clicked() && !d.busy {
			d.detached[member.ID] = !pending
		}
	})
}

func projectRepositoryChoice(c *ui.Context, p theme.Palette, key, name, path string, checked *bool, status string, disabled bool) bool {
	label := name
	if path != "" {
		label += " — " + path
	}
	b := ui.ButtonBase(c.Key("project-member-"+key)).
		FillWidth().MinHeight(49).Padding(9, 10).Radius(theme.RadiusMD).
		Role(ui.RoleCheckBox).Label(label).Checked(*checked).Disabled(disabled).Transition(theme.ButtonTransition)
	if disabled {
		b.Opacity(0.55).Cursor(ui.CursorNotAllowed)
	} else {
		b.Cursor(ui.CursorPointer)
		if b.Hovered() || b.Focused() {
			b.Background(p.FillTertiary)
		}
	}
	b.Children(func() {
		ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			box := ui.Row(c).Size(16, 16).Radius(theme.RadiusXS).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
			if *checked {
				box.Background(p.Solid).Border(1, p.Solid).Children(func() {
					ui.Icon(c, icons.Check).Size(11, 11).TextColor(p.SolidText)
				})
			} else {
				box.Background(p.BgSurface).Border(1, p.BorderStrong)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, name).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
				if path != "" {
					ui.Text(c, path).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap().Pretty()
				}
			})
			if status != "" && disabled {
				uikit.Tag(c, status, p, uikit.TagProps{Tone: uikit.ToneNeutral})
			}
		})
	})
	if b.Clicked() && !disabled {
		*checked = !*checked
		return true
	}
	return false
}

func (d *projectMembersDialog) visibleRepositories() []orcarpc.RepoInfo {
	query := strings.ToLower(strings.TrimSpace(d.query))
	rows := make([]orcarpc.RepoInfo, 0, len(d.repos))
	for _, repo := range d.repos {
		if query == "" || strings.Contains(strings.ToLower(repo.Label()), query) || strings.Contains(strings.ToLower(repo.Path), query) {
			rows = append(rows, repo)
		}
	}
	return rows
}

func (d *projectMembersDialog) availableRepositories() []orcarpc.RepoInfo {
	query := strings.ToLower(strings.TrimSpace(d.query))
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

func projectMembersEmpty(c *ui.Context, message string, loading bool, p theme.Palette) {
	ui.Row(c).FillWidth().Height(54).PaddingX(12).Gap(8).AlignItems(ui.Center).
		Radius(theme.RadiusMD).Background(p.BgSurface).Border(1, p.BorderSubtle).Children(func() {
		if loading {
			uikit.Spinner(c, 14, p.TextMuted)
		}
		ui.Text(c, message).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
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
