package shell

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func groupFixture(t *testing.T) *bots.State {
	t.Helper()
	s := bots.NewState()
	s.SetBots([]bots.Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "b2", Name: "Beta", Agent: "codex", HostID: "local"},
	})
	s.SelectedID = "b1"
	p := s.Phase6()
	g := bots.BotGroup{
		ID: "g1", Name: "Release room", HostID: "local", Revision: 2,
		Members: []bots.BotGroupMember{{BotID: "b1", SessionID: "s1"}, {BotID: "b2", SessionID: "s2"}},
		Threads: []bots.BotGroupThread{
			{ID: "th1", Title: "Launch", Members: []bots.BotGroupMember{{BotID: "b1", SessionID: "s1t"}, {BotID: "b2", SessionID: "s2t"}}},
			{ID: "th2", Title: "Retro", Members: []bots.BotGroupMember{{BotID: "b1", SessionID: "s1r"}, {BotID: "b2", SessionID: "s2r"}}},
		},
		ReplyMode: bots.BotGroupReplyMode{Kind: "mentions"},
	}
	p.Groups = []bots.BotGroup{g}
	p.GroupsLoaded = true
	p.GroupSelectedID, p.GroupThreadID, p.GroupOpen = "g1", "", true
	room := p.Room("g1", "")
	room.Loaded = true
	room.Group = g
	room.Messages = []bots.BotGroupMessage{{
		ID: "m1", GroupID: "g1", Sequence: 1,
		Author: bots.BotGroupAuthor{Kind: "owner"},
		Text:   "Is the release ready? https://example.com/plan",
		Turns: []bots.BotGroupTurn{
			{OperationID: "op1", BotID: "b1", BotName: "Alpha", Agent: "claude", SessionID: "s1", State: "needs-you", Reply: new("Mostly ready")},
			{OperationID: "op2", BotID: "b2", BotName: "Beta", Agent: "codex", SessionID: "s2", State: "running"},
		},
	}}
	room.TurnRows = map[string][]string{"op1": {"Ran tests"}}
	return s
}

type groupCall struct {
	method string
	params map[string]any
}

