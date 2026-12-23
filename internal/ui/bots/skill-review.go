package bots

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// skillReviewDialog is one open review (or unlink confirmation) of a project's skills. Nothing
// reaches the bot until the owner approves the exact text shown.
type skillReviewDialog struct {
	repo                    SkillProjectView
	review                  *SkillProjectReview
	err                     string
	loading, saving, unlink bool
}

func reviewStatusText(status string) string {
	switch status {
	case "approved":
		return "Approved"
	case "needsReview":
		return "Needs review"
	case "unavailable":
		return "Skills can't be read"
	}
	return ""
}

// skillProjects lists the projects whose skills can be linked to the bot. A project's skills
// reach the bot only after the owner reviewed them; the bound project is one such source.
func (v *view) skillProjects() {
	prefs := v.prefs()
	if v.cb.OnReviewSkillProject == nil || v.cb.OnChangeSkillProject == nil {
		return
	}
	v.loadSkillScan()
	v.remade(func() string {
		scan := prefs.scan
		if scan == nil {
			return ""
		}
		b := ui.Untrack(v.bot)
		return fmt.Sprint(scan.loading, scan.loaded, scan.err, scan.data, b.ProjectID)
	}, v.skillProjectList)
	v.skillReview()
}

func (v *view) skillProjectList() {
	scan, b := v.prefs().scan, ui.Untrack(v.bot)
	if scan == nil {
		return
	}
	v.inset("Project skills", func() {
		switch {
		case scan.loading && !scan.loaded:
			v.panelNote("Loading projects…")
			return
		case scan.err != nil && !scan.loaded:
			v.panelNote(scan.err.Error())
			return
		case len(scan.data.Available)+len(scan.data.Projects) == 0:
			v.panelNote("No projects are registered on this computer yet.")
			return
		}
		linked := make(map[string]bool, len(scan.data.Projects))
		row := func(repo SkillProjectView, isLinked bool) {
			linked[repo.RepoID] = true
			detail := reviewStatusText(repo.ReviewStatus)
			if repo.RepoID == b.ProjectID || repo.Bound {
				if detail != "" {
					detail += " · "
				}
				detail += "Bound project · its skills load only after you review them"
			}
			uikit.SettingRow(repo.Name, detail, nil, v.p, func() {
				if repo.Status == "local" {
					v.action("skill-review-"+repo.RepoID, "Review", nil, func() { v.startSkillReview(scan, repo) })
				}
				if isLinked {
					v.action("skill-unlink-"+repo.RepoID, "Unlink", nil, func() { scan.review = &skillReviewDialog{repo: repo, unlink: true} })
				}
			})
		}
		for _, repo := range scan.data.Projects {
			row(repo, true)
		}
		for _, repo := range scan.data.Available {
			if !linked[repo.RepoID] {
				row(repo, false)
			}
		}
	})
}

func (v *view) startSkillReview(scan *skillScan, repo SkillProjectView) {
	dialog := &skillReviewDialog{repo: repo, loading: true}
	scan.review = dialog
	v.cb.OnReviewSkillProject(ui.Untrack(v.bot), repo.RepoID, func(review *SkillProjectReview, err error) {
		v.change(func() {
			dialog.loading = false
			switch {
			case err != nil:
				dialog.err = err.Error()
			case review == nil || review.RepoID != repo.RepoID:
				dialog.err = "The host did not return a review for this project."
			default:
				dialog.review = review
			}
		})
	})
}

// skillReview is the dialog showing the exact text the owner approves, or an unlink to confirm.
func (v *view) skillReview() {
	prefs, p := v.prefs(), v.p
	current := func() *skillReviewDialog {
		if prefs.scan == nil {
			return nil
		}
		return prefs.scan.review
	}
	open := rx.Mirror(v.read(func() bool { return current() != nil }))
	label := v.read(func() string {
		if d := current(); d != nil && d.unlink {
			return "Unlink project"
		}
		return "Approve skills"
	})
	uikit.Modal(open, p, uikit.ModalProps{
		TitleFunc: v.read(func() string {
			if d := current(); d != nil {
				return "Project skills: " + d.repo.Name
			}
			return "Project skills"
		}),
		Width:      680,
		OkTextFunc: label,
		OkDisabled: v.read(func() bool {
			d := current()
			return d == nil || d.saving || d.loading || !d.ready()
		}),
		OnOk: func() { v.change(func() { v.applySkillReview(current()) }) },
		OnClose: func() {
			v.change(func() {
				if d := current(); d != nil && !d.saving {
					prefs.scan.review = nil
				}
			})
			// A change being saved keeps its dialog up.
			open.Set(current() != nil)
		},
	}, func() {
		v.remade(func() string {
			if d := current(); d != nil {
				return fmt.Sprint(d.loading, d.unlink, d.err, d.review)
			}
			return ""
		}, func() { v.skillReviewBody(current()) })
	})
}

// ready tells whether there is something to approve.
func (d *skillReviewDialog) ready() bool {
	return d.unlink || d.review != nil && d.review.Digest != "" && len(d.review.Skills) > 0
}

func (v *view) skillReviewBody(dialog *skillReviewDialog) {
	p := v.p
	if dialog == nil {
		return
	}
	text := func(line string, color style.Color) ui.Element {
		return ui.Text(line).Style(style.FontSize(theme.FontSM), style.TextColor(color))
	}
	switch {
	case dialog.unlink:
		text("Stop including this project's skills in future turns? Existing chat history will not change.", p.TextSecondary)
	case dialog.loading:
		text("Reading skills…", p.TextMuted)
	case dialog.review != nil:
		text("Review the exact text below. Only these skill bodies will be included. Changes require another review; project settings, hooks, scripts and other files are not loaded.", p.TextSecondary)
		for _, skill := range dialog.review.Skills {
			text(skill.Name+" · "+skill.Path, p.TextPrimary).Style(medium)
			text(skill.Body, p.TextPrimary)
		}
		if len(dialog.review.Skills) == 0 {
			text("No eligible skills were found.", p.TextMuted)
		}
		for _, skipped := range dialog.review.Skipped {
			text("Skipped: "+skipped, p.TextMuted).Style(style.FontSize(theme.FontXS))
		}
	}
	if dialog.err != "" {
		text(dialog.err, p.Danger)
	}
}

func (v *view) applySkillReview(dialog *skillReviewDialog) {
	if dialog == nil || dialog.saving || dialog.loading || !dialog.ready() {
		return
	}
	scan := v.prefs().scan
	dialog.saving, dialog.err = true, ""
	digest := ""
	if !dialog.unlink {
		digest = dialog.review.Digest
	}
	v.cb.OnChangeSkillProject(ui.Untrack(v.bot), dialog.repo.RepoID, digest, func(err error) {
		v.change(func() {
			dialog.saving = false
			if err != nil {
				dialog.err = err.Error()
				return
			}
			if scan.review == dialog {
				scan.review = nil
			}
			v.ensureSkillScan(true)
		})
	})
}
