package orcarpc

import "testing"

func TestBotMentionLinks(t *testing.T) {
	link := BotMentionLink(`Sage [ops] \ (prod)`, "bot_1-a")
	got := BotMentions("ask " + link + " now")
	if len(got) != 1 || got[0].Name != `Sage [ops] \ (prod)` || got[0].ID != "bot_1-a" || got[0].ChatID != "" {
		t.Fatalf("%q read back as %+v", link, got)
	}
	// Every form a client writes reads by name; a plain link and a broken one stay.
	for in, want := range map[string]string{
		"a [Bot: A](bot:1) b [Bot: B](bot:2@env%3A1) c": "a @A b @B c",
		"[Bot: C](bot:3@client:abc)":                    "@C",
		"[Bot: D](bot-chat:4/sess_123456789)":           "@D › chat sess_1",
		"[Bot: E](https://x.test) and (bot:5)":          "[Bot: E](https://x.test) and (bot:5)",
		"[Bot: F](bot:6 7)":                             "[Bot: F](bot:6 7)",
	} {
		if got := PlainBotMentions(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
