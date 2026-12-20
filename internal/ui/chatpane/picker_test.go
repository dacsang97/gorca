package chatpane

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// settle lets a popover finish appearing: until then its parts report the
// place they came in at.
func settle(tester *ui.Tester) {
	tester.Frame()
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
}

func openPicker(t *testing.T, tester *ui.Tester, trigger string) {
	t.Helper()
	if err := tester.Click(trigger); err != nil {
		t.Fatalf("%v: %v", err, tester.Texts())
	}
	settle(tester)
}

func clickRow(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatalf("%v: %v", err, tester.Texts())
	}
	settle(tester)
}

// clickModel clicks the list's row called label: the Default row names
// the agent's default model too.
func clickModel(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	row, ok := tester.AccessByRole(ui.RoleMenuItemRadio, label)
	if !ok {
		t.Fatalf("the picker lists no %s: %v", label, tester.Texts())
	}
	tester.ClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	settle(tester)
}

// agentTile finds the rail's tile of the agent called name: a search may
// list a row of the same name beside it.
func agentTile(t *testing.T, tester *ui.Tester, name string) ui.AccessInfo {
	t.Helper()
	tile, ok := tester.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatalf("the rail has no tile for %s: %v", name, tester.Texts())
	}
	return tile
}

func clickAgentTile(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	tile := agentTile(t, tester, name).Bounds
	tester.ClickAt(tile.X+tile.W/2, tile.Y+tile.H/2)
	settle(tester)
}

// setEffort moves the footer's slider to the stop'th of its stops.
func setEffort(t *testing.T, tester *ui.Tester, stop, stops int) {
	t.Helper()
	slider, ok := tester.AccessByRole(ui.RoleSlider, "Effort")
	if !ok {
		t.Fatal("the picker has no effort slider")
	}
	b := slider.Bounds
	tester.ClickAt(b.X+uikit.StopSliderThumb/2+(b.W-uikit.StopSliderThumb)*float32(stop)/float32(stops-1), b.Y+b.H/2)
	settle(tester)
}

type optionPick struct{ key, value string }

// pickerChat is a chat with Claude on the test host, with a message in it,
// and what its picker asked of the host.
type pickerChat struct {
	s       *SessionState
	tester  *ui.Tester
	options []optionPick
	targets []*orcarpc.ChatTarget
}

func newPickerChat(t *testing.T, w, h int, rows ...obj) *pickerChat {
	t.Helper()
	pc := &pickerChat{}
	pc.s = newChat(t, snapshot(t, false, nil, rows...))
	pc.s.SetAgents(hostAgents())
	pc.s.SetOptions(chatOptions())
	cb := onHost(&Callbacks{Palette: theme.Dark}, &pc.s, &pc.targets)
	cb.OnSetOption = func(_, key, value string) { pc.options = append(pc.options, optionPick{key, value}) }
	pc.tester = pane(pc.s, cb, w, h)
	pc.tester.Frame()
	return pc
}

// shownInOrder are the rows among labels that the picker's list shows, top to bottom.
func shownInOrder(tester *ui.Tester, labels ...string) []string {
	type placed struct {
		label string
		y     float32
	}
	var shown []placed
	for _, label := range labels {
		if at, ok := tester.AccessByRole(ui.RoleMenuItemRadio, label); ok && at.Bounds.H > 0 {
			shown = append(shown, placed{label, at.Bounds.Y})
		}
	}
	slices.SortStableFunc(shown, func(a, b placed) int { return int(a.y - b.y) })
	out := make([]string, len(shown))
	for i, row := range shown {
		out[i] = row.label
	}
	return out
}

