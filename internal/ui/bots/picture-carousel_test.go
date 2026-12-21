package bots

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type lookSave struct{ avatar, color, outfit string }

func pictureTester(t *testing.T, b Bot) (*State, *ui.Tester, *[]lookSave, func(string)) {
	t.Helper()
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "Picture")
	var saves []lookSave
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnLook: func(_ Bot, avatar, color, outfit string) { saves = append(saves, lookSave{avatar, color, outfit}) }}}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 380, 800)
	tt.Frame()
	return s, tt, &saves, func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
}

func TestPictureIsSavedOnlyWhenSaveIsPressed(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Agent: "claude", Avatar: "mascot:A1"}
	s, tt, saves, click := pictureTester(t, b)
	if _, ok := tt.Find("Save picture"); !ok {
		t.Fatalf("no Save: %v", tt.Texts())
	}
	if err := tt.Click("Save picture"); err == nil && len(*saves) != 0 {
		t.Fatal("Save with nothing changed saved")
	}
	click("Next picture")
	click("Color Lavender")
	click("Outfit Detective")
	if len(*saves) != 0 {
		t.Fatalf("choosing saved before Save: %v", *saves)
	}
	click("Save picture")
	if len(*saves) != 1 || (*saves)[0] != (lookSave{"mascot:B1", "#c9b8e8", "detective"}) {
		t.Fatalf("saved %v", *saves)
	}
	if s.Panel.prefs.page != "" || s.Panel.prefs.look != nil {
		t.Fatal("the Picture page stayed open with its draft after Save")
	}
}

func TestPictureCancelAndDefaultColorClearThemselves(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Avatar: "mascot:A1", AvatarColor: "#c9b8e8", AvatarOutfit: "party"}
	_, tt, saves, click := pictureTester(t, b)
	click("Color Sky")
	click("Outfit None")
	click("Save picture")
	if len(*saves) != 1 || (*saves)[0] != (lookSave{"mascot:A1", "", ""}) {
		t.Fatalf("the default color and no outfit save as \"\" so orcad clears them: %v", *saves)
	}
	_, tt, saves, click = pictureTester(t, b)
	click("Next picture")
	click("Cancel")
	if len(*saves) != 0 {
		t.Fatal("Cancel saved")
	}
	_ = tt
}

func TestAnUploadedPictureIsOneMoreFaceAndKeepsItsLook(t *testing.T) {
	b := Bot{ID: "b", Name: "Scout", Avatar: "upload:abc", AvatarColor: "#679EEB"}
	_, tt, saves, click := pictureTester(t, b)
	if tt.HasText("Outfit") {
		t.Fatal("an uploaded picture offers outfits")
	}
	click("Next picture")
	if !tt.HasText("Outfit") {
		t.Fatalf("a mascot offers no outfits: %v", tt.Texts())
	}
	click("Save picture")
	if len(*saves) != 1 || (*saves)[0].avatar != "mascot:A1" {
		t.Fatalf("saved %v", *saves)
	}
}

func TestOnlyABotWithALookIsDrawnAsALook(t *testing.T) {
	for name, tc := range map[string]struct {
		bot  Bot
		want bool
	}{
		"plain mascot":               {Bot{Avatar: "mascot:A1"}, false},
		"main's own tint":            {Bot{Avatar: "mascot:A1", AvatarColor: "#679EEB"}, false},
		"a picker color":             {Bot{Avatar: "mascot:A1", AvatarColor: "#c9b8e8"}, true},
		"an outfit":                  {Bot{Avatar: "mascot:A1", AvatarOutfit: "tie"}, true},
		"an outfit nobody knows":     {Bot{Avatar: "mascot:A1", AvatarOutfit: "crown"}, false},
		"an upload with a color":     {Bot{Avatar: "upload:x", AvatarColor: "#c9b8e8"}, false},
		"a mascot nobody knows":      {Bot{Avatar: "mascot:ZZ", AvatarOutfit: "tie"}, false},
		"an imported retired mascot": {Bot{Avatar: "mascot:S2", AvatarOutfit: "tie"}, true},
	} {
		if _, got := botLookOf(tc.bot); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestEveryOutfitHasItsArtForEveryMascotAtBothSizes(t *testing.T) {
	for _, id := range mascots {
		for _, outfit := range MascotOutfits {
			for _, large := range []bool{false, true} {
				base, _, _, _, art := mascotLook{id: id, color: DefaultMascotColor, outfit: outfit, large: large}.layers()
				if base == nil || art.sheet == nil || art.rect[2] <= 0 {
					t.Errorf("%s in %s (large=%v) has no art: base=%v sheet=%v rect=%v", id, outfit, large, base != nil, art.sheet != nil, art.rect)
				}
			}
		}
	}
	if _, rim, _, _, _ := (mascotLook{id: "A1", color: "#1f2126"}).layers(); rim == nil {
		t.Error("a dark tile has no rim")
	}
	if _, rim, _, _, _ := (mascotLook{id: "A1", color: DefaultMascotColor}).layers(); rim != nil {
		t.Error("a light tile has a rim")
	}
}
