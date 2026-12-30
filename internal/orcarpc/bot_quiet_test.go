package orcarpc

import "testing"

func TestStreamingBotResultTextPrefixes(t *testing.T) {
	for _, tc := range []struct{ prefix, want string }{
		{"", ""},
		{"\n  `", ""},
		{" **NO_REPLY**\r\n\n__", ""},
		{"NO_REPLY\nChecked.\n\n**", "Checked."},
		{"Done. NO_REPLY\n\n", "Done."},
		{"Done. **", "Done."},
		{"Done!", "Done!"},
		{"Wait...", "Wait..."},
		{"完成。", "完成。"},
	} {
		for n := 1; n <= len(BotQuietMarker); n++ {
			input := tc.prefix + BotQuietMarker[:n]
			if got := StreamingBotResultText(input); got != tc.want {
				t.Errorf("StreamingBotResultText(%q) = %q, want %q", input, got, tc.want)
			}
		}
	}
	if got := QuietBotResultText("Done. NO"); got != "Done. NO" {
		t.Errorf("settling a literal prefix lost prose: %q", got)
	}
}

func TestStreamingBotResultTextPreservesProse(t *testing.T) {
	for _, input := range []string{
		"NO_REPLY_TOKEN", "Done.NO_REPLY_TOKEN", "Done. NO_REPLY_TOKEN",
		"NO_REPLICA", "NOW", "Normal reply", "Done. NOTHING", "Done. NO\n",
		"Use NO_RE", "Use NO_REPLY", "  Done.\n\n", "NO_REPLY NO_REPLY",
		"Check obj?.NO_RE", "See src/foo.NO_REPLY", "See foo.NO_REPLY.ts",
		"`NO_REPLY` is broken", "Check `Done. NO_REPLY`", "Check ``Done. NO_RE",
		"```ts\nNO_RE", "~~~\nDone. NO_REPLY", "Answer\n\n    NO_REPLY",
		"请注意。NO_REPLY是静默标记", "説明！ NO_REPLYは制御用",
	} {
		if got := StreamingBotResultText(input); got != input {
			t.Errorf("StreamingBotResultText(%q) changed prose to %q", input, got)
		}
	}
}

func TestStreamingBotResultTextMarkerStacks(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"\n\n**", ""},
		{"Done.\nNO_REPLY\n\n**", "Done."},
		{"Done.\nNO_REPLY\n\n**NO_RE", "Done."},
		{"\n\nNO_REPLYgm\n\n`NO_REPLY`!\n\n", ""},
		{"\n\nNO_REPLY\r\n\r\n**NO_REPLY**\n  Done.\r\nNO_REPLY\n\n", "  Done."},
		{"\n\nNO_REPLYgm Checked it. **NO_REPLY**\n\n", "Checked it."},
		{"NO_REPLY\n\nNO_REPLY Checked.\n\n`NO_RE", "Checked."},
		{"Answer\n\n    NO_REPLY\n\nNO_RE", "Answer\n\n    NO_REPLY"},
		{"```ts\nNO_REPLY\n```\nNO_REPLY\n", "```ts\nNO_REPLY\n```"},
		{"Done. **NO_REPLY**\r\n`NO_REPLY`!\n\n", "Done."},
	} {
		if got := StreamingBotResultText(tc.input); got != tc.want {
			t.Errorf("StreamingBotResultText(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
