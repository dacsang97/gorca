package bots

import (
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func homeBuffer(d *Detail, file string, h *HomeFile) *ui.TextBuffer {
	if d.HomeBufs == nil {
		d.HomeBufs = map[string]*ui.TextBuffer{}
	}
	buf := d.HomeBufs[file]
	if buf == nil {
		buf = ui.NewTextBuffer(h.Draft)
		d.HomeBufs[file] = buf
	}
	return buf
}

// renderHomeFilePanel draws an editable SOUL.md or MEMORY.md card with a read preview, save,
// reload, and a file-changed-on-disk notice when the loaded copy moved away from the draft's base.
func renderHomeFilePanel(c *ui.Context, s *State, b Bot, file, title, caption string, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	h := d.HomeFile(file)
	uikit.SectionGroup(c, title, caption, p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
				ui.Text(c, file).FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine().Shrink(0)
				ui.Box(c).Grow(1)
				if !h.Loaded {
					if uikit.Button(c.Key("home-load-"+b.ID+"-"+file), "Load "+file, p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnLoadHomeFile != nil {
						cb.OnLoadHomeFile(b, file)
					}
				} else {
					if uikit.Button(c.Key("home-reload-"+b.ID+"-"+file), "Reload", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnLoadHomeFile != nil {
						cb.OnLoadHomeFile(b, file)
					}
				}
				if uikit.Button(c.Key("home-open-"+b.ID+"-"+file), "Open "+file+" as file", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnOpenFile != nil {
					cb.OnOpenFile(b, file)
				}
			})
			if h.Conflict {
				uikit.Alert(c, file+" changed on disk.", p, uikit.AlertProps{
					Tone: uikit.ToneWarning,
					Actions: func() {
						if uikit.Button(c.Key("home-use-theirs-"+b.ID+"-"+file), "Use theirs", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
							h.Base, h.Draft, h.Conflict = h.Disk, h.Disk, false
							homeBuffer(d, file, h).Set(h.Disk)
						}
						if uikit.Button(c.Key("home-keep-mine-"+b.ID+"-"+file), "Keep mine", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() {
							h.Base, h.Conflict = h.Disk, false
						}
					},
				})
			}
			if h.Err != "" {
				ui.Text(c, h.Err).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			}
			if !h.Loaded {
				if h.Err == "" {
					ui.Text(c, "Not loaded yet.").FontSize(theme.FontXS).TextColor(p.TextMuted)
				}
				return
			}
			buf := homeBuffer(d, file, h)
			h.Draft = buf.String()
			// Preview (read) above the editor.
			ui.Column(c).FillWidth().Padding(8, 10).Gap(2).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
				ui.Text(c, "Preview").FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted)
				lines := strings.Split(strings.TrimRight(h.Draft, "\n"), "\n")
				if len(lines) > 24 {
					lines = append(lines[:24], "…")
				}
				for _, line := range lines {
					if strings.TrimSpace(line) == "" {
						continue
					}
					ui.Text(c, line).FontSize(theme.FontSM).TextColor(p.TextPrimary).Wrap()
				}
			})
			uikit.TextAreaBuffer(c.Key("home-editor-"+b.ID+"-"+file), buf, p, uikit.TextAreaProps{Label: "Edit " + file, Height: 160})
			h.Draft = buf.String()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				state := "Saved"
				if h.Draft != h.Disk {
					state = "Unsaved"
				}
				ui.Text(c, state).FontSize(theme.FontXS).TextColor(p.TextMuted).Grow(1)
				if uikit.Button(c.Key("home-save-"+b.ID+"-"+file), "Save "+file, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM, Disabled: h.Conflict || h.Draft == h.Disk}).Clicked() && cb.OnSaveHomeFile != nil {
					cb.OnSaveHomeFile(b, file, h.Draft)
				}
			})
		})
	})
}