func TestPickerTriggerShowsTheAgentInForceAndTheStagedOne(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	s, tester := pc.s, pc.tester
	if got, want := s.choice(), (modelChoice{agent: "claude", model: "Sonnet 4.5", effort: "Medium"}); got != want {
		t.Fatalf("the trigger shows %+v, want %+v", got, want)
	}
	trigger, ok := tester.Access("Model: Sonnet 4.5")
	if !ok || trigger.Description != "Sonnet 4.5 · Claude · Medium" || !tester.HasText("Medium") {
		t.Fatalf("trigger for the agent in force: %+v (found=%v), %v", trigger, ok, tester.Texts())
	}

	// The host staged a switch: the trigger shows where the next message goes.
	staged := chatOptions()
	staged.Current.StagedTarget = &orcarpc.ChatTarget{
		Agent: "codex", Label: "Codex", ModelLabel: "GPT-5.2",
		Options: map[string]string{"model": "gpt-5.2", "effort": "high", "fastMode": "true"},
	}
	s.SetOptions(staged)
	tester.Frame()
	if got, want := s.choice(), (modelChoice{agent: "codex", model: "GPT-5.2", effort: "High", fast: true}); got != want {
		t.Fatalf("with a switch staged the trigger shows %+v, want %+v", got, want)
	}
	trigger, ok = tester.Access("Model: GPT-5.2")
	if want := "GPT-5.2 · Codex · High\nSwitches to Codex for your next message"; !ok || trigger.Description != want || !tester.HasText("High Fast") {
		t.Fatalf("trigger for the staged agent: %+v (found=%v), %v", trigger, ok, tester.Texts())
	}

	// The stream tells the switch was made: Codex is the agent in force.
	s.feed(raw(t, obj{
		"type": "batch", "sessionId": "sess-1", "working": true, "agent": "codex",
		"batch": obj{"cursor": obj{"epoch": testEpoch, "sequence": 2}, "items": []obj{}, "removedItemIds": []string{}},
	}))
	if got := s.Agent(); got != "codex" {
		t.Fatalf("after the switch the chat runs %q", got)
	}
	tester.Frame()
	if _, ok := tester.Find("Model: GPT-5.2"); ok {
		t.Fatalf("Claude's choices still show for Codex: %v", tester.Texts())
	}
	codex := &orcarpc.ChatSessionOptions{Agent: "codex", Models: hostModels("codex").Models}
	s.SetOptions(codex)
	tester.Frame()
	if got, want := s.choice(), (modelChoice{agent: "codex", model: "GPT-5.2 Codex", effort: "Medium"}); got != want {
		t.Fatalf("on Codex the trigger shows %+v, want %+v", got, want)
	}
}

func TestPickerBrowsesAnAgentWithoutPickingIt(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	if !tester.Focused("Search all models and agents…") {
		t.Fatal("the picker did not open with the focus in its search field")
	}
	if got := shownInOrder(tester, "Default", "Sonnet 4.5", "Opus 4.1", "Haiku 4.5"); len(got) != 4 {
		t.Fatalf("the picker opened on %v, want Claude's models under Default", got)
	}
	if row, _ := tester.AccessByRole(ui.RoleMenuItemRadio, "Default"); !row.Checked {
		t.Fatal("no check on Default, which is in force until a model is picked")
	}

	clickAgentTile(t, tester, "Codex")
	if got := shownInOrder(tester, "Default", "GPT-5.2 Codex", "GPT-5.2", "GPT-5.1 Codex Mini", "Opus 4.1"); !slices.Equal(got, []string{"Default", "GPT-5.2 Codex", "GPT-5.2", "GPT-5.1 Codex Mini"}) {
		t.Fatalf("browsing Codex lists %v", got)
	}
	for _, label := range []string{"Default", "GPT-5.2 Codex", "GPT-5.2"} {
		if row, _ := tester.AccessByRole(ui.RoleMenuItemRadio, label); row.Checked {
			t.Fatalf("%s is checked for an agent the chat neither runs nor is about to", label)
		}
	}
	if len(pc.options) != 0 || len(pc.targets) != 0 {
		t.Fatalf("browsing picked something: options %v, targets %v", pc.options, pc.targets)
	}
	if tile := agentTile(t, tester, "Codex"); !tile.Checked {
		t.Fatal("the browsed agent's tile is not marked")
	}

	// An agent that is not installed says so, and offers nothing to pick.
	if tile := agentTile(t, tester, "Gemini"); tile.Description != "Gemini wasn't found on this computer." {
		t.Fatalf("the tile of an agent that cannot run says %q", tile.Description)
	}
	clickAgentTile(t, tester, "Gemini")
	if !tester.HasText("Gemini wasn't found on this computer.") || len(shownInOrder(tester, "Default")) != 0 {
		t.Fatalf("an agent that cannot run: %v", tester.Texts())
	}
}

