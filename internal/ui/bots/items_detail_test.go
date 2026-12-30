package bots

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestRightPanelItemsGroupsSearchAndDetailActions(t *testing.T) {
	b1 := Bot{ID: "b1", Name: "Scout", Agent: "claude", ChatSessionID: "home-1"}
	b2 := Bot{ID: "b2", Name: "Tess", Agent: "codex", ChatSessionID: "home-2"}

	var statusCalls []string
	var reassignedTo string
	var openedItems []int

	s := NewState()
	s.SetBots([]Bot{b1, b2})
	future := time.Now().Add(2 * time.Hour).UnixMilli()
	s.Details["b1"] = &Detail{
		Chats: []Chat{
			{ID: "home-1", Home: true},
			{ID: "side-1", Title: "Audit thread"},
		},
		Work: []Work{
			{DispatchID: "ctx_w1", ChatID: "side-1", SessionID: "sess_worker_1", Title: "Shader audit", WorkerStatus: "running"},
		},
		Items: []Item{
			{
				UID: "u1", Number: 1, BotID: "b1", ChatID: "side-1",
				Title: "Audit WebGL shaders", Status: "working",
				Description: "Check **fragment** precision and fallbacks.",
				DoneMeans:   "Zero visual artifacts on Retina",
				Links: []ItemLink{
					{Kind: "dispatch", Ref: "ctx_w1", Title: "Shader audit", State: "working", SessionID: "sess_worker_1"},
					{Kind: "pr", Ref: "https://github.com/acme/web/pull/42"},
				},
				LastActivityAt: time.Now().UnixMilli(),
			},
			{
				UID: "u2", Number: 2, BotID: "b1", ChatID: "home-1",
				Title: "Wait for staging deploy", Status: "waiting",
				WaitingOn: "CI deploy workflow",
			},
			{
				UID: "u3", Number: 3, BotID: "b1", ChatID: "home-1",
				Title: "Snoozed follow-up", Status: "planned",
				SnoozedUntil: &future,
			},
			{
				UID: "u4", Number: 4, BotID: "b1", ChatID: "home-1",
				Title: "Shipped login fix", Status: "done",
				CloseNote: "Merged and verified",
			},
			{UID: "u5", Number: 5, BotID: "b1", Title: "Check WebGL fallback", Status: "working"},
		},
	}

	cb := Callbacks{
		LoadItemEvents: func(_ Bot, it Item, done func([]ItemEvent, bool, error)) {
			ev1 := ItemEvent{ID: 1, Kind: "created", At: time.Now().Add(-10 * time.Minute).UnixMilli()}
			ev1.Actor.Kind, ev1.Actor.BotID = "bot", "b1"
			ev1.Body.Status = "planned"

			ev2 := ItemEvent{ID: 2, Kind: "linked", At: time.Now().Add(-8 * time.Minute).UnixMilli()}
			ev2.Actor.Kind, ev2.Actor.BotID = "bot", "b1"
			ev2.Body.Kind, ev2.Body.Ref = "dispatch", "ctx_w1"

			ev3 := ItemEvent{ID: 3, Kind: "commented", At: time.Now().Add(-3 * time.Minute).UnixMilli()}
			ev3.Actor.Kind = "owner"
			ev3.Body.Text = "Please double-check Safari."
			done([]ItemEvent{ev1, ev2, ev3}, false, nil)
		},
		LocalActions: LocalActions{
			OnItemStatus: func(_ Bot, it Item, st, _ string) {
				statusCalls = append(statusCalls, it.UID+":"+st)
			},
			OnItemReassign: func(_ Bot, _ Item, to string) {
				reassignedTo = to
			},
			OnItemOpened: func(_ Bot, it Item) {
				openedItems = append(openedItems, it.Number)
			},
		},
	}
	tt := mountBot(t, s, cb, "b1", (*view).rightPanel, 390, 760)
	click := clicker(t, tt)

	// 1. Calm "Nothing needs you" all-clear indicator renders; open groups show while Snoozed & Closed fold by default.
	for _, want := range []string{"Nothing needs you", "Working", "Audit WebGL shaders", "Waiting", "Wait for staging deploy", "Snoozed", "Closed"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q on outer items panel: %v", want, tt.Texts())
		}
	}
	if tt.HasText("Shipped login fix") || tt.HasText("Snoozed follow-up") {
		t.Fatalf("Closed and Snoozed groups should be folded by default: %v", tt.Texts())
	}

	// Unfolding Closed reveals closed items.
	click("Expand Closed")
	if !tt.HasText("Shipped login fix") {
		t.Fatalf("unfolding Closed did not show closed item: %v", tt.Texts())
	}

	// 2. Search filters items across groups (including folded ones).
	click("Search items")
	click("Search items") // toggle off
	click("Search items") // toggle back on
	s.Panel.itemSearch = "#4"
	s.Rev.Touch()
	settle(tt)
	if !tt.HasText("Shipped login fix") || tt.HasText("Audit WebGL shaders") {
		t.Fatalf("item search '#4' did not filter properly: %v", tt.Texts())
	}
	click("Clear item search")

	// 3. Open item #1 detail page: sticky header, link chips, metadata grid,stepper, and formatted activity timeline.
	click("Audit WebGL shaders")
	for _, want := range []string{
		"Item #1", "1 / 2", "Audit WebGL shaders", "Working",
		"Shader audit", "web#42",
		"Assignee", "Scout", "Chat", "Audit thread", "Done means", "Zero visual artifacts on Retina",
		"Scout created this item (planned)", "Please double-check Safari.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in item detail view: %v", want, tt.Texts())
		}
	}
	if len(openedItems) == 0 || openedItems[0] != 1 {
		t.Fatalf("opening item detail did not trigger OnItemOpened: %v", openedItems)
	}

	// Clicking the live worker link chip opens the worker's structured chat session in Bots.
	click("Shader audit")
	if s.ChatID != "sess_worker_1" {
		t.Fatalf("worker link chip did not open worker session: got %q", s.ChatID)
	}

	// Status dropdown transitions item status via OnItemStatus.
	click("Status: Working")
	click("Done")
	if len(statusCalls) != 1 || statusCalls[0] != "u1:done" {
		t.Fatalf("status menu did not call OnItemStatus: %v", statusCalls)
	}

	// Assignee dropdown reassigns to Tess.
	click("Assignee: Scout")
	click("Tess")
	if reassignedTo != "b2" {
		t.Fatalf("reassign menu did not call OnItemReassign(b2): got %q", reassignedTo)
	}

	// Status changes and new work must not move the owner into a different queue.
	s.Details["b1"].Items[0].Status = "done"
	s.Details["b1"].Items = append(s.Details["b1"].Items, Item{UID: "u6", Number: 6, BotID: "b1", Title: "New work", Status: "working"})
	s.Rev.Touch()
	settle(tt)
	click("Next item")
	if s.Panel.item != 5 || !tt.HasText("Check WebGL fallback") || !tt.HasText("2 / 2") {
		t.Fatalf("stepper left the original section: item=%d texts=%v", s.Panel.item, tt.Texts())
	}
	tt.Key(ui.Cmd|ui.Alt, ui.KeyDown)
	settle(tt)
	if s.Panel.item != 5 {
		t.Fatal("wrapped past end of section")
	}
	click("Previous item")
	if s.Panel.item != 1 {
		t.Fatal("lost changed item when stepping back")
	}
	tt.Key(0, ui.KeyEscape)
	if s.Panel.item != 0 {
		tt.Key(0, ui.KeyEscape)
	}
	settle(tt)
	if s.Panel.item != 0 {
		t.Fatalf("Escape did not leave item detail: item=%d", s.Panel.item)
	}
}

