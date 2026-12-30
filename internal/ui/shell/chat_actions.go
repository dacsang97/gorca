package shell

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/workspace"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/apprail"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// createChatTabAsync opens a chat with the first agent the host can run.
func (a *App) createChatTabAsync(paneID, wtID string) {
	a.launchChatAsync(a.Client(), paneID, wtID, "", nil, "", nil)
}

// launchChatAsync creates a chat with agent on cl's host and opens its tab
// in paneID. opts are the chat's picks ("model", "effort", "fastMode");
// firstMessage, when set, is sent as the opening turn. An empty agent means
// the first one the host can run. cl is the host the caller chose the
// workspace and the picks on: a host the app has since switched away from
// gets nothing. done, when not nil, hears whether the chat was created.
func (a *App) launchChatAsync(cl *orcarpc.Client, paneID, wtID, agent string, opts map[string]string, firstMessage string, done func(error)) {
	fail := func(reason string) {
		a.PostToast(reason)
		if done != nil {
			done(errors.New(reason))
		}
	}
	if cl == nil || a.Client() != cl {
		fail("orcad is not connected yet")
		return
	}
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	if wtID == "" {
		fail("Open or select a project space first")
		return
	}
	go func() {
		if agent == "" {
			agents, err := cl.AgentSessionAgents(context.Background())
			if err != nil {
				fail("New chat failed: " + chatReason(err))
				return
			}
			for _, candidate := range agents {
				if candidate.Runnable() {
					agent = candidate.Key()
					break
				}
			}
			if agent == "" {
				fail("No chat agent is installed on this host")
				return
			}
		}
		res, err := cl.AgentSessionCreate(context.Background(), orcarpc.AgentSessionCreateParams{
			WorktreeID:   wtID,
			Agent:        agent,
			Options:      opts,
			FirstMessage: firstMessage,
		})
		if err != nil {
			fail("New chat failed: " + chatReason(err))
			return
		}
		if done != nil {
			done(nil)
		}
		a.postUI(func() {
			if a.Client() != cl {
				return
			}
			a.rememberThreadChat(a.currentActiveMachineID(), orcarpc.AgentHistoryThread{
				SessionID: res.SessionID, WorktreeID: wtID, Agent: agent, Title: res.Title, UpdatedAt: time.Now(), TabOpen: true,
			})
			a.InvalidateViews()
			a.Layout.Lock()
			if a.Layout.ActiveWorkspaceID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
				a.Layout.Unlock()
				return
			}
			if a.Layout.FindPane(paneID) != nil {
				a.focusPaneLocked(paneID)
			}
			tab := a.selectAgentTabLocked(&state.AgentItem{
				WorktreeID: wtID, SessionID: res.SessionID, Provider: agent, Name: res.Title,
			})
			a.Layout.Unlock()
			a.ensureChatSession(tab, res.Fence)
			a.syncActiveAgentKey()
			a.persistLayoutAsync()
			a.InvalidateViews()
		})
	}()
}

func (a *App) chatSession(sessionID string) *chatpane.SessionState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.Chats[sessionID]
}

func (a *App) chatFence(sessionID string) int {
	if sess := a.chatSession(sessionID); sess != nil {
		if fence := sess.CurrentFence(); fence > 0 {
			return fence
		}
	}
	return 1
}

// Hydrating a visible chat is not navigation. In particular, a host refresh
// can hydrate several panes long after the user selected a different tab.
func (a *App) ensureChatSession(tab splittree.Tab, fence int) {
	a.ensureChatSessionOn(a.currentActiveMachineID(), tab, fence)
}