func TestPickerPicksAModelOfTheChatsAgentOrStagesAnother(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	clickRow(t, tester, "Opus 4.1")
	if want := []optionPick{{"model", "opus"}}; !slices.Equal(pc.options, want) || len(pc.targets) != 0 {
		t.Fatalf("a model of the chat's own agent: options %v, targets %v", pc.options, pc.targets)
	}
	if _, ok := tester.Find("Opus 4.1"); !ok {
		t.Fatal("a click closed the picker")
	}

	// Codex's default model takes four levels: the footer's goes with the pick.
	clickAgentTile(t, tester, "Codex")
	setEffort(t, tester, 2, 4)
	clickRow(t, tester, "Fast")
	if len(pc.options) != 1 || len(pc.targets) != 0 {
		t.Fatalf("the footer of a browsed agent reached the host: options %v, targets %v", pc.options, pc.targets)
	}
	clickModel(t, tester, "GPT-5.2 Codex")
	if len(pc.targets) != 1 {
		t.Fatalf("a model of another agent staged %d switches", len(pc.targets))
	}
	want := map[string]string{"model": "gpt-5.2-codex", "effort": "high", "fastMode": "true"}
	if got := pc.targets[0]; got.Agent != "codex" || !maps.Equal(got.Options, want) {
		t.Fatalf("staged %+v, want codex with %v", got, want)
	}
	if len(pc.options) != 1 {
		t.Fatalf("a pick of another agent changed the chat's own options: %v", pc.options)
	}
	if row, _ := tester.AccessByRole(ui.RoleMenuItemRadio, "GPT-5.2 Codex"); !row.Checked {
		t.Fatal("the staged model is not checked")
	}

	// GPT-5.2 takes no fast mode and three levels: the pick carries what it takes.
	clickModel(t, tester, "GPT-5.2")
	if got, want := pc.targets[1].Options, (map[string]string{"model": "gpt-5.2", "effort": "high"}); !maps.Equal(got, want) {
		t.Fatalf("staged %v, want %v", got, want)
	}
	// The footer now sets the staged pick.
	setEffort(t, tester, 0, 3)
	if got, want := pc.targets[2], (map[string]string{"model": "gpt-5.2", "effort": "low"}); got.Agent != "codex" || !maps.Equal(got.Options, want) {
		t.Fatalf("the footer staged %+v, want codex with %v", got, want)
	}

	// Back to a model of the chat's own agent: the switch is dropped.
	clickAgentTile(t, tester, "Claude")
	clickRow(t, tester, "Haiku 4.5")
	if len(pc.targets) != 4 || pc.targets[3] != nil || pc.options[len(pc.options)-1] != (optionPick{"model", "haiku"}) {
		t.Fatalf("a model of the chat's agent with a switch staged: options %v, targets %v", pc.options, pc.targets)
	}
}

// A model with levels but none in force leaves the agent to decide until
// one is picked; a model without levels has nothing to set.
func TestPickerFooterWithoutALevelInForce(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	clickAgentTile(t, tester, "OpenCode")
	slider := func() ui.AccessInfo {
		t.Helper()
		at, ok := tester.AccessByRole(ui.RoleSlider, "Effort")
		if !ok {
			t.Fatal("the picker has no effort slider")
		}
		return at
	}
	// Rows: Default, three of Anthropic's, then Devin's Claude Fable 5 and SWE-1.5.
	for range 5 {
		tester.Key(0, ui.KeyDown)
	}
	settle(tester)
	if at := slider(); !at.Disabled || !tester.HasText("—") {
		t.Fatalf("SWE-1.5 takes no levels, yet its slider is on offer: %+v, %v", at, tester.Texts())
	}
	tester.Key(0, ui.KeyUp)
	settle(tester)
	if at := slider(); at.Disabled || at.Value != "" || tester.HasText("—") {
		t.Fatalf("Devin's Claude Fable 5 has levels and none in force: %+v, %v", at, tester.Texts())
	}

	// The first stop is a pick like any other, and goes with the model.
	setEffort(t, tester, 0, 4)
	if at := slider(); at.Value != "Low" || len(pc.targets) != 0 {
		t.Fatalf("after a press on the first stop the slider reads %q, targets %v", at.Value, pc.targets)
	}
	clickRow(t, tester, "Search all models and agents…")
	tester.Key(0, ui.KeyEnter)
	settle(tester)
	want := map[string]string{"model": "devin/claude-fable-5", "effort": "low"}
	if len(pc.targets) != 1 || pc.targets[0].Agent != "opencode" || !maps.Equal(pc.targets[0].Options, want) {
		t.Fatalf("staged %+v, want opencode with %v", pc.targets, want)
	}
}

