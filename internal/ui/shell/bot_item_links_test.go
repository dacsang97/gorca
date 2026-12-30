package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/splittree"
)

// itemLinks is a bots app on a host with an open item of Alpha's (home folder:ws1), a closed one
// that its list leaves out, one of Beta's, and one of a bot the app has not read of yet.
type itemLinks struct {
	*App
	t      *testing.T
	tt     *appTester
	queued chan func()
	shown  atomic.Int32  // items asked for
	hold   chan struct{} // when set, an item is answered once it is closed
	listed atomic.Value  // what bots.list answers; nothing while unset
}

func newItemLinks(t *testing.T) *itemLinks {
	t.Helper()
	l := &itemLinks{App: sampleBotsApp(t), t: t, queued: make(chan func(), 256)}
	items := map[int]map[string]any{
		1:  {"botId": "b1", "number": 1, "version": 9, "title": "Ship 1.2", "status": "needs_you", "questions": []any{map[string]any{"text": "Ship before [the 3D level](item:10)?", "options": []string{"Yes", "No"}, "recommended": 1}}},
		10: {"botId": "b1", "number": 10, "version": 4, "title": "Cozy 3D level", "status": "done", "description": "After [the task of Beta](item:20)."},
		// As an Orca host has it.
		20: {"owner": map[string]any{"botId": "b2", "name": "Beta"}, "number": 20, "version": 1, "title": "Beta's task", "status": "working"},
		30: {"botId": "b3", "number": 30, "title": "New bot's task", "status": "working"},
	}
	l.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		switch req.Method {
		case "bots.items.owner.show":
			l.shown.Add(1)
			if l.hold != nil {
				<-l.hold
			}
			var p struct{ Item any }
			_ = json.Unmarshal(req.Params, &p)
			for n, it := range items {
				if fmt.Sprint(p.Item) == fmt.Sprint(n) {
					return map[string]any{"item": it}, nil
				}
			}
			if fmt.Sprint(p.Item) == "99" {
				return nil, &orcarpc.RPCError{Code: "not_found", Message: "No item"}
			}
		case "bots.list":
			if list := l.listed.Load(); list != nil {
				return map[string]any{"botsEnabled": true, "bots": list}, nil
			}
		}
		return nil, &orcarpc.RPCError{Code: "unavailable", Message: "not in this test"}
	})
	l.PostUI = func(fn func()) { l.queued <- fn }
	l.ensureChatSession(splittree.Tab{SessionID: "sess_alpha", WorktreeID: "folder:ws1", Agent: "claude"}, 0)
	l.tt = newAppTester(l.App, l.View, 1500, 900)
	l.tt.changed()
	return l
}

// until runs what the app posts until ok.
func (l *itemLinks) until(what string, ok func() bool) {
	l.t.Helper()
	for deadline := time.After(5 * time.Second); !ok(); {
		select {
		case fn := <-l.queued:
			fn()
		case <-deadline:
			l.t.Fatalf("timed out waiting for %s; toasts %q, shown %q", what, toasts(l.App), l.tt.Texts())
		}
	}
}

func (l *itemLinks) shows(text string) func() bool {
	return func() bool { l.tt.changed(); return l.tt.HasText(text) }
}

func (l *itemLinks) says(text string) func() bool {
	return func() bool { return slices.Contains(toasts(l.App), text) }
}

func (l *itemLinks) click(link string) { l.chatSession("sess_alpha").MDOpts.OnLink(link) }

func (l *itemLinks) room(members ...string) {
	g := bots.Group{ID: "g1", Name: "Platform", FolderWorkspaceID: "room"}
	for _, id := range members {
		g.Members = append(g.Members, bots.GroupMember{BotID: id})
	}
	l.Bots.Groups = []bots.Group{g}
	l.Bots.EnterRoom("g1", "")
	l.Bots.Room = bots.Room{Group: g}
	l.tt.changed()
}

func records(ids ...string) []any {
	var out []any
	for _, id := range ids {
		out = append(out, map[string]any{"id": id, "name": "Bot " + id, "agent": "claude", "folderWorkspaceId": "home-" + id})
	}
	return out
}

