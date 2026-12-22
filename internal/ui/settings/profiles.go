package settings

import (
	"slices"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func (v *view) profilesPage() {
	p, cb := v.p, v.cb
	if cb.RenderCloudAccount != nil {
		cb.RenderCloudAccount()
	}
	profiles := rx.DeriveDeep(func() []orcarpc.ProfileSummaryItem {
		if cb.Profiles == nil {
			return nil
		}
		return slices.Clone(cb.Profiles())
	}, &v.s.Rev)
	activeID := rx.Derive(func() string {
		if cb.ActiveProfileID == nil {
			return ""
		}
		return cb.ActiveProfileID()
	}, &v.s.Rev)
	name := func(prof orcarpc.ProfileSummaryItem) string {
		if prof.Name == "" {
			return prof.ID
		}
		return prof.Name
	}

	uikit.SectionGroup("Available profiles", "Each profile keeps its own workspaces, session tabs, and credentials.", p, func() {
		ui.Show(func() bool { return len(profiles.Get()) == 0 }, func() {
			uikit.SettingRow("No profiles available", "Connect to the runtime to load profiles.", nil, p, nil)
		})
		eachRow(profiles, func(prof orcarpc.ProfileSummaryItem) string { return prof.ID }, p.Border, false, func(prof func() orcarpc.ProfileSummaryItem) {
			id := ui.Untrack(prof).ID
			settingRow(p, func() string { return name(prof()) }, func() string {
				if prof().Name == "" {
					return ""
				}
				return id
			}, func() {
				ui.Show(func() bool { return activeID.Get() == id }, func() {
					uikit.StatusBadge("Active", uikit.ToneAccent, p)
				}, func() {
					uikit.Button("Switch", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
						Label(func() string { return "Switch to " + name(prof()) }).
						OnClick(func() {
							if cb.OnSwitchProfile != nil {
								cb.OnSwitchProfile(id)
							}
						})
				})
			})
		})
	})
	if cb.OnImportProfile != nil {
		uikit.SectionGroup("Migration", "", p, func() {
			uikit.SettingRow("Import from Orca", "Copy Orca's projects again, or move its Mobile and Remote Server pairings to GOrca.", nil, p, func() {
				uikit.Button("Import…", p, uikit.ButtonProps{Size: theme.SizeSM}).OnClick(cb.OnImportProfile)
			})
		})
	}
}
