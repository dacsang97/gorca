package shell

import (
	"encoding/json"
	"log"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type botWorkIntro struct{ card, code, questions bool }

func (i *botWorkIntro) UnmarshalJSON(data []byte) error {
	if string(data) == `"card"` {
		*i = botWorkIntro{card: true}
		return nil
	}
	var topics []string
	if err := json.Unmarshal(data, &topics); err != nil {
		return err
	}
	*i = botWorkIntro{code: slices.Contains(topics, "codeWork"), questions: slices.Contains(topics, "questions")}
	return nil
}

func (i botWorkIntro) value() any {
	if i.card {
		return "card"
	}
	topics := []string{}
	if i.code {
		topics = append(topics, "codeWork")
	}
	if i.questions {
		topics = append(topics, "questions")
	}
	return topics
}

func isBotWorkLink(link string) bool {
	return link == "bot-settings:code-work" || link == "bot-settings:questions"
}

func (a *App) openWorkChoice(b bots.Bot, link string) {
	if !a.Bots.CanChangeBotPermissions(b) {
		return
	}
	topic, key, own := "codeWork", settings.BotsCodeWorkSwitch, b.CodeWork
	if link == "bot-settings:questions" {
		topic, key, own = "questions", settings.BotsQuestionsSwitch, b.Questions
	}
	if own == "" && a.Bots.IsDesktop {
		a.openWorkDefaults(b.MachineID, key)
		return
	}
	a.selectBot(b.ID)
	a.Bots.ShowSettings(b, topic)
	a.SetActiveSection(apprail.SectionBots)
}

func (a *App) openWorkDefaults(machine, key string) {
	a.settings.BotWorkTarget = settings.BotsBusyKey(machine, key)
	a.settings.ActiveTab = settings.TabBots
	a.openSettings()
}

type botWorkNotice struct {
	hosts  map[string]botWorkIntro
	seen   botWorkIntro
	saving map[string]bool
}

// Each host remembers the topics already shown on the person's other machines.
func (a *App) mergeBotWorkIntros(hosts map[string]botWorkIntro) {
	n := &a.botsMeta.workIntro
	n.hosts = hosts
	next := n.seen
	next.card = false
	for _, state := range hosts {
		next.code = next.code || state.code
		next.questions = next.questions || state.questions
		next.card = next.card || state.card
	}
	next.card = next.card && !next.code && !next.questions
	n.seen = next
	for id, state := range hosts {
		if state == next || n.saving[id] {
			continue
		}
		if n.saving == nil {
			n.saving = map[string]bool{}
		}
		n.saving[id] = true
		go func() {
			err := a.botsCallFor(id, botsCallTimeout, "settings.update", map[string]any{"botWorkIntro": next.value()}, nil)
			if err != nil {
				log.Printf("saving bot work introduction: %v", err)
			}
			a.postUI(func() {
				delete(n.saving, id)
				if _, present := n.hosts[id]; !present {
					return
				}
				if err == nil {
					n.hosts[id] = next
				}
				if n.seen != next {
					a.mergeBotWorkIntros(n.hosts)
				}
			})
		}()
	}
}

func (a *App) dismissBotWorkNotice() {
	n := &a.botsMeta.workIntro
	n.seen = botWorkIntro{code: true, questions: true}
	a.mergeBotWorkIntros(n.hosts)
	a.touch()
}

func (a *App) renderBotWorkNotice(p theme.Palette) {
	ui.Show(func() bool {
		a.rev.Track()
		a.Bots.Rev.Track()
		a.settings.Rev.Track()
		if !a.botsMeta.workIntro.seen.card || a.currentSection() == apprail.SectionSettings || a.Bots.NewBot != nil || a.Bots.Batch != nil || a.Bots.FolderEdit != nil || a.Bots.Bundle != nil || len(a.updateNotices()) != 0 {
			return false
		}
		for _, b := range a.Bots.Bots {
			if a.botsMeta.workIntro.hosts[b.MachineID].card {
				return true
			}
		}
		return false
	}, func() {
		open := func() {
			for _, b := range a.Bots.Bots {
				if a.botsMeta.workIntro.hosts[b.MachineID].card {
					a.openWorkDefaults(b.MachineID, "both")
					a.dismissBotWorkNotice()
					return
				}
			}
		}
		ui.Overlay(func() {
			ui.Column().Key("bot-work-intro").Style(s.Attach(s.AnchorBottomRight, s.AnchorBottomRight), s.Right(16), s.Bottom(16), s.Width(344), s.Background(p.BgElevated), s.Radius(theme.RadiusXL), s.BorderWidth(1), s.BorderColor(p.Border), s.Overflow(s.Clip), p.Elevate(theme.ElevationOverlay)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Background(p.Accent.Alpha(.13)), s.Padding(16, 20, 0, 20)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Background(p.BgElevated), s.Radius(theme.RadiusMD), s.Padding(10, 14, 4, 14)).Children(func() {
						ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(10), s.PaddingBottom(8)).Children(func() {
							bots.RenderMascotLook("A1", "", "", 36, 8)
							ui.Text("Bots").Style(s.Grow(1), s.FontSize(theme.FontBase), s.TextColor(p.TextPrimary), s.FontWeight(s.Weight(theme.WeightSemibold)))
							uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Dismiss", BoxSize: 24, GlyphSize: 12}).OnClick(a.dismissBotWorkNotice)
						})
						for _, label := range []string{"Use worker agents", "Track tasks and questions"} {
							theme.HDivider(p.BorderSubtle)
							ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.MinHeight(36), s.Cursor(s.CursorPointer)).OnClick(open).Children(func() {
								ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
									ui.Text(label).Style(s.Grow(1), s.FontSize(theme.FontSM), s.TextColor(p.TextPrimary))
									ui.Row().Style(s.Width(28), s.Height(16), s.Radius(theme.RadiusPill), s.Background(p.Accent), s.Align(s.Center), s.Justify(s.End), s.Padding(2)).Children(func() { ui.Box().Style(s.Width(12), s.Height(12), s.Radius(6), s.Background(p.BgElevated)) })
								})
							})
						}
					})
				})
				ui.Column().Style(s.Width(s.Fill), s.Padding(16, 18), s.Gap(8)).Children(func() {
					ui.Text("New in Bots").Style(s.FontSize(theme.FontSM), s.TextColor(p.Accent))
					ui.Text("Bots’ worker agents are now optional").Style(s.Width(s.Fill), s.FontSize(16), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
					ui.Text("Your bots can do the code work themselves. Task tracking is optional too.").Style(s.Width(s.Fill), s.FontSize(theme.FontBase), s.TextColor(p.TextSecondary))
					uikit.Button("Open settings", p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnPrimary, TrailingIcon: icons.ArrowRight}).Style(s.AlignSelf(s.End)).OnClick(open)
				})
			})
		})
	})
}