func TestItemWalkClosedPageDoesNotReopenAfterBack(t *testing.T) {
	var finish func([]Item, string, error)
	b := Bot{ID: "scout", Name: "Scout"}
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{LoadClosedItems: func(_ Bot, cursor string, done func([]Item, string, error)) {
		if cursor != "5" {
			t.Fatalf("wrong closed cursor %q", cursor)
		}
		finish = done
	}})
	d := s.Details[b.ID]
	first := Item{Number: 5, UID: "five", BotID: b.ID, Title: "Review notes", Status: "done"}
	d.Items = []Item{first}
	d.ClosedTotal, d.ClosedCursor = 2, "5"
	s.Rev.Touch()
	settle(tt)
	click("Closed")
	click("Review notes")
	click("Next item")
	if finish == nil {
		t.Fatal("did not request next page")
	}
	if ui.Cmd == ui.Super {
		tt.Key(ui.Cmd, ui.KeyBracketLeft)
	} else {
		tt.Key(ui.Alt, ui.KeyLeft)
	}
	settle(tt)
	if s.Panel.item != 0 {
		t.Fatal("back shortcut did not leave item")
	}
	finish([]Item{first, {Number: 3, UID: "three", BotID: b.ID, Title: "Earlier review", Status: "done"}}, "", nil)
	settle(tt)
	if s.Panel.item != 0 || !tt.HasText("Earlier review") || len(d.Items) != 2 {
		t.Fatalf("late page reopened item or lost history: %v", tt.Texts())
	}
	click("Review notes")
	click("Next item")
	if s.Panel.item != 3 || !tt.HasText("2 / 2") {
		t.Fatalf("wrong closed item: %v", tt.Texts())
	}
}