func (a *App) ensureChatSessionOn(machineID string, tab splittree.Tab, fence int) {
	a.mu.Lock()
	sess := a.Chats[tab.SessionID]
	if sess == nil {
		sess = chatpane.NewSessionState(tab.SessionID, tab.WorktreeID, tab.Agent)
		id, wtID := tab.SessionID, tab.WorktreeID
		sess.MDOpts.OnLink = func(link string) bool {
			machineID, from := a.chatMachineID(id), wtID
			if _, item := orcarpc.ItemLinkNumber(link); !item && !isBotWorkLink(link) {
				from = a.chatWorkspace(machineID, id, wtID)
			}
			a.openChatLink(machineID, from, link)
			return true
		}
		sess.ItemLinks = func() bool {
			a.Bots.Rev.Track()
			_, ok := a.itemHomeOf(a.chatMachineID(id), wtID)
			return ok
		}
		if fence > 0 {
			sess.Fence = fence
		}
		a.Chats[tab.SessionID] = sess
	}
	if a.chatMachines == nil {
		a.chatMachines = make(map[string]string)
	}
	a.chatMachines[tab.SessionID] = machineID
	if a.chatCancels[tab.SessionID] != nil {
		a.mu.Unlock()
		return
	}
	cl := a.client
	isPrimary := machineID == a.activeMachineID
	if !isPrimary {
		cl = a.botClients[machineID]
	}
	if isPrimary && (cl == nil || cl.WS == nil) {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.chatCancels[tab.SessionID] = cancel
	a.chatClients[tab.SessionID] = cl
	a.mu.Unlock()
	if cl == nil || cl.WS == nil {
		go func() {
			dialed, err := a.botClientFor(ctx, machineID)
			if err != nil || dialed == nil || dialed.WS == nil {
				a.mu.Lock()
				if ctx.Err() == nil {
					delete(a.chatCancels, tab.SessionID)
					delete(a.chatClients, tab.SessionID)
				}
				a.mu.Unlock()
				return
			}
			a.mu.Lock()
			if ctx.Err() != nil {
				a.mu.Unlock()
				return
			}
			a.chatClients[tab.SessionID] = dialed
			a.mu.Unlock()
			a.streamChatSession(ctx, dialed, sess)
		}()
		return
	}
	go a.streamChatSession(ctx, cl, sess)
}

// stopChatStreamsLocked releases subscriptions owned by cl, or every subscription
// when cl is nil. A discarded client or SessionState must not block a new follower.
func (a *App) stopChatStreamsLocked(cl *orcarpc.Client) {
	for id, cancel := range a.chatCancels {
		if cl != nil && a.chatClients[id] != cl {
			continue
		}
		cancel()
		delete(a.chatCancels, id)
		delete(a.chatClients, id)
	}
}

// chatMachineID is the machine a chat runs on.
func (a *App) chatMachineID(sessionID string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if machineID, ok := a.chatMachines[sessionID]; ok {
		return machineID
	}
	return a.activeMachineID
}

func (a *App) chatClientForSession(ctx context.Context, sessionID string) (*orcarpc.Client, string, error) {
	machineID := a.chatMachineID(sessionID)
	cl, err := a.botClientFor(ctx, machineID)
	return cl, machineID, err
}

func (a *App) ensureAvailabilityStream(cl *orcarpc.Client) {
	if cl == nil {
		return
	}
	a.availStreamMu.Lock()
	if a.availStreams != nil && a.availStreams[cl] != nil {
		a.availStreamMu.Unlock()
		return
	}
	if a.availStreams == nil {
		a.availStreams = make(map[*orcarpc.Client]context.CancelFunc)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.availStreams[cl] = cancel
	if cl == a.Client() {
		a.availStreamFor = cl
		a.availStreamStop = cancel
	}
	a.availStreamMu.Unlock()

	go func() {
		avail, err := cl.AgentSessionSubscribeAvailability(ctx)
		if err != nil {
			a.availStreamMu.Lock()
			delete(a.availStreams, cl)
			a.availStreamMu.Unlock()
			return
		}
		for ev := range avail {
			a.mu.RLock()
			chats := make([]*chatpane.SessionState, 0, len(a.Chats))
			for _, s := range a.Chats {
				chats = append(chats, s)
			}
			a.mu.RUnlock()
			for _, s := range chats {
				s.ApplyAvailabilityEvent(ev)
				a.redrawChat(s)
			}
		}
		a.availStreamMu.Lock()
		delete(a.availStreams, cl)
		a.availStreamMu.Unlock()
	}()
}

// chatStatus is what the sidebar and the tabs show of a chat.
type chatStatus struct {
	agent, ask    string
	working, live bool
}

// redrawChat shows what a chat received. A reply streams many small parts:
// they reach the chat's own pane, and the rest of the window only once the
// chat's status changes with them.
func (a *App) redrawChat(sess *chatpane.SessionState) {
	if a.PostUI == nil {
		a.InvalidateViews()
		return
	}
	if _, waiting := a.chatRedraws.LoadOrStore(sess, true); waiting {
		return
	}
	a.PostUI(func() {
		a.chatRedraws.Delete(sess)
		sess.Rev.Touch()
		now := chatStatus{agent: sess.Agent()}
		now.ask, _, now.working, now.live = sess.SidebarActivity()
		if a.chatStatuses[sess.SessionID] != now {
			a.chatStatuses[sess.SessionID] = now
			a.InvalidateViews()
		}
	})
}

// streamChatSession keeps a chat's pane current with its host until ctx
// ends or the host ends the chat.
func (a *App) streamChatSession(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState) {
	if agents, err := cl.AgentSessionAgents(ctx); err == nil {
		sess.SetAgents(agents)
		a.redrawChat(sess)
	}
	if ctx.Err() != nil {
		return
	}
	a.ensureAvailabilityStream(cl)
	id := sess.SessionID
	sess.Follow(ctx, chatpane.Stream{
		Subscribe: func(ctx context.Context) (<-chan json.RawMessage, func(context.Context), error) {
			frames, subscription, err := cl.AgentSessionSubscribe(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			return frames, func(ctx context.Context) { _ = cl.AgentSessionUnsubscribe(ctx, id, subscription) }, nil
		},
		Changed: func() { a.redrawChat(sess) },
		Settled: func() {
			go func() {
				if options, err := cl.AgentSessionOptions(ctx, id); err == nil {
					sess.SetOptions(options)
					a.redrawChat(sess)
				}
			}()
		},
	})
}

// chatReason is why a chat request failed, in the host's words when it gave any.
func chatReason(err error) string {
	var refused *orcarpc.RPCError
	if errors.As(err, &refused) && refused.Message != "" {
		return refused.Message
	}
	return err.Error()
}

var errChatOffline = errors.New("not connected to the host")

const (
	// olderPage is how many earlier rows one read of a chat's history asks for.
	olderPage = 100
	// chatRequestTimeout frees the pane from a host that stopped answering;
	// it leaves room for a message's attachments to upload.
	chatRequestTimeout = 2 * time.Minute
)

type chatCall func(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState, fence int) error

// chatRequest runs one request for a chat off the UI thread, hands its
// outcome to done and redraws.
func (a *App) chatRequest(sess *chatpane.SessionState, call chatCall, done func(sess *chatpane.SessionState, err error)) {
	ctx, cancel := context.WithTimeout(context.Background(), chatRequestTimeout)
	defer cancel()
	cl, machineID, err := a.chatClientForSession(ctx, sess.SessionID)
	if err != nil || cl == nil {
		if err == nil {
			err = errChatOffline
		}
	} else {
		err = call(ctx, cl, sess, a.chatFence(sess.SessionID))
		if err != nil && !isRPCError(err) && ctx.Err() == nil && !a.isActiveMachine(machineID) {
			a.dropBotClient(machineID, cl)
		}
	}
	done(sess, err)
	a.redrawChat(sess)
}

// chatChange runs a request that changes the chat. A chat's changes reach
// the host one after the other, in the order the user made them: a message
// sent right after a model was picked runs on that model.
func (a *App) chatChange(sessionID string, call chatCall, done func(sess *chatpane.SessionState, err error)) {
	if sess := a.chatSession(sessionID); sess != nil {
		sess.InOrder(func() { a.chatRequest(sess, call, done) })
	}
}

// chatRead runs a request that only reads the chat, beside any other.
func (a *App) chatRead(sessionID string, call chatCall, done func(sess *chatpane.SessionState, err error)) {
	if sess := a.chatSession(sessionID); sess != nil {
		go a.chatRequest(sess, call, done)
	}
}

// chatFailure reports a refused change above the chat's composer.
func chatFailure(what string) func(*chatpane.SessionState, error) {
	return func(sess *chatpane.SessionState, err error) {
		if err != nil {
			sess.Fail(what + ": " + chatReason(err))
		}
	}
}

// promptAnswered reports the outcome of an answer to an approval or a question.
func promptAnswered(itemID string) func(*chatpane.SessionState, error) {
	return func(sess *chatpane.SessionState, err error) {
		reason := ""
		if err != nil {
			reason = "Could not send your answer: " + chatReason(err)
		}
		sess.PromptAnswered(itemID, reason)
	}
}

// chatContext is where the chat of a workspace works, named as the sidebar
// names its machine, project and workspace.
func (a *App) chatContext(snap state.Snapshot, worktreeID string) chatpane.Context {
	wt, ok := explorerWorktree(snap, worktreeID)
	if !ok {
		return chatpane.Context{}
	}
	ctx := chatpane.Context{FolderPath: wt.Path, Branch: wt.Branch}
	// Open tabs are the connected machine's.
	for _, m := range a.machineCatalogsForSidebar(snap) {
		if m.Active {
			ctx.Machine = m.Name
			if m.ID == "" {
				ctx.Machine = a.localMachineName()
			}
			break
		}
	}
	project, _ := explorerProject(snap, wt.RepoID)
	ctx.Folder = sidebar.WorkspaceTitle(project, wt)
	// A folder workspace goes by its project's name alone.
	if name := sidebar.ProjectLabel(project); name != "" && name != ctx.Folder {
		ctx.Folder = name + " / " + ctx.Folder
	}
	return ctx
}

// renderChatTab draws a chat tab and wires its pane to the chat's host.
func (a *App) renderChatTab(paneID string, tab splittree.Tab, p theme.Palette) {
	ui.DynamicOn(func() *chatpane.SessionState { a.rev.Track(); return a.chatSession(tab.SessionID) }, func(sess *chatpane.SessionState) {
		cb := a.chatCallbacks(tab.WorktreeID, p)
		cb.OnHandOff = func(_, ctx string) { a.handOffChat(paneID, tab.WorktreeID, ctx) }
		if sess != nil && !tab.SavedOnly {
			machine := a.chatMachineID(tab.SessionID)
			cb.OnContinueInTerminal = func(id, agent, provID string) {
				if id != tab.SessionID || a.chatSession(id) != sess || machine != a.chatMachineID(id) || provID != sess.ProviderSessionID() {
					return
				}
				if agent == "claude" {
					a.continueChatInTerminal(paneID, tab.WorktreeID, agent, provID)
					return
				}
				hostTab := tab.RemoteTabID
				if hostTab == "" {
					hostTab = id
				}
				row := sidebar.Thread{HostTabID: hostTab, Agent: state.AgentItem{
					MachineID: machine, WorktreeID: tab.WorktreeID, SessionID: id, Provider: agent,
				}}
				a.prepareThreadTerminal(row, orcarpc.ChatTerminalFork{
					TabID: hostTab, SessionID: id,
					WorktreeID: tab.WorktreeID, Agent: agent, ProviderSessionID: provID,
				})
			}
		}
		cb.OnSplitRight = func() { a.splitPane(paneID, splittree.AxisHorizontal, tab.WorktreeID) }
		cb.OnSplitDown = func() { a.splitPane(paneID, splittree.AxisVertical, tab.WorktreeID) }
		chatpane.Render(sess, cb)
	})
}

// handOffChat starts a new chat in paneID seeded with the previous chat's context excerpt.
func (a *App) handOffChat(paneID, wtID, contextText string) {
	contextText = strings.TrimSpace(contextText)
	if contextText == "" {
		a.PostToast("No chat context to hand off")
		return
	}
	a.launchChatAsync(a.Client(), paneID, wtID, "", nil, "Continue from this conversation context:\n\n"+contextText, nil)
}

// chatTerminalResumeCommand formats the shell-safe CLI command to resume a provider conversation.
func chatTerminalResumeCommand(agent, providerSessionID string) string {
	agent = strings.ToLower(strings.TrimSpace(agent))
	sid := strings.TrimSpace(providerSessionID)
	if agent == "" || sid == "" {
		return ""
	}
	q := "'" + strings.ReplaceAll(sid, "'", `'\''`) + "'"
	switch agent {
	case "claude":
		return agent + " --resume " + q
	default:
		return ""
	}
}

// continueChatInTerminal opens a terminal tab in paneID resuming the chat's provider conversation.
func (a *App) continueChatInTerminal(paneID, wtID, agent, providerSessionID string) {
	cl := a.Client()
	if cl == nil {
		a.PostToast("orcad is not connected yet")
		return
	}
	if wtID == "" {
		wtID = a.Store.Snapshot().ActiveWorktreeID
	}
	cmd := chatTerminalResumeCommand(agent, providerSessionID)
	if cmd == "" {
		a.PostToast("Cannot resume this agent in a terminal")
		return
	}
	go func() {
		info, err := cl.TerminalCreate(context.Background(), orcarpc.TerminalCreateParams{
			Worktree:    wtID,
			Command:     cmd,
			LaunchAgent: agent,
			Title:       agent,
		})
		if err != nil {
			a.PostToast("Could not continue in terminal: " + chatReason(err))
			return
		}
		a.postUI(func() {
			if a.Client() != cl {
				return
			}
			a.Layout.Lock()
			if a.Layout.ActiveWorkspaceID != "" && wtID != "" && !workspace.WorktreeIDsEqual(a.Layout.ActiveWorkspaceID, wtID) {
				a.Layout.Unlock()
				return
			}
			if a.TermManager != nil && a.TermManager.Attach != nil {
				a.TermManager.Attach(context.Background(), info.Handle, wtID)
			}
			if a.Layout.FindPane(paneID) != nil {
				a.focusPaneLocked(paneID)
			}
			title := info.Title
			if title == "" {
				title = agent
			}
			a.Layout.OpenOrFocusTab(splittree.Tab{
				Kind:           splittree.TabTerminal,
				Title:          title,
				WorktreeID:     wtID,
				TerminalHandle: info.Handle,
				Agent:          agent,
				Shell:          info.Shell,
			}, nil)
			a.Layout.Unlock()
			a.persistLayoutAsync()
			a.InvalidateViews()
		})
	}()
}

// setChatOption changes a chat's model, effort or mode; done hears how the host took it.
func (a *App) setChatOption(sessionID, key, value string, done func(*chatpane.SessionState, error)) {
	a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState, fence int) error {
		err := cl.AgentSessionSetOption(ctx, sessionID, fence, key, value)
		// The host's answer replaces the pick the pane showed ahead of it.
		if options, readErr := cl.AgentSessionOptions(ctx, sessionID); readErr == nil {
			sess.SetOptions(options)
		}
		return err
	}, done)
}

func (a *App) legacySidebar() bool {
	a.Sidebar.Rev.Track()
	return a.Sidebar.LegacySidebar
}

// chatCallbacks is what the pane of a chat in worktreeID asks of its host.
func (a *App) chatCallbacks(worktreeID string, p theme.Palette) chatpane.Callbacks {
	return chatpane.Callbacks{
		Palette:       p,
		LegacySidebar: a.legacySidebar,
		Offline:       a.offline,
		OnToast:       a.PostToast,
		Context:       rx.Derive(func() chatpane.Context { return a.chatContext(a.snapshot(), worktreeID) }).Get,
		Mentions:      func() []uikit.MentionCandidate { return a.chatMentions(worktreeID, p) },

		ReadPicture: func(path string) ([]byte, error) { return a.readChatPicture(a.currentActiveMachineID(), path) },
		OnSend: func(sessionID, messageID, text string, attachments []chatpane.PendingAttachment) {
			// asked says the send request went out: from there on only the
			// host knows whether it holds the message.
			asked := false
			hostKey := a.chatHostKey()
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				paths, err := uploadChatAttachments(hostKey, sessionID, attachments, func(att chatpane.PendingAttachment, data []byte) (string, error) {
					return cl.AgentSessionUploadAttachment(ctx, sessionID, att.Name, att.MimeType, data)
				})
				if err != nil {
					return err
				}
				asked = true
				_, err = cl.AgentSessionSend(ctx, sessionID, fence, messageID, text, paths)
				return err
			}, func(sess *chatpane.SessionState, err error) {
				if asked {
					sess.SendReplied(err)
					return
				}
				sess.SendFailed("Message not sent: " + chatReason(err))
			})
		},
		OnStop: func(sessionID string) {
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				return cl.AgentSessionCancel(ctx, sessionID, fence)
			}, chatFailure("Could not stop the agent"))
		},
		OnDeleteQueued: func(sessionID, messageID string) {
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				return cl.AgentSessionDeleteQueued(ctx, sessionID, fence, messageID)
			}, chatFailure("Could not remove the queued message"))
		},
		OnSetOption: func(sessionID, key, value string) {
			a.setChatOption(sessionID, key, value, chatFailure("Could not change the setting"))
		},
		// Open tabs are the connected machine's: its agents and their models
		// are the ones a chat can switch to.
		Agents: func() []orcarpc.RegisteredAgent { return a.chatInventory(a.trackedClient()).agents },
		AgentModels: func(agent string) chatpane.AgentModels {
			return a.chatAgentModels(a.trackedClient(), agent)
		},
		OnPickTarget: func(sessionID string, target *orcarpc.ChatTarget) {
			var staged *orcarpc.ChatTarget
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState, _ int) error {
				var err error
				staged, err = cl.AgentSessionSetTarget(ctx, sessionID, target)
				// A pick of the chat's own agent changes its options, and a
				// refused one leaves them: the host tells which it is.
				if options, readErr := cl.AgentSessionOptions(ctx, sessionID); readErr == nil {
					sess.SetOptions(options)
				}
				return err
			}, func(sess *chatpane.SessionState, err error) {
				reason := ""
				if err != nil {
					reason = chatReason(err)
				}
				sess.TargetPicked(staged, reason)
			})
		},
		OnLoadOlder: func(sessionID string) {
			var page *orcarpc.ChatPage
			a.chatRead(sessionID, func(ctx context.Context, cl *orcarpc.Client, sess *chatpane.SessionState, _ int) (err error) {
				if cursor, ok := sess.OldestCursor(); ok {
					page, err = cl.AgentSessionHistoryBefore(ctx, sessionID, cursor, olderPage)
				}
				return err
			}, func(sess *chatpane.SessionState, err error) {
				reason := ""
				if err != nil {
					reason = chatReason(err)
				}
				sess.OlderLoaded(page, reason)
			})
		},
		OnLoadRow: func(sessionID, itemID string) {
			var item *orcarpc.ChatItem
			a.chatRead(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, _ int) error {
				var err error
				item, err = cl.AgentSessionItem(ctx, sessionID, itemID)
				return err
			}, func(sess *chatpane.SessionState, err error) {
				if err != nil {
					sess.RowLoaded(itemID, nil, chatReason(err))
					return
				}
				sess.RowLoaded(itemID, item, "")
			})
		},
		OnApprove: func(sessionID, itemID string, revision int, optionID string) {
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				return cl.AgentSessionRespondToApproval(ctx, sessionID, fence, itemID, revision, optionID)
			}, promptAnswered(itemID))
		},
		OnAnswer: func(sessionID, itemID string, revision int, answers []orcarpc.QuestionAnswer) {
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				return cl.AgentSessionRespondToQuestion(ctx, sessionID, fence, itemID, revision, answers)
			}, promptAnswered(itemID))
		},
		OnDismissPrompt: func(sessionID, itemID string, revision int) {
			a.chatChange(sessionID, func(ctx context.Context, cl *orcarpc.Client, _ *chatpane.SessionState, fence int) error {
				return cl.AgentSessionDismissPrompt(ctx, sessionID, fence, itemID, revision)
			}, promptAnswered(itemID))
		},
		ResolveSender: func(address string) chatpane.SenderInfo {
			return a.resolveChatSender(a.currentActiveMachineID(), address, p)
		},
		OpenSender: func(address, botID, chatID string) {
			a.openChatSender(a.currentActiveMachineID(), address, botID, chatID)
		},
		LoadBotRequestOutcome: func(botID, messageID string, done func(orcarpc.BotRequestOutcomeResult, error)) {
			a.loadBotRequestOutcomeOn(a.currentActiveMachineID(), botID, messageID, done)
		},
		OnAcceptBotOffer: func(offer orcarpc.ChatBotCreateOffer, done func()) {
			a.acceptBotCreateOffer(a.currentActiveMachineID(), offer, done)
		},
	}
}

