package uikit

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestUIKitPrimitivesRenderAndInteractInDarkAndLight(t *testing.T) {
	for _, pal := range []theme.Palette{theme.Dark, theme.Light} {
		segIdx := 0
		swOn := false
		chk := false
		inpVal := ""
		modalOpen := true
		expanded := false
		fontVal := 13
		confirmed := false
		closed := false

		tester := ui.NewTester(func(c *ui.Context) {
			c.SetTheme(pal.UITheme())
			ui.Column(c).Fill().Padding(16).Gap(10).Background(pal.BgPanel).Children(func() {
				Toolbar(c, pal, func() {
					ActionIcon(c, icons.Plus, pal, ActionIconProps{Title: "Quick add"})
					Segmented(c, &segIdx, []string{"Split", "Unified"}, pal, SegmentedProps{})
				})
				SectionGroup(c, "Preferences", "Configure appearance and behavior.", pal, func() {
					SettingRow(c, "Account guard", "Restrict inbound connections.", icons.Shield, pal, func() {
						Switch(c, &swOn, pal, SwitchProps{Label: "Account guard", ShowState: true})
					})
					theme.HDivider(c, pal.BorderSubtle)
					SettingRow(c, "Font size", "", nil, pal, func() {
						dec, inc := Stepper(c, "13 pt", "Decrease font", "Increase font", fontVal > 10, fontVal < 24, pal)
						if dec {
							fontVal--
						}
						if inc {
							fontVal++
						}
					})
				})
				Checkbox(c, &chk, "Transfer continuity credentials", false, pal)
				Field(c, "Workspace name", "Lowercase slug", "", pal, func() {
					Input(c, &inpVal, pal, InputProps{Label: "Workspace name", Placeholder: "my-space", Clearable: true})
				})
				SpaceAvatar(c, theme.SpaceColor(0), 18)
				AgentStatus(c, state.UrgencyWorking, false, pal)
				AgentStatus(c, state.UrgencyBlocked, false, pal)
				CollapsibleCard(c, "Tool: go test", "Done", ToneSuccess, &expanded, pal, nil, func() {
					ui.Text(c, "ok ./internal/ui/uikit")
				})
				Alert(c, "Runtime notice", pal, AlertProps{Tone: ToneWarning, Description: "Restart required."})
			})
			if Modal(c, &modalOpen, pal, ModalProps{
				Title:   "Confirm Action",
				OkText:  "Apply",
				OnClose: func() { closed = true },
			}, func() {
				ui.Text(c, "Proceed with workspace setup?")
			}) {
				confirmed = true
				modalOpen = false
			}
		}, 900, 760)
		tester.Frame()

		if err := tester.Click("Apply"); err != nil || !confirmed || modalOpen {
			t.Fatalf("modal primary action failed (dark=%v): err=%v confirmed=%v open=%v", pal.IsDark, err, confirmed, modalOpen)
		}
		tester.Frame()

		if err := tester.Click("Unified"); err != nil || segIdx != 1 {
			t.Fatalf("segmented click failed (dark=%v): err=%v idx=%d", pal.IsDark, err, segIdx)
		}
		if err := tester.Click("Off"); err != nil || !swOn {
			t.Fatalf("switch state click failed (dark=%v): err=%v sw=%v", pal.IsDark, err, swOn)
		}
		if err := tester.Click("Increase font"); err != nil || fontVal != 14 {
			t.Fatalf("stepper increment failed (dark=%v): err=%v val=%d", pal.IsDark, err, fontVal)
		}
		if err := tester.Click("Transfer continuity credentials"); err != nil || !chk {
			t.Fatalf("checkbox click failed (dark=%v): err=%v chk=%v", pal.IsDark, err, chk)
		}
		if err := tester.Click("Tool: go test"); err != nil || !expanded {
			t.Fatalf("collapsible card click failed (dark=%v): err=%v", pal.IsDark, err)
		}

		// Reopen modal and dismiss via Close button -> must invoke OnClose
		modalOpen = true
		tester.Frame()
		if err := tester.Click("Close"); err != nil || modalOpen || !closed {
			t.Fatalf("modal close button failed (dark=%v): err=%v open=%v closed=%v", pal.IsDark, err, modalOpen, closed)
		}
	}
}

