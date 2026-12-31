package shell

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

// Opening an agent's link to its tracked work, as Orca's bot-item-open.ts and bot-link-open.ts do.

const itemMissing = "That item isn't on this computer."

// itemHome is whose chat an item link is in: a bot's, or a group's when groupID is set.
type itemHome struct{ machineID, botID, groupID string }

// itemHomeOf is the home a workspace of a machine is. An item opens from no other chat.
func (a *App) itemHomeOf(machineID, worktreeID string) (itemHome, bool) {
	if b := a.botOfWorkspace(machineID, worktreeID); b != nil {
		return itemHome{machineID: machineID, botID: b.ID}, true
	}
	if g := a.groupOfWorkspace(machineID, worktreeID); g != nil {
		return itemHome{machineID: machineID, groupID: g.ID}, true
	}
	return itemHome{}, false
}

// itemPlace is where the owner is: the page of Bots, or the tab of a workspace.
type itemPlace struct {
	section, machine                string
	page, bot, group, thread, chat  string
	botTab                          int
	workspace, pane, workspaceTabID string
	automation, run                 string
}

func (a *App) itemPlace() itemPlace {
	at := itemPlace{section: a.currentSection(), machine: a.currentActiveMachineID()}
	switch at.section {
	case apprail.SectionAutomations:
		at.page, at.automation, at.run = a.Automations.PageView, a.Automations.SelectedRowKey, a.Automations.SelectedRunID
	case apprail.SectionBots:
		s := a.Bots
		at.page, at.bot, at.group, at.thread, at.chat, at.botTab = s.Page, s.SelectedID, s.GroupID, s.ThreadID, s.ChatID, s.Tab
	case apprail.SectionWorkspaces:
		a.Layout.Lock()
		defer a.Layout.Unlock()
		at.workspace, at.pane = a.Layout.ActiveWorkspaceID, a.Layout.FocusedPaneID
		if leaf := a.Layout.FindPane(at.pane); leaf != nil && leaf.ActiveTab >= 0 && leaf.ActiveTab < len(leaf.Tabs) {
			at.workspaceTabID = leaf.Tabs[leaf.ActiveTab].ID
		}
	}
	return at
}

// itemOpen is an item link being opened. Going elsewhere meanwhile, even there and back, cancels it.
type itemOpen struct {
	key  string
	from itemPlace
}

// startItemOpen takes the place of the open before it; nil when that one is the same, unless again.
func (a *App) startItemOpen(key string, again bool) *itemOpen {
	if at := a.botsMeta.itemOpen; !again && at != nil && at.key == key && a.itemOpening(at) {
		return nil
	}
	at := &itemOpen{key: key, from: a.itemPlace()}
	a.botsMeta.itemOpen = at
	return at
}

// itemOpening reports whether the owner still waits for the open. Refresh asks after each change.
func (a *App) itemOpening(at *itemOpen) bool {
	if a.botsMeta.itemOpen != at {
		return false
	}
	now := a.itemPlace()
	// The host may bring a workspace its first tab, which is not the owner going anywhere.
	if now.workspaceTabID == "" || at.from.workspaceTabID == "" {
		now.workspaceTabID = at.from.workspaceTabID
	}
	if now != at.from {
		a.botsMeta.itemOpen = nil
		return false
	}
	return true
}

func (a *App) itemNotOpened(why string) {
	a.botsMeta.itemOpen = nil
	a.PostToast(why)
}

func (a *App) unreachableText(machineIDs ...string) string {
	return fmt.Sprintf("Couldn't reach %s. The bot may be there; open the link again once it's back.", a.machineNamesText(machineIDs))
}

func (a *App) machineNamesText(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = a.botMachineName(id)
	}
	return strings.Join(names, ", ")
}

// openItemLink opens the item a link in home's chat, or in one of its items, names.
func (a *App) openItemLink(home itemHome, number int) {
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%d", home.machineID, home.botID, home.groupID, number)
	if at := a.startItemOpen(key, false); at != nil {
		a.openItem(at, home, number, false)
	}
}

// openItem shows the item numbered so on home's machine: in home's own panel when the item is its
// bot's or home is a group, else on the page of the bot that has it. fromOutside goes to the bot's
// Home Chat first, wherever the owner is.
func (a *App) openItem(at *itemOpen, home itemHome, number int, fromOutside bool) {
	go func() {
		var out struct {
			Item struct {
				bots.Item
				Owner struct{ BotID string } // an Orca host's; orcad of GOrca says botId
			}
		}
		err := a.botsCallFor(home.machineID, botsCallTimeout, "bots.items.owner.show", map[string]any{"item": strconv.Itoa(number), "newest": true}, &out)
		it := out.Item.Item
		if it.BotID == "" {
			it.BotID = out.Item.Owner.BotID
		}
		a.postUI(func() {
			if !a.itemOpening(at) {
				return
			}
			var refused *orcarpc.RPCError
			switch {
			case errors.As(err, &refused) && refused.Code == "not_found":
				a.itemNotOpened(itemMissing)
			case err != nil:
				a.itemNotOpened(a.unreachableText(home.machineID))
			case home.groupID != "" || a.botOn(home.machineID, it.BotID):
				a.showItem(home, it, fromOutside)
			default:
				// The bot may be newer than the list last read.
				go func() {
					a.refreshBotsList()
					a.postUI(func() {
						switch {
						case !a.itemOpening(at):
						case a.botOn(home.machineID, it.BotID):
							a.showItem(home, it, fromOutside)
						default:
							a.itemNotOpened(itemMissing)
						}
					})
				}()
			}
		})
	}()
}

