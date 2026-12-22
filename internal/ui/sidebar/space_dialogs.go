package sidebar

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// renderRenameDialog asks for a Space's new name.
func (v *view) renderRenameDialog() {
	st, p := v.s, v.p
	commit := func() (string, bool) {
		st.Rev.Track()
		return renameCommit(st.renameTarget.current, st.renameName.Get())
	}
	submit := func() {
		name, ok := renameCommit(st.renameTarget.current, st.renameName.Peek())
		t := st.renameTarget
		if !ok || t.id == "" || !st.renameOpen.Peek() {
			return
		}
		if v.cb.OnRenameWorkspace != nil {
			v.cb.OnRenameWorkspace(t.machine, t.id, name)
		}
		st.renameOpen.Set(false)
	}
	uikit.Modal(st.renameOpen, p, uikit.ModalProps{
		TitleFunc:    track(v, func() string { return st.renameTarget.title }),
		SubtitleFunc: track(v, func() string { return st.renameTarget.current }),
		Width:        380,
		OkText:       "Rename",
		OkDisabled:   func() bool { _, ok := commit(); return !ok },
		OnOk:         submit,
	}, func() {
		uikit.Input(st.renameName, p, uikit.InputProps{Label: "Name", Placeholder: st.renameTarget.current}).OnSubmit(submit)
	})
}

// removeTexts words the question for what a Remove action takes away.
func removeTexts(t removeTarget) (title, body string) {
	switch t.kind {
	case removeProject:
		return "Remove Project", "“" + t.name + "” is removed from the project list on every machine that shares this profile. Its files stay on disk."
	case removeWorktree:
		return "Remove Worktree", "This runs git worktree remove and deletes the folder " + t.path + ". Git refuses if it has uncommitted changes."
	case removeWorkspace:
		return "Remove Workspace", "“" + t.name + "” is removed from the sidebar. Its files stay on disk."
	}
	return "", ""
}

// renderRemoveDialog asks before a Remove menu action runs.
func (v *view) renderRemoveDialog() {
	st, p := v.s, v.p
	title := track(v, func() string { title, _ := removeTexts(st.removeTarget); return title })
	uikit.Modal(st.removeOpen, p, uikit.ModalProps{
		TitleFunc:    title,
		SubtitleFunc: track(v, func() string { return st.removeTarget.name }),
		Width:        420,
		OkTextFunc:   title,
		DangerOk:     true,
		OnOk: func() {
			t := st.removeTarget
			if !st.removeOpen.Peek() {
				return // pressed again as it fades out
			}
			st.removeOpen.Set(false)
			switch t.kind {
			case removeProject:
				if v.cb.OnRemoveProject != nil {
					v.cb.OnRemoveProject(t.machine, t.id)
				}
			case removeWorktree, removeWorkspace:
				if v.cb.OnRemoveWorktree != nil {
					v.cb.OnRemoveWorktree(t.machine, t.id)
				}
			}
		},
	}, func() {
		ui.Text(track(v, func() string { _, body := removeTexts(st.removeTarget); return body })).
			Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextSecondary))
	})
}

