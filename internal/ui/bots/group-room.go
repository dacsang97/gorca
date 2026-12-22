package bots

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// groupForm makes a group, or changes the one being edited.
func (v *view) groupForm() {
	s, p := v.s, v.p
	busy := v.busy("create")
	name := v.read(func() string { return strings.TrimSpace(s.DraftName) })
	members := func() []string {
		var ids []string
		for _, b := range s.Bots {
			if s.Members[b.ID] {
				ids = append(ids, b.ID)
			}
		}
		return ids
	}
	scrollPage(func() {
		v.action("cancel-create", "Cancel", busy, func() { s.openPage("") })
		title, submit := "New group", "Create group"
		if s.EditGroup.ID != "" {
			title, submit = "Edit group", "Save group"
		}
		uikit.SectionGroup(title, "Choose two or more bots to work together.", p, func() {
			v.input(func() string { return s.DraftName }, func(name string) { s.DraftName = name }, uikit.InputProps{Placeholder: "Name", Label: "Name", AutoFocus: true, Disabled: busy}).Key("new-bot-name")
			type row struct{ id, name, agent string }
			rows := rx.DeriveDeep(func() []row {
				rows := make([]row, len(s.Bots))
				for i, b := range s.Bots {
					rows[i] = row{b.ID, b.Name, b.Agent}
				}
				return rows
			}, &s.Rev)
			ui.For(rows, func(r row) string { return r.id }, func(r row) {
				uikit.SettingRow(r.name, r.agent, nil, p, func() {
					v.toggle(func() bool { return s.Members[r.id] }, func(on bool) { setFlag(&s.Members, r.id, on) }, uikit.SwitchProps{Label: r.name}).Key("member-" + r.id)
				})
			})
			uikit.Button(submit, p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: func() bool { return name() == "" || len(members()) < 2 }}).
				Key("submit-create").OnClick(func() {
				if v.cb.OnGroupCreate != nil {
					v.change(func() { v.cb.OnGroupCreate(name(), members()) })
				}
			})
		})
	})
}

// room is the open group's chat, or why it does not show yet.
func (v *view) room() {
	s, p := v.s, v.p
	const (
		opening = iota
		failed
		open
	)
	ui.DynamicOn(v.read(func() int {
		switch {
		case s.Room.Group.ID == s.GroupID:
			return open
		case s.ActionError != "":
			return failed
		}
		return opening
	}), func(state int) {
		switch state {
		case failed:
			uikit.EmptyState(icons.Bot, "Unable to load group", v.read(func() string { return s.ActionError }), "Retry", p, func() {
				v.change(func() { v.cb.OnRoom(s.GroupID, s.ThreadID, 0) })
			})
		case opening:
			uikit.EmptyState(icons.LoaderCircle, "Opening group…", "", "", p, nil)
		default:
			v.roomBar()
			theme.HDivider(p.BorderSubtle)
			ui.DynamicOn(v.read(func() string { return s.ThreadID }), v.roomThread)
		}
	})
}

// roomBar names the group and switches between its chats.
func (v *view) roomBar() {
	s, p, cb := v.s, v.p, v.cb
	name := v.read(func() string { return s.Room.Group.Name })
	ui.Row().Style(fill, style.Padding(10, 16), style.Align(style.Center), style.Gap(8), style.Wrap(true)).Children(func() {
		ui.Text(name).Style(semibold, style.TextColor(p.TextPrimary))
		shown := func(thread string) func() bool { return v.read(func() bool { return s.ThreadID == thread }) }
		v.action("main-thread", "Main chat", shown(""), func() { cb.OnRoom(s.Room.Group.ID, "", 0) })
		type thread struct{ id, label string }
		threads := rx.DeriveDeep(func() []thread {
			var rows []thread
			for i, t := range s.Room.Group.Threads {
				rows = append(rows, thread{t.ID, choose(t.Title == "", fmt.Sprintf("Chat %d", i+1), t.Title)})
			}
			return rows
		}, &s.Rev)
		ui.For(threads, func(t thread) string { return t.id }, func(t thread) {
			v.action(t.id, t.label, shown(t.id), func() { cb.OnRoom(s.Room.Group.ID, t.id, 0) })
		})
		v.action("edit-group", "Edit group", nil, func() {
			g := s.Room.Group
			s.openPage("group")
			s.EditGroup, s.DraftName = g, g.Name
			for _, m := range g.Members {
				s.Members[m.BotID] = true
			}
		})
		v.action("add-thread", "+ New chat", v.busy("thread"), func() { cb.OnThread(s.Room.Group) })
	})
}

