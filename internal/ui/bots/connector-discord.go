package bots

import (
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type discordGuild struct {
	ID     string `json:"guildId"`
	Name   string
	Joined bool
}

type discordChoice struct {
	ID, Name, Detail string
}

// discordPage is the Discord row's own state: the token being typed (never kept once sent), the
// servers the Discord bot is in, and the roles and people the owner can allow.
type discordPage struct {
	open           bool
	token          string
	err            string
	busy           bool
	guilds         []discordGuild
	guildsLoaded   bool
	guildsLoading  bool
	choices        []discordChoice
	choicesFor     string
	choicesLoading bool
	userID, user   string
	confirmUnlink  bool
}

func discordMembers(b Bot) []Member {
	var out []Member
	for _, m := range b.Members {
		if m.Source == "discord" {
			out = append(out, m)
		}
	}
	return out
}

// discordCall runs bots.discord.<method> and reports its error (never its token) on the row.
func (d *discordPage) call(b Bot, cb Callbacks, method string, params map[string]any, then func(out map[string]any)) {
	if cb.OnDiscord == nil || d.busy {
		return
	}
	d.busy, d.err = true, ""
	cb.OnDiscord(b, method, params, func(out map[string]any, err error) {
		d.busy = false
		if err != nil {
			d.err = err.Error()
			return
		}
		if then != nil {
			then(out)
		}
	})
}

func (d *discordPage) loadGuilds(b Bot, cb Callbacks) {
	if cb.OnDiscord == nil || d.guildsLoading {
		return
	}
	d.guildsLoading = true
	cb.OnDiscord(b, "guilds", nil, func(out map[string]any, err error) {
		d.guildsLoading, d.guildsLoaded = false, true
		d.guilds = nil
		if err != nil {
			d.err = err.Error()
			return
		}
		DecodeInto(out["guilds"], &d.guilds)
	})
}

func (d *discordPage) loadChoices(b Bot, cb Callbacks, guild string) {
	if cb.OnDiscord == nil || d.choicesLoading {
		return
	}
	d.choicesLoading, d.choicesFor = true, guild
	cb.OnDiscord(b, "people", map[string]any{"guildId": guild}, func(out map[string]any, err error) {
		d.choicesLoading = false
		d.choices = nil
		if err != nil {
			d.err = err.Error()
			return
		}
		var roles, people []struct{ ID, Name, Handle string }
		DecodeInto(out["roles"], &roles)
		DecodeInto(out["people"], &people)
		for _, r := range roles {
			d.choices = append(d.choices, discordChoice{ID: r.ID, Name: r.Name, Detail: "Role"})
		}
		for _, p := range people {
			d.choices = append(d.choices, discordChoice{ID: p.ID, Name: p.Name, Detail: "@" + p.Handle})
		}
	})
}

func (d *connectorPage) renderDiscord(c *ui.Context, s *State, b Bot, cb Callbacks, note func(string), load func(bool)) {
	p, dc := cb.Palette, &d.discord
	var svc struct {
		Source, Detail  string
		SignedIn, Wakes bool
	}
	for _, sv := range d.status.Services {
		if sv.Source == "discord" {
			svc = sv
		}
	}
	caption := "Answer people on Discord"
	if svc.SignedIn {
		who, _, _ := strings.Cut(svc.Detail, ";")
		caption = "Connected " + who
	}
	connectorRow(c, p, icons.MessageSquare, "Discord", caption, svc.SignedIn, &dc.open)
	if !dc.open {
		theme.HDivider(c, p.BorderSubtle)
		return
	}
	refresh := func() { load(false); dc.guildsLoaded, dc.choicesFor = false, "" }
	ui.Column(c).FillWidth().Padding(0, 12, 12, 12).Gap(8).Children(func() {
		if dc.err != "" {
			ui.Text(c, dc.err).FontSize(theme.FontSM).TextColor(p.Danger).Wrap()
		}
		if !svc.SignedIn {
			note("Make a bot in the Discord Developer Portal, turn on its Message Content Intent, and paste its token. The token stays on this computer.")
			uikit.Input(c.Key("discord-token"), &dc.token, p, uikit.InputProps{Placeholder: "Bot token", Label: "Discord bot token", Disabled: dc.busy}).Password()
			token := strings.TrimSpace(dc.token)
			if action(c, "discord-connect", "Connect", p, dc.busy || token == "") {
				dc.token = ""
				dc.call(b, cb, "connectToken", map[string]any{"token": token}, func(map[string]any) { refresh() })
			}
			return
		}
		if svc.Wakes {
			note("Listening. It answers mentions, replies and direct messages from people on Who can ask.")
		} else if _, detail, ok := strings.Cut(svc.Detail, ";"); ok {
			note(strings.TrimSpace(detail) + ".")
		}
		if !dc.guildsLoaded && !dc.guildsLoading {
			dc.loadGuilds(b, cb)
		}
		ui.Text(c, "Servers").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
		if dc.guildsLoading {
			note("Loading servers…")
		} else if len(dc.guilds) == 0 {
			note("The Discord bot is not in any server yet.")
		}
		joined := ""
		for _, g := range dc.guilds {
			label, method := "Answer here", "join"
			if g.Joined {
				label, method, joined = "Stop", "disconnect", firstNonEmptyString(joined, g.ID)
			}
			uikit.SettingRow(c, g.Name, map[bool]string{true: "Answering here", false: ""}[g.Joined], nil, p, func() {
				if action(c, "discord-guild-"+g.ID, label, p, dc.busy) {
					dc.call(b, cb, method, map[string]any{"guildId": g.ID}, func(map[string]any) { refresh() })
				}
			})
		}
		if action(c, "discord-install", "Add the bot to a server", p, dc.busy || cb.OpenURL == nil) {
			dc.call(b, cb, "install", nil, func(out map[string]any) {
				if link, _ := out["authorizeUrl"].(string); link != "" {
					cb.OpenURL(link)
				}
			})
		}
		theme.HDivider(c, p.BorderSubtle)
		d.renderDiscordPeople(c, b, cb, note, joined)
		theme.HDivider(c, p.BorderSubtle)
		if !dc.confirmUnlink {
			if action(c, "discord-unlink", "Disconnect Discord", p, dc.busy) {
				dc.confirmUnlink = true
			}
			return
		}
		note("Forget the bot token and stop answering on Discord?")
		ui.Row(c).Gap(6).Children(func() {
			if action(c, "discord-unlink-confirm", "Disconnect", p, dc.busy) {
				dc.confirmUnlink = false
				dc.call(b, cb, "unlink", nil, func(map[string]any) { dc.guilds, dc.guildsLoaded = nil, false; refresh() })
			}
			if action(c, "discord-unlink-cancel", "Cancel", p, false) {
				dc.confirmUnlink = false
			}
		})
	})
}

func firstNonEmptyString(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// renderDiscordPeople is Who can ask for Discord: who is on the list, and who can be added by
// picking a role or someone the bot has seen in an answering server, or by their user id.
func (d *connectorPage) renderDiscordPeople(c *ui.Context, b Bot, cb Callbacks, note func(string), guild string) {
	p, dc := cb.Palette, &d.discord
	ui.Text(c, "Who can ask").FontSize(theme.FontSM).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
	members := discordMembers(b)
	listed := map[string]bool{}
	for _, m := range members {
		listed[m.ID] = true
	}
	if len(members) == 0 {
		note("Nobody yet: the bot ignores everyone on Discord until you add someone.")
	}
	replace := func(next []Member) {
		if cb.OnMembers != nil {
			cb.OnMembers(b, next)
		}
	}
	for _, m := range members {
		name := firstNonEmptyString(m.Name, m.ID)
		detail := "Discord user " + m.ID
		if strings.HasPrefix(m.ID, "&") {
			detail = "Discord role"
		}
		uikit.SettingRow(c, name, detail, nil, p, func() {
			if action(c, "discord-remove-"+m.ID, "Remove", p, false) {
				var keep []Member
				for _, other := range b.Members {
					if other.ID != m.ID || other.Source != "discord" {
						keep = append(keep, other)
					}
				}
				replace(keep)
			}
		})
	}
	add := func(id, name string) {
		replace(append(append([]Member{}, b.Members...), Member{ID: id, Name: name, Source: "discord"}))
	}
	if guild != "" {
		if dc.choicesFor != guild && !dc.choicesLoading {
			dc.loadChoices(b, cb, guild)
		}
		for _, ch := range dc.choices {
			if listed[ch.ID] {
				continue
			}
			uikit.SettingRow(c, ch.Name, ch.Detail, nil, p, func() {
				if action(c, "discord-add-"+ch.ID, "Add", p, false) {
					add(ch.ID, ch.Name)
				}
			})
		}
		note("People appear above once they have written to the bot in a server.")
	}
	uikit.Input(c.Key("discord-user-id"), &dc.userID, p, uikit.InputProps{Placeholder: "Discord user id", Label: "Discord user id"})
	uikit.Input(c.Key("discord-user-name"), &dc.user, p, uikit.InputProps{Placeholder: "Name", Label: "Name for this person"})
	id, name := strings.TrimSpace(dc.userID), strings.TrimSpace(dc.user)
	if action(c, "discord-add-by-id", "Add person", p, id == "" || name == "" || listed[id]) {
		dc.userID, dc.user = "", ""
		add(id, name)
	}
}