func TestGroupPageRoomThreadsAndControls(t *testing.T) {
	s := groupFixture(t)
	var replyModes []bots.BotGroupReplyMode
	var sent []string
	var stopped []string
	var turnRows []string
	var openedThreads []string
	var renamedThreads []string
	var newThreads []string
	var openedURLs []string
	var loadedItems []string
	var savedGroups []string
	cb := bots.Callbacks{
		Palette: theme.Dark,
		OnUpdateReplyMode: func(gid string, rev int, mode bots.BotGroupReplyMode) {
			if gid != "g1" || rev != 2 {
				t.Errorf("reply mode target: %s rev %d", gid, rev)
			}
			replyModes = append(replyModes, mode)
		},
		OnSendGroupPost: func(gid, thread, text string) { sent = append(sent, gid+"|"+thread+"|"+text) },
		OnStopGroup:     func(gid, thread, bot string) { stopped = append(stopped, gid+"|"+thread+"|"+bot) },
		OnOpenGroup:     func(_ bots.BotGroup, thread string) { openedThreads = append(openedThreads, thread) },
		OnRenameThread:  func(gid, thread, title string) { renamedThreads = append(renamedThreads, gid+"|"+thread+"|"+title) },
		OnNewThread:     func(gid string) { newThreads = append(newThreads, gid) },
		OnGroupTurnRows: func(gid, thread, op string) {
			turnRows = append(turnRows, gid+"|"+thread+"|"+op)
		},
		OnOpenURL:        func(u string) { openedURLs = append(openedURLs, u) },
		OnLoadGroupItems: func(gid string) { loadedItems = append(loadedItems, gid) },
		OnSaveGroupMembers: func(g bots.BotGroup, name string, ids []string) {
			savedGroups = append(savedGroups, g.ID+"|"+name+"|"+strings.Join(ids, ","))
		},
		OnDeleteGroup: func(g bots.BotGroup) {},
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1700, 2000)
	texts := func() string { return strings.Join(tester.Texts(), "\n") }
	tester.Frame()
	got := texts()
	for _, want := range []string{
		"Release room", "local", "Members: Alpha, Beta", "Rooms", "Launch", "Retro",
		"Replies: Only when mentioned", "Stop room", "Mark seen (0)", "Approval needed",
		"Alpha · Needs you", "Is the release ready?", "Owner", "Mostly ready", "Ran tests",
		"Stop Beta", "Turn rows", "Room links", "https://example.com/plan",
		"Quiet wake", "Journal", "Mention", "@Alpha", "Post",
		"New thread in Release room", "Rename thread", "Move thread down",
		"Manage members", "Delete group…", "Items",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("group page missing %q:\n%s", want, got)
		}
	}

	// Reply picker opens on click and choosing All bots calls bots.groups.update via callback.
	if err := tester.Click("Replies: Only when mentioned"); err != nil {
		t.Fatalf("Click(Replies): %v", err)
	}
	tester.Frame()
	if !strings.Contains(texts(), "Who answers your messages") {
		t.Fatalf("reply picker did not open:\n%s", texts())
	}
	if err := tester.Click("All bots"); err != nil {
		t.Fatalf("Click(All bots): %v", err)
	}
	tester.Frame()
	if len(replyModes) != 1 || replyModes[0].Kind != "all" {
		t.Fatalf("reply mode calls: %+v", replyModes)
	}

	// Mention button fills the room composer; Post sends and clears it.
	if err := tester.Click("@Alpha"); err != nil {
		t.Fatalf("Click(@Alpha): %v", err)
	}
	tester.Frame()
	room := s.Phase6().Room("g1", "")
	if room.Composer != "@Alpha" {
		t.Fatalf("composer after mention: %q", room.Composer)
	}
	room.Composer = "@Alpha status?"
	tester.Frame()
	if err := tester.Click("Post"); err != nil {
		t.Fatalf("Click(Post): %v", err)
	}
	tester.Frame()
	if len(sent) != 1 || sent[0] != "g1||@Alpha status?" {
		t.Fatalf("post calls: %v", sent)
	}
	if room.Composer != "" {
		t.Fatalf("composer not cleared: %q", room.Composer)
	}

	// Stop room, Stop Beta and Turn rows.
	if err := tester.Click("Stop room"); err != nil {
		t.Fatalf("Click(Stop room): %v", err)
	}
	tester.Frame()
	if len(stopped) != 1 || stopped[0] != "g1||" {
		t.Fatalf("stop room calls: %v", stopped)
	}
	if err := tester.Click("Stop Beta"); err != nil {
		t.Fatalf("Click(Stop Beta): %v", err)
	}
	tester.Frame()
	if len(stopped) != 2 || stopped[1] != "g1||b2" {
		t.Fatalf("stop turn calls: %v", stopped)
	}
	if err := tester.Click("Turn rows"); err != nil {
		t.Fatalf("Click(Turn rows): %v", err)
	}
	tester.Frame()
	if len(turnRows) != 1 || turnRows[0] != "g1||op1" {
		t.Fatalf("turn rows calls: %v", turnRows)
	}

	// Room links open their URL.
	if err := tester.Click("https://example.com/plan"); err != nil {
		t.Fatalf("Click(link): %v", err)
	}
	tester.Frame()
	if len(openedURLs) != 1 || openedURLs[0] != "https://example.com/plan" {
		t.Fatalf("opened urls: %v", openedURLs)
	}

	// Quiet wake and Journal toggles flip local room state.
	if err := tester.Click("Quiet wake"); err != nil {
		t.Fatalf("Click(Quiet wake): %v", err)
	}
	tester.Frame()
	if !s.Phase6().GroupQuietWake {
		t.Fatal("Quiet wake not toggled")
	}
	if err := tester.Click("Journal"); err != nil {
		t.Fatalf("Click(Journal): %v", err)
	}
	tester.Frame()
	if !s.Phase6().GroupJournal {
		t.Fatal("Journal not toggled")
	}

	// Mark seen advances the seen sequence.
	if err := tester.Click("Mark seen (0)"); err != nil {
		t.Fatalf("Click(Mark seen): %v", err)
	}
	tester.Frame()
	if room.SeenSequence != 1 {
		t.Fatalf("seen sequence: %d", room.SeenSequence)
	}

	// Threads: open, rename, reorder and new thread.
	if err := tester.Click("Launch"); err != nil {
		t.Fatalf("Click(Launch thread): %v", err)
	}
	tester.Frame()
	if len(openedThreads) != 1 || openedThreads[0] != "th1" || s.Phase6().GroupThreadID != "th1" {
		t.Fatalf("opened threads: %v id=%q", openedThreads, s.Phase6().GroupThreadID)
	}
	if err := tester.Click("Rename thread"); err != nil {
		t.Fatalf("Click(Rename thread): %v", err)
	}
	tester.Frame()
	s.Phase6().GroupRenameDraft = "Launch 2"
	tester.Frame()
	if err := tester.Click("Save thread"); err != nil {
		t.Fatalf("Click(Save thread): %v", err)
	}
	tester.Frame()
	if len(renamedThreads) != 1 || renamedThreads[0] != "g1|th1|Launch 2" {
		t.Fatalf("renamed threads: %v", renamedThreads)
	}
	if err := tester.Click("Move thread down"); err != nil {
		t.Fatalf("Click(Move thread down): %v", err)
	}
	tester.Frame()
	g := s.GroupByID("g1")
	if len(g.Threads) != 2 || g.Threads[0].ID != "th2" || g.Threads[1].ID != "th1" {
		t.Fatalf("thread order after move: %+v", g.Threads)
	}
	if err := tester.Click("New thread in Release room"); err != nil {
		t.Fatalf("Click(New thread): %v", err)
	}
	tester.Frame()
	if len(newThreads) != 1 || newThreads[0] != "g1" {
		t.Fatalf("new thread calls: %v", newThreads)
	}

	// Items panel toggle loads items and shows them.
	s.Phase6().GroupItems = []bots.Item{{Number: 4, Title: "Release checklist", Status: "needs_you"}}
	if err := tester.Click("Items"); err != nil {
		t.Fatalf("Click(Items): %v", err)
	}
	tester.Frame()
	if !s.Phase6().GroupShowItems || len(loadedItems) != 1 || loadedItems[0] != "g1" {
		t.Fatalf("items toggle state=%v loads=%v", s.Phase6().GroupShowItems, loadedItems)
	}
	if !strings.Contains(texts(), "Release checklist") || !strings.Contains(texts(), "This group") {
		t.Fatalf("group items panel missing:\n%s", texts())
	}

	// Manage members opens the dialog; Save sends the updated name/members.
	if err := tester.Click("Manage members"); err != nil {
		t.Fatalf("Click(Manage members): %v", err)
	}
	tester.Frame()
	if !strings.Contains(texts(), "Manage members") || !strings.Contains(texts(), "Selected Alpha") {
		t.Fatalf("members dialog missing:\n%s", texts())
	}
	if err := tester.Click("Save"); err != nil {
		t.Fatalf("Click(Save members): %v", err)
	}
	tester.Frame()
	if len(savedGroups) != 1 || !strings.HasPrefix(savedGroups[0], "g1|Release room|b1,b2") {
		t.Fatalf("saved groups: %v", savedGroups)
	}
}

