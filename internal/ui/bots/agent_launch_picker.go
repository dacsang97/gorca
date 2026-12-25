package bots

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/modelgroup"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BotLaunchDraft holds editable model, effort, and fast-mode selections in NewBotDialog or Settings.
type BotLaunchDraft struct {
	Model  string
	Effort string
	Fast   bool
	Search string
}

func (d BotLaunchDraft) Launch() BotLaunch {
	return BotLaunch{
		Model:  strings.TrimSpace(d.Model),
		Effort: strings.TrimSpace(d.Effort),
		Fast:   d.Fast,
	}
}

func (d *BotLaunchDraft) Reset() {
	d.Model, d.Effort, d.Fast, d.Search = "", "", false, ""
}

// Reconcile drops carried effort or fast picks that the effective model in models does not offer.
func (d *BotLaunchDraft) Reconcile(models tabstrip.LauncherModels) bool {
	if len(models.Models) == 0 {
		return false
	}
	eff := effectiveBotModel(models, d.Model)
	if eff == nil {
		return false
	}
	changed := false
	if d.Effort != "" {
		found := slices.ContainsFunc(eff.Efforts, func(e tabstrip.LauncherEffort) bool { return e.Value == d.Effort })
		if !found {
			d.Effort = ""
			changed = true
		}
	}
	if d.Fast && !eff.SupportsFast {
		d.Fast = false
		changed = true
	}
	return changed
}

func effectiveBotModel(models tabstrip.LauncherModels, pickedID string) *tabstrip.LauncherModel {
	if pickedID != "" {
		for i := range models.Models {
			if models.Models[i].ID == pickedID {
				return &models.Models[i]
			}
		}
		return nil
	}
	for i := range models.Models {
		if models.Models[i].IsDefault {
			return &models.Models[i]
		}
	}
	return nil
}

func botModelDisplayLabel(m tabstrip.LauncherModel) string {
	if m.Label != "" {
		return m.Label
	}
	return m.ID
}

// BotAgentAndModelSummary formats `<Agent> · <Model>` (or `<Agent>` when using chat default)
// for the Bot Settings root row, matching Orca's BotSettingsRoot.
func BotAgentAndModelSummary(b Bot, models tabstrip.LauncherModels) string {
	agentLabel := orcarpc.BotAgentLabel(b.Agent)
	if b.Launch.Model == "" {
		if b.Launch.Effort != "" {
			return agentLabel + " · " + b.Launch.Effort
		}
		return agentLabel
	}
	modelText := b.Launch.Model
	for _, m := range models.Models {
		if m.ID == b.Launch.Model {
			modelText = botModelDisplayLabel(m)
			break
		}
	}
	return agentLabel + " · " + modelText
}

type botModelListRow struct {
	key, heading      string
	id, label, detail string
}

func buildBotModelRows(models tabstrip.LauncherModels, pickedID, query string) []botModelListRow {
	if len(models.Models) == 0 {
		return nil
	}
	search := uikit.NewModelSearch(query)
	var rows []botModelListRow
	if search.Matches("Default", "") {
		detail := "Uses chat default"
		for _, m := range models.Models {
			if m.IsDefault {
				detail = "Uses " + botModelDisplayLabel(m)
				break
			}
		}
		rows = append(rows, botModelListRow{key: "model:__default__", id: "", label: "Default", detail: detail})
	}
	ids := make([]string, len(models.Models))
	for i, m := range models.Models {
		ids[i] = m.ID
	}
	order, providers := modelgroup.Arrange(ids)
	lastGroup := ""
	for at, i := range order {
		m := models.Models[i]
		if !search.Matches(m.Label, m.ID) {
			continue
		}
		grp := providers[at]
		if grp != "" && grp != lastGroup {
			rows = append(rows, botModelListRow{key: "provider:" + grp, heading: grp})
			lastGroup = grp
		}
		detail := m.Description
		if grp != "" {
			detail = strings.TrimPrefix(m.ID, grp+"/")
		}
		rows = append(rows, botModelListRow{
			key:    "model:" + m.ID,
			id:     m.ID,
			label:  botModelDisplayLabel(m),
			detail: detail,
		})
	}
	if pickedID != "" && effectiveBotModel(models, pickedID) == nil && search.Matches(pickedID, pickedID) {
		rows = append(rows, botModelListRow{
			key:    "model:" + pickedID,
			id:     pickedID,
			label:  pickedID,
			detail: "Not in current catalog",
		})
	}
	return rows
}

