package shell

import (
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func TestRightSidebarShowsBotTabsOnlyOnABotHome(t *testing.T) {
	a := &App{Bots: bots.NewState()}
	a.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", WorkspaceID: "folder:fw1"}})
	home := state.Snapshot{ActiveWorktreeID: "folder:fw1"}
	other := state.Snapshot{ActiveWorktreeID: "wt-other"}

	a.botsMeta.enabled.Store(true)
	if got := a.rightTabsFor(home); !slices.Equal(got, []RightPanelTab{RightTabBotHome, RightTabBotConnectors, RightTabBotChats, RightTabBotPeople, RightTabFiles, RightTabGit, RightTabSearch}) {
		t.Fatalf("bot home tabs = %v", got)
	}
	if got := a.rightTabsFor(other); !slices.Equal(got, []RightPanelTab{RightTabFiles, RightTabGit, RightTabSearch}) {
		t.Fatalf("ordinary workspace tabs = %v", got)
	}
	a.RightTab = RightTabBotChats
	if a.effectiveRightTab(home) != RightTabBotChats {
		t.Fatal("a bot tab should show on the bot's home")
	}
	if a.effectiveRightTab(other) != RightTabFiles {
		t.Fatal("a bot tab must fall back to Files off the bot's home")
	}
	a.botsMeta.enabled.Store(false)
	if a.effectiveRightTab(home) != RightTabFiles || len(a.rightTabsFor(home)) != 3 {
		t.Fatal("bot tabs must disappear while bots are off")
	}
}

func TestRightBotDataIsReadWhenAbsentAndThenOnlyWhenStale(t *testing.T) {
	a := &App{Bots: bots.NewState()}
	a.Bots.SetBots([]bots.Bot{{ID: "b1", Name: "Alpha", WorkspaceID: "folder:fw1"}})
	t0 := time.Now()
	if !a.rightBotDataDue("b1", t0) {
		t.Fatal("a bot whose page data was never read must be read when its tab shows")
	}
	if a.rightBotDataDue("b1", t0.Add(time.Second)) {
		t.Fatal("asked again within a second: one render frame after another must not start more reads")
	}
	if !a.rightBotDataDue("b1", t0.Add(rightBotRetryAfter+time.Second)) {
		t.Fatal("a read that never arrived must be asked for again")
	}
	d := &bots.Detail{Loaded: map[string]bool{}}
	d.MarkTabLoaded(bots.TabChats)
	d.MarkTabLoaded(bots.TabItems)
	a.Bots.Details["b1"] = d
	at := a.rightBotLoadAt["b1"]
	if a.rightBotDataDue("b1", at.Add(rightBotRetryAfter+time.Second)) {
		t.Fatal("loaded data is trusted for the refresh interval")
	}
	if !a.rightBotDataDue("b1", at.Add(rightBotRefreshEvery+time.Second)) {
		t.Fatal("loaded data goes stale")
	}
	delete(a.rightBotLoadAt, "b1") // what clicking a tab does
	if !a.rightBotDataDue("b1", at.Add(time.Second)) {
		t.Fatal("clicking a bot tab must read again at once")
	}
}