func TestItemReadFailurePreservesDraftAndPreventsStaleReply(t *testing.T) {
	b := Bot{ID: "research", Name: "Research"}
	var finish func([]ItemEvent, bool, error)
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{LoadItemEvents: func(_ Bot, _ Item, done func([]ItemEvent, bool, error)) { finish = done }})
	s.Details[b.ID].Items = []Item{{BotID: b.ID, Number: 42, Status: "working", Title: "Release review", Description: "Check totals"}}
	s.Rev.Touch()
	settle(tt)
	click("Release review")
	finish(nil, false, nil)
	settle(tt)
	click("Reply to item")
	tt.Type("unsent")
	click("Refresh item activity")
	finish(nil, false, errors.New("host disconnected"))
	settle(tt)
	if tt.HasText("Reply to item") || !tt.HasText("Check totals") || !tt.HasText("host disconnected") {
		t.Fatal(tt.Texts())
	}
	click("Retry")
	finish(nil, false, nil)
	settle(tt)
	if !tt.HasText("unsent") {
		t.Fatal("lost draft", tt.Texts())
	}
	click("Refresh item activity")
	finish(nil, false, &orcarpc.RPCError{Code: "not_found"})
	settle(tt)
	if !tt.HasText("This item was deleted.") || tt.HasText("Reply to item") {
		t.Fatal(tt.Texts())
	}
}

