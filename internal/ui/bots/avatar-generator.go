package bots

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type avatarDraft struct {
	description, problem string
	choice               int
	preview              *ui.Bitmap
	png                  []byte
	cancel               context.CancelFunc
}

func (d *avatarDraft) stop() {
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
}

func (d *avatarDraft) render(c *ui.Context, cb Callbacks, apply func([]byte, *ui.Bitmap)) {
	if cb.GenerateAvatar == nil || cb.SettingsAgents == nil {
		return
	}
	available := cb.SettingsAgents()
	var ids, labels []string
	for _, provider := range []struct{ id, name string }{{"codex", "Codex"}, {"antigravity", "Antigravity"}} {
		if available[provider.id] {
			ids = append(ids, provider.id)
			labels = append(labels, provider.name)
		}
	}
	if len(ids) == 0 && d.cancel == nil && d.preview == nil {
		return
	}
	p := cb.Palette
	ui.Column(c).FillWidth().Gap(8).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Icon(c, icons.Sparkles).Size(16, 16).TextColor(p.TextSecondary)
			ui.Text(c, "Generate a picture").FontSize(theme.FontBase).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
		})
		if d.cancel != nil {
			ui.Text(c, "Generating…").TextColor(p.TextMuted).FontSize(theme.FontSM)
			if action(c, "cancel-avatar", "Cancel generation", p, false) {
				d.stop()
			}
			return
		}
		if d.preview != nil {
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Box(c).Size(68, 68).Radius(14).Clip().Children(func() { ui.Image(c, d.preview).Size(68, 68) })
				if uikit.Button(c.Key("use-image"), "Use picture", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Clicked() {
					apply(d.png, d.preview)
					d.preview, d.png = nil, nil
				}
			})
		}
		if len(ids) == 0 {
			return
		}
		if d.choice >= len(ids) {
			d.choice = 0
		}
		if len(ids) > 1 {
			uikit.Segmented(c.Key("image-agent"), &d.choice, labels, p, uikit.SegmentedProps{Size: theme.SizeSM})
		} else {
			panelNote(c, labels[0], p)
		}
		panelNote(c, "Uses your "+labels[d.choice]+" image allowance.", p)
		tooLong := utf8.RuneCountInString(d.description) > 500
		uikit.Input(c.Key("avatar-description"), &d.description, p, uikit.InputProps{Label: "Describe the picture", Placeholder: "Describe the picture…", Invalid: tooLong})
		if tooLong {
			panelNote(c, "Use 500 characters or fewer.", p)
		} else if d.problem != "" {
			ui.Text(c, d.problem).FontSize(theme.FontSM).TextColor(p.Warning).Wrap()
		}
		label := "Generate"
		if d.preview != nil {
			label = "Generate again"
		}
		disabled := tooLong || strings.TrimSpace(d.description) == ""
		if uikit.Button(c.Key("generate-avatar"), label, p, uikit.ButtonProps{Block: true, Disabled: disabled}).Clicked() && !disabled {
			ctx, cancel := context.WithCancel(context.Background())
			d.cancel, d.problem = cancel, ""
			cb.GenerateAvatar(ctx, ids[d.choice], d.description, func(data []byte, err error) {
				if ctx.Err() != nil {
					return
				}
				d.stop()
				if err != nil {
					d.problem = err.Error()
					return
				}
				d.preview = decodePicture(data)
				if d.preview == nil {
					d.problem = "The image could not be read."
					return
				}
				d.png = data
			})
		}
	})
}