// renderMemoryPanel draws MEMORY.md: what it knows (each bullet with Forget, an Add fact field)
// and History (every change with Undo).
func renderMemoryPanel(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	h := d.HomeFile("MEMORY.md")
	if s.MemoryTab == "" {
		s.MemoryTab = "facts"
	}
	uikit.SectionGroup(c, "Memory", "MEMORY.md is what it keeps. Saving records each line you add or remove in its history.", p, func() {
		ui.Column(c).FillWidth().Padding(12, 14).Gap(8).Background(p.BgSurface).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				if uikit.Button(c.Key("memory-tab-facts-"+b.ID), "What it knows", p, uikit.ButtonProps{Variant: btnVariant(s.MemoryTab != "history"), Size: theme.SizeSM}).Clicked() {
					s.MemoryTab = "facts"
				}
				if uikit.Button(c.Key("memory-tab-history-"+b.ID), "History", p, uikit.ButtonProps{Variant: btnVariant(s.MemoryTab == "history"), Size: theme.SizeSM}).Clicked() {
					s.MemoryTab = "history"
					if cb.OnMemoryHistory != nil {
						cb.OnMemoryHistory(b)
					}
				}
				ui.Box(c).Grow(1)
				if uikit.Button(c.Key("memory-open-"+b.ID), "Open MEMORY.md", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnOpenFile != nil {
					cb.OnOpenFile(b, "MEMORY.md")
				}
			})
			if s.MemoryTab == "history" {
				renderMemoryHistory(c, s, b, p, cb)
				return
			}
			if h.Err != "" {
				ui.Text(c, h.Err).FontSize(theme.FontXS).TextColor(p.Danger).Wrap()
			}
			if !h.Loaded {
				if uikit.Button(c.Key("memory-load-"+b.ID), "Load MEMORY.md", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnLoadHomeFile != nil {
					cb.OnLoadHomeFile(b, "MEMORY.md")
				}
				return
			}
			facts := HomeFileLines(h.Disk)
			if len(facts) == 0 {
				ui.Text(c, "No facts in memory yet.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			}
			for _, fact := range facts {
				fact := fact
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fact).FontSize(theme.FontSM).TextColor(p.TextPrimary).Grow(1).MinWidth(0).Wrap()
					if uikit.Button(c.Key("memory-forget-"+b.ID+"-"+fact), "Forget", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnMemoryForget != nil {
						cb.OnMemoryForget(b, fact)
					}
				})
			}
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				draft := s.MemoryAddDraft
				ui.Box(c).Grow(1).MinWidth(0).Children(func() {
					uikit.Input(c.Key("memory-add-input-"+b.ID), &draft, p, uikit.InputProps{Label: "Add a fact to memory", Placeholder: "Add a fact…", Size: theme.SizeSM})
				})
				s.MemoryAddDraft = draft
				if uikit.Button(c.Key("memory-add-"+b.ID), "Add fact", p, uikit.ButtonProps{Size: theme.SizeSM, Disabled: strings.TrimSpace(draft) == ""}).Clicked() && cb.OnMemoryEdit != nil {
					text := strings.TrimSpace(draft)
					s.MemoryAddDraft = ""
					cb.OnMemoryEdit(b, "", text)
				}
			})
		})
	})
	if topics := d.MemoryTopics; topics != nil {
		uikit.SectionGroup(c, "Topic files", "", p, func() {
			if len(topics.Files) == 0 {
				ui.Text(c, "No topic files yet.").FontSize(theme.FontSM).TextColor(p.TextMuted).Padding(8, 12)
			}
			open := func(name string) {
				uikit.SettingRow(c, name, "", nil, p, func() {
					if uikit.Button(c.Key("memory-topic-"+name), "Open "+name, p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() && cb.OnOpenFile != nil {
						cb.OnOpenFile(b, "memory/"+name)
					}
				})
			}
			for _, name := range topics.Files {
				open(name)
			}
			if topics.Archive {
				open("archive.md")
			}
		})
	}
}