func TestCheckedCheckboxKeepsDarkSurfaceWithoutHover(t *testing.T) {
	const label = "Transfer Mobile & Remote Server pairings to GOrca"
	p := theme.Dark
	checked := true
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(p.UITheme())
		ui.Column(c).Fill().Padding(10).Background(p.BgSurface).Children(func() {
			Checkbox(c, &checked, label, false, p)
		})
	}, 480, 120)
	assertReadable := func(phase string) ui.Rect {
		t.Helper()
		control, ok := tester.AccessByRole(ui.RoleCheckBox, label)
		if !ok || !control.Checked || control.Offscreen {
			t.Fatalf("%s: checked handoff checkbox not exposed: %+v", phase, control)
		}
		b := control.Bounds
		// Sample the middle of the row, away from the checkmark and label.
		pixel := tester.Image().RGBAAt(int(b.X+b.W-20), int(b.Y+b.H/2))
		if pixel.R > 80 || pixel.G > 80 || pixel.B > 80 {
			t.Fatalf("%s: checked row painted a light background beneath light text: %v", phase, pixel)
		}
		return b
	}
	b := assertReadable("rest")
	tester.Move(b.X+b.W-20, b.Y+b.H/2)
	tester.Advance(time.Second)
	assertReadable("hover")
	tester.Move(0, 0)
	tester.Advance(time.Second)
	assertReadable("after hover")
}

func TestDropdownButtonLeftAlignsLabelAndPinsChevronRight(t *testing.T) {
	p := theme.Dark
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(p.UITheme())
		ui.Column(c).Width(480).Padding(16).Gap(8).Background(p.BgPanel).Children(func() {
			Button(c.Key("dd-block"), "This computer", p, ButtonProps{
				Variant:      BtnDefault,
				TrailingIcon: icons.ChevronDown,
				Block:        true,
				Label:        "Host select",
			})
			Button(c.Key("cta-block"), "Save Changes", p, ButtonProps{
				Variant: BtnPrimary,
				Block:   true,
				Label:   "Save CTA",
			})
		})
	}, 520, 200)
	tester.Frame()

	ddBtn, ok := tester.Find("Host select")
	if !ok {
		t.Fatal("expected Host select button")
	}
	ddText, ok := tester.Find("This computer")
	if !ok {
		t.Fatal("expected This computer label")
	}
	if offset := ddText.X - ddBtn.X; offset > 20 {
		t.Fatalf("dropdown text must be left-aligned inside wide trigger, got left offset %.1f (btn=%+v text=%+v)", offset, ddBtn, ddText)
	}

	ctaBtn, ok := tester.Find("Save CTA")
	if !ok {
		t.Fatal("expected Save CTA button")
	}
	ctaText, ok := tester.Find("Save Changes")
	if !ok {
		t.Fatal("expected Save Changes label")
	}
	if offset := ctaText.X - ctaBtn.X; offset < 120 {
		t.Fatalf("regular block CTA text should stay centered, got left offset %.1f (btn=%+v text=%+v)", offset, ctaBtn, ctaText)
	}
}

func TestOrcaButtonStates(t *testing.T) {
	for _, p := range []theme.Palette{theme.Light, theme.Dark} {
		bg, _, fg := buttonPalette(p, BtnDanger, stateRest, false)
		want := p.Danger
		if p.IsDark {
			want = want.Alpha(.6)
		}
		if bg != want || fg != ui.Hex("#ffffff") {
			t.Error("destructive actions need scheme-specific label ink")
		}
		bg, _, fg = buttonPalette(p, BtnPrimary, stateHover, false)
		if bg != p.Solid.Alpha(.9) || fg != p.SolidText {
			t.Error("primary hover should retain primary label ink")
		}
		bg, border, _ := buttonPalette(p, BtnDefault, stateRest, false)
		if border != p.InputBorder || (p.IsDark && bg != p.InputBorder.Alpha(.3)) || (!p.IsDark && bg != p.BgPanel) {
			t.Error("outline button should use the native input border and Orca fill")
		}
		for _, st := range []interactState{stateRest, stateHover, stateActive} {
			bg, border, _ := buttonPalette(p, BtnGhost, st, false)
			iconBg, iconBorder := actionIconSurface(p, IconBorderless, st, false)
			if bg != iconBg || border != iconBorder {
				t.Errorf("ghost and icon surfaces disagree at %d", st)
			}
		}
	}
}