func (a *App) acceptBotCreateOffer(machineID string, offer orcarpc.ChatBotCreateOffer, done func()) {
	prop := offer.Proposal
	seed := map[string]any{
		"purpose": prop.Purpose,
	}
	if prop.Watches != "" {
		seed["watches"] = prop.Watches
	}
	if prop.Does != "" {
		seed["does"] = prop.Does
	}
	if prop.Reports != "" {
		seed["reports"] = prop.Reports
	}
	if len(prop.Automations) > 0 {
		seed["automations"] = prop.Automations
	}
	if prop.TemplateID != "" {
		seed["templateId"] = prop.TemplateID
	}
	params := map[string]any{
		"name": prop.Name,
		"seed": seed,
		"fromOffer": map[string]any{
			"botId":   offer.BotID,
			"offerId": offer.OfferID,
		},
	}
	if prop.Agent != "" {
		params["agent"] = prop.Agent
	}
	if prop.Launch != nil {
		params["launch"] = prop.Launch
	}
	if prop.Mascot != "" {
		if strings.HasPrefix(prop.Mascot, "mascot:") {
			params["avatar"] = prop.Mascot
		} else {
			params["avatar"] = "mascot:" + prop.Mascot
		}
	}
	if prop.Destination != nil {
		delete(params, "fromOffer")
		a.acceptPairedBotOffer(machineID, offer, params, done)
		return
	}
	a.botsDoFor(machineID, "Creating "+prop.Name, offer.OfferID, "accept-offer", botsCallTimeout, "bots.create", params, func(map[string]any) {
		if done != nil {
			done()
		}
	})
}

