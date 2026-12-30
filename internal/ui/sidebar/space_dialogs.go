package sidebar

import (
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