func (v *view) renderNewSpaceDialog() {
	st, p := v.s, v.p
	pending := track(v, func() bool { return st.createPending })
	gitProject := track(v, func() bool { return st.newSpaceProject.Kind == "git" })
	isGit := func() bool { return gitProject() && st.newSpaceMode.Get() == 1 }
	submit := func() {
		project, name := st.newSpaceProject, strings.TrimSpace(st.newSpaceName.Peek())
		if name == "" || !st.newSpaceOpen.Peek() || st.createPending || v.cb.OnCreateSpace == nil {
			return
		}
		gitWorktree, base := ui.Untrack(isGit), ""
		if gitWorktree {
			base = strings.TrimSpace(st.newSpaceBase.Peek())
		}
		draft := st.draftID
		st.createPending, st.createError = true, ""
		st.Rev.Touch()
		v.cb.OnCreateSpace(project.ID, name, base, gitWorktree, func(err error) bool {
			if st.draftID != draft || !st.createPending {
				return false
			}
			if err != nil {
				st.createPending = false
				st.createError = err.Error()
				st.Rev.Touch()
			} else {
				st.CloseNewSpace()
			}
			return true
		})
	}
	uikit.Modal(st.newSpaceOpen, p, uikit.ModalProps{
		Title: "New workspace", SubtitleFunc: track(v, func() string { return ProjectLabel(st.newSpaceProject) }), Width: 460,
		OkTextFunc: func() string {
			if pending() {
				return "Creating…"
			}
			return "Create workspace"
		},
		OkDisabled: func() bool { return strings.TrimSpace(st.newSpaceName.Get()) == "" || pending() },
		OnOk:       submit, OnClose: st.CloseNewSpace,
	}, func() {
		ui.Show(pending, func() {
			ui.Text(func() string { return "Creating " + strings.TrimSpace(st.newSpaceName.Get()) + "…" }).Style(style.FontSize(theme.FontSM), style.TextColor(p.TextSecondary))
		}, func() {
			failure := track(v, func() string { return st.createError })
			ui.Show(func() bool { return failure() != "" }, func() {
				ui.Text(failure).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger))
			})
			ui.Show(gitProject, func() {
				uikit.Segmented(st.newSpaceMode, []string{"Shared folder", "Git worktree"}, p, uikit.SegmentedProps{Block: true})
			})
			v.newSpaceNameField(isGit, submit)
			ui.Show(isGit, func() { v.newSpaceBaseField(submit) })
		})
	})
}

func (v *view) newSpaceNameField(isGit func() bool, submit func()) {
	st, p := v.s, v.p
	// uikit.Field's hint is fixed, and the field must keep its focus as the
	// hint changes with the kind of workspace.
	uikit.Field("Name", "", nil, p, func() {
		uikit.Input(st.newSpaceName, p, uikit.InputProps{Label: "Workspace name", Placeholder: "Workspace name"}).OnSubmit(submit)
		ui.Text(track(v, func() string {
			switch {
			case isGit():
				return "Use a separate checkout. An existing local branch with this name will be reused."
			case st.newSpaceProject.Kind == "folder":
				return "This folder has no Git checkout. Workspaces share files and keep separate tabs and terminals."
			}
			return "Use the same files with separate tabs and terminals."
		})).Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.Pretty(true))
	})
}

func (v *view) newSpaceBaseField(submit func()) {
	st, p := v.s, v.p
	branches := func() []string {
		st.Rev.Track()
		return append([]string(nil), st.baseBranches...)
	}
	uikit.Field("Base branch (optional)", "Leave blank to start a new branch from the current checkout.", nil, p, func() {
		ui.Row().Style(fillWidth, style.Gap(4), style.Align(style.Center)).Children(func() {
			ui.Column().Style(grow).Children(func() {
				uikit.Input(st.newSpaceBase, p, uikit.InputProps{Label: "Base branch", Placeholder: "HEAD"}).OnSubmit(submit)
			})
			ui.Show(func() bool { return len(branches()) > 0 }, func() {
				btn := uikit.ActionIcon(icons.ChevronDown, p, uikit.ActionIconProps{Title: "Choose base branch", BoxSize: 26, GlyphSize: 14})
				btn.OnClick(func() { st.branchMenu.Set(!st.branchMenu.Peek()) })
				ui.PopoverBase(btn, st.branchMenu, func(panel ui.Element) {
					uikit.StyleMenuPopup(panel, 240, p)
					ui.ScrollView().Style(fillWidth, style.MaxHeight(220)).Children(func() {
						ui.For(branches, func(b string) string { return b }, func(branch string) {
							scopeRow(branch, branch, icons.Branch, func() bool { return st.newSpaceBase.Get() == branch }, false, p).OnClick(func() {
								st.newSpaceBase.Set(branch)
								st.branchMenu.Set(false)
							})
						})
					})
				})
			})
		})
	})
}
