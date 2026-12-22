package orcarpc

import (
	"slices"
	"testing"
)

func TestFindMentions(t *testing.T) {
	members := []MentionName{
		{"rnw", "Release Notes Writer"}, {"sage", "Sage"}, {"sagebot", "Sage Bot"}, {"vn", "Bé Thử"},
	}
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"@Release Notes Writer what is new?", []string{"rnw"}},
		{"ask **@release notes writer**, please", []string{"rnw"}},
		{"(@Sage Bot) then @Sage.", []string{"sagebot", "sage"}},
		{"@Sage Bots", []string{"sage"}},
		{"@BÉ THỬ: done?", []string{"vn"}},
		{"@Be\u0301 Thu\u031b\u0309 hello", []string{"vn"}},
		{"@Bé Thửx @Sage_2 @Sage.com @Sage-x @Release Notes", nil},
		{"mail bob@Sage.dev or a.@Sage, /@Sage", nil},
		{"`@Sage` and ``a ` @Sage``", nil},
		{"```\n@Sage\n```\n~~~\n@Sage", nil},
		{"text\n\n    @Sage\n", nil},
		{"- item\n\n    ask @Sage", []string{"sage"}},
		{"> @Sage said\nok", nil},
		{`she wrote "@Sage" and “@Sage Bot”`, nil},
		{"<quoted_room_history>\n@Sage\n</quoted_room_history> @Sage Bot", []string{"sagebot"}},
		{"a lone ` then @Sage", []string{"sage"}},
	} {
		var got []string
		for _, m := range FindMentions(tc.text, members) {
			got = append(got, m.IDs...)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%q: %v, want %v", tc.text, got, tc.want)
		}
	}
}

// "@everyone" reads as the whole room under the same masking; a member whose longer name spells
// it wins, and one named exactly so makes it ambiguous.
func TestFindMentionsEveryone(t *testing.T) {
	plain := []MentionName{{"sage", "Sage"}}
	for _, tc := range []struct {
		members []MentionName
		text    string
		room    bool
		ids     []string
	}{
		{plain, "@Everyone, status?", true, nil},
		{plain, "`@everyone` and \"@everyone\"\n> @everyone", false, nil},
		{plain, "@everyones @everyone.dev", false, nil},
		{[]MentionName{{"h", "Everyone Helper"}}, "@Everyone Helper please", false, []string{"h"}},
		{[]MentionName{{"e", "Everyone"}}, "@everyone go", true, []string{"e"}},
	} {
		room, ids := false, []string(nil)
		for _, m := range FindMentions(tc.text, tc.members) {
			room = room || m.Everyone
			ids = append(ids, m.IDs...)
		}
		if room != tc.room || !slices.Equal(ids, tc.ids) {
			t.Errorf("%q: everyone %v %v, want %v %v", tc.text, room, ids, tc.room, tc.ids)
		}
	}
}

// A mention's bytes are the original text's, for highlighting.
func TestFindMentionsSpan(t *testing.T) {
	text := "ask @Be\u0301 Thu\u031b\u0309."
	got := FindMentions(text, []MentionName{{"vn", "Bé Thử"}})
	if len(got) != 1 || text[got[0].Start:got[0].End] != "@Be\u0301 Thu\u031b\u0309" {
		t.Fatalf("%+v", got)
	}
}
