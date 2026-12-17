package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

var importAppLabels = map[string]string{
	"openclaw": "OpenClaw",
	"hermes":   "Hermes",
	"openbot":  "OpenBot",
	"orca":     "Orca",
	"export":   "another app",
}

func importAppLabel(app string) string {
	if l := importAppLabels[app]; l != "" {
		return l
	}
	return app
}

// renderImportModal is the import wizard: sources -> plan -> done. The done step shows the
// server's copied files and refusal notes (keys, login files and other skipped files).
func renderImportModal(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if !s.ImportOpen {
		return
	}
	title := "Import a bot"
	switch s.ImportStep {
	case 1:
		title = "Import plan"
	case 2:
		title = "Imported"
	}
	uikit.Modal(c, &s.ImportOpen, p, uikit.ModalProps{
		Title:    title,
		Subtitle: "Bring over a bot another app keeps on this computer. Nothing in its folder is changed.",
		Width:    600,
		Height:   540,
		NoFooter: true,
	}, func() {
		switch s.ImportStep {
		case 0:
			renderImportSources(c, s, p, cb)
		case 1:
			renderImportPlan(c, s, p, cb)
		default:
			renderImportDone(c, s, p, cb)
		}
	})
}

func renderImportSources(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	if s.ImportErr != "" {
		ui.Text(c, s.ImportErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
	}
	if s.ImportBusy {
		ui.Text(c, "Looking for bots in other apps…").FontSize(theme.FontSM).TextColor(p.TextMuted)
	} else if len(s.ImportSources) == 0 {
		ui.Text(c, "No bots found in OpenClaw, Hermes, OpenBot or Orca on this computer.").
			FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	}
	for _, src := range s.ImportSources {
		src := src
		ui.Text(c, importAppLabel(src.App)+" · "+src.Home).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary).SingleLine().Ellipsis("…")
		if len(src.Bots) == 0 {
			ui.Text(c, "No bots here.").FontSize(theme.FontXS).TextColor(p.TextMuted)
		}
		for _, b := range src.Bots {
			b := b
			label := b.Name
			if label == "" {
				label = b.Agent
			}
			key := "import-source-" + src.App + "-" + b.AbsolutePath
			row := ui.ButtonBase(c.Key(key)).FillWidth().Padding(8, 10).Radius(theme.RadiusSM).Label(label).Cursor(ui.CursorPointer)
			if row.Hovered() {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, label).FontSize(theme.FontBase).TextColor(p.TextPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						if b.ImportedAs != nil {
							uikit.Tag(c, "Imported before", p, uikit.TagProps{Tone: uikit.ToneNeutral})
						}
					})
					ui.Text(c, b.Path).FontSize(theme.FontXS).TextColor(p.TextMuted).SingleLine().Ellipsis("…")
				})
			})
			if row.Clicked() {
				s.PickImportSource(src, b)
			}
		}
	}
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
		if uikit.Button(c.Key("import-refresh"), "Refresh", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Loading: s.ImportBusy}).Clicked() && cb.OnImportSources != nil {
			s.ImportBusy = true
			cb.OnImportSources()
		}
		if uikit.Button(c.Key("import-close"), "Close", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).Clicked() {
			s.ImportOpen = false
		}
	})
}

func renderImportPlan(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	pick := s.ImportPick
	ui.Text(c, "Bring "+displayPickName(pick)+" over from "+importAppLabel(pick.App)+".").
		FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
	uikit.Input(c.Key("import-name"), &s.ImportName, p, uikit.InputProps{
		Label: "Bot name", Placeholder: "Bot name", Invalid: strings.TrimSpace(s.ImportName) == "",
	})
	if pick.ImportedAs != nil {
		name, _ := pick.ImportedAs["name"].(string)
		ui.Text(c, "This folder was imported before as "+name+"; importing again makes another bot.").
			FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	}
	ui.Text(c, "Its files stay in "+importAppLabel(pick.App)+". Only plan, soul, memory and abilities come over; key and login files are refused.").
		FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
	ui.Text(c, "Folder: "+pick.Path).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
	if s.ImportErr != "" {
		ui.Text(c, s.ImportErr).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
	}
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
		back := uikit.Button(c.Key("import-back"), "Back", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM})
		if back.Clicked() {
			s.ImportStep = 0
			s.ImportErr = ""
			s.ImportBusy = false
		}
		if uikit.Button(c.Key("import-create"), "Import", p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary, Size: theme.SizeSM, Loading: s.ImportBusy,
			Disabled: strings.TrimSpace(s.ImportName) == "" || s.ImportBusy,
		}).Clicked() && strings.TrimSpace(s.ImportName) != "" && !s.ImportBusy {
			s.ImportBusy = true
			s.ImportErr = ""
			if cb.OnConfirmImport != nil {
				cb.OnConfirmImport(pick, strings.TrimSpace(s.ImportName))
			}
		}
	})
}

func renderImportDone(c *ui.Context, s *State, p theme.Palette, cb Callbacks) {
	res := s.ImportResult
	name := res.BotName
	if name == "" {
		name = s.ImportName
	}
	if res.Message != "" {
		ui.Text(c, res.Message).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
	} else if name != "" {
		ui.Text(c, "Imported "+name+".").FontSize(theme.FontBase).TextColor(p.TextPrimary).Wrap()
	}
	if len(res.Copied) > 0 {
		ui.Text(c, "Copied").FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextSecondary)
		for _, f := range res.Copied {
			ui.Text(c, "• "+f).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
	}
	if len(res.Skipped) > 0 {
		ui.Text(c, "Skipped (keys, login files and other refused files)").
			FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.Danger)
		for _, f := range res.Skipped {
			ui.Text(c, "• "+f).FontSize(theme.FontSM).TextColor(p.TextMuted).Wrap()
		}
	}
	if len(res.SkillFiles) > 0 {
		ui.Text(c, "Extra skill files copied as inert files: "+strings.Join(res.SkillFiles, ", ")).
			FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
	}
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
		if uikit.Button(c.Key("import-done"), "Done", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() {
			s.ImportOpen = false
			s.ImportStep = 0
		}
	})
}

func displayPickName(pick ImportPick) string {
	if pick.Name != "" {
		return pick.Name
	}
	if pick.Path != "" {
		return pick.Path
	}
	return "this bot"
}
