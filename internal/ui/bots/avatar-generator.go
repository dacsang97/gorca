package bots

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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

// imageAgent is an agent that makes pictures.
type imageAgent struct{ id, name string }

var imageAgents = []imageAgent{{"codex", "Codex"}, {"antigravity", "Antigravity"}}

// avatarGenerator has an agent draw a picture, which apply takes once the owner chooses it.
func (v *view) avatarGenerator(d *avatarDraft, apply func([]byte, *ui.Bitmap)) {
	cb, p := v.cb, v.p
	if cb.GenerateAvatar == nil || cb.SettingsAgents == nil {
		return
	}
	able := ui.NewMemoFunc(v.read(func() []imageAgent {
		available := cb.SettingsAgents()
		return slices.DeleteFunc(slices.Clone(imageAgents), func(a imageAgent) bool { return !available[a.id] })
	}), slices.Equal)
	generating := v.read(func() bool { return d.cancel != nil })
	preview := v.read(func() *ui.Bitmap { return d.preview })
	ui.Show(func() bool { return len(able.Get()) > 0 || generating() || preview() != nil }, func() {
		ui.Column().Style(fill, style.Gap(8)).Children(func() {
			ui.Row().Style(fill, style.Align(style.Center), style.Gap(6)).Children(func() {
				ui.Icon(icons.Sparkles).Style(style.Width(16), style.Height(16), style.TextColor(p.TextSecondary))
				ui.Text("Generate a picture").Style(style.FontSize(theme.FontBase), semibold, style.TextColor(p.TextPrimary))
			})
			ui.Show(generating, func() {
				v.note("Generating…")
				v.action("cancel-avatar", "Cancel generation", nil, d.stop)
			}, func() {
				ui.DynamicOn(preview, func(pic *ui.Bitmap) {
					if pic == nil {
						return
					}
					ui.Row().Style(fill, style.Align(style.Center), style.Gap(10)).Children(func() {
						ui.Box().Style(style.Width(68), style.Height(68), style.Radius(14), style.Overflow(style.Clip)).Children(func() {
							ui.Image(pic).Style(style.Width(68), style.Height(68))
						})
						uikit.Button("Use picture", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Size: theme.SizeSM}).Key("use-image").OnClick(func() {
							v.change(func() {
								apply(d.png, pic)
								d.preview, d.png = nil, nil
							})
						})
					})
				})
				ui.Show(func() bool { return len(able.Get()) > 0 }, func() { v.avatarPrompt(d, able.Get) })
			})
		})
	})
}

// avatarPrompt asks what to draw, and which agent draws it.
func (v *view) avatarPrompt(d *avatarDraft, able func() []imageAgent) {
	choice := v.read(func() int { return choose(d.choice < len(able()), d.choice, 0) })
	agent := func() imageAgent {
		if able := able(); len(able) > 0 {
			return able[choice()]
		}
		return imageAgent{}
	}
	ui.DynamicOn(func() string {
		var names []string
		for _, a := range able() {
			names = append(names, a.name)
		}
		return strings.Join(names, "\n")
	}, func(names string) {
		labels := strings.Split(names, "\n")
		if len(labels) == 1 {
			v.panelNote(labels[0])
			return
		}
		chosen, changed := control(v, choice, func(i int) { d.choice = i })
		uikit.Segmented(chosen, labels, v.p, uikit.SegmentedProps{Size: theme.SizeSM, OnChange: changed}).Key("image-agent")
	})
	v.panelNote(func() string { return "Uses your " + agent().name + " image allowance." })
	description := v.read(func() string { return d.description })
	tooLong := func() bool { return utf8.RuneCountInString(description()) > 500 }
	v.input(description, func(text string) { d.description = text }, uikit.InputProps{Label: "Describe the picture", Placeholder: "Describe the picture…", Invalid: tooLong}).Key("avatar-description")
	ui.Show(tooLong, func() { v.panelNote("Use 500 characters or fewer.") }, func() {
		problem := v.read(func() string { return d.problem })
		ui.Show(func() bool { return problem() != "" }, func() { ui.Text(problem).Style(v.small(v.p.Warning)) })
	})
	uikit.Button(v.read(func() string { return choose(d.preview != nil, "Generate again", "Generate") }), v.p, uikit.ButtonProps{
		Block: true, Disabled: func() bool { return tooLong() || strings.TrimSpace(description()) == "" },
	}).Key("generate-avatar").OnClick(func() { v.change(func() { v.generateAvatar(d, agent().id) }) })
}

func (v *view) generateAvatar(d *avatarDraft, agent string) {
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel, d.problem = cancel, ""
	v.cb.GenerateAvatar(ctx, agent, d.description, func(data []byte, err error) {
		if ctx.Err() != nil {
			return
		}
		v.change(func() {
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
	})
}