func renderMemoryHistory(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	d := s.Detail(b.ID)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "Memory history").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).Grow(1)
		if uikit.Button(c.Key("memory-history-refresh-"+b.ID), "Refresh history", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() && cb.OnMemoryHistory != nil {
			cb.OnMemoryHistory(b)
		}
	})
	if d.MemoryHistory == nil {
		ui.Text(c, "History not loaded.").FontSize(theme.FontSM).TextColor(p.TextMuted)
		return
	}
	if len(d.MemoryHistory) == 0 {
		ui.Text(c, "No changes yet.").FontSize(theme.FontSM).TextColor(p.TextMuted)
		return
	}
	var undone map[string]bool
	for _, row := range d.MemoryHistory {
		if row.ByKind == "undo" {
			if undone == nil {
				undone = make(map[string]bool)
			}
			undone[row.ByOf] = true
		}
	}
	for _, row := range d.MemoryHistory {
		expanded, set := d.memoryExpanded[row.ID]
		if !set {
			expanded = b.MemoryAutoUnfold
		}
		ui.Column(c).FillWidth().Padding(8, 10).Gap(4).Radius(theme.RadiusSM).Background(p.BgPanel).Border(1, p.BorderSubtle).Children(func() {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				kind := row.ByKind
				if kind == "" {
					kind = "change"
				}
				ui.Text(c, strings.ToUpper(kind[:1])+kind[1:]+" · "+time.UnixMilli(row.At).Format("Jan 2 15:04")).FontSize(theme.FontXS).FontWeight(theme.WeightMedium).TextColor(p.TextSecondary).Grow(1).MinWidth(0)
				if undone[row.ID] {
					uikit.Tag(c, "Undone", p, uikit.TagProps{Tone: uikit.ToneNeutral})
				} else if row.Undoable {
					if uikit.Button(c.Key("memory-undo-"+b.ID+"-"+row.ID), "Undo", p, uikit.ButtonProps{Size: theme.SizeSM}).Clicked() && cb.OnMemoryUndo != nil {
						cb.OnMemoryUndo(b, row.ID)
					}
				} else {
					uikit.Tag(c, "Not undoable", p, uikit.TagProps{Tone: uikit.ToneNeutral})
				}
			})
			if len(row.Removed)+len(row.Added) == 0 {
				return
			}
			label := "Show changes"
			if expanded {
				label = "Hide changes"
			}
			if uikit.Button(c.Key("memory-expand-"+b.ID+"-"+row.ID), label, p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).Clicked() {
				expanded = !expanded
				if d.memoryExpanded == nil {
					d.memoryExpanded = make(map[string]bool)
				}
				d.memoryExpanded[row.ID] = expanded
			}
			if !expanded {
				return
			}
			for _, rem := range row.Removed {
				ui.Text(c, "− "+rem).FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
			}
			for _, add := range row.Added {
				ui.Text(c, "+ "+add).FontSize(theme.FontXS).TextColor(p.TextPrimary).Wrap()
			}
		})
	}
}

// renderSoulMemorySections is the Memory group in a bot's Settings: SOUL editor/preview, MEMORY
// panel with history and undo, tidy-up, file-changed notices and the auto-unfold toggle.
func renderSoulMemorySections(c *ui.Context, s *State, b Bot, p theme.Palette, cb Callbacks) {
	renderHomeFilePanel(c, s, b, "SOUL.md", "SOUL", "Who "+b.Name+" is. Saving records the change in its home.", p, cb)
	renderMemoryPanel(c, s, b, p, cb)
	renderTidyUpSection(c, s, b, p, cb)
	renderMemoryHistorySettings(c, b, p, cb)
}

func renderMemoryHistorySettings(c *ui.Context, b Bot, p theme.Palette, cb Callbacks) {
	unfold := b.MemoryAutoUnfold
	uikit.SectionGroup(c, "Memory history display", "", p, func() {
		uikit.SettingRow(c, "Auto-unfold changes", "Show new memory history changes expanded in the bot's settings.", nil, p, func() {
			if uikit.Switch(c.Key("memory-autounfold-"+b.ID), &unfold, p, uikit.SwitchProps{Label: "Toggle auto-unfold"}) && cb.OnMemoryAutoUnfold != nil {
				cb.OnMemoryAutoUnfold(b, unfold)
			}
		})
	})
}
