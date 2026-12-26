package orcarpc

import "testing"

func TestPlainItemLinks(t *testing.T) {
	for in, want := range map[string]string{
		"see [Cozy 3D](item:10), or [b](item:2).": "see Cozy 3D, or b.",
		"[fix [a] now](item:3)":                   "fix [a] now",
		`[a \] b](item:3)`:                        `a \] b`,
		"[x](item:0) [y](https://a.dev)":          "[x](item:0) [y](https://a.dev)",
		"`[x](item:1)` and [y](item:2)":           "`[x](item:1)` and y",
		"```\n[x](item:1)\n```\n[y](item:2)":      "```\n[x](item:1)\n```\ny",
		"```\n[still writing](item:1)":            "```\n[still writing](item:1)",
	} {
		if got := PlainItemLinks(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestItemLinkTargets(t *testing.T) {
	if n, ok := ItemLinkNumber("item:10"); !ok || n != 10 {
		t.Errorf("item:10: %d %v", n, ok)
	}
	for _, bad := range []string{"item:0", "item:x", "item:1/../2", "item://1", "item:12345678901", " item:1"} {
		if _, ok := ItemLinkNumber(bad); ok {
			t.Errorf("%q names an item", bad)
		}
	}
	for _, link := range []string{"orca://bot/b_1?botItem=7", "gorca://bot/b_1/?conversation=slack:C1&botItem=7"} {
		if bot, n, ok := ParseBotItemLink(link); !ok || bot != "b_1" || n != 7 {
			t.Errorf("%q: %q %d %v", link, bot, n, ok)
		}
	}
	for _, bad := range []string{"orca://bot/b1", "orca://bot/b1?botItem=0", "orca://bot/a/b?botItem=1", "orca://pair?botItem=1", "https://bot/b1?botItem=1", "orca://bot/b%201?botItem=1"} {
		if _, _, ok := ParseBotItemLink(bad); ok {
			t.Errorf("%q names an item", bad)
		}
	}
}
