package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type skillReviewDialog struct {
	repo                    SkillProjectView
	review                  *SkillProjectReview
	err                     string
	loading, saving, unlink bool
}

func renderSkillProjectActions(c *ui.Context, s *State, d *Detail, b Bot, scan *SkillScan, p theme.Palette, cb Callbacks) {
	linked := make(map[string]bool, len(scan.Projects))
	startReview := func(repo SkillProjectView) {
		dialog := &skillReviewDialog{repo: repo, loading: true}
		d.SkillReview = dialog
		cb.OnReviewSkillProject(b, repo.RepoID, func(review *SkillProjectReview, err error) {
			dialog.loading = false
			if err != nil {
				dialog.err = err.Error()
			} else if review == nil || review.RepoID != repo.RepoID {
				dialog.err = "The host did not return a review for this project."
			} else {
				dialog.review = review
			}
		})
	}
	if len(scan.Available)+len(scan.Projects) > 0 {
		ui.Text(c, "Project skill sources").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
	}
	for _, repo := range scan.Projects {
		linked[repo.RepoID] = true
		uikit.SettingRow(c, repo.Name, "", nil, p, func() {
			if repo.Status == "local" && uikit.Button(c.Key("skill-review-"+repo.RepoID), "Review skills", p, uikit.ButtonProps{Size: theme.SizeSM, Label: "Review skills from " + repo.Name}).Clicked() {
				startReview(repo)
			}
			if uikit.Button(c.Key("skill-unlink-"+repo.RepoID), "Unlink", p, uikit.ButtonProps{Size: theme.SizeSM, Label: "Unlink " + repo.Name}).Clicked() {
				d.SkillReview = &skillReviewDialog{repo: repo, unlink: true}
			}
		})
	}
	for _, repo := range scan.Available {
		if linked[repo.RepoID] {
			continue
		}
		detail := ""
		if repo.Bound {
			detail = "Bound project · its skills load only after you review them"
		}
		uikit.SettingRow(c, repo.Name, detail, nil, p, func() {
			if uikit.Button(c.Key("skill-review-"+repo.RepoID), "Review skills", p, uikit.ButtonProps{Size: theme.SizeSM, Label: "Review skills from " + repo.Name}).Clicked() {
				startReview(repo)
			}
		})
	}
	dialog := d.SkillReview
	if dialog == nil {
		return
	}
	open := true
	label := "Approve these skills"
	if dialog.unlink {
		label = "Unlink project"
	}
	ready := dialog.unlink || (dialog.review != nil && dialog.review.Digest != "" && len(dialog.review.Skills) > 0)
	action := uikit.Modal(c.Key("skill-review-dialog"), &open, p, uikit.ModalProps{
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
	if action && ready && !dialog.saving {
		dialog.saving, dialog.err = true, ""
		digest := ""
		if !dialog.unlink {
			digest = dialog.review.Digest
		}
		cb.OnChangeSkillProject(b, dialog.repo.RepoID, digest, func(err error) {
			dialog.saving = false
			if err != nil {
				dialog.err = err.Error()
			} else if current := s.Detail(b.ID); current.SkillReview == dialog {
				current.SkillReview = nil
			}
		})
	} else if !open && !dialog.saving {
		d.SkillReview = nil
	}
}

// renderSkillsSection draws the bot's own skills, linked project skills, and a notice for any
// skill left out (skipped) with the reason documented by the scanner.
func renderSkillsSection(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	uikit.SectionGroup(c, "Skills", "Skills in the bot's skills/ folder load into its next chat. A skill needs SKILL.md front matter with only name and description.", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Bot skills").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1)
				if uikit.Button(c.Key("skills-scan-"+b.ID), "Rescan skills", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnLoadSkillScan != nil {
					cb.OnLoadSkillScan(b)
				}
			})
			scan := d.Skills
			if scan == nil {
				uikit.SettingRow(c, "Not scanned yet", "Rescan to list "+b.Name+"'s skills.", nil, p, nil)
				return
			}
			if scan.Own != nil {
				if len(scan.Own.Skipped) > 0 {
					text := "Skills not loaded: "
					for i, label := range scan.Own.Skipped {
						if i > 0 {
							text += ", "
						}
						text += label
					}
					text += ". A skill loads only when its folder name is plain, its SKILL.md front matter has only name and description, and the skills stay within 100 and 10 MB."
					uikit.Alert(c, text, p, uikit.AlertProps{Tone: uikit.ToneWarning})
				}
				if scan.Own.SkillsDir != "" {
					ui.Text(c, scan.Own.SkillsDir).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
				}
				own := append(append([]SkillInfo{}, scan.Own.Skills...), scan.Own.AgentOnly...)
				if len(own) == 0 {
					ui.Text(c, "No skills of its own yet.").FontSize(theme.FontSM).TextColor(p.TextMuted)
				}
				for _, sk := range own {
					sk := sk
					detail := sk.Description
					if sk.Folder != "" {
						detail += " · " + sk.Folder
					}
					uikit.SettingRow(c, sk.Name, detail, icons.Sparkles, p, nil)
				}
			}
			if cb.OnReviewSkillProject != nil && cb.OnChangeSkillProject != nil {
				renderSkillProjectActions(c, s, d, b, scan, p, cb)
			}
			if len(scan.Projects) > 0 {
				ui.Text(c, "Linked projects").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
				for _, pr := range scan.Projects {
					pr := pr
					switch pr.Status {
					case "missing":
						uikit.SettingRow(c, pr.Name, "This project is no longer in GOrca.", nil, p, nil)
					case "remote":
						uikit.SettingRow(c, pr.Name, "On another computer; this bot can't load these yet.", nil, p, nil)
					default:
						switch pr.ReviewStatus {
						case "needsReview":
							uikit.SettingRow(c, pr.Name, "Review the current skill text before it can be used in a turn.", nil, p, nil)
						case "unavailable":
							uikit.SettingRow(c, pr.Name, "The source cannot be read safely. It will not be included in turns.", nil, p, nil)
						}
						if len(pr.Skills) == 0 {
							uikit.SettingRow(c, pr.Name, "No skills in this project yet.", nil, p, nil)
						} else {
							for _, sk := range pr.Skills {
								uikit.SettingRow(c, sk.Name, firstNonemptyStr(sk.Folder, sk.Description)+" · "+pr.Name, icons.Sparkles, p, nil)
							}
						}
					}
				}
			}
		})
	})
}
