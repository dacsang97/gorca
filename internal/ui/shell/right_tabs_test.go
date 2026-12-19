package shell

import (
	"slices"
	"testing"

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