func TestItemLinkOpensTheItemBesideItsBotsChat(t *testing.T) {
	l := newItemLinks(t)
	l.Bots.Panel.Hidden = true

	l.click("item:1")
	l.until("the open item", l.shows("Item #1"))
	l.until("its question, the link in it as words", l.shows("Ship before the 3D level?"))
	snapshot(t, l.tt, "item-question-link")
	if l.Bots.Panel.Hidden || l.Bots.SelectedID != "b1" {
		t.Fatalf("hidden %v, bot %q", l.Bots.Panel.Hidden, l.Bots.SelectedID)
	}

	l.click("item:10")
	l.until("the closed item", l.shows("Cozy 3D level"))
	snapshot(t, l.tt, "bot-item-link")
	// A reload lists open items only; the closed one stays on screen.
	if !l.Bots.Apply(bots.Refresh{Seq: l.Bots.Applied + 100, Bots: l.Bots.Bots, Details: map[string]*bots.Detail{"b1": {Items: []bots.Item{{Number: 1, Title: "Ship 1.2"}}}}}) {
		t.Fatal("reload refused")
	}
	l.Bots.Rev.Touch()
	if !l.shows("Item #10")() {
		t.Fatalf("a reload closed the item: %q", l.tt.Texts())
	}
	if err := l.tt.Click("Back to bot home"); err != nil {
		t.Fatal(err)
	}
	if l.shows("Item #10")() {
		t.Fatal("Back kept the item")
	}
}

func TestItemLinkOpensAnotherBotsPage(t *testing.T) {
	l := newItemLinks(t)
	l.click("item:20")
	l.until("Beta's item", l.shows("Beta's task"))
	if l.Bots.SelectedID != "b2" {
		t.Fatalf("selected %q", l.Bots.SelectedID)
	}
}

// An item's text is Markdown, and its item links open as the chat's do.
func TestItemLinkInAnItemOpens(t *testing.T) {
	l := newItemLinks(t)
	l.click("item:10")
	l.until("the item", l.shows("After the task of Beta."))
	l.openBotLink(l.Bots.Bots[0], "item:20")
	l.until("the item it links", l.shows("Item #20"))
}

func TestItemLinkFromAWorkspaceTabOpensBots(t *testing.T) {
	l := newItemLinks(t)
	l.selectBot("b2")
	l.SetActiveSection(apprail.SectionWorkspaces)
	l.click("item:10")
	l.until("the item", l.shows("Cozy 3D level"))
	if l.currentSection() != apprail.SectionBots || l.Bots.SelectedID != "b1" {
		t.Fatalf("section %q, bot %q", l.currentSection(), l.Bots.SelectedID)
	}
}

func TestItemLinkInAGroupOpensInTheGroupsPanel(t *testing.T) {
	l := newItemLinks(t)
	l.room("b1", "b2")
	l.openChatLink("", "folder:room", "item:20")
	l.until("Beta's item", l.shows("Beta · Item #20"))
	snapshot(t, l.tt, "group-item-link")
	if l.Bots.GroupID != "g1" || l.Bots.PanelBotID() != "" {
		t.Fatalf("group %q, member %q", l.Bots.GroupID, l.Bots.PanelBotID())
	}
	if err := l.tt.Click("Back to group"); err != nil {
		t.Fatal(err)
	}
	if !l.shows("Members")() || l.tt.HasText("Beta · Item #20") {
		t.Fatalf("not the group's panel: %q", l.tt.Texts())
	}
	l.tt.checkRetained(t)
}

// As in Orca, a group's panel lists its members' items only.
func TestItemLinkInAGroupToAnotherBotsItemShowsTheGroup(t *testing.T) {
	l := newItemLinks(t)
	l.room("b1")
	l.Bots.Panel.Hidden = true
	l.openChatLink("", "folder:room", "item:20")
	l.until("the group's panel", l.shows("Members"))
	if l.tt.HasText("Beta's task") || l.Bots.GroupID != "g1" {
		t.Fatalf("group %q: %q", l.Bots.GroupID, l.tt.Texts())
	}
}

func TestItemLinkSaysWhyItDidNotOpen(t *testing.T) {
	l := newItemLinks(t)
	l.click("item:99")
	l.until("no such item", l.says("That item isn't on this computer."))
	l.click("item:50")
	l.until("a host that fails", l.says(l.unreachableText("")))
	l.click("item:30")
	l.until("a bot that is not listed", func() bool { return strings.Count(strings.Join(toasts(l.App), "\n"), "That item isn't") == 2 })
	l.click("item:x")
	l.until("a malformed link", l.says("Blocked chat link: blocked untrusted URI scheme: item"))
}

func TestItemLinkReadsTheBotsAgainForANewOne(t *testing.T) {
	l := newItemLinks(t)
	l.listed.Store(records("b1", "b2", "b3"))
	l.click("item:30")
	l.until("the new bot's item", l.shows("New bot's task"))
	if l.Bots.SelectedID != "b3" {
		t.Fatalf("selected %q", l.Bots.SelectedID)
	}
}

