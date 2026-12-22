package uikit

import (
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MachineNameMaxLen bounds a machine's display name so it still fits the
// sidebar header and the machine filter beside its status dot.
const MachineNameMaxLen = 64

// MachineRename is the state of one Rename Machine dialog. The name it sets
// is GOrca's own label for the machine on this computer: the saved link, the
// remote machine and other apps sharing the profile keep their names.
type MachineRename struct {
	Open     *ui.Signal[bool]
	Draft    *ui.Signal[string]
	ID       string
	Original string // the name the saved link carries
	Detail   string // where the machine is, as "host · Orca link"
	Custom   string // the label set before this dialog opened; "" uses Original
}

// NewMachineRename returns the state of a closed dialog.
func NewMachineRename() *MachineRename {
	return &MachineRename{Open: ui.NewSignal(false), Draft: ui.NewSignal("")}
}

// Begin opens the dialog for one machine, seeded with its current label so a
// canceled draft never comes back on the next open.
func (r *MachineRename) Begin(id, original, detail, custom string) {
	r.ID, r.Original, r.Detail, r.Custom = id, original, detail, custom
	if custom == "" {
		custom = original
	}
	r.Draft.Set(custom)
	r.Open.Set(true)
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
func MachineRenameDialog(r *MachineRename, p theme.Palette, save func(id, label string)) {
	commit := func() (string, bool) { return MachineRenameCommit(r.Original, r.Custom, r.Draft.Get()) }
	tooLong := func() bool { return utf8.RuneCountInString(strings.TrimSpace(r.Draft.Get())) > MachineNameMaxLen }
	finish := func(label string) {
		r.Open.Set(false)
		if save != nil {
			save(r.ID, label)
		}
	}
	submit := func() {
		if label, ok := commit(); ok {
			finish(label)
		}
	}
	Modal(r.Open, p, ModalProps{
		Title:      "Rename machine",
		Width:      420,
		OkText:     "Save",
		OkDisabled: func() bool { _, ok := commit(); return !ok },
		OnOk:       submit,
		FooterStart: func() {
			if r.Custom == "" {
				return
			}
			Button("Use saved name", p, ButtonProps{
				Variant: BtnGhost, Size: theme.SizeSM, Icon: icons.RotateCcw,
				Tooltip: "Show this machine as “" + r.Original + "” again",
			}).OnClick(func() { finish("") })
		},
	}, func() {
		machineIdentityCard(r, p)
		ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			ui.Text("Display name").Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary))
			Input(r.Draft, p, InputProps{
				Label: "Display name", Placeholder: r.Original, Clearable: true, Invalid: tooLong, AutoFocus: true,
			}).OnSubmit(submit)
			ui.Text(func() string {
				if tooLong() {
					return "Use 64 characters or fewer."
				}
				return "Only GOrca on this computer shows this name. Leave it blank to use the saved name."
			}).Style(s.FontSize(theme.FontXS), s.Pretty(true), s.TextColor(func() s.Color {
				if tooLong() {
					return p.Danger
				}
				return p.TextMuted
			}))
		})
	})
}

// machineIdentityCard shows which machine is being renamed by what does not
// change: the saved name and where it is.
func machineIdentityCard(r *MachineRename, p theme.Palette) {
	ui.Row().Style(s.Width(s.Fill), s.Padding(10, 12), s.Gap(10), s.Align(s.Center), s.Radius(theme.RadiusMD), s.Background(p.FillQuaternary), s.BorderWidth(1), s.BorderColor(p.BorderSubtle)).Children(func() {
		ui.Row().Style(s.Width(30), s.Height(30), s.Radius(theme.RadiusMD-1), s.Background(p.FillTertiary), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Icon(icons.Server).Style(s.Width(15), s.Height(15), s.TextColor(p.TextSecondary))
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(r.Original).Style(s.FontSize(theme.FontSM+0.5), s.FontWeight(s.Weight(theme.WeightMedium)), s.TextColor(p.TextPrimary), s.SingleLine(true), s.Ellipsis("…")).Tooltip(r.Original)
			if r.Detail != "" {
				ui.Text(r.Detail).Style(s.FontSize(theme.FontXS), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…")).Tooltip(r.Detail)
			}
		})
		if r.Custom != "" {
			Tag("Shown as "+r.Custom, p, TagProps{Round: true}).Style(s.MaxWidth(150)).Tooltip("Shown as " + r.Custom)
		}
	})
}