func TestGroupCreateDialogValidationAndCreate(t *testing.T) {
	s := bots.NewState()
	s.SetBots([]bots.Bot{
		{ID: "b1", Name: "Alpha", Agent: "claude", HostID: "local"},
		{ID: "b2", Name: "Beta", Agent: "codex", HostID: "local"},
		{ID: "b3", Name: "Twin", Agent: "claude", HostID: "local"},
		{ID: "b4", Name: "Twin", Agent: "codex", HostID: "local"},
	})
	var created []bots.GroupDraft
	cb := bots.Callbacks{
		Palette:       theme.Dark,
		OnCreateGroup: func(d bots.GroupDraft) { created = append(created, d) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 1100)
	texts := func() string { return strings.Join(tester.Texts(), "\n") }
	tester.Frame()
	if err := tester.Click("New group"); err != nil {
		t.Fatalf("Click(New group): %v", err)
	}
	tester.Frame()
	got := texts()
	for _, want := range []string{"New group", "Bots in a group share one room.", "Name", "Members · 0 picked", "Select Alpha", "Select Beta", "local"} {
		if !strings.Contains(got, want) {
			t.Fatalf("new group dialog missing %q:\n%s", want, got)
		}
	}
	if !s.Phase6().GroupCreateOpen {
		t.Fatal("new group dialog did not open")
	}
	// Validation: no name; name but no members; duplicate member names; no local member; over 200.
	if err := s.GroupCreateError(bots.GroupDraft{}); !strings.Contains(err, "Name your group") {
		t.Fatalf("empty draft error: %q", err)
	}
	if err := s.GroupCreateError(bots.GroupDraft{Name: "Room"}); !strings.Contains(err, "at least one bot") {
		t.Fatalf("no members error: %q", err)
	}
	if err := s.GroupCreateError(bots.GroupDraft{Name: "Room", BotIDs: []string{"b1", "b2"}}); err != "" {
		t.Fatalf("valid draft rejected: %q", err)
	}
	if err := s.GroupCreateError(bots.GroupDraft{Name: "Room", BotIDs: []string{"b3", "b4"}}); !strings.Contains(err, "different names") {
		t.Fatalf("duplicate names error: %q", err)
	}
	remote := bots.NewState()
	remote.Bots = []bots.Bot{{ID: "r1", Name: "Remote", HostID: "remote"}}
	if err := remote.GroupCreateError(bots.GroupDraft{Name: "Room", BotIDs: []string{"r1"}}); !strings.Contains(err, "at least one bot on this computer") {
		t.Fatalf("remote-only error: %q", err)
	}
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "b1"
	}
	if err := s.GroupCreateError(bots.GroupDraft{Name: "Room", BotIDs: tooMany}); !strings.Contains(err, "at most 200") {
		t.Fatalf("too many members error: %q", err)
	}

	// Picking members and naming the group enables Create; it fires OnCreateGroup with the draft.
	if err := tester.Click("Select Alpha"); err != nil {
		t.Fatalf("Click(Select Alpha): %v", err)
	}
	tester.Frame()
	s.Phase6().GroupCreate.Name = "Release room"
	tester.Frame()
	if err := tester.Click("Create"); err != nil {
		t.Fatalf("Click(Create): %v", err)
	}
	tester.Frame()
	if len(created) != 1 || created[0].Name != "Release room" || len(created[0].BotIDs) != 1 || created[0].BotIDs[0] != "b1" {
		t.Fatalf("created drafts: %+v", created)
	}
	if s.Phase6().GroupCreateOpen {
		t.Fatal("dialog stayed open after Create")
	}
}