func (a *App) resolveChatSender(machineID, address string, p theme.Palette) chatpane.SenderInfo {
	a.rev.Track()
	if a.Bots != nil {
		a.Bots.Rev.Track()
	}
	address = strings.TrimSpace(address)
	botInfo := func(b bots.Bot, chatID string) chatpane.SenderInfo {
		targetChat := chatID
		if targetChat == "" {
			targetChat = b.ChatSessionID
		}
		working := false
		failed := false
		if sess := a.chatSession(targetChat); sess != nil {
			_, _, working, _ = sess.SidebarActivity()
		} else if a.Bots != nil {
			if d := a.Bots.Details[b.ID]; d != nil {
				for _, ch := range d.Chats {
					if ch.ID == targetChat {
						working = ch.Status == "running"
						failed = ch.Status == "failed"
						break
					}
				}
			}
		}
		botID := b.ID
		return chatpane.SenderInfo{
			Name:    b.Name,
			Agent:   b.Agent,
			Bot:     true,
			BotID:   botID,
			ChatID:  targetChat,
			Working: working,
			Failed:  failed,
			RenderAvatar: func(size float32) bool {
				if a.Bots == nil {
					return false
				}
				a.Bots.Face(botID, size, p)
				return true
			},
		}
	}

	switch {
	case strings.HasPrefix(address, "bot:"):
		want := strings.TrimSpace(strings.TrimPrefix(address, "bot:"))
		if a.Bots != nil && want != "" {
			var fallback *bots.Bot
			for i := range a.Bots.Bots {
				b := &a.Bots.Bots[i]
				if b.ID == want {
					return botInfo(*b, "")
				}
				if strings.EqualFold(b.Name, want) {
					if b.MachineID == machineID {
						return botInfo(*b, "")
					}
					if fallback == nil {
						fallback = b
					}
				}
			}
			if fallback != nil {
				return botInfo(*fallback, "")
			}
		}
	case strings.HasPrefix(address, "orca_session_id:"):
		sid := strings.TrimPrefix(address, "orca_session_id:")
		if a.Bots != nil && sid != "" {
			for _, b := range a.Bots.Bots {
				if b.ChatSessionID == sid {
					return botInfo(b, sid)
				}
				if d := a.Bots.Details[b.ID]; d != nil {
					for _, ch := range d.Chats {
						if ch.ID == sid {
							return botInfo(b, sid)
						}
					}
				}
			}
		}
		snap := a.snapshot()
		var findAgent func(list []*state.AgentItem) *state.AgentItem
		findAgent = func(list []*state.AgentItem) *state.AgentItem {
			for _, ag := range list {
				if ag.SessionID == sid {
					return ag
				}
				if found := findAgent(ag.Children); found != nil {
					return found
				}
			}
			return nil
		}
		if ag := findAgent(snap.Agents); ag != nil {
			name := ag.Name
			if name == "" {
				name = ag.Provider
			}
			return chatpane.SenderInfo{
				Name:    name,
				Agent:   ag.Provider,
				ChatID:  sid,
				Working: ag.Status == "running" || ag.Status == "busy",
				Failed:  ag.Status == "failed" || ag.Status == "error",
			}
		}
	case strings.HasPrefix(address, "term_"):
		if a.Bots != nil {
			for _, b := range a.Bots.Bots {
				if d := a.Bots.Details[b.ID]; d != nil {
					for _, w := range d.Work {
						if w.Terminal == address {
							name := w.Title
							if name == "" {
								name = w.TaskID
							}
							if name == "" {
								name = "Worker"
							}
							return chatpane.SenderInfo{
								Name:    name,
								Agent:   w.Agent,
								BotID:   b.ID,
								ChatID:  w.SessionID,
								Working: w.WorkerStatus == "running" || w.WorkerStatus == "working",
								Failed:  w.WorkerStatus == "failed" || w.WorkerStatus == "error",
							}
						}
					}
				}
			}
		}
		snap := a.snapshot()
		var findTerm func(list []*state.AgentItem) *state.AgentItem
		findTerm = func(list []*state.AgentItem) *state.AgentItem {
			for _, ag := range list {
				if ag.TerminalHandle == address {
					return ag
				}
				if found := findTerm(ag.Children); found != nil {
					return found
				}
			}
			return nil
		}
		if ag := findTerm(snap.Agents); ag != nil {
			name := ag.Name
			if name == "" {
				name = "Worker"
			}
			return chatpane.SenderInfo{
				Name:    name,
				Agent:   ag.Provider,
				Working: ag.Status == "running" || ag.Status == "busy",
				Failed:  ag.Status == "failed" || ag.Status == "error",
			}
		}
		for _, t := range snap.Tabs {
			if t.Handle == address {
				name := t.Title
				if name == "" {
					name = "Worker"
				}
				return chatpane.SenderInfo{Name: name}
			}
		}
	}
	return chatpane.SenderInfo{}
}