func (a *App) botOn(machineID, id string) bool {
	b := a.botByID(id)
	return b != nil && b.MachineID == machineID
}

func (a *App) showItem(home itemHome, it bots.Item, fromOutside bool) {
	a.botsMeta.itemOpen = nil
	s := a.Bots
	switch {
	case home.groupID != "":
		if s.GroupID != home.groupID {
			a.openBotRoom(home.groupID, "", 0)
		}
	case fromOutside || s.GroupID != "" || s.SelectedID != it.BotID:
		a.selectBot(it.BotID)
	}
	s.ShowItem(it)
	a.SetActiveSection(apprail.SectionBots)
	a.InvalidateViews()
	go a.refreshBots(false, it.BotID)
}

// itemChanged takes in the item an owner's change answers with.
func (a *App) itemChanged(out map[string]any) {
	var it bots.Item
	bots.DecodeInto(out["item"], &it)
	a.Bots.ItemChanged(it)
}

// openBotLink opens a link in the text of a bot's item, as one in the chat beside it.
func (a *App) openBotLink(b bots.Bot, link string) {
	if isBotWorkLink(link) {
		if a.Bots.GroupID == "" {
			a.openWorkChoice(b, link)
		}
		return
	}
	number, ok := orcarpc.ItemLinkNumber(link)
	switch {
	case !ok:
		a.openChatLink(b.MachineID, b.WorkspaceID, link)
	case a.Bots.GroupID != "":
		a.openItemLink(itemHome{machineID: b.MachineID, groupID: a.Bots.GroupID}, number)
	default:
		a.openItemLink(itemHome{machineID: b.MachineID, botID: b.ID}, number)
	}
}

// What a machine last answered when asked for its bots; one that did not has no answer.
type botsAnswer int

const (
	botsListed    botsAnswer = iota + 1
	botsNotListed            // it is too old to list them
)

// OpenDeepLink opens a link the system gave the app. One that comes before the bots are first
// read waits for them. It reports whether the link is one the app opens.
func (a *App) OpenDeepLink(link string) bool {
	botID, number, ok := orcarpc.ParseBotItemLink(link)
	if ok {
		a.postUI(func() {
			a.botsMeta.deepLink = func() { a.openBotItem(botID, number) }
			a.openHeldDeepLink()
		})
	}
	return ok
}

func (a *App) openHeldDeepLink() {
	if open := a.botsMeta.deepLink; open != nil && a.Bots.Applied > 0 {
		a.botsMeta.deepLink = nil
		open()
	}
}

// openBotItem opens an item of a bot on whichever machine lists the bot.
func (a *App) openBotItem(botID string, number int) {
	at := a.startItemOpen(fmt.Sprintf("%s\x00%d", botID, number), true)
	if on := a.machinesWithBot(botID); len(on) == 1 {
		a.openItem(at, itemHome{machineID: on[0], botID: botID}, number, true)
		return
	}
	go func() {
		a.refreshBotsList()
		a.postUI(func() {
			if !a.itemOpening(at) {
				return
			}
			on := a.machinesWithBot(botID)
			if len(on) == 1 {
				a.openItem(at, itemHome{machineID: on[0], botID: botID}, number, true)
				return
			}
			var silent, old []string
			for _, m := range a.knownMachineIDsAndNames() {
				switch a.botsMeta.answers[m.id] {
				case 0:
					silent = append(silent, m.id)
				case botsNotListed:
					old = append(old, m.id)
				}
			}
			switch {
			case len(on) > 1:
				a.itemNotOpened(fmt.Sprintf("More than one computer has a bot for this link: %s. Open it from the sidebar.", a.machineNamesText(on)))
			case len(silent) > 0:
				a.itemNotOpened(a.unreachableText(silent...))
			case len(old) > 0:
				a.itemNotOpened(fmt.Sprintf("Update Orca on %s to open this bot here.", a.machineNamesText(old)))
			default:
				a.itemNotOpened("This work is tracked in its owner's Orca. Only the agent's owner can open it.")
			}
		})
	}()
}

// machinesWithBot are the machines that list the bot now: one that is offline cannot open it.
func (a *App) machinesWithBot(botID string) []string {
	var on []string
	for _, b := range a.Bots.Bots {
		if b.ID == botID && a.botsMeta.answers[b.MachineID] == botsListed {
			on = append(on, b.MachineID)
		}
	}
	return on
}