func TestPickerSaysWhatIsStagedAndCancelsIt(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	const notice = "Switches to Codex for your next message"
	if tester.HasText(notice) {
		t.Fatal("a switch is announced before any is staged")
	}
	clickAgentTile(t, tester, "Codex")
	clickModel(t, tester, "GPT-5.2")
	if !tester.HasText(notice) {
		t.Fatalf("the staged switch is not announced: %v", tester.Texts())
	}
	clickRow(t, tester, "Cancel")
	if len(pc.targets) != 2 || pc.targets[1] != nil {
		t.Fatalf("Cancel asked the host for %v", pc.targets)
	}
	if tester.HasText(notice) {
		t.Fatal("the switch is still announced after it was cancelled")
	}
	if _, ok := tester.Find("Model: Sonnet 4.5"); !ok {
		t.Fatalf("the trigger did not go back to the chat's agent: %v", tester.Texts())
	}
}

func TestPickerShowsWhyTheHostRefusedAPick(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	s, tester := pc.s, pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	clickAgentTile(t, tester, "Codex")
	clickModel(t, tester, "GPT-5.2")

	const reason = "OpenCode can't ask before it acts, so this chat stays on Claude while it asks for approval."
	s.TargetPicked(nil, reason)
	settle(tester)
	if !tester.HasText(reason) || tester.HasText("Switches to Codex for your next message") {
		t.Fatalf("the refusal does not take the notice's place: %v", tester.Texts())
	}
	// What was staged before the refused pick still is.
	if _, ok := tester.Find("Model: GPT-5.2"); !ok {
		t.Fatalf("a refused pick changed what is staged: %v", tester.Texts())
	}
	// Closed, the pane still says it.
	tester.Key(0, ui.KeyEscape)
	settle(tester)
	if !tester.HasText(reason) {
		t.Fatalf("the refusal went away with the picker: %v", tester.Texts())
	}
	// Dismissed, it gives the place back to what is staged; the next pick starts over.
	openPicker(t, tester, "Model: GPT-5.2")
	clickRow(t, tester, "Dismiss message")
	if tester.HasText(reason) || !tester.HasText("Switches to Codex for your next message") {
		t.Fatalf("a dismissed refusal: %v", tester.Texts())
	}
	s.TargetPicked(nil, reason)
	settle(tester)
	clickModel(t, tester, "GPT-5.2 Codex")
	if tester.HasText(reason) {
		t.Fatal("the refusal outlived the next pick")
	}
}

func TestPickerSearchesAcrossAgents(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	openPicker(t, tester, "Model: Sonnet 4.5")
	tester.Type("code")
	settle(tester)
	// Agents named by the search come first, then the models of every agent.
	got := shownInOrder(tester, "Codex", "OpenCode", "GPT-5.2 Codex", "GPT-5.1 Codex Mini", "GPT-5.2", "Sonnet 4.5", "Default")
	if want := []string{"Codex", "OpenCode", "GPT-5.2 Codex", "GPT-5.1 Codex Mini"}; !slices.Equal(got, want) {
		t.Fatalf("searching code lists %v, want %v", got, want)
	}

	// Every word has to be in the label or the id.
	for range "code" {
		tester.Key(0, ui.KeyBackspace)
	}
	tester.Type("fable DEVIN")
	settle(tester)
	rows := shownInOrder(tester, "Claude Fable 5", "Claude Sonnet 4.5", "SWE-1.5", "OpenCode")
	if !slices.Equal(rows, []string{"Claude Fable 5"}) || !tester.HasText("devin/claude-fable-5") || tester.HasText("anthropic/claude-fable-5") {
		t.Fatalf("searching two words lists %v: %v", rows, tester.Texts())
	}

	for range "fable DEVIN" {
		tester.Key(0, ui.KeyBackspace)
	}
	tester.Type("nothing like it")
	settle(tester)
	if !tester.HasText("No models match your search.") {
		t.Fatalf("a search that finds nothing: %v", tester.Texts())
	}

	// An agent row shows that agent's models and picks nothing.
	for range "nothing like it" {
		tester.Key(0, ui.KeyBackspace)
	}
	tester.Type("open")
	settle(tester)
	clickModel(t, tester, "OpenCode")
	if search, _ := tester.Access("Search all models and agents…"); search.Value != "" {
		t.Fatalf("the search still reads %q after an agent was chosen", search.Value)
	}
	if !agentTile(t, tester, "OpenCode").Checked || !tester.HasText("SWE-1.5") || len(pc.targets) != 0 || len(pc.options) != 0 {
		t.Fatalf("an agent row: targets %v, options %v, %v", pc.targets, pc.options, tester.Texts())
	}
	// Two providers list a model of the same name: each row tells its id.
	for _, id := range []string{"anthropic/claude-fable-5", "devin/claude-fable-5", "Anthropic", "Devin"} {
		if !tester.HasText(id) {
			t.Fatalf("OpenCode's list lacks %q: %v", id, tester.Texts())
		}
	}
	if tester.HasText("devin/swe-1.5") {
		t.Fatal("a model whose name is its own shows its id")
	}
}