// roomLine is one message of a group, or a bot's reply to one.
type roomLine struct {
	sequence, turn int
	name, text     string
}

func (s *State) roomLines() []roomLine {
	first := func(texts ...string) string {
		for _, text := range texts {
			if text != "" {
				return text
			}
		}
		return ""
	}
	var lines []roomLine
	for _, msg := range s.Room.Messages {
		lines = append(lines, roomLine{msg.Sequence, 0, first(msg.Author.Name, "You"), msg.Text})
		for i, turn := range msg.Turns {
			lines = append(lines, roomLine{msg.Sequence, i + 1, turn.BotName, first(turn.Reply, turn.Error, turn.Outcome, turn.State, "Waiting for a reply…")})
		}
	}
	return lines
}

func (v *view) roomThread(thread string) {
	s, p, cb := v.s, v.p, v.cb
	group := s.Room.Group.ID
	empty := v.read(func() bool { return len(s.Room.Messages) == 0 })
	ui.ScrollView().Key("room-"+group+thread).Style(fill, style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Column().Style(fill, style.Padding(20), style.Gap(14)).Children(func() {
			ui.Show(func() bool { return !empty() && s.Room.HasOlder }, func() {
				v.action("older", "Load older messages", nil, func() { cb.OnRoom(group, thread, s.Room.Messages[0].Sequence) })
			})
			ui.Show(empty, func() {
				ui.Text("Mention a bot with @ or ask the group a question.").Style(style.TextColor(p.TextMuted))
			})
			type key struct{ sequence, turn int }
			lines := rx.DeriveDeep(s.roomLines, &s.Rev)
			ui.ForStore(lines, func(l roomLine) key { return key{l.sequence, l.turn} }, func(l *ui.Store[roomLine]) {
				ui.Column().Style(fill, style.Gap(4)).Children(func() {
					ui.Text(func() string { return l.Get().name }).Style(v.small(p.TextSecondary), semibold)
					ui.Text(func() string { return l.Get().text }).Style(style.FontSize(theme.FontBase), style.TextColor(p.TextPrimary))
				})
			})
		})
	})
	ui.Row().Style(fill, style.Padding(12), style.Gap(8), style.Align(style.Center)).Children(func() {
		key := group + "/" + thread
		draft := v.read(func() string { return s.Drafts[key] })
		busy := v.busy("send")
		send := func() {
			if text := draft(); strings.TrimSpace(text) != "" && !busy() {
				v.change(func() { cb.OnGroupSend(s.Room.Group, thread, text) })
			}
		}
		v.input(draft, func(text string) { s.Drafts[key] = text }, uikit.InputProps{Label: "Message group", Placeholder: "Message " + s.Room.Group.Name, Grow: true, Disabled: busy}).
			OnSubmit(send).Key("message-" + key)
		v.action("stop-group", "Stop", v.busy("stop"), func() { cb.OnGroupStop(group, thread) })
		uikit.Button("Send", p, uikit.ButtonProps{Variant: uikit.BtnPrimary, Loading: busy, Disabled: func() bool { return strings.TrimSpace(draft()) == "" }}).
			Key("send-group").OnClick(send)
	})
}
