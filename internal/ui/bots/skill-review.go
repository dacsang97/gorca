package bots

import (
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

// renderSkillProjects lists the projects whose skills can be linked to the bot. A project's
// skills reach the bot only after the owner reviewed them; the bound project is one such source.
func renderSkillProjects(c *ui.Context, s *State, b Bot, cb Callbacks, note func(string)) {
	p, prefs := cb.Palette, &s.Panel.prefs
	scan := prefs.scan
	if scan == nil || cb.OnReviewSkillProject == nil || cb.OnChangeSkillProject == nil {
		return
	}
	inset(c, p, "Project skills", func() {
		switch {
		case scan.loading && !scan.loaded:
			panelNote(c, "Loading projects…", p)
			return
		case scan.err != nil && !scan.loaded:
			panelNote(c, scan.err.Error(), p)
			return
		case len(scan.data.Available)+len(scan.data.Projects) == 0:
			panelNote(c, "No projects are registered on this computer yet.", p)
			return
		}
		linked := make(map[string]bool, len(scan.data.Projects))
		startReview := func(repo SkillProjectView) {
			dialog := &skillReviewDialog{repo: repo, loading: true}
			scan.review = dialog
			cb.OnReviewSkillProject(b, repo.RepoID, func(review *SkillProjectReview, err error) {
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
		}
		row := func(repo SkillProjectView, isLinked bool) {
			linked[repo.RepoID] = true
			detail := reviewStatusText(repo.ReviewStatus)
			if repo.RepoID == b.ProjectID || repo.Bound {
				if detail != "" {
					detail += " · "
				}
				detail += "Bound project · its skills load only after you review them"
			}
			uikit.SettingRow(c, repo.Name, detail, nil, p, func() {
				if repo.Status == "local" && action(c, "skill-review-"+repo.RepoID, "Review", p, false) {
					startReview(repo)
				}
				if isLinked && action(c, "skill-unlink-"+repo.RepoID, "Unlink", p, false) {
					scan.review = &skillReviewDialog{repo: repo, unlink: true}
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
	if dialog := scan.review; dialog != nil {
		renderSkillReview(c, prefs, b, cb, scan, dialog)
	}
}

func renderSkillReview(c *ui.Context, prefs *botPreferences, b Bot, cb Callbacks, scan *skillScan, dialog *skillReviewDialog) {
	p := cb.Palette
	open := true
	label := "Approve these skills"
	if dialog.unlink {
		label = "Unlink project"
	}
	ready := dialog.unlink || (dialog.review != nil && len(dialog.review.Digest) > 0 && len(dialog.review.Skills) > 0)
	confirmed := uikit.Modal(c.Key("skill-review-dialog"), &open, p, uikit.ModalProps{
		Title: "Project skills: " + dialog.repo.Name, Width: 680,
		OkText: label, OkDisabled: !ready || dialog.saving || dialog.loading,
	}, func() {
		switch {
		case dialog.unlink:
			ui.Text(c, "Stop including this project's skills in future turns? Existing chat history will not change.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		case dialog.loading:
			ui.Text(c, "Reading skills…").FontSize(theme.FontSM).TextColor(p.TextMuted)
		case dialog.review != nil:
			ui.Text(c, "Review the exact text below. Only these skill bodies will be included. Changes require another review; project settings, hooks, scripts and other files are not loaded.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
			for _, skill := range dialog.review.Skills {
				ui.Text(c, skill.Name+" · "+skill.Path).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Wrap()
				ui.Text(c, skill.Body).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
			}
			if len(dialog.review.Skills) == 0 {
				ui.Text(c, "No eligible skills were found.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			}
			for _, skipped := range dialog.review.Skipped {
				ui.Text(c, "Skipped: "+skipped).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
		}
		if dialog.err != "" {
			ui.Text(c, dialog.err).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
		}
	})
	switch {
	case confirmed && ready && !dialog.saving:
		dialog.saving, dialog.err = true, ""
		digest := ""
		if !dialog.unlink {
			digest = dialog.review.Digest
		}
		cb.OnChangeSkillProject(b, dialog.repo.RepoID, digest, func(err error) {
			dialog.saving = false
			if err != nil {
				dialog.err = err.Error()
				return
			}
			if scan.review == dialog {
				scan.review = nil
			}
			ensureSkillScan(prefs, b, cb, true)
		})
	case !open && !dialog.saving:
		scan.review = nil
	}
}
