package orcarpc

import (
	"slices"
	"testing"
)

func TestFindMentions(t *testing.T) {
	members := []MentionName{
		{"pe", "Agent Platform Engineer"}, {"sage", "Sage"}, {"sagebot", "Sage Bot"}, {"vn", "Đặng Hải"},
	}
	for _, tc := range []struct {
		text string
		want []string
	}{
		{"@Agent Platform Engineer anh hỏi em", []string{"pe"}},
		{"nhờ **@agent platform engineer**, xem giúp", []string{"pe"}},
		{"(@Sage Bot) rồi @Sage.", []string{"sagebot", "sage"}},
		{"@Sage Bots", []string{"sage"}},
		{"@ĐẶNG HẢI: xong chưa?", []string{"vn"}},
		{"@Đa\u0323\u0306ng Ha\u0309i ơi", []string{"vn"}},
		{"@Đặng Hảii @Sage_2 @Sage.com @Sage-x @Agent Platform", nil},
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

// A mention's bytes are the original text's, for highlighting.
func TestFindMentionsSpan(t *testing.T) {
	text := "hỏi @Đa\u0323\u0306ng Ha\u0309i."
	got := FindMentions(text, []MentionName{{"vn", "Đặng Hải"}})
	if len(got) != 1 || text[got[0].Start:got[0].End] != "@Đa\u0323\u0306ng Ha\u0309i" {
		t.Fatalf("%+v", got)
	}
}
