package bots

import (
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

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
						if len(pr.Skills) == 0 {
							uikit.SettingRow(c, pr.Name, "No skills in this project yet.", nil, p, nil)
						} else {
							for _, sk := range pr.Skills {
								uikit.SettingRow(c, sk.Name, sk.Description+" · "+pr.Name, icons.Sparkles, p, nil)
							}
						}
					}
				}
			}
		})
	})
}