func TestItemWalkPendingRetryAndEditorFocus(t *testing.T) {
	b := Bot{ID: "scout", Name: "Scout"}
	var finish func([]Item, string, error)
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{LoadClosedItems: func(_ Bot, _ string, done func([]Item, string, error)) {
		finish = done
	}})
	d := s.Details[b.ID]
	d.Items = []Item{
		{Number: 5, UID: "five", BotID: b.ID, Title: "Review notes", Status: "done"},
		{Number: 4, UID: "four", BotID: b.ID, Title: "Older notes", Status: "done"},
	}
	d.ClosedTotal, d.ClosedCursor = 4, "4"
	s.Rev.Touch()
	settle(tt)
	click("Closed")
	click("Review notes")
	tt.Type("draft")
	tt.Key(ui.Cmd|ui.Alt, ui.KeyDown)
	settle(tt)
	if s.Panel.item != 4 || !tt.Focused("Reply to item") || s.Drafts["item-scout-5"] != "draft" {
		t.Fatalf("editor step lost draft or focus: %v %v", s.Drafts, tt.Texts())
	}
	click("Next item")
	tt.Key(ui.Cmd|ui.Alt, ui.KeyUp)
	settle(tt)
	if finish == nil || s.Panel.item != 4 {
		t.Fatal("pending page did not lock the walk")
	}
	finish(nil, "", errors.New("offline"))
	settle(tt)
	click("Retry")
	finish([]Item{
		{Number: 1, UID: "one", BotID: b.ID, Title: "First in page", Status: "done"},
		{Number: 3, UID: "three", BotID: b.ID, Title: "Second in page", Status: "done"},
	}, "", nil)
	settle(tt)
	if s.Panel.item != 1 || !tt.HasText("3 / 4") {
		t.Fatalf("retry did not preserve page order: %v", tt.Texts())
	}
}

func TestItemHeaderWaitingAndUnsnooze(t *testing.T) {
	b := Bot{ID: "scout", Name: "Scout"}
	var status, note string
	var woke bool
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{
		OnItemStatus: func(_ Bot, _ Item, st, text string) { status, note = st, text },
		OnItemSnooze: func(_ Bot, _ Item, until int64) { woke = until == 0 },
	})
	until := time.Now().Add(time.Hour).UnixMilli()
	s.Details[b.ID].Items = []Item{{Number: 5, UID: "five", BotID: b.ID, Title: "Review notes", Status: "working", SnoozedUntil: &until}}
	s.Rev.Touch()
	settle(tt)
	click("Snoozed")
	click("Review notes")
	click("Unsnooze")
	click("Status: Working")
	click("Waiting")
	click("Set Waiting")
	if !woke || status != "" || !tt.HasText("Enter what this item is waiting on.") {
		t.Fatalf("invalid wait or unsnooze: %v", tt.Texts())
	}
	click("Waiting on")
	tt.Type("  CI  ")
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if status != "waiting" || note != "CI" {
		t.Fatalf("wait note = %q %q", status, note)
	}
}