func TestPickerKeys(t *testing.T) {
	pc := newPickerChat(t, 900, 600, row("u1", 1, userMsg("Go")))
	tester := pc.tester
	const search = "Search all models and agents…"
	key := func(mods ui.Modifiers, k ui.Key) {
		tester.Key(mods, k)
		settle(tester)
	}

	openPicker(t, tester, "Model: Sonnet 4.5")
	// The highlight starts on the choice in force and stops at the ends.
	key(0, ui.KeyUp)
	key(0, ui.KeyDown)
	key(0, ui.KeyDown)
	key(0, ui.KeyEnter)
	if want := []optionPick{{"model", "opus"}}; !slices.Equal(pc.options, want) {
		t.Fatalf("Enter picked %v, want %v", pc.options, want)
	}
	if _, ok := tester.Find(search); ok {
		t.Fatal("Enter left the picker open")
	}

	openPicker(t, tester, "Model: Opus 4.1")
	key(0, ui.KeyEnd)
	key(0, ui.KeyEnter)
	openPicker(t, tester, "Model: Haiku 4.5")
	key(0, ui.KeyHome)
	key(0, ui.KeyEnter)
	if want := []optionPick{{"model", "opus"}, {"model", "haiku"}, {"model", ""}}; !slices.Equal(pc.options, want) {
		t.Fatalf("End and Home picked %v, want %v", pc.options, want)
	}

	// Shift+Tab goes to the rail, whose arrows browse and wrap.
	openPicker(t, tester, "Model: Sonnet 4.5")
	key(ui.Shift, ui.KeyTab)
	if !tester.Focused("Claude") {
		t.Fatal("Shift+Tab did not move the focus to the browsed agent's tile")
	}
	key(0, ui.KeyUp)
	if !tester.Focused("Gemini") || !agentTile(t, tester, "Gemini").Checked {
		t.Fatal("Up from the first agent did not wrap to the last")
	}
	key(0, ui.KeyDown)
	key(0, ui.KeyDown)
	if !tester.Focused("Codex") || !tester.HasText("GPT-5.2 Codex") {
		t.Fatalf("Down did not browse Codex: %v", tester.Texts())
	}
	key(0, ui.KeyRight)
	if !tester.Focused(search) {
		t.Fatal("Right did not return the focus to the search field")
	}
	key(ui.Shift, ui.KeyTab)
	key(0, ui.KeyTab)
	if !tester.Focused(search) {
		t.Fatal("Tab did not return the focus to the search field")
	}

	// Typing filters; Enter on a model of another agent stages it and closes.
	tester.Type("codex mini")
	settle(tester)
	key(0, ui.KeyEnter)
	if len(pc.targets) != 1 || pc.targets[0].Agent != "codex" || pc.targets[0].Options["model"] != "gpt-5.1-codex-mini" {
		t.Fatalf("Enter on a searched model staged %v", pc.targets)
	}
	if _, ok := tester.Find(search); ok {
		t.Fatal("Enter left the picker open")
	}

	openPicker(t, tester, "Model: GPT-5.1 Codex Mini")
	key(0, ui.KeyEscape)
	if _, ok := tester.Find(search); ok || len(pc.targets) != 1 {
		t.Fatalf("Escape: open=%v, targets %v", ok, pc.targets)
	}
}

func TestPickerStaysInsideANarrowPane(t *testing.T) {
	for _, width := range []int{380, 520, 900} {
		pc := newPickerChat(t, width, 600, row("u1", 1, userMsg("Go")))
		tester := pc.tester
		tester.Frame()
		openPicker(t, tester, "Model: Sonnet 4.5")
		search, ok := tester.Find("Search all models and agents…")
		tile := agentTile(t, tester, "Claude").Bounds
		fast, hasFast := tester.AccessByRole(ui.RoleButton, "Fast")
		if !ok || !hasFast {
			t.Fatalf("%d wide: search found=%v, Fast found=%v: %v", width, ok, hasFast, tester.Texts())
		}
		left, right := tile.X-(pickerRailW-pickerTile)/2, fast.Bounds.X+fast.Bounds.W
		if left < pickerEdge-1 || right > float32(width)-pickerEdge+1 || search.X < left || right-left > pickerWidth {
			t.Fatalf("%d wide: the picker spans %v to %v", width, left, right)
		}
	}
}

