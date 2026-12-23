package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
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
func (v *view) discordCall(d *discordPage, method string, params map[string]any, then func(out map[string]any)) {
	if v.cb.OnDiscord == nil || d.busy {
		return
	}
	d.busy, d.err = true, ""
	v.cb.OnDiscord(v.bot(), method, params, func(out map[string]any, err error) {
		v.change(func() {
			d.busy = false
			if err != nil {
				d.err = err.Error()
				return
			}
			if then != nil {
				then(out)
			}
		})
	})
}

func (v *view) discordGuilds(d *discordPage) {
	if v.cb.OnDiscord == nil || d.guildsLoading {
		return
	}
	d.guildsLoading = true
	v.cb.OnDiscord(v.bot(), "guilds", nil, func(out map[string]any, err error) {
		v.change(func() {
			d.guildsLoading, d.guildsLoaded = false, true
			d.guilds = nil
			if err != nil {
				d.err = err.Error()
				return
			}
			DecodeInto(out["guilds"], &d.guilds)
		})
	})
}

func (v *view) discordChoices(d *discordPage, guild string) {
	if v.cb.OnDiscord == nil || d.choicesLoading {
		return
	}
	d.choicesLoading, d.choicesFor = true, guild
	v.cb.OnDiscord(v.bot(), "people", map[string]any{"guildId": guild}, func(out map[string]any, err error) {
		v.change(func() {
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
	})
}

func discordService(d *connectorPage) (svc struct {
	Source, Detail  string
	SignedIn, Wakes bool
},
) {
	for _, sv := range d.status.Services {
		if sv.Source == "discord" {
			svc = sv
		}
	}
	return svc
}

// answeringGuild is the first server the Discord bot answers in, whose people can be picked.
func (d *discordPage) answeringGuild() string {
	for _, g := range d.guilds {
		if g.Joined {
			return g.ID
		}
	}
	return ""
}

// discordConnector is the Discord row of the connectors: its token, servers and who can ask.
func (v *view) discordConnector(d *connectorPage) {
	p, dc := v.p, &d.discord
	signedIn := v.read(func() bool { return discordService(d).SignedIn })
	open := v.read(func() bool { return dc.open })
	v.connectorRow(icons.MessageSquare, "Discord", v.read(func() string {
		if svc := discordService(d); svc.SignedIn {
			who, _, _ := strings.Cut(svc.Detail, ";")
			return "Connected " + who
		}
		return "Answer people on Discord"
	}), signedIn, open, func() { dc.open = !dc.open })
	ui.Show(open, func() {
		// What the open row needs is read as it opens, and again after a change of it.
		ui.Watch(v.read(func() bool { return discordService(d).SignedIn && !dc.guildsLoaded && !dc.guildsLoading }), func(due, _ bool) {
			if due {
				v.change(func() { v.discordGuilds(dc) })
			}
		})
		ui.Watch(v.read(func() string {
			if guild := dc.answeringGuild(); guild != dc.choicesFor && !dc.choicesLoading {
				return guild
			}
			return ""
		}), func(guild, _ string) {
			if guild != "" {
				v.change(func() { v.discordChoices(dc, guild) })
			}
		})
		ui.Column().Style(style.Width(style.Fill), style.Padding(0, 12, 12, 12), style.Gap(8)).Children(func() {
			problem := v.read(func() string { return dc.err })
			ui.Show(func() bool { return problem() != "" }, func() {
				ui.Text(problem).Style(style.FontSize(theme.FontSM), style.TextColor(p.Danger))
			})
			ui.Show(signedIn, func() { v.discordSettings(d) }, func() { v.discordSignIn(dc) })
		})
	})
	theme.HDivider(p.BorderSubtle)
}

func (v *view) discordSignIn(dc *discordPage) {
	v.note("Make a bot in the Discord Developer Portal, turn on its Message Content Intent, and paste its token. The token stays on this computer.")
	busy := v.read(func() bool { return dc.busy })
	v.input(func() string { return dc.token }, func(token string) { dc.token = token }, uikit.InputProps{Placeholder: "Bot token", Label: "Discord bot token", Disabled: busy}).Password(true).Key("discord-token")
	v.action("discord-connect", "Connect", v.read(func() bool { return dc.busy || strings.TrimSpace(dc.token) == "" }), func() {
		token := strings.TrimSpace(dc.token)
		dc.token = ""
		v.discordCall(dc, "connectToken", map[string]any{"token": token}, func(map[string]any) { v.discordReload() })
	})
}

// discordReload reads the connectors and the servers again.
func (v *view) discordReload() {
	if d := v.prefs().connectors; d != nil {
		d.discord.guildsLoaded, d.discord.choicesFor = false, ""
		v.loadConnectors(d, false)
	}
}

func (v *view) discordSettings(d *connectorPage) {
	p, dc := v.p, &d.discord
	// Remade as anything it shows changes; what is typed stays in the model.
	v.remade(func() string {
		svc := discordService(d)
		return fmt.Sprint(svc.Wakes, svc.Detail, dc.busy, dc.guildsLoading, dc.guilds, dc.choices, dc.confirmUnlink, ui.Untrack(v.bot).Members)
	}, func() {
		svc, cb := discordService(d), v.cb
		if svc.Wakes {
			v.note("Listening. It answers mentions, replies and direct messages from people on Who can ask.")
		} else if _, detail, ok := strings.Cut(svc.Detail, ";"); ok {
			v.note(strings.TrimSpace(detail) + ".")
		}
		ui.Text("Servers").Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary))
		if dc.guildsLoading {
			v.note("Loading servers…")
		} else if len(dc.guilds) == 0 {
			v.note("The Discord bot is not in any server yet.")
		}
		busy := dc.busy
		locked := func() bool { return busy }
		for _, g := range dc.guilds {
			label, method := "Answer here", "join"
			if g.Joined {
				label, method = "Stop", "disconnect"
			}
			uikit.SettingRow(g.Name, map[bool]string{true: "Answering here", false: ""}[g.Joined], nil, p, func() {
				v.action("discord-guild-"+g.ID, label, locked, func() {
					v.discordCall(dc, method, map[string]any{"guildId": g.ID}, func(map[string]any) { v.discordReload() })
				})
			})
		}
		v.action("discord-install", "Add the bot to a server", func() bool { return busy || cb.OpenURL == nil }, func() {
			v.discordCall(dc, "install", nil, func(out map[string]any) {
				if link, _ := out["authorizeUrl"].(string); link != "" {
					cb.OpenURL(link)
				}
			})
		})
		theme.HDivider(p.BorderSubtle)
		v.discordPeople(dc, dc.answeringGuild())
		theme.HDivider(p.BorderSubtle)
		if !dc.confirmUnlink {
			v.action("discord-unlink", "Disconnect Discord", locked, func() { dc.confirmUnlink = true })
			return
		}
		v.note("Forget the bot token and stop answering on Discord?")
		ui.Row().Style(style.Gap(6)).Children(func() {
			v.action("discord-unlink-confirm", "Disconnect", locked, func() {
				dc.confirmUnlink = false
				v.discordCall(dc, "unlink", nil, func(map[string]any) { dc.guilds = nil; v.discordReload() })
			})
			v.action("discord-unlink-cancel", "Cancel", nil, func() { dc.confirmUnlink = false })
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

// discordPeople is Who can ask for Discord: who is on the list, and who can be added by picking
// a role or someone the bot has seen in an answering server, or by their user id.
func (v *view) discordPeople(dc *discordPage, guild string) {
	p, b := v.p, ui.Untrack(v.bot)
	ui.Text("Who can ask").Style(style.FontSize(theme.FontSM), medium, style.TextColor(p.TextPrimary))
	members := discordMembers(b)
	listed := map[string]bool{}
	for _, m := range members {
		listed[m.ID] = true
	}
	if len(members) == 0 {
		v.note("Nobody yet: the bot ignores everyone on Discord until you add someone.")
	}
	replace := func(next []Member) {
		if v.cb.OnMembers != nil {
			v.cb.OnMembers(b, next)
		}
	}
	for _, m := range members {
		name := firstNonEmptyString(m.Name, m.ID)
		detail := "Discord user " + m.ID
		if strings.HasPrefix(m.ID, "&") {
			detail = "Discord role"
		}
		uikit.SettingRow(name, detail, nil, p, func() {
			v.action("discord-remove-"+m.ID, "Remove", nil, func() {
				var keep []Member
				for _, other := range b.Members {
					if other.ID != m.ID || other.Source != "discord" {
						keep = append(keep, other)
					}
				}
				replace(keep)
			})
		})
	}
	add := func(id, name string) {
		replace(append(append([]Member{}, b.Members...), Member{ID: id, Name: name, Source: "discord"}))
	}
	if guild != "" {
		for _, ch := range dc.choices {
			if listed[ch.ID] {
				continue
			}
			uikit.SettingRow(ch.Name, ch.Detail, nil, p, func() {
				v.action("discord-add-"+ch.ID, "Add", nil, func() { add(ch.ID, ch.Name) })
			})
		}
		v.note("People appear above once they have written to the bot in a server.")
	}
	v.input(func() string { return dc.userID }, func(id string) { dc.userID = id }, uikit.InputProps{Placeholder: "Discord user id", Label: "Discord user id"}).Key("discord-user-id")
	v.input(func() string { return dc.user }, func(name string) { dc.user = name }, uikit.InputProps{Placeholder: "Name", Label: "Name for this person"}).Key("discord-user-name")
	v.action("discord-add-by-id", "Add person", v.read(func() bool {
		id, name := strings.TrimSpace(dc.userID), strings.TrimSpace(dc.user)
		return id == "" || name == "" || listed[id]
	}), func() {
		id, name := strings.TrimSpace(dc.userID), strings.TrimSpace(dc.user)
		dc.userID, dc.user = "", ""
		add(id, name)
	})
}