func TestItemWalkSearchKeysAndBack(t *testing.T) {
	b := Bot{ID: "scout", Name: "Scout"}
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{})
	s.Details[b.ID].Items = []Item{
		{Number: 3, BotID: b.ID, Title: "Review UI", Status: "working"},
		{Number: 2, BotID: b.ID, Title: "Review code", Status: "waiting"},
		{Number: 1, BotID: b.ID, Title: "Other", Status: "waiting"},
	}
	s.Rev.Touch()
	settle(tt)
	click("Search items")
	tt.Type("Review")
	settle(tt)
	tt.Key(0, ui.KeyDown)
	settle(tt)
	if !tt.Focused("Review UI") {
		t.Fatalf("search did not enter results: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	settle(tt)
	if !tt.Focused("Review code") {
		t.Fatalf("search did not cross sections: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if s.Panel.item != 2 || !tt.HasText("1 / 1") {
		t.Fatalf("wrong search result: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	if !tt.Focused("Review code") {
		t.Fatalf("back lost row focus: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	settle(tt)
	click("Search items")
	tt.Type("Review")
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if s.Panel.item != 3 {
		t.Fatalf("Enter did not open first match: %v", tt.Texts())
	}
}

func TestItemWalkFilteredNeedsYou(t *testing.T) {
	b := Bot{ID: "scout", Name: "Khám phá"}
	s, tt, click := rightPanelTester(t, b, 400, Callbacks{LoadItemEvents: func(_ Bot, it Item, done func([]ItemEvent, bool, error)) {
		ev := ItemEvent{ID: 25, Kind: "commented", At: it.LastActivityAt}
		ev.Actor.Kind, ev.Actor.BotID = "bot", b.ID
		ev.Body.Text = "Em đã nghe thử hai mẫu. Mẫu đầu dùng tiếng mưa nhẹ, mẫu sau có thêm nhịp nền.\n\nAnh thử mỗi mẫu khoảng năm phút khi đọc hoặc viết, rồi chọn hướng mình nên làm tiếp nhé."
		ev.Body.Asks = it.Questions
		done([]ItemEvent{ev}, false, nil)
	}})
	now := time.Now()
	title := "Demo âm thanh tập trung: nghe thử và chốt hướng đi"
	s.Details[b.ID].Items = []Item{
		{UID: "old", Number: 200, BotID: b.ID, Title: "Demo tiếp theo", Status: "needs_you"},
		{UID: "other", Number: 240, BotID: b.ID, Title: "Ngoài bộ lọc", Status: "needs_you"},
		{UID: "demo", Number: 239, BotID: b.ID, Title: title, Status: "needs_you", CreatedAt: now.Add(-31 * time.Minute).UnixMilli(), LastActivityAt: now.UnixMilli(), QuestionEvent: 25, Questions: []Question{{Text: "Nghe thử xong anh thấy mẫu nào hợp hơn?", Options: []string{"Chọn tiếng mưa | Làm bản thử dài hơn", "Chọn nhịp nền | Giảm âm lượng một chút"}}}},
	}
	s.Panel.itemSearch = "Demo"
	s.Rev.Touch()
	settle(tt)
	click(title)
	if !tt.HasText("1 / 2") {
		t.Fatalf("expected filtered activity order: %v", tt.Texts())
	}
	click("Reply to item")
	tt.Type("Chọn tiếng mưa.")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("Giữ âm lượng thấp và gửi lại bản thử dài hơn nhé.")
	settle(tt)
	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "item-239.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	click("Next item")
	if s.Panel.item != 200 || !tt.HasText("2 / 2") {
		t.Fatalf("walk ignored filter: %v", tt.Texts())
	}
	click("Previous item")
	if s.Panel.item != 239 || !tt.HasText("Chọn tiếng mưa.\nGiữ âm lượng thấp và gửi lại bản thử dài hơn nhé.") {
		t.Fatal("returning to the item lost its multiline reply", tt.Texts())
	}
}

func TestItemDetailInlineNeedsYouQuickRepliesFoldingAndAutoScroll(t *testing.T) {
	bot := Bot{ID: "b1", Name: "Cozy CEO", Agent: "claude", ChatSessionID: "home-1"}
	var answers []string
	var revealedFile string

	s := NewState()
	s.SetBots([]Bot{bot})
	s.Details["b1"] = &Detail{
		Chats: []Chat{{ID: "home-1", Home: true}},
		Items: []Item{{
			UID: "u4", Number: 4, BotID: "b1", ChatID: "home-1",
			Title:          "Màn mẫu diorama: phòng đọc sách (màn 1)",
			Status:         "needs_you",
			QuestionEvent:  25,
			CreatedAt:      time.Now().Add(-3 * time.Hour).UnixMilli(),
			LastActivityAt: time.Now().UnixMilli(),
			Questions: []Question{{
				Text:        "Anh cho dùng AI tạo ảnh để vẽ ý tưởng phòng không?",
				Options:     []string{"Chỉ dùng Gemini", "Cho dùng OpenAI có sẵn | Không mua thêm gói mới", "Không dùng AI tạo ảnh"},
				Recommended: 2,
			}},
		}},
	}

	cb := Callbacks{
		Palette: theme.Dark,
		LoadItemEvents: func(_ Bot, _ Item, done func([]ItemEvent, bool, error)) {
			var events []ItemEvent
			ev1 := ItemEvent{ID: 1, Kind: "created", At: time.Now().Add(-3 * time.Hour).UnixMilli()}
			ev1.Actor.Kind, ev1.Actor.BotID = "bot", "b1"
			ev1.Body.Status = "planned"
			events = append(events, ev1)

			// Historical clamped 5-line comment
			ev2 := ItemEvent{ID: 2, Kind: "commented", At: time.Now().Add(-2 * time.Hour).UnixMilli()}
			ev2.Actor.Kind, ev2.Actor.BotID = "bot", "b1"
			ev2.Body.Text = "Line 1 old update\nLine 2 old update\nLine 3 old update\nLine 4 hidden behind show more\nLine 5 hidden"
			ev2.Body.Files = []string{"/tmp/room-sketch.png"}
			events = append(events, ev2)

			// Historical answered ask -> folds to "Answered"
			ev3 := ItemEvent{ID: 3, Kind: "commented", At: time.Now().Add(-90 * time.Minute).UnixMilli()}
			ev3.Actor.Kind, ev3.Actor.BotID = "bot", "b1"
			ev3.Body.Text = "Chọn tỉ lệ khung hình cho màn 1"
			ev3.Body.Asks = []Question{{Text: "Dùng tỉ lệ nào?", Options: []string{"16:9", "4:3"}, Recommended: 1}}
			events = append(events, ev3)

			ev4 := ItemEvent{ID: 4, Kind: "commented", At: time.Now().Add(-89 * time.Minute).UnixMilli()}
			ev4.Actor.Kind = "owner"
			ev4.Body.Text = "16:9"
			ev4.Body.Answer = &struct {
				Ask    int    `json:"ask"`
				Option string `json:"option"`
			}{Ask: 0, Option: "16:9"}
			events = append(events, ev4)

			// Filler status history so the pane overflows vertically and tests auto-scroll to latest
			for i := 5; i < 24; i++ {
				ev := ItemEvent{ID: int64(i), Kind: "status", At: time.Now().Add(-time.Duration(80-i) * time.Minute).UnixMilli()}
				ev.Actor.Kind, ev.Actor.BotID = "bot", "b1"
				ev.Body.To = "waiting"
				ev.Body.Note = "Waiting step"
				events = append(events, ev)
			}

			// Live open ask at the end of Activity + redundant paired status event
			evAsk := ItemEvent{ID: 25, Kind: "commented", At: time.Now().Add(-1 * time.Minute).UnixMilli()}
			evAsk.Actor.Kind, evAsk.Actor.BotID = "bot", "b1"
			evAsk.Body.Text = "Em cần anh quyết một việc trước khi vẽ concept."
			evAsk.Body.Asks = s.Details["b1"].Items[0].Questions
			events = append(events, evAsk)

			evRedundant := ItemEvent{ID: 26, Kind: "status", At: evAsk.At}
			evRedundant.Actor.Kind, evRedundant.Actor.BotID = "bot", "b1"
			evRedundant.Body.To = "needs_you"
			events = append(events, evRedundant)

			done(events, false, nil)
		},
		OnAnswer: func(_ Bot, _ Item, _ int, option, key string) {
			delete(s.Busy, key)
			answers = append(answers, option)
		},
		RevealFolder: func(p string) {
			revealedFile = p
		},
	}

	tt := mountBot(t, s, cb, "b1", func(v *view) { v.itemPage(4) }, 390, 560)
	if !tt.HasText(formatEventTimestamp(s.Details["b1"].Items[0].CreatedAt)) {
		t.Fatalf("missing creation time: %v", tt.Texts())
	}
	click := clicker(t, tt)

	// 1. Recommended option ("Cho dùng OpenAI có sẵn", Recommended=2) is placed FIRST with "Suggested" badge,
	//    inline in Activity, and composer shows "Replying to: Anh cho dùng AI tạo ảnh để vẽ ý tưởng phòng không?".
	recAt, ok1 := tt.Find("Cho dùng OpenAI có sẵn")
	firstOrigAt, ok2 := tt.Find("Chỉ dùng Gemini")
	if !ok1 || !ok2 {
		t.Fatalf("quick-reply options missing: %v", tt.Texts())
	}
	if recAt.Y >= firstOrigAt.Y {
		t.Fatalf("recommended option (Y=%v) should render above non-recommended option (Y=%v)", recAt.Y, firstOrigAt.Y)
	}
	for _, want := range []string{"Needs you", "Suggested", "Không mua thêm gói mới", "Replying to:", "Em cần anh quyết một việc trước khi vẽ concept."} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in inline ask / composer view: %v", want, tt.Texts())
		}
	}

	if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "item-live-reply.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	// 2. Pressing key "1" picks the #1 displayed option (the recommended one!).
	tt.Key(0, ui.Key1)
	settle(tt)
	if len(answers) != 1 || answers[0] != "Cho dùng OpenAI có sẵn" {
		t.Fatalf("pressing 1 did not pick recommended option #1: got %v", answers)
	}

	click("Reply to item")
	tt.Type("Draft")
	click("Other answer")
	tt.Type("thêm")
	tt.Key(ui.Shift, ui.KeyEnter)
	settle(tt)
	tt.Type("files")
	settle(tt)
	if got := s.Drafts["item-b1-4"]; got != "Draft thêm files" || len(answers) != 1 {
		t.Fatalf("Shift+Enter should move words and focus to the composer: %q, answers %v", got, answers)
	}

	// 3. Typing a custom answer into inline "Other…" and pressing Enter submits it via OnAnswer.
	click("Other answer")
	tt.Type("Dùng Nano Banana local trước")
	settle(tt)
	tt.Key(0, ui.KeyEnter)
	settle(tt)
	if len(answers) != 2 || answers[1] != "Dùng Nano Banana local trước" {
		t.Fatalf("submitting Other… did not send custom answer: got %v", answers)
	}

	// 4. Older 5-line comment is clamped to 3 lines behind "Show more", historical ask is folded to "Answered",
	//    and file attachment chip triggers RevealFolder.
	if tt.HasText("Line 4 hidden behind show more") {
		t.Fatalf("older multi-line comment should be clamped initially: %v", tt.Texts())
	}
	if !tt.HasText("Answered") || !tt.HasText("Dùng tỉ lệ nào?") {
		t.Fatalf("historical answered ask did not fold to Answered summary: %v", tt.Texts())
	}
	// Scroll up to top of Activity to reveal "Jump to latest", "Show more", and file chip.
	if tt.HasText("Jump to latest") {
		t.Fatalf("Jump to latest should be hidden when already pinned at bottom: %v", tt.Texts())
	}
	tt.Scroll(ui.Point{X: 180, Y: 280}, 0, -2000)
	settle(tt)
	if !tt.HasText("Jump to latest") {
		// Try opposite wheel sign if platform wheel convention uses positive dy for upward scroll.
		tt.Scroll(ui.Point{X: 180, Y: 280}, 0, 4000)
		settle(tt)
	}
	if !tt.HasText("Jump to latest") {
		t.Fatalf("scrolling up did not reveal Jump to latest button: %v", tt.Texts())
	}

	click("room-sketch.png")
	if revealedFile != "/tmp/room-sketch.png" {
		t.Fatalf("clicking comment file chip did not reveal path: got %q", revealedFile)
	}
	click("Show more")
	if !tt.HasText("Line 4 hidden behind show more") {
		t.Fatalf("clicking Show more did not expand clamped comment: %v", tt.Texts())
	}

	// Clicking "Jump to latest" scrolls back down to the bottom and hides the floating pill.
	click("Jump to latest")
	if tt.HasText("Jump to latest") {
		t.Fatalf("Jump to latest should hide after jumping back to bottom: %v", tt.Texts())
	}

	// 5. Dismissing "Replying to:" hides the composer reply banner.
	click("Hide replying to")
	if tt.HasText("Replying to:") {
		t.Fatalf("Hide replying to did not dismiss banner: %v", tt.Texts())
	}
}
