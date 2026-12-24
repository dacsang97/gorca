package bots

import (
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// panelChat is a chat of the bot's panel with the workers it started.
type panelChat struct {
	chat    chatRow
	workers []Work
}

// chatList is what the panel's search leaves of the bot's chats, those that need the owner
// first, and of the workers no chat shown has.
type chatList struct {
	chats   []panelChat
	workers []Work
}

func (v *view) chatList(q string) chatList {
	s, b, data := v.s, v.bot(), v.detail()
	history := s.Panel.historyMatches(q)
	workers := map[string][]Work{}
	for _, w := range data.Work {
		if workerMatches(w, q) {
			workers[w.ChatID] = append(workers[w.ChatID], w)
		}
	}
	chats := slices.DeleteFunc(slices.Clone(liveChats(data.Chats, v.cb)), func(ch Chat) bool {
		return !ch.listed() || q != "" && !history[ch.ID] && len(workers[ch.ID]) == 0 && !chatMatches(b, ch, q) && !strings.Contains(strings.ToLower(ch.LastAnswer), q)
	})
	rank := func(ch Chat) int {
		switch {
		case ch.Home:
			return 0
		case ch.NeedsReply:
			return 1
		case ch.Status == "running":
			return 2
		case ch.Unseen:
			return 3
		}
		return 4
	}
	slices.SortStableFunc(chats, func(a, b Chat) int { return rank(a) - rank(b) })
	var list chatList
	for _, ch := range chats {
		list.chats = append(list.chats, panelChat{newChatRow(b, ch, s.showsChat(ch)), workers[ch.ID]})
		delete(workers, ch.ID)
	}
	for _, w := range data.Work {
		if _, ok := workers[w.ChatID]; ok && workerMatches(w, q) {
			list.workers = append(list.workers, w)
		}
	}
	return list
}

func (v *view) panelChats() {
	s, d := v.s, &v.s.Panel
	query := rx.Derive(func() string { return strings.ToLower(strings.TrimSpace(d.search)) }, &s.Rev)
	ago := newClock()
	ui.Column().Style(fill, style.Padding(10)).Children(func() {
		v.input(func() string { return d.search }, func(q string) { d.search = q }, uikit.InputProps{Label: "Search chats and workers", Placeholder: "Search chats and workers", Clearable: true, Variant: uikit.FieldSidebarSearch}).Key("panel-search")
	})
	v.searchHistory(query.Get)

	list := rx.DeriveDeep(func() chatList { return v.chatList(query.Get()) }, &s.Rev)
	chats := rx.DeriveDeep(func() []panelChat { return list.Get().chats })
	ui.ScrollView().Key("panel-chats").Style(fill, style.Height(style.Fill)).Children(func() {
		ui.Column().Style(fill, style.Padding(0, 10, 12, 10), style.Gap(4)).Children(func() {
			uikit.SectionHeader("Chats", countText(func() int { return len(chats.Get()) }), v.p, func() {
				ui.Show(v.read(func() bool { return v.cb.OnNewChat != nil && !s.Busy["new-chat"] }), func() {
					v.panelIcon("Start new chat", icons.Plus, func() { v.cb.OnNewChat(v.bot()) })
				})
			})
			ui.ForStore(chats, func(ch panelChat) string { return ch.chat.id }, func(row *ui.Store[panelChat]) {
				chat := func() chatRow { return row.Get().chat }
				id := row.Peek().chat.id
				del := v.deleteChat(v.botID)
				ui.Row().Key("chat-box-"+id).Group().Style(fill, style.Align(style.Start), style.Gap(2)).Children(func() {
					ui.Column().Style(grow).Children(func() {
						v.chatRow(chat, ago, true, func() { v.openChat(v.botID, chat().id, chat().home) }, del)
					})
					// The Home Chat stays: it is where the bot's mail and connectors land.
					ui.Show(func() bool { return del != nil && !chat().home }, func() {
						uikit.ActionIcon(icons.Trash, v.p, uikit.ActionIconProps{TitleFunc: func() string { return "Delete chat " + chat().label }, Tooltip: "Delete chat", BoxSize: 24, GlyphSize: 13}).
							Key("chat-delete-" + id).OnClick(func() { v.change(func() { s.Confirm = "delete-chat-" + id }) })
					})
				})
				ui.Show(func() bool { return len(row.Get().workers) > 0 }, func() {
					ui.Column().Key("workers-"+row.Peek().chat.id).Style(fill, style.Padding(0, 0, 0, theme.Space4)).Children(func() {
						ui.For(func() []Work { return row.Get().workers }, workKey, v.worker)
					})
				})
			})
			ui.For(func() []Work { return list.Get().workers }, workKey, v.worker)
			searching := v.read(func() bool {
				return d.history != nil && (d.history.waiting || d.history.loading || d.history.err != nil)
			})
			ui.Show(func() bool { l := list.Get(); return len(l.chats)+len(l.workers) == 0 && !searching() }, func() {
				v.panelNote(func() string { return choose(query.Get() != "", "No matches", "No chats yet.") })
			})
		})
	})
}

func workKey(w Work) string { return w.DispatchID + "\x00" + w.WorkerStatus }

func workerMatches(w Work, q string) bool {
	return q == "" || strings.Contains(strings.ToLower(w.Title+" "+w.TaskID+" "+w.DispatchID+" "+w.PR+" "+w.WorkerStatus), q)
}

func (v *view) worker(w Work) {
	title := w.Title
	if title == "" {
		title = w.TaskID
	}
	if title == "" {
		title = w.DispatchID
	}
	// Only a worker still running can be stopped; the stop is its own click, never the row's.
	ui.Row().Key("worker-box-"+w.DispatchID).Style(fill, style.Gap(2), style.Align(style.Center)).Children(func() {
		ui.Column().Style(grow).Children(func() {
			if w.ChatID == "" {
				v.panelNote(title + " · " + w.WorkerStatus)
				return
			}
			v.panelRow("worker-"+w.DispatchID, rx.Const(title), rx.Const(w.WorkerStatus+" "+w.PR), icons.Layers, func() {
				v.openChat(v.botID, w.ChatID, w.ChatID == v.bot().ChatSessionID)
			})
		})
		if w.WorkerStatus == "running" && w.DispatchID != "" && v.cb.OnStopWorker != nil {
			uikit.Button("Stop", v.p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Label: "Stop worker " + title, Disabled: v.busy("stop-" + w.DispatchID)}).
				Key("worker-stop-" + w.DispatchID).Style(style.NoShrink(true)).
				OnClick(func() { v.change(func() { v.cb.OnStopWorker(v.bot(), w) }) })
		}
	})
}