func TestGroupDeleteConfirm(t *testing.T) {
	s := groupFixture(t)
	var deleted []string
	cb := bots.Callbacks{
		Palette:       theme.Dark,
		OnDeleteGroup: func(g bots.BotGroup) { deleted = append(deleted, g.ID) },
	}
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, s, cb) }, 1280, 1000)
	texts := func() string { return strings.Join(tester.Texts(), "\n") }
	tester.Frame()
	if err := tester.Click("Delete group…"); err != nil {
		t.Fatalf("Click(Delete group…): %v", err)
	}
	tester.Frame()
	got := texts()
	for _, want := range []string{"Delete Release room?", "Its bots are not deleted.", "Delete group"} {
		if !strings.Contains(got, want) {
			t.Fatalf("delete confirm missing %q:\n%s", want, got)
		}
	}
	if len(deleted) != 0 {
		t.Fatalf("delete fired before confirm: %v", deleted)
	}
	if err := tester.Click("Delete group"); err != nil {
		t.Fatalf("Click(Delete group): %v", err)
	}
	tester.Frame()
	if len(deleted) != 1 || deleted[0] != "g1" {
		t.Fatalf("deleted: %v", deleted)
	}
}

// The shell's group callbacks call bots.groups.* with the right params and update state.
func TestGroupsControllerCallbacks(t *testing.T) {
	var mu sync.Mutex
	calls := []groupCall{}
	group := map[string]any{
		"id": "g1", "name": "Release room", "hostId": "local", "revision": float64(2),
		"members": []any{
			map[string]any{"botId": "b1", "sessionId": "s1"},
			map[string]any{"botId": "b2", "sessionId": "s2"},
		},
		"replyMode": map[string]any{"kind": "mentions"},
	}
	client := newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		var params map[string]any
		_ = json.Unmarshal(req.Params, &params)
		mu.Lock()
		calls = append(calls, groupCall{req.Method, params})
		mu.Unlock()
		switch req.Method {
		case "bots.groups.list":
			return map[string]any{"groups": []any{group}}, nil
		case "bots.groups.create":
			return map[string]any{"group": group}, nil
		case "bots.groups.read":
			return map[string]any{"group": group, "messages": []any{map[string]any{
				"id": "m1", "groupId": "g1", "sequence": 1, "author": map[string]any{"kind": "owner"}, "text": "hello", "turns": []any{},
			}}, "hasOlder": false}, nil
		case "bots.groups.send":
			return map[string]any{"message": map[string]any{"id": "m2"}}, nil
		case "bots.groups.newThread":
			g2 := cloneGroupWithThreads(group, []any{map[string]any{"id": "th9", "title": "", "members": []any{}}})
			g2["revision"] = float64(3)
			return map[string]any{"group": g2, "threadId": "th9"}, nil
		case "bots.groups.update":
			return map[string]any{"group": group}, nil
		case "bots.groups.renameThread":
			return map[string]any{"group": group}, nil
		case "bots.groups.reorder":
			return map[string]any{"ok": true}, nil
		case "bots.groups.stop":
			return map[string]any{"stopped": true}, nil
		case "bots.groups.delete":
			return map[string]any{"deleted": true}, nil
		case "bots.groups.turnRows":
			return map[string]any{"items": []any{map[string]any{"text": "Ran tests"}}}, nil
		case "bots.items.owner.list":
			return map[string]any{"items": []any{map[string]any{"number": 1, "title": "Item one", "status": "needs_you"}}}, nil
		}
		return nil, &orcarpc.RPCError{Code: "method_not_found", Message: req.Method}
	})
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = client
	app.botsMeta.enabled.Store(true)
	app.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", HostID: "local"}, {ID: "b2", Name: "Beta", HostID: "local"}})
	cb := app.botsCallbacks(theme.Dark, true)

	// Load list, read room, create a group.
	cb.OnLoadGroups()
	waitState(t, func() bool { return len(app.Bots.Phase6().Groups) == 1 })
	cb.OnReadGroup("g1", "")
	waitState(t, func() bool {
		p := app.Bots.Phase6()
		return p.Room("g1", "").Loaded && len(p.Room("g1", "").Messages) == 1
	})
	cb.OnCreateGroup(bots.GroupDraft{Name: "New room", BotIDs: []string{"b1", "b2"}})
	waitState(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range calls {
			if c.method == "bots.groups.create" {
				return true
			}
		}
		return false
	})
	// Send a post with the group's revision and a UUID message id.
	cb.OnSendGroupPost("g1", "", "hello room")
	waitState(t, func() bool { return findCall(calls, &mu, "bots.groups.send") != nil })
	send := findCall(calls, &mu, "bots.groups.send")
	if send["groupId"] != "g1" || send["text"] != "hello room" || send["revision"].(float64) != 2 {
		t.Fatalf("send params: %+v", send)
	}
	if id, _ := send["messageId"].(string); len(id) != 36 {
		t.Fatalf("send messageId not a uuid: %q", id)
	}
	// Stop room and stop a bot turn.
	cb.OnStopGroup("g1", "", "")
	cb.OnStopGroup("g1", "", "b2")
	waitState(t, func() bool { return len(findAllCalls(calls, &mu, "bots.groups.stop")) == 2 })
	stops := findAllCalls(calls, &mu, "bots.groups.stop")
	sawRoom, sawBot := false, false
	for _, st := range stops {
		if st["botId"] == nil {
			sawRoom = true
		}
		if st["botId"] == "b2" {
			sawBot = true
		}
	}
	if !sawRoom || !sawBot {
		t.Fatalf("stop params: %+v", stops)
	}
	// New thread selects the new thread room; rename thread, reply mode, reorder.
	cb.OnNewThread("g1")
	waitState(t, func() bool { return app.Bots.Phase6().GroupThreadID == "th9" })
	cb.OnRenameThread("g1", "th9", "Planning")
	waitState(t, func() bool { return findCall(calls, &mu, "bots.groups.renameThread") != nil })
	cb.OnUpdateReplyMode("g1", 2, bots.BotGroupReplyMode{Kind: "bot", BotID: "b2"})
	waitState(t, func() bool { return findCall(calls, &mu, "bots.groups.update") != nil })
	cb.OnReorderGroup("g1", 4)
	waitState(t, func() bool { return findCall(calls, &mu, "bots.groups.reorder") != nil })
	if c := findCall(calls, &mu, "bots.groups.reorder"); c["sidebarOrder"].(float64) != 4 {
		t.Fatalf("reorder params: %+v", c)
	}
	// Turn rows fill the room's TurnRows.
	cb.OnGroupTurnRows("g1", "", "op1")
	waitState(t, func() bool { return len(app.Bots.Phase6().Room("g1", "").TurnRows["op1"]) == 1 })
	if rows := app.Bots.Phase6().Room("g1", "").TurnRows["op1"]; rows[0] != "Ran tests" {
		t.Fatalf("turn rows: %v", rows)
	}
	// Group items load from member bots.
	cb.OnLoadGroupItems("g1")
	waitState(t, func() bool { return len(app.Bots.Phase6().GroupItems) >= 1 })
	if app.Bots.Phase6().GroupItems[0].Title != "Item one" {
		t.Fatalf("group items: %+v", app.Bots.Phase6().GroupItems)
	}
	// Delete removes the group and closes the room.
	cb.OnDeleteGroup(bots.BotGroup{ID: "g1", Name: "Release room"})
	waitState(t, func() bool {
		return findCall(calls, &mu, "bots.groups.delete") != nil && len(app.Bots.Phase6().Groups) == 0
	})
	if app.Bots.Phase6().GroupOpen {
		t.Fatal("group page stayed open after delete")
	}
}

func cloneGroupWithThreads(g map[string]any, threads []any) map[string]any {
	out := map[string]any{}
	for k, v := range g {
		out[k] = v
	}
	out["threads"] = threads
	return out
}

func findCall(calls []groupCall, mu *sync.Mutex, method string) map[string]any {
	mu.Lock()
	defer mu.Unlock()
	for _, c := range calls {
		if c.method == method {
			return c.params
		}
	}
	return nil
}

func findAllCalls(calls []groupCall, mu *sync.Mutex, method string) []map[string]any {
	mu.Lock()
	defer mu.Unlock()
	var out []map[string]any
	for _, c := range calls {
		if c.method == method {
			out = append(out, c.params)
		}
	}
	return out
}
