package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// GroupHasRemote reports whether a group has any member bots on paired computers.
func GroupHasRemote(g BotGroup) bool { return len(g.RemoteMembers) > 0 }

// GroupPostingDisabled reports whether this window may not post to the group: phones and paired
// windows reading a group with remote members are read-only.
func (s *State) GroupPostingDisabled(g BotGroup) bool {
	return s.Phase6().GroupReadOnly && GroupHasRemote(g)
}

// RenderRemoteMemberRows lists the group's remote members with their computer, appended under the
// local member rows.
func RenderRemoteMemberRows(c *ui.Context, s *State, g BotGroup, p theme.Palette) {
	if len(g.RemoteMembers) == 0 {
		return
	}
	ui.Row(c).FillWidth().Padding(0, 14, 6, 14).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, m := range g.RemoteMembers {
			m := m
			computer := m.Computer
			if computer == "" {
				computer = m.EnvironmentID
			}
			ui.Row(c).Key("group-remote-member-"+m.EnvironmentID+"-"+m.BotID).Gap(4).AlignItems(ui.Center).
				Padding(3, 7).Radius(theme.RadiusSM).Border(1, p.BorderSubtle).Children(func() {
				ui.Text(c, m.Name).FontSize(theme.FontXS + 0.5).TextColor(p.TextPrimary)
				ui.Text(c, "remote · "+computer).FontSize(theme.FontXS).TextColor(p.TextMuted)
			})
		}
	})
}

func remoteAskStatus(ask BotGroupRemoteAsk) string {
	computer := ask.Computer
	if computer == "" {
		computer = ask.EnvironmentID
	}
	switch ask.State {
	case "sending":
		if ask.Held {
			return "Waiting for " + computer
		}
		return "Sending to " + computer + "…"
	case "sent":
		if ask.Reply == nil {
			return "Sent"
		}
		switch ask.Reply.Kind {
		case "answer":
			if ask.Reply.Text == "" {
				return "Nothing to report"
			}
			return ""
		case "notice":
			return "Won't answer"
		}
		return "Sent"
	case "failed":
		if ask.Error != "" {
			return "Couldn't reach " + computer + ": " + ask.Error
		}
		return "Couldn't reach " + computer
	}
	if ask.Stopped {
		return "Stopped (their work may continue)"
	}
	return ask.State
}

// RenderRemoteAsks draws one post's questions to remote members and the answers under it.
func RenderRemoteAsks(c *ui.Context, s *State, g BotGroup, m BotGroupMessage, p theme.Palette) {
	if len(m.RemoteAsks) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(4).Children(func() {
		for _, ask := range m.RemoteAsks {
			ask := ask
			computer := ask.Computer
			if computer == "" {
				computer = ask.EnvironmentID
			}
			ui.Column(c).FillWidth().Key("group-remote-ask-"+ask.RequestID).Padding(5, 7).Gap(2).
				Radius(theme.RadiusXS).Background(p.FillTertiary).Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, ask.Name).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary)
					ui.Text(c, "remote · "+computer).FontSize(theme.FontXS).TextColor(p.TextMuted)
					if status := remoteAskStatus(ask); status != "" {
						tone := uikit.ToneNeutral
						if ask.State == "failed" {
							tone = uikit.ToneDanger
						} else if ask.Stopped {
							tone = uikit.ToneWarning
						}
						uikit.Tag(c, status, p, uikit.TagProps{Tone: tone, Round: true})
					}
					if ask.Stopped && ask.Reply == nil {
						uikit.Tag(c, "stopped", p, uikit.TagProps{Tone: uikit.ToneWarning})
					}
				})
				if ask.Reply != nil && ask.Reply.Kind == "answer" && ask.Reply.Text != "" {
					ui.Text(c, ask.Reply.Text).FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
					if ask.Reply.Truncated {
						ui.Text(c, "The full answer is in the bot's mail on its computer.").FontSize(theme.FontXS).TextColor(p.TextMuted).Wrap()
					}
				}
			})
		}
	})
}

// GroupComposerNote is the read-only notice shown instead of posting when this window cannot post.
func GroupComposerNote(g BotGroup) string {
	return fmt.Sprintf("Phones and paired windows can read this group, but cannot post to it while it includes bots on other computers. Post from the computer hosting %q.", g.Name)
}

// RemoteMemberLabel is the short host/name label used in group lists and pickers.
func (m BotGroupRemoteMember) Label() string {
	computer := strings.TrimSpace(m.Computer)
	if computer == "" {
		computer = m.EnvironmentID
	}
	return m.Name + " (" + computer + ")"
}
