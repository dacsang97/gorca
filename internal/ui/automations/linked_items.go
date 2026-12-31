package automations

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type BotItemOption struct {
	UID, Title, Status string
	Number             int
}

func (it BotItemOption) label() string { return fmt.Sprintf("#%d · %s", it.Number, it.Title) }

func (s *State) OpenCreateForItem(machineID, botID string, machines []MachineInfo, item BotItemOption) {
	s.newDraft(machineID, machines)
	d := &s.Editor
	d.item = &item
	d.DestinationIndex.Set(1)
	d.BotID.Set(botID)
	d.Name.Set(fmt.Sprintf("Follow up on item #%d", item.Number))
	d.PromptBuf.Set(ui.NewTextBuffer(fmt.Sprintf("Read item #%d and its latest activity. If it is closed, stop. Otherwise check what changed, add a short update to the item and flag anything that needs my decision.", item.Number)))
	d.Preset.Set("once")
	loc, err := time.LoadLocation(d.Timezone.Peek())
	if err != nil {
		loc = time.Local
	}
	d.OnceDate.Set(time.Now().In(loc).AddDate(0, 0, 1).Format(time.DateOnly))
	d.openEditor()
}

func (v *view) linkedItems() {
	if v.cb.OnLoadItems == nil || v.cb.OnOpenItem == nil {
		return
	}
	type target struct{ machine, bot, id string }
	ui.DynamicOn(func() target {
		r := v.selected.Get()
		if b := r.Automation.Bot; b != nil {
			return target{r.MachineID, b.BotID, r.Automation.ID}
		}
		if v.s.ArchivedRun != nil && r.MachineID == v.s.FilterBotMachineID {
			return target{r.MachineID, v.s.FilterBotID, r.Automation.ID}
		}
		return target{}
	}, func(t target) {
		if t.bot == "" || t.id == "" {
			return
		}
		items := ui.NewSignalFunc([]BotItemOption(nil), nil)
		failed := ui.NewSignal(false)
		closed := false
		ui.OnCleanup(func() { closed = true })
		load := func() {
			failed.Set(false)
			v.cb.OnLoadItems(t.machine, t.bot, t.id, func(list []BotItemOption, err error) {
				if closed {
					return
				}
				failed.Set(err != nil)
				items.Set(list)
			})
		}
		load()
		ui.Show(failed.Get, func() {
			uikit.Button("Couldn’t load linked items · Retry", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(load)
		})
		ui.For(items, func(it BotItemOption) int { return it.Number }, func(it BotItemOption) {
			ui.ButtonBase().Key(fmt.Sprintf("auto-item-%d", it.Number)).Label("Open item "+it.label()).Tooltip(it.Title).
				Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(theme.RadiusSM), style.Background(v.p.FillTertiary), style.Hover(style.Background(v.p.FillSecondary)), style.Cursor(style.CursorPointer)).
				OnClick(func() { v.cb.OnOpenItem(t.machine, t.bot, it.Number) }).Children(func() {
				ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text("Item "+it.label()).Style(v.value, ellipsis, style.Grow(1), style.MinWidth(0), style.TextColor(v.p.TextPrimary))
					ui.Text(strings.ReplaceAll(it.Status, "_", " ")).Style(v.note, style.NoShrink(true))
					ui.Icon(icons.ExternalLink).Style(style.Width(12), style.Height(12), style.TextColor(v.p.TextMuted))
				})
			})
		})
	})
}
