package orcarpc

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// An agent links to its tracked work as "[words](item:<number>)" (Orca's bot-item-references.ts).
var (
	itemLinkTarget = regexp.MustCompile(`^item:([1-9][0-9]{0,9})$`)
	itemNumber     = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)
	deepLinkBot    = regexp.MustCompile(`^/([A-Za-z0-9_-]{1,128})/?$`)
	// Code is matched first, so that a link written in it stays as written.
	itemLinkOrCode = regexp.MustCompile("(?s)```.*?(?:```|$)|~~~.*?(?:~~~|$)|``.+?``|`[^`]*`|" +
		`\[((?:\\.|[^\\\[\]]|\[[^\[\]]*\])*)\]\(item:[1-9][0-9]{0,9}\)`)
)

// ItemLinkNumber is the item a link's target names.
func ItemLinkNumber(target string) (int, bool) {
	m := itemLinkTarget.FindStringSubmatch(target)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// PlainItemLinks is Markdown with each item link its words alone, for where no item opens.
func PlainItemLinks(text string) string {
	if !strings.Contains(text, "](item:") {
		return text
	}
	var out strings.Builder
	last := 0
	for _, at := range itemLinkOrCode.FindAllStringSubmatchIndex(text, -1) {
		if at[2] < 0 {
			continue // code
		}
		out.WriteString(text[last:at[0]])
		out.WriteString(text[at[2]:at[3]])
		last = at[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

// ParseBotItemLink reads "orca://bot/<bot>?botItem=<number>", Orca's link to a bot's item from
// outside the app, or the same under gorca://, the scheme this app is registered for.
func ParseBotItemLink(link string) (botID string, number int, ok bool) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "orca" && u.Scheme != "gorca") || u.Host != "bot" {
		return "", 0, false
	}
	bot, item := deepLinkBot.FindStringSubmatch(u.Path), u.Query().Get("botItem")
	if bot == nil || !itemNumber.MatchString(item) {
		return "", 0, false
	}
	number, err = strconv.Atoi(item)
	return bot[1], number, err == nil
}
