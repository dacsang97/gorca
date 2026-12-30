package uikit

import (
	"bytes"
	"image/color"
	"strconv"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// clean fails the test for what a retained view must not do: read state
// outside a binding, or write a signal another component owns.
func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for what, found := range map[string][]string{"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(), "static effects": tt.StaticEffects()} {
		if len(found) > 0 {
			t.Errorf("%s: %v", what, found)
		}
	}
}

func TestUIKitPrimitivesRenderAndInteractInDarkAndLight(t *testing.T) {
	for _, dark := range []bool{true, false} {
		p := theme.Colors
		segIdx := ui.NewSignal(0)
		swOn, chk, modalOpen, expanded := ui.NewSignal(false), ui.NewSignal(false), ui.NewSignal(true), ui.NewSignal(false)
		inpVal, fontVal := ui.NewSignal(""), ui.NewSignal(13)
		confirmed, closed, renders := false, false, 0

		tester := ui.NewTester(func() {
			renders++
			ui.Current().SetTheme(theme.Light.UITheme())
			if dark {
				ui.Current().SetTheme(theme.Dark.UITheme())
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(10), s.Background(p.BgPanel)).Children(func() {
				Toolbar(p, func() {
					ActionIcon(icons.Plus, p, ActionIconProps{Title: "Quick add"})
					Segmented(segIdx, []string{"Split", "Unified"}, p, SegmentedProps{})
				})
				SectionGroup("Preferences", "Configure appearance and behavior.", p, func() {
					SettingRow("Account guard", "Restrict inbound connections.", icons.Shield, p, func() {
						Switch(swOn, p, SwitchProps{Label: "Account guard", ShowState: true})
					})
					theme.HDivider(p.BorderSubtle)
					SettingRow("Font size", "", nil, p, func() {
						Stepper(func() string { return strconv.Itoa(fontVal.Get()) + " pt" }, p, StepperProps{
							DecLabel: "Decrease font", IncLabel: "Increase font",
							CanDec: func() bool { return fontVal.Get() > 10 }, CanInc: func() bool { return fontVal.Get() < 14 },
							OnDec: func() { fontVal.Set(fontVal.Peek() - 1) }, OnInc: func() { fontVal.Set(fontVal.Peek() + 1) },
						})
					})
				})
				Checkbox(chk, "Transfer continuity credentials", nil, p, nil)
				Field("Workspace name", "Lowercase slug", nil, p, func() {
					Input(inpVal, p, InputProps{Label: "Workspace name", Placeholder: "my-space", Clearable: true})
				})
				SpaceAvatar(theme.SpaceColor(0), 18)
				AgentStatus(func() state.Urgency { return state.UrgencyWorking }, false, p)
				AgentStatus(func() state.Urgency { return state.UrgencyBlocked }, false, p)
				CollapsibleCard("Tool: go test", func() CardBadge { return CardBadge{"Done", ToneSuccess} }, expanded, p, nil, func() {
					ui.Text("ok ./internal/ui/uikit")
				})
				Alert("Runtime notice", p, AlertProps{Tone: ToneWarning, Description: func() string { return "Restart required." }})
			})
			Modal(modalOpen, p, ModalProps{
				Title:   "Confirm Action",
				OkText:  "Apply",
				OnOk:    func() { confirmed = true; modalOpen.Set(false) },
				OnClose: func() { closed = true },
			}, func() {
				ui.Text("Proceed with workspace setup?")
			})
		}, 900, 760)
		tester.SetDark(dark)
		tester.Frame()

		click := func(name string) {
			t.Helper()
			if err := tester.Click(name); err != nil {
				t.Fatalf("dark=%v: %v", dark, err)
			}
			tester.Advance(time.Second)
		}
		if click("Apply"); !confirmed || modalOpen.Peek() || !closed || tester.HasText("Proceed with workspace setup?") {
			t.Fatalf("modal primary action failed (dark=%v): confirmed=%v open=%v closed=%v", dark, confirmed, modalOpen.Peek(), closed)
		}
		if click("Unified"); segIdx.Peek() != 1 {
			t.Fatalf("segmented click failed (dark=%v): idx=%d", dark, segIdx.Peek())
		}
		if click("Off"); !swOn.Peek() || !tester.HasExactText("On") {
			t.Fatalf("switch state click failed (dark=%v): sw=%v", dark, swOn.Peek())
		}
		click("Increase font")
		_ = tester.Click("Increase font") // disabled at its end
		if fontVal.Peek() != 14 || !tester.HasExactText("14 pt") {
			t.Fatalf("stepper increment failed (dark=%v): val=%d", dark, fontVal.Peek())
		}
		if click("Transfer continuity credentials"); !chk.Peek() {
			t.Fatalf("checkbox click failed (dark=%v)", dark)
		}
		if click("Tool: go test"); !expanded.Peek() || !tester.HasText("ok ./internal/ui/uikit") {
			t.Fatalf("collapsible card click failed (dark=%v)", dark)
		}

		// Reopen modal and dismiss via Close button -> must invoke OnClose
		closed = false
		modalOpen.Set(true)
		tester.Advance(time.Second)
		if click("Close"); modalOpen.Peek() || !closed {
			t.Fatalf("modal close button failed (dark=%v): open=%v closed=%v", dark, modalOpen.Peek(), closed)
		}
		if renders != 1 {
			t.Errorf("the view ran %d times, want once", renders)
		}
		clean(t, tester)
	}
}

