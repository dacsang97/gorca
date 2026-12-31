package automations

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (s *State) backToList() {
	if s.fromRuns {
		s.ShowRunsList(s.RunsAutoFilterKey)
	} else {
		s.ShowAutomationsList()
	}
}

func (v *view) targetName(row HostAutomationRow) string {
	project, workspace := ResolveRowProjectAndWorkspace(row, v.machines.Get())
	if row.Automation.Bot == nil && row.Automation.WorkspaceMode == "existing" && workspace != "" {
		return workspace
	}
	return project
}

func (v *view) targetLabel(row HostAutomationRow) string {
	if v.cb.OnOpenTarget == nil {
		return ""
	}
	switch {
	case row.Automation.Bot != nil:
		if row.Automation.Bot.Chat != nil {
			return "Open bot chat"
		}
		return "Open bot"
	case row.Automation.WorkspaceID != nil && *row.Automation.WorkspaceID != "":
		return "Open workspace"
	case row.LatestRun != nil && row.LatestRun.WorkspaceID != nil && *row.LatestRun.WorkspaceID != "":
		return "Open latest workspace"
	}
	return ""
}

func (v *view) openTarget(row HostAutomationRow) {
	if v.cb.OnOpenTarget != nil {
		v.cb.OnOpenTarget(row)
	}
}

func (v *view) catalogNotice() {
	s := v.s
	ui.Show(v.has(func() bool { return len(s.CatalogErrors) > 0 }), func() {
		message := ui.NewMemo(func() string {
			s.Rev.Track()
			names := make([]string, 0, len(s.CatalogErrors))
			for _, name := range s.CatalogErrors {
				names = append(names, name)
			}
			slices.Sort(names)
			return "Couldn’t refresh automations on " + strings.Join(names, ", ") + ". Results may be out of date."
		})
		ui.Row().Style(style.Width(style.Fill), style.PaddingY(theme.Space1), style.PaddingX(v.gutter), style.Gap(theme.Space2), style.Align(style.Center), style.Background(v.p.BgSurface)).Children(func() {
			ui.Text(message.Get).Style(v.value, style.MinWidth(0), style.Grow(1), ellipsis).Tooltip(message.Get)
			if v.cb.OnRefresh != nil {
				uikit.Button("Retry", v.p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnGhost}).OnClick(v.cb.OnRefresh)
			}
		})
	})
}