func TestSwitchDividerNamesBothSidesAndWhen(t *testing.T) {
	var s *SessionState
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		Render(c, s, Callbacks{Palette: theme.Dark})
	}, 900, 600)
	at := tester.Now().Add(-3 * time.Minute)
	s = newChat(t, snapshot(t, false, nil,
		row("u1", 1, userMsg("Go")),
		row("sw", 2, switched("codex", "", "claude", "Opus 4.1"), observedAt(at)),
	))
	s.SetAgents(hostAgents())
	tester.Frame()
	divider, ok := tester.AccessByRole(ui.RoleSeparator, "Switched from Codex to Claude")
	if !ok {
		t.Fatalf("no divider where the chat changed agents: %v", tester.Texts())
	}
	from, _ := tester.Find("Codex")
	to, _ := tester.Find("Opus 4.1")
	when, ok := tester.Find("· " + at.In(tester.Now().Location()).Format("3:04 PM"))
	if !ok || from.W == 0 || from.X >= to.X || to.X >= when.X {
		t.Fatalf("divider reads from=%+v to=%+v when=%+v (found=%v): %v", from, to, when, ok, tester.Texts())
	}
	// It stands in the middle of its line.
	middle := divider.Bounds.X + divider.Bounds.W/2
	if left, right := from.X, when.X+when.W; left >= middle || right <= middle {
		t.Fatalf("divider spans %v to %v around %v", left, right, middle)
	}
	if strings.Contains(strings.Join(tester.Texts(), "\n"), "Switched from codex") {
		t.Fatal("the divider also shows the host's sentence")
	}
}

func TestEmptyChatAndPlaceholderNameTheStagedAgent(t *testing.T) {
	s := newChat(t, snapshot(t, false, nil))
	s.SetAgents(hostAgents())
	s.SetOptions(chatOptions())
	tester := pane(s, &Callbacks{Palette: theme.Dark}, 900, 600)
	tester.Frame()
	placeholder := func() string {
		t.Helper()
		field, ok := tester.Access("Message")
		if !ok {
			t.Fatal("no composer")
		}
		return field.Placeholder
	}
	if !tester.HasText("Start a chat with Claude") || placeholder() != "Ask Claude anything" {
		t.Fatalf("empty chat: placeholder %q, %v", placeholder(), tester.Texts())
	}

	s.TargetPicked(&orcarpc.ChatTarget{Agent: "codex", Label: "Codex"}, "")
	tester.Frame()
	if !tester.HasText("Start a chat with Codex") || !tester.HasText("Ask Codex to inspect code, explain output, or make a change.") ||
		placeholder() != "Ask Codex anything" {
		t.Fatalf("empty chat with a switch staged: placeholder %q, %v", placeholder(), tester.Texts())
	}

	// With messages in it the chat is its running agent's until the switch is made.
	s.feed(batch(t, testEpoch, false, row("u1", 1, userMsg("Go"))))
	tester.Frame()
	if placeholder() != "Ask Claude anything" {
		t.Fatalf("a chat with messages asks %q", placeholder())
	}
}

func TestOMPBotKeepsDraftUntilModelChosen(t *testing.T) {
	s := NewSessionState("sid", "folder:bot", "omp")
	o := &orcarpc.ChatSessionOptions{Agent: "omp"}
	o.Current.NeedsModelChoice = true
	s.SetOptions(o)
	s.f.options, s.f.agentID, s.f.canSend = o, "omp", true
	sends := 0
	cb := Callbacks{BotName: "Review", OnSend: func(_, _, _ string, _ []PendingAttachment) { sends++ }}
	if s.submit("hello", cb) || !s.picker.open || sends != 0 {
		t.Fatal("sent to an unselected OMP provider")
	}
	s.choose(pickerRow{agent: "omp", id: "apple/on-device"}, true, cb)
	if !s.submit("hello", cb) || sends != 1 {
		t.Fatal("selected model could not send")
	}
}