func TestSpinnerOnlyRepaints(t *testing.T) {
	SetAnimationsActive(true)
	t.Cleanup(func() { SetAnimationsActive(true) })
	binds := 0
	tt := ui.NewTester(func() {
		ui.Text(func() string { binds++; return "label" })
		Spinner(16, theme.Colors.TextPrimary)
	}, 80, 40)
	tt.Frame()
	first, before := tt.Image(), tt.Stats()
	tt.Advance(4 * brailleStep)
	if bytes.Equal(first.Pix, tt.Image().Pix) {
		t.Fatal("the spinner did not turn")
	}
	if after := tt.Stats(); after.Made != before.Made || binds != 1 {
		t.Fatalf("turning made %d nodes and ran the label %d times", after.Made-before.Made, binds)
	}

	SetAnimationsActive(false)
	tt.Frame()
	still := tt.Image()
	tt.Advance(4 * brailleStep)
	if !bytes.Equal(still.Pix, tt.Image().Pix) {
		t.Fatal("the spinner turns in an unfocused window")
	}
	if n := tt.Timers(); n != 0 {
		t.Fatalf("a still spinner keeps %d timers", n)
	}
	clean(t, tt)
}

func TestCheckedCheckboxKeepsDarkSurfaceWithoutHover(t *testing.T) {
	const label = "Transfer Mobile & Remote Server pairings to GOrca"
	p := theme.Colors
	checked := ui.NewSignal(true)
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(theme.Dark.UITheme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10), s.Background(p.BgSurface)).Children(func() {
			Checkbox(checked, label, nil, p, nil)
		})
	}, 480, 120)
	tester.SetDark(true)
	tester.Frame()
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
	tester.MoveTo(ui.Point{X: b.X + b.W - 20, Y: b.Y + b.H/2})
	tester.Advance(time.Second)
	assertReadable("hover")
	tester.MoveTo(ui.Point{})
	tester.Advance(time.Second)
	assertReadable("after hover")
}

func TestDropdownButtonLeftAlignsLabelAndPinsChevronRight(t *testing.T) {
	p := theme.Dark
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(p.UITheme())
		ui.Column().Style(s.Width(480), s.Padding(16), s.Gap(8), s.Background(p.BgPanel)).Children(func() {
			Button("This computer", p, ButtonProps{
				Variant:      BtnDefault,
				TrailingIcon: icons.ChevronDown,
				Block:        true,
				Label:        "Host select",
			})
			Button("Save Changes", p, ButtonProps{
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

func TestButtonColorsFollowThemeAndState(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := theme.Light
		if dark {
			p = theme.Dark
		}
		over := func(c s.Color) color.RGBA { v := c.Over(p.BgPanel); return color.RGBA{v.R, v.G, v.B, 255} }
		tt := ui.NewTester(func() {
			ui.Current().SetTheme(p.UITheme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(12), s.Align(s.Start), s.Background(theme.Colors.BgPanel)).Children(func() {
				Button("Delete", theme.Colors, ButtonProps{Variant: BtnDanger})
				Button("Create", theme.Colors, ButtonProps{Variant: BtnPrimary})
				Button("Outline", theme.Colors, ButtonProps{})
				Button("Ghost", theme.Colors, ButtonProps{Variant: BtnGhost})
				ActionIcon(icons.Plus, theme.Colors, ActionIconProps{Title: "Icon"})
			})
		}, 300, 300)
		tt.SetDark(dark)
		tt.Frame()
		fill := func(name string) color.RGBA {
			t.Helper()
			// By role: a tooltip says the same name once the button is hovered.
			b, ok := tt.AccessByRole(ui.RoleButton, name)
			if !ok {
				t.Fatalf("missing %s", name)
			}
			return tt.Image().RGBAAt(int(b.Bounds.X+3), int(b.Bounds.Y+b.Bounds.H/2))
		}
		near := func(name string, got, want color.RGBA) {
			t.Helper()
			for _, d := range []int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
				if d < -2 || d > 2 {
					t.Errorf("dark=%v: %s = %v, want %v", dark, name, got, want)
					return
				}
			}
		}
		danger, outline := p.Danger, p.BgPanel
		if dark {
			danger, outline = danger.Alpha(.6), p.BgInput
		}
		near("destructive", fill("Delete"), over(danger))
		near("outline", fill("Outline"), over(outline))
		near("ghost", fill("Ghost"), over(s.Transparent))
		hover := func(name string) color.RGBA {
			t.Helper()
			if err := tt.Hover(name); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			return fill(name)
		}
		near("primary hover", hover("Create"), over(p.SolidHover))
		near("ghost and icon hover", hover("Ghost"), hover("Icon"))
		clean(t, tt)
	}
}
