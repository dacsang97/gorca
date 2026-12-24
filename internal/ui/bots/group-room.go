package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// groupForm makes a group, or changes the one being edited.
func (v *view) groupForm() {
	s, p := v.s, v.p
	busy := v.busy("create")
	name := v.read(func() string { return strings.TrimSpace(s.DraftName) })
	targetMachine := func() (string, bool) {
		if s.EditGroup.ID != "" {
			return s.EditGroup.MachineID, true
		}
		for _, b := range s.Bots {
			if s.Members[b.ID] {
				return b.MachineID, true
			}
		}
		return "", false
	}
	members := func() []string {
		var ids []string
		for _, b := range s.Bots {
			if s.Members[b.ID] {
				ids = append(ids, b.ID)
			}
		}
		return ids
	}
	scrollPage(func() {
		v.action("cancel-create", "Cancel", busy, func() { s.openPage("") })
		title, submit := "New group", "Create group"
		if s.EditGroup.ID != "" {
			title, submit = "Edit group", "Save group"
		}
		uikit.SectionGroup(title, "Choose two or more bots to work together.", p, func() {
			v.input(func() string { return s.DraftName }, func(name string) { s.DraftName = name }, uikit.InputProps{Placeholder: "Name", Label: "Name", AutoFocus: true, Disabled: busy}).Key("new-bot-name")
			type row struct{ id, name, agent, machineID string }
			rows := rx.DeriveDeep(func() []row {
				var rows []row
				for _, b := range s.Bots {
					if s.EditGroup.ID != "" && b.MachineID != s.EditGroup.MachineID {
						continue
					}
					detail := b.Agent
					if b.MachineID != "" && b.MachineName != "" {
						detail += " · " + b.MachineName
					}
					rows = append(rows, row{b.ID, b.Name, detail, b.MachineID})
				}
				return rows
			}, &s.Rev)
			ui.For(rows, func(r row) string { return r.id }, func(r row) {
				uikit.SettingRow(r.name, r.agent, nil, p, func() {
					disabled := v.read(func() bool {
						m, pinned := targetMachine()
						return pinned && r.machineID != m
					})
					v.toggle(func() bool { return s.Members[r.id] }, func(on bool) { setFlag(&s.Members, r.id, on) }, uikit.SwitchProps{Label: r.name, Disabled: disabled}).Key("member-" + r.id)
				})
			})
			uikit.Button(submit, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: func() bool { return name() == "" || len(members()) < 2 }}).
				Key("submit-create").OnClick(func() {
				if v.cb.OnGroupCreate != nil {
					v.change(func() { v.cb.OnGroupCreate(name(), members()) })
				}
			})
		})
	})
}