func botEffortStops(models tabstrip.LauncherModels, pickedModel string) []tabstrip.LauncherEffort {
	m := effectiveBotModel(models, pickedModel)
	if m == nil || len(m.Efforts) == 0 {
		return nil
	}
	stops := make([]tabstrip.LauncherEffort, 0, len(m.Efforts)+1)
	stops = append(stops, tabstrip.LauncherEffort{Value: "", Label: "Default"})
	for _, e := range m.Efforts {
		lbl := e.Label
		switch e.Value {
		case "minimal":
			lbl = "Min"
		case "medium":
			lbl = "Med"
		case "xhigh":
			lbl = "XHigh"
		}
		if lbl == "" {
			lbl = e.Value
		}
		stops = append(stops, tabstrip.LauncherEffort{Value: e.Value, Label: lbl})
	}
	return stops
}

func botOffersFast(models tabstrip.LauncherModels, pickedModel string) bool {
	m := effectiveBotModel(models, pickedModel)
	return m != nil && m.SupportsFast
}

// renderBotModelControls renders Orca's searchable Model list, dynamic per-model Effort slider,
// dynamic per-model Fast switch, inherited default hint, and "Use chat defaults" reset link.
// disabled may be nil.
func (v *view) renderBotModelControls(
	keyPrefix string,
	agent func() string,
	modelsGetter func() tabstrip.LauncherModels,
	readDraft func() BotLaunchDraft,
	editDraft func(func(*BotLaunchDraft)),
	disabled func() bool,
) {
	p := v.p
	models := rx.DeriveDeep(func() tabstrip.LauncherModels {
		v.s.Rev.Track()
		if modelsGetter == nil {
			return tabstrip.LauncherModels{}
		}
		return modelsGetter()
	})
	rows := rx.DeriveDeep(func() []botModelListRow {
		v.s.Rev.Track()
		d := readDraft()
		return buildBotModelRows(models.Get(), d.Model, d.Search)
	})
	efforts := rx.DeriveDeep(func() []tabstrip.LauncherEffort {
		v.s.Rev.Track()
		return botEffortStops(models.Get(), readDraft().Model)
	})
	offersFast := ui.NewMemo(func() bool {
		v.s.Rev.Track()
		return botOffersFast(models.Get(), readDraft().Model)
	})
	note := ui.NewMemo(func() string {
		m := models.Get()
		return uikit.ModelsNote(m.Status, orcarpc.BotAgentShortLabel(agent()), len(m.Models) > 0)
	})

	ui.Column().Style(fill, style.Gap(6)).Children(func() {
		ui.Row().Style(fill, style.Align(style.Center)).Children(func() {
			ui.Text("Model").Style(style.FontSize(theme.FontBase), medium, style.TextColor(p.TextPrimary), style.Grow(1))
			ui.Show(v.read(func() bool {
				d := readDraft()
				return d.Model != "" || d.Effort != "" || d.Fast
			}), func() {
				uikit.Button("Use chat defaults", p, uikit.ButtonProps{
					Variant: uikit.BtnGhost, Size: theme.SizeSM, Disabled: disabled,
				}).Key(keyPrefix + "-reset-defaults").OnClick(func() {
					v.change(func() { editDraft(func(d *BotLaunchDraft) { d.Reset() }) })
				})
			})
		})

		ui.Column().Style(fill, style.Radius(10), style.Overflow(style.Clip), style.Background(insetFill), style.BorderWidth(1), style.BorderColor(p.BorderSubtle)).Children(func() {
			ui.Show(func() bool { return len(models.Get().Models) > 4 }, func() {
				query, changed := control(v, func() string { return readDraft().Search }, func(q string) {
					editDraft(func(d *BotLaunchDraft) { d.Search = q })
				})
				ui.Row().Style(fill, style.Padding(2, 4)).Children(func() {
					uikit.Input(query, p, uikit.InputProps{
						Variant:     uikit.FieldBorderless,
						Prefix:      icons.Search,
						Placeholder: "Search models…",
						Disabled:    disabled,
					}).Key(keyPrefix + "-model-search").OnChange(func() { changed(query.Peek()) })
				})
				theme.HDivider(p.BorderSubtle)
			})

			ui.Show(func() bool { return len(models.Get().Models) > 0 }, func() {
				ui.Show(func() bool { return len(rows.Get()) > 0 }, func() {
					ui.ScrollView().Key(keyPrefix+"-model-list").Style(fill, style.MaxHeight(176), style.Padding(4)).Children(func() {
						ui.For(rows, func(r botModelListRow) string { return r.key }, func(r botModelListRow) {
							if r.heading != "" {
								uikit.ProviderHeading(r.heading, p)
								return
							}
							uikit.ModelRow(p, uikit.ModelRowProps{
								Label:   r.label,
								Detail:  rx.Const(r.detail),
								Checked: v.read(func() bool { return readDraft().Model == r.id }),
							}).Key(keyPrefix + "-" + r.key).Disabled(func() bool { return rx.On(disabled) }).OnClick(func() {
								v.change(func() {
									m := ui.Untrack(models.Get)
									editDraft(func(d *BotLaunchDraft) {
										d.Model = r.id
										d.Reconcile(m)
									})
								})
							})
						})
					})
				}, func() {
					ui.Row().Style(fill, style.Padding(10, 12)).Children(func() {
						ui.Text("No models match.").Style(v.small(p.TextMuted))
					})
				})
			})

			ui.Show(func() bool { return note.Get() != "" }, func() {
				ui.Row().Style(fill, style.Padding(10, 12), style.Gap(8), style.Align(style.Center)).Children(func() {
					ui.Show(func() bool { return models.Get().Status == uikit.ModelsLoading }, func() {
						uikit.Spinner(12, p.TextMuted)
					})
					ui.Text(note.Get).Style(v.small(p.TextMuted), style.Grow(1), style.MinWidth(0))
				})
			})

			hasEfforts := func() bool { return len(efforts.Get()) > 0 }
			ui.Show(func() bool { return hasEfforts() || offersFast.Get() }, func() {
				theme.HDivider(p.BorderSubtle)
				ui.Column().Style(fill, style.Padding(6, 10), style.Gap(4)).Children(func() {
					ui.Show(hasEfforts, func() {
						at := v.read(func() int {
							cur := readDraft().Effort
							for i, st := range efforts.Get() {
								if st.Value == cur {
									return i
								}
							}
							return 0
						})
						stopName := func(idx int) string {
							list := efforts.Get()
							if idx >= 0 && idx < len(list) {
								return list[idx].Label
							}
							return ""
						}
						ui.Row().Style(fill, style.Height(theme.ControlSM), style.Gap(10), style.Align(style.Center)).Children(func() {
							ui.Text("Effort").Style(v.small(p.TextSecondary), style.SingleLine(true), style.Width(44), style.NoShrink(true))
							uikit.StopSlider(p, uikit.StopSliderProps{
								Label: "Effort",
								Stops: func() int { return len(efforts.Get()) },
								At:    at,
								Name:  stopName,
								OnMove: func(to int) {
									list := efforts.Peek()
									if to >= 0 && to < len(list) {
										v.change(func() {
											editDraft(func(d *BotLaunchDraft) { d.Effort = list[to].Value })
										})
									}
								},
							}).Key(keyPrefix + "-effort")
							ui.Text(func() string { return stopName(at()) }).
								Style(v.small(p.TextPrimary), medium, style.SingleLine(true), style.Width(52), style.NoShrink(true), style.TextAlign(style.End))
						})
					})
					ui.Show(offersFast.Get, func() {
						fastOn, fastChanged := control(v, func() bool { return readDraft().Fast }, func(on bool) {
							editDraft(func(d *BotLaunchDraft) { d.Fast = on })
						})
						ui.Row().Style(fill, style.Height(theme.ControlSM), style.Gap(8), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.Zap).Style(square(13), style.TextColor(p.TextSecondary))
							ui.Text("Fast").Style(v.small(p.TextSecondary), style.SingleLine(true), style.Grow(1))
							uikit.Switch(fastOn, p, uikit.SwitchProps{
								Size: theme.SizeSM, Label: "Fast mode", Disabled: disabled, OnChange: fastChanged,
							}).Key(keyPrefix + "-fast")
						})
					})
				})
			})
		})

		ui.Show(v.read(func() bool { return readDraft().Model == "" }), func() {
			ui.Text("Using your chat default. Background runs use your Agents setting.").
				Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted))
		})
	})
}