func (a *App) openChatSender(machineID, address, botID, chatID string) {
	if botID == "" && chatID != "" && a.Bots != nil {
		for _, b := range a.Bots.Bots {
			if b.ChatSessionID == chatID {
				botID = b.ID
				break
			}
			if d := a.Bots.Details[b.ID]; d != nil {
				for _, ch := range d.Chats {
					if ch.ID == chatID {
						botID = b.ID
						break
					}
				}
			}
		}
	}
	if botID != "" && a.Bots != nil {
		b := a.botByID(botID)
		if b == nil {
			for i := range a.Bots.Bots {
				if strings.EqualFold(a.Bots.Bots[i].Name, botID) && (machineID == "" || a.Bots.Bots[i].MachineID == machineID) {
					b = &a.Bots.Bots[i]
					botID = b.ID
					break
				}
			}
		}
		a.selectBot(botID)
		if b != nil && chatID != "" && chatID != b.ChatSessionID {
			a.Bots.ChatID = chatID
			go a.refreshBots(false, botID)
		}
		a.SetActiveSection(apprail.SectionBots)
		a.InvalidateViews()
		return
	}
	if strings.HasPrefix(address, "term_") {
		if a.Bots != nil {
			for _, b := range a.Bots.Bots {
				if d := a.Bots.Details[b.ID]; d != nil {
					for _, w := range d.Work {
						if w.Terminal == address && w.SessionID != "" {
							a.selectBot(b.ID)
							a.Bots.ChatID = w.SessionID
							a.SetActiveSection(apprail.SectionBots)
							a.InvalidateViews()
							return
						}
					}
				}
			}
		}
		a.Layout.Lock()
		for _, p := range a.Layout.AllPanes() {
			for i, tab := range p.Tabs {
				if tab.TerminalHandle == address {
					p.ActiveTab = i
					a.focusPaneLocked(p.PaneID)
					a.Layout.Unlock()
					a.SetActiveSection(apprail.SectionWorkspaces)
					a.persistLayoutAsync()
					a.InvalidateViews()
					return
				}
			}
		}
		a.Layout.Unlock()
	}
	if chatID != "" {
		a.Layout.Lock()
		for _, p := range a.Layout.AllPanes() {
			for i, tab := range p.Tabs {
				if tab.SessionID == chatID {
					p.ActiveTab = i
					a.focusPaneLocked(p.PaneID)
					a.Layout.Unlock()
					a.SetActiveSection(apprail.SectionWorkspaces)
					a.persistLayoutAsync()
					a.InvalidateViews()
					return
				}
			}
		}
		a.Layout.Unlock()
	}
}

func (a *App) loadBotRequestOutcomeOn(machineID, botID, messageID string, done func(orcarpc.BotRequestOutcomeResult, error)) {
	if messageID == "" || done == nil {
		return
	}
	targetMachine := machineID
	if a.Bots != nil && botID != "" {
		for _, b := range a.Bots.Bots {
			if b.ID == botID || (b.MachineID == machineID && strings.EqualFold(b.Name, botID)) {
				targetMachine = b.MachineID
				break
			}
		}
	}
	go func() {
		var out orcarpc.BotRequestOutcomeResult
		err := a.botsCallFor(targetMachine, botsCallTimeout, "bots.request.outcome", map[string]any{"messageId": messageID}, &out)
		a.postUI(func() {
			done(out, err)
		})
	}()
}
