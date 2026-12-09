package uikit

import (
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// MachineNameMaxLen bounds a machine's display name so it still fits the
// sidebar header and the machine filter beside its status dot.
const MachineNameMaxLen = 64

// MachineRename is the state of one Rename Machine dialog. The name it sets
// is GOrca's own label for the machine on this computer: the saved link, the
// remote machine and other apps sharing the profile keep their names.
type MachineRename struct {
	Open     bool
	ID       string
	Original string // the name the saved link carries
	Detail   string // where the machine is, as "host · Orca link"
	Custom   string // the label set before this dialog opened; "" uses Original
	Draft    string
	focus    bool
}

// Begin opens the dialog for one machine, seeded with its current label so a
// canceled draft never comes back on the next open.
func (r *MachineRename) Begin(id, original, detail, custom string) {
	*r = MachineRename{Open: true, ID: id, Original: original, Detail: detail, Custom: custom, Draft: custom, focus: true}
	if r.Draft == "" {
		r.Draft = original
	}
}

// MachineRenameCommit applies the rename rule. A blank name, or the saved
// name itself, clears the custom label. ok is false when the draft changes
// nothing or is too long.
func MachineRenameCommit(original, custom, draft string) (label string, ok bool) {
	name := strings.Join(strings.Fields(draft), " ")
	if utf8.RuneCountInString(name) > MachineNameMaxLen {
		return "", false
	}
	if name == original {
		name = ""
	}
	return name, name != custom
}

// MachineRenameDialog renders the dialog while r.Open and calls save with the
// machine ID and the new label ("" restores the saved name).
func MachineRenameDialog(c *ui.Context, r *MachineRename, p theme.Palette, save func(id, label string)) {
	if r == nil || !r.Open {
		return
	}
	label, ok := MachineRenameCommit(r.Original, r.Custom, r.Draft)
	tooLong := utf8.RuneCountInString(strings.TrimSpace(r.Draft)) > MachineNameMaxLen
	var submitted, reset bool
	confirmed := Modal(c, &r.Open, p, ModalProps{
		Title:      "Rename machine",
		Width:      420,
		OkText:     "Save",
		OkDisabled: !ok,
		FooterStart: func() {
			if r.Custom == "" {
				return
			}
			if Button(c, "Use saved name", p, ButtonProps{
				Variant: BtnGhost, Size: theme.SizeSM, Icon: icons.RotateCcw,
				Tooltip: "Show this machine as “" + r.Original + "” again",
			}).Clicked() {
				reset = true
			}
		},
		OnClose: func() { *r = MachineRename{} },
	}, func() {
		machineIdentityCard(c, r, p)
		ui.Column(c).FillWidth().Gap(6).Children(func() {
			ui.Text(c, "Display name").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
			input := Input(c, &r.Draft, p, InputProps{
				Label: "Display name", Placeholder: r.Original, Clearable: true, Invalid: tooLong,
			})
			if r.focus {
				r.focus = false
				input.Focus()
			}
			submitted = input.Submitted()
			hint, hintColor := "Only GOrca on this computer shows this name. Leave it blank to use the saved name.", p.TextMuted
			if tooLong {
				hint, hintColor = "Use 64 characters or fewer.", p.Danger
			}
			ui.Text(c, hint).FontSize(theme.FontXS).TextColor(hintColor).Wrap().Pretty()
		})
	})
	switch {
	case reset:
		label = ""
	case !(confirmed || submitted) || !ok:
		return
	}
	id := r.ID
	*r = MachineRename{}
	if save != nil {
		save(id, label)
	}
}

// machineIdentityCard shows which machine is being renamed by what does not
// change: the saved name and where it is.
func machineIdentityCard(c *ui.Context, r *MachineRename, p theme.Palette) {
	ui.Row(c).FillWidth().Padding(10, 12).Gap(10).AlignItems(ui.Center).
		Radius(theme.RadiusMD).Background(p.FillQuaternary).Border(1, p.BorderSubtle).Children(func() {
		ui.Row(c).Size(30, 30).Radius(theme.RadiusMD - 1).Background(p.FillTertiary).
			AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
			ui.Icon(c, icons.Server).Size(15, 15).TextColor(p.TextSecondary)
		})
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, r.Original).FontSize(theme.FontSM + 0.5).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).
				SingleLine().Ellipsis("…").Tooltip(r.Original)
			if r.Detail != "" {
				ui.Text(c, r.Detail).FontSize(theme.FontXS).TextColor(p.TextMuted).
					SingleLine().Ellipsis("…").Tooltip(r.Detail)
			}
		})
		if r.Custom != "" {
			Tag(c, "Shown as "+r.Custom, p, TagProps{Round: true}).MaxWidth(150).Tooltip("Shown as " + r.Custom)
		}
	})
}