// Only a bot's or a group's chat opens items; in any other the link is words.
func TestItemLinksAreWordsOutsideBotChats(t *testing.T) {
	l := newItemLinks(t)
	l.ensureChatSession(splittree.Tab{SessionID: "sess_project", WorktreeID: "wt-of-a-project", Agent: "claude"}, 0)
	if !l.chatSession("sess_alpha").ItemLinks() || l.chatSession("sess_project").ItemLinks() {
		t.Fatal("item links belong in the bot's chat alone")
	}
	if !l.chatSession("sess_project").MDOpts.OnLink("item:1") {
		t.Fatal("ignored item link fell through to the Markdown view")
	}
	if l.shown.Load() != 0 || len(toasts(l.App)) != 0 {
		t.Fatalf("asked %d, said %q", l.shown.Load(), toasts(l.App))
	}
}

func TestItemLinkClickedAgainWhileOpeningIsOneOpen(t *testing.T) {
	l := newItemLinks(t)
	l.hold = make(chan struct{})
	l.click("item:10")
	at := l.botsMeta.itemOpen
	l.click("item:10")
	if at == nil || l.botsMeta.itemOpen != at {
		t.Fatal("the second click opened it again")
	}
	l.click("item:20")
	close(l.hold)
	l.until("the newer link's item", l.shows("Beta's task"))
}

func TestItemLinkIsCancelledByGoingElsewhere(t *testing.T) {
	l := newItemLinks(t)
	l.hold = make(chan struct{})
	for name, leave := range map[string]func(){
		"another bot and back": func() { l.selectBot("b2"); l.Refresh(); l.selectBot("b1") },
		"another section":      func() { l.SetActiveSection(apprail.SectionAutomations) },
	} {
		l.selectBot("b1")
		l.SetActiveSection(apprail.SectionBots)
		l.click("item:10")
		leave()
		l.Refresh()
		if l.botsMeta.itemOpen != nil {
			t.Errorf("%s: still opening", name)
		}
	}
	l.SetActiveSection(apprail.SectionWorkspaces)
	l.Layout.Lock()
	pane := l.Layout.FindPane(l.Layout.FocusedPaneID)
	pane.Tabs, pane.ActiveTab = []splittree.Tab{{ID: "one"}, {ID: "two"}}, 0
	l.Layout.Unlock()
	l.click("item:10")
	l.Layout.Lock()
	pane.ActiveTab = 1
	l.Layout.Unlock()
	l.Refresh()
	if l.botsMeta.itemOpen != nil {
		t.Error("another tab: still opening")
	}
	close(l.hold)
}

func TestDeepLinkOpensABotsItem(t *testing.T) {
	l := newItemLinks(t)
	l.selectBot("b1")
	if l.OpenDeepLink("orca://bot/b2") || l.OpenDeepLink("gorca://pair") {
		t.Fatal("took a link it does not open")
	}
	l.OpenDeepLink("gorca://bot/b2?botItem=20")
	(<-l.queued)()
	if l.shown.Load() != 0 || l.botsMeta.deepLink == nil {
		t.Fatal("a link before the bots are read must wait")
	}
	l.listed.Store(records("b1", "b2"))
	go l.refreshBotsList()
	l.until("the item once the bots are read", func() bool { l.Refresh(); return l.shows("Beta's task")() })
	if l.Bots.SelectedID != "b2" {
		t.Fatalf("selected %q", l.Bots.SelectedID)
	}

	l.OpenDeepLink("gorca://bot/stranger?botItem=1")
	l.until("someone else's bot", l.says("This work is tracked in its owner's Orca. Only the agent's owner can open it."))

	// A machine that does not answer may be the one with the bot.
	l.mu.Lock()
	l.machineOrder = append(l.machineOrder, "studio")
	l.machineNames = map[string]string{"studio": "Studio"}
	l.mu.Unlock()
	l.OpenDeepLink("gorca://bot/stranger?botItem=1")
	l.until("a silent machine", l.says("Couldn't reach Studio. The bot may be there; open the link again once it's back."))

	twin := l.Bots.Bots[0]
	twin.MachineID = "studio"
	l.Bots.Bots = append(l.Bots.Bots, twin)
	l.botsMeta.answers["studio"] = botsListed
	if on := l.machinesWithBot(twin.ID); len(on) != 2 {
		t.Fatalf("on %q", on)
	}
}
