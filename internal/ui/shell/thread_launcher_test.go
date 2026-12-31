package shell

import (
	"context"
	"encoding/json"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestThreadLauncherSelectAndSend(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	queued := make(chan func(), 8)
	app.PostUI = func(fn func()) { queued <- fn }
	created := make(chan json.RawMessage, 1)
	app.ConnectMachine = func(_ context.Context, machine string) (*orcarpc.Client, error) {
		if machine != "studio" {
			t.Errorf("wrong machine %q", machine)
		}
		return newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			switch req.Method {
			case "agentSession.agents":
				return []orcarpc.RegisteredAgent{{Agent: "omp", Name: "OMP"}, {Agent: "codex", Name: "Codex"}}, nil
			case "settings.get":
				return map[string]any{"settings": map[string]string{"defaultTuiAgent": "omp"}}, nil
			case "agentSession.create":
				created <- req.Params
				return map[string]any{"ok": true, "value": map[string]string{"sessionId": "chat"}}, nil
			}
			return nil, &orcarpc.RPCError{Code: "unexpected_call", Message: req.Method}
		}), nil
	}
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	app.machineOrder = []string{"", "studio"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{"studio": {Name: "Studio", Spaces: []state.Worktree{
		{ID: "folder:old", Name: "Old", LastActivityAt: 1},
		{ID: "folder:new", Name: "Recent", LastActivityAt: 10},
		{ID: "hidden", Name: "Hidden", LastActivityAt: 100, Archived: true},
	}}}
	app.showThreadLauncher("studio", "")
	tt := newAppTester(app, func() { app.renderThreadLauncher(app.threads.launcher, theme.Dark) }, 720, 500)
	tt.SetDark(true)
	drain := func() {
		t.Helper()
		select {
		case fn := <-queued:
			fn()
			tt.Frame()
		case <-time.After(3 * time.Second):
			t.Fatal("launcher did not finish", tt.Texts())
		}
	}
	tt.Frame()
	drain()
	for _, label := range []string{"Host", "Recent projects", "Agent or bot", "Open terminal", "Open browser", "New file", "Send"} {
		if r, ok := tt.Find(label); !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 720 {
			t.Fatalf("missing or clipped %q: %+v %v", label, r, tt.Texts())
		}
	}
	snapshot(t, tt, "new-thread")
	recent, ok := tt.Find("Recent")
	message, _ := tt.Find("Message")
	old, _ := tt.Find("Old")
	if !ok || recent.Y >= message.Y || recent.X >= old.X || tt.HasText("Hidden") {
		t.Fatal("recent project order or position", tt.Texts())
	}
	if err := tt.Click("Recent"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("From an issue, PR or branch"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Source"); err != nil {
		t.Fatal(err)
	}
	tt.Type("#72")
	snapshot(t, tt, "launcher-source")
	if err := tt.Click("Agent or bot"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if err := tt.Click("Message"); err != nil {
		t.Fatal(err)
	}
	tt.Type("Review this change")
	tt.Key(0, ui.KeyEnter)
	app.settings.SwitchingMachine = true
	drain()
	select {
	case raw := <-created:
		var req struct {
			Agent, Worktree string
			FirstMessage    struct {
				Body struct{ Blocks []struct{ Text string } }
			}
		}
		if json.Unmarshal(raw, &req) != nil || req.Agent != "codex" || req.Worktree != "id:folder:new" || len(req.FirstMessage.Body.Blocks) != 1 || req.FirstMessage.Body.Blocks[0].Text != "Source: #72\n\nReview this change" {
			t.Fatalf("wrong launch: %s", raw)
		}
	default:
		t.Fatal("no chat created", tt.Texts())
	}
}

func TestThreadLauncherQuickActions(t *testing.T) {
	for _, tc := range []struct{ label, method string }{
		{"Open terminal", "session.tabs.createTerminal"},
		{"Command", "session.tabs.createTerminal"},
		{"Branch", "worktree.create"},
		{"Place", "agentSession.create"},
		{"PlaceNew", "worktree.create"},
		{"SourceBranch", "worktree.create"},
		{"SourcePR", "agentSession.create"},
		{"SourceIssues", "agentSession.create"},
		{"TypedIssue", "agentSession.create"},
		{"DeletedIssue", "agentSession.create"},
		{"Open browser", "session.tabs.createBrowser"},
		{"ProjectBrowser", "session.tabs.createBrowser"},
		{"New file", "session.tabs.openFile"},
		{"Bot", "agentSession.send"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			app := NewApp(state.NewStore(nil), nil, "")
			queued := make(chan func(), 16)
			app.PostUI = func(fn func()) { queued <- fn }
			app.machineOrder = []string{"studio"}
			app.machineCatalogs = map[string]sidebar.MachineCatalog{"studio": {Name: "Studio"}}
			switch tc.label {
			case "Branch", "SourceBranch", "SourcePR", "SourceIssues", "TypedIssue", "DeletedIssue", "Place", "PlaceNew", "ProjectBrowser":
				app.Sidebar.NewChatsStartIn = "last"
				if tc.label == "Branch" {
					app.Sidebar.NewChatsStartIn = "new"
				}
				app.machineCatalogs["studio"] = sidebar.MachineCatalog{
					Name: "Studio", Projects: []state.Project{{ID: "repo", Kind: "git"}},
					Spaces: []state.Worktree{
						{ID: "main", RepoID: "repo", RepoName: "Tools", Name: "Main", LastActivityAt: 5, IsMain: true},
						{ID: "other", RepoID: "repo", RepoName: "Tools", Name: "Other", Branch: "refs/heads/fix-checkout"},
					},
				}
			}
			app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
			app.Bots.Bots = []bots.Bot{{ID: "review", Name: "Reviewer", MachineID: "studio"}}
			calls := make(chan localrpc.Request, 16)
			serve := func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
				calls <- req
				switch req.Method {
				case "agentSession.agents":
					return []orcarpc.RegisteredAgent{{Agent: "omp", Name: "OMP"}}, nil
				case "github.listWorkItems":
					var params struct{ Repo, Query string }
					if json.Unmarshal(req.Params, &params) != nil || params.Repo != "main" {
						t.Errorf("wrong source target: %s", req.Params)
					}
					switch params.Query {
					case "is:issue is:open":
						issue := func(n int, title, state string, age time.Duration) orcarpc.GitHubThreadSource {
							return orcarpc.GitHubThreadSource{Number: n, Kind: "issue", State: state, Title: title, URL: "https://github.com/a/b/issues/" + strconv.Itoa(n), UpdatedAt: time.Now().Add(-age).Format(time.RFC3339)}
						}
						return map[string]any{"items": []orcarpc.GitHubThreadSource{
							issue(1188, "[Bug][Payments] Payments fail on flaky networks", "open", 50*time.Minute),
							issue(974, "Discount codes ignore the currency of the cart they are applied to when a gift card covers part of it", "closed", 9*24*time.Hour),
							issue(951, "Receipts show the wrong time zone", "open", 15*24*time.Hour),
							issue(940, "Cart badge keeps its count after checkout", "open", 21*24*time.Hour),
						}}, nil
					case "is:issue missing":
						return map[string]any{"items": []orcarpc.GitHubThreadSource{}}, nil
					case "is:issue missing!":
						return nil, &orcarpc.RPCError{Code: "unavailable", Message: "GitHub unavailable"}
					case "is:pr is:open":
						return map[string]any{"items": []orcarpc.GitHubThreadSource{
							{Number: 17, Kind: "pr", Title: "Improve loading", URL: "https://github.com/a/b/pull/17"},
							{Number: 21, Kind: "pr", Title: "Add shortcuts", URL: "https://github.com/a/b/pull/21"},
						}}, nil
					case "#72":
						return map[string]any{"items": []orcarpc.GitHubThreadSource{
							{Number: 72, Kind: "issue", Title: "Review shortcuts", URL: "https://github.com/a/b/issues/72"},
						}}, nil
					}
					t.Errorf("unexpected query: %s", req.Params)
					return nil, nil
				case "git.localBranches":
					var params struct{ Worktree string }
					if json.Unmarshal(req.Params, &params) != nil || params.Worktree != "id:main" {
						t.Errorf("wrong branch query: %s", req.Params)
					}
					return map[string]any{"branches": []string{"main", "release"}}, nil
				case "folderWorkspace.create":
					return map[string]any{"folder": map[string]string{"id": "shared"}}, nil
				case "bots.session.start":
					return map[string]string{"sessionId": "new-bot-chat"}, nil
				case "agentSession.send":
					return map[string]bool{"ok": true}, nil
				}
				return map[string]any{}, nil
			}
			app.ConnectMachine = func(_ context.Context, id string) (*orcarpc.Client, error) {
				if id != "studio" {
					t.Errorf("wrong host: %s", id)
				}
				return newTestLocalClient(t, serve), nil
			}
			var activated *state.AgentItem
			app.OnActivateMachine = func(request MachineActivation) {
				if tc.method == "agentSession.create" {
					if request.MachineID != "studio" || request.Agent == nil || request.SpaceID != request.Agent.WorktreeID {
						t.Fatalf("wrong chat activation: %+v", request)
					}
					activated = request.Agent
					return
				}
				if request.MachineID != "studio" || request.SpaceID != "folder:shared" || request.After == nil {
					t.Fatalf("wrong Home activation: %+v", request)
				}
				app.client = newTestLocalClient(t, serve)
				t.Cleanup(func() { app.client.Close() })
				app.activeMachineID = request.MachineID
				request.After()
			}
			app.showThreadLauncher("studio", "")
			var width, height float32 = 600, 480
			if tc.label == "SourceIssues" {
				width, height = 880, 900
			}
			tt := newAppTester(app, func() { app.renderThreadLauncher(app.threads.launcher, theme.Dark) }, width, height)
			tt.SetDark(true)
			tt.Frame()
			deadline := time.After(3 * time.Second)
			select {
			case fn := <-queued:
				fn()
				tt.Frame()
			case <-deadline:
				t.Fatal("agents not loaded")
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Frame()
			}
			capture := func(id string) {
				tt.Advance(300 * time.Millisecond)
				tt.Frame()
				snapshot(t, tt, id)
			}
			waitText := func(label string) {
				t.Helper()
				for !tt.HasText(label) {
					select {
					case fn := <-queued:
						fn()
						tt.Frame()
					case <-deadline:
						t.Fatal("missing", label, tt.Texts())
					}
				}
			}
			switch tc.label {
			case "Place", "PlaceNew":
				click("Tools")
				click("Choose workspace")
				capture("places")
				if tc.label == "Place" {
					tt.Type("fix-checkout")
					tt.Frame()
					capture("place-search")
					tt.Key(0, ui.KeyEnter)
					tt.Frame()
				} else {
					click("New workspace")
				}
				click("Send")
			case "SourceIssues":
				click("Tools")
				click("From an issue, PR or branch")
				click("GitHub issues")
				var stale func()
				select {
				case stale = <-queued:
				case <-deadline:
					t.Fatal("no issues response")
				}
				capture("launcher-source-loading")
				tt.Key(0, ui.KeyBackspace)
				tt.Frame()
				click("Pull requests")
				stale()
				tt.Frame()
				if tt.HasText("Receipts show the wrong time zone") {
					t.Fatal("stale issues replaced pull requests")
				}
				waitText("#21 Add shortcuts")
				click("Back")
				click("GitHub issues")
				waitText("Receipts show the wrong time zone")
				capture("launcher-source-issues")
				tt.Type("missing")
				tt.Frame()
				waitText("No matches for “missing”")
				snapshot(t, tt, "launcher-source-empty")
				tt.Type("!")
				waitText("GitHub unavailable")
				snapshot(t, tt, "launcher-source-error")
				tt.Key(0, ui.KeyEscape)
				tt.Frame()
				if tt.HasText("GitHub unavailable") || !tt.HasText("Message") {
					t.Fatal(tt.Texts())
				}
				return
			case "SourceBranch", "SourcePR", "TypedIssue", "DeletedIssue":
				click("Tools")
				if tc.label == "TypedIssue" || tc.label == "DeletedIssue" {
					click("Message")
					tt.Type("Fix #72")
					tt.Frame()
					tt.Key(0, ui.KeyEnter)
					waitText("#72 Review shortcuts")
					capture("launcher-typed-issue")
					tt.Key(0, ui.KeyTab)
					tt.Frame()
					if !tt.HasText("Remove source") {
						t.Fatal(tt.Texts())
					}
					capture("launcher-issue-picked")
					if tc.label == "DeletedIssue" {
						for range 4 {
							tt.Key(0, ui.KeyBackspace)
						}
						tt.Frame()
						if tt.HasText("Remove source") {
							t.Fatal(tt.Texts())
						}
					}
				} else {
					click("From an issue, PR or branch")
					capture("launcher-source-menu")
					if tc.label == "SourceBranch" {
						click("Branches")
						waitText("release")
						capture("launcher-source-branches")
						click("release")
					} else {
						click("Pull requests")
						waitText("#21 Add shortcuts")
						capture("launcher-source-prs")
						tt.Key(0, ui.KeyDown)
						tt.Key(0, ui.KeyEnter)
					}
				}
				tt.Frame()
				click("Send")
			case "Branch":
				click("Tools")
				select {
				case fn := <-queued:
					fn()
					tt.Frame()
				case <-deadline:
					t.Fatal("missing branches", tt.Texts())
				}
				click("Base branch")
				tt.Key(0, ui.KeyEnd)
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
				snapshot(t, tt, "launcher-branch")
				click("Send")
			case "Command":
				click("Agent or bot")
				tt.Key(0, ui.KeyDown)
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
				click("Command to run")
				tt.Type("echo hello")
				snapshot(t, tt, "launcher-terminal")
				tt.Key(0, ui.KeyEnter)
			case "Bot":
				click("Agent or bot")
				tt.Key(0, ui.KeyEnd)
				tt.Key(0, ui.KeyEnter)
				tt.Frame()
				if !tt.HasText("Chat with Reviewer") {
					t.Fatal(tt.Texts())
				}
				click("Message")
				tt.Type("Review the diff")
				click("Send")
			case "ProjectBrowser":
				click("Tools")
				click("Message")
				tt.Type("Review dispatch")
				click("Open browser")
			case "New file":
				click(tc.label)
				click("File name")
				tt.Type("notes.txt")
				click("Create")
			default:
				click(tc.label)
			}
			created := false
			for {
				select {
				case fn := <-queued:
					if tc.label != "Bot" {
						fn()
					}
				case req := <-calls:
					var params struct {
						Worktree, RelativePath, BotID string
						Command                       string
						Repo, BaseBranch              string
						Activate, Select              bool
						Envelope                      struct{ SessionID string }
						Message                       struct {
							Body struct{ Blocks []struct{ Text string } }
						}
						FirstMessage struct {
							Body struct{ Blocks []struct{ Text string } }
						}
					}
					if err := json.Unmarshal(req.Params, &params); err != nil {
						t.Fatal(err)
					}
					switch req.Method {
					case "files.createFile":
						created = params.RelativePath == "notes.txt" && params.Worktree == "id:folder:shared"
					case "bots.session.start":
						created = params.BotID == "review"
					}
					if req.Method == tc.method {
						if req.Method == "agentSession.create" {
							// The UI queue and the RPC log can be ready in either order.
							for activated == nil {
								select {
								case fn := <-queued:
									fn()
								case <-deadline:
									t.Fatal("created chat was not activated")
								}
							}
							if activated.SessionID == "" || activated.SessionID != params.Envelope.SessionID || "id:"+activated.WorktreeID != params.Worktree {
								t.Fatalf("activated a different chat: %+v for %s", activated, req.Params)
							}
						}
						if tc.label == "SourcePR" || tc.label == "TypedIssue" || tc.label == "DeletedIssue" {
							want := "Source: https://github.com/a/b/pull/21\n\n#21"
							if tc.label == "TypedIssue" {
								want = "Source: https://github.com/a/b/issues/72\n\nFix #72"
							} else if tc.label == "DeletedIssue" {
								want = "Fix"
							}
							blocks := params.FirstMessage.Body.Blocks
							if len(blocks) != 1 || blocks[0].Text != want || params.Worktree != "id:main" {
								t.Fatalf("wrong source: %s", req.Params)
							}
							return
						}
						if tc.label == "Place" {
							if params.Worktree != "id:other" {
								t.Fatalf("search sent chat to wrong workspace: %s", req.Params)
							}
							return
						}
						if tc.label == "PlaceNew" {
							if params.Repo != "id:repo" || params.BaseBranch != "" {
								t.Fatalf("wrong placement: %s", req.Params)
							}
							return
						}
						if tc.label == "Branch" || tc.label == "SourceBranch" {
							if params.Repo != "id:repo" || params.BaseBranch != "release" {
								t.Fatalf("wrong branch: %s", req.Params)
							}
							return
						}
						if tc.label == "ProjectBrowser" {
							app.showThreadLauncher("studio", "")
							if app.threads.launcher.workspace != "main" || app.threads.launcher.prompt.String() != "Review dispatch" {
								t.Fatal("quick tab lost the project draft")
							}
						}
						if tc.label == "Command" && (params.Command != "echo hello" || !params.Activate || !params.Select) {
							t.Fatalf("wrong terminal command: %s", req.Params)
						}
						if tc.label == "Bot" {
							if !created || params.Envelope.SessionID != "new-bot-chat" || len(params.Message.Body.Blocks) != 1 || params.Message.Body.Blocks[0].Text != "Review the diff" {
								t.Fatalf("wrong bot target: %s", req.Params)
							}
						} else if params.Worktree != "id:folder:shared" || tc.label == "New file" && !created {
							t.Fatalf("wrong destination: %s", req.Params)
						}
						return
					}
				case <-deadline:
					t.Fatal("missing", tc.method, tt.Texts())
				}
			}
		})
	}
}

func TestThreadLauncherCompactProject(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	queued := make(chan func(), 8)
	app.PostUI = func(fn func()) { queued <- fn }
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	app.machineOrder = []string{"studio"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{"studio": {Name: "Studio", Spaces: []state.Worktree{
		{ID: "one", Name: "First"}, {ID: "two", Name: "Second"}, {ID: "three", Name: "Customer platform frontend worker"},
	}}}
	app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) {
		return newTestLocalClient(t, func(context.Context, localrpc.Request) (any, *orcarpc.RPCError) {
			return []orcarpc.RegisteredAgent{{Agent: "codex", Name: "Codex"}}, nil
		}), nil
	}
	app.showThreadLauncher("studio", "three")
	tt := newAppTester(app, func() { app.renderThreadLauncher(app.threads.launcher, theme.Dark) }, 360, 480)
	tt.SetDark(true)
	tt.Frame()
	select {
	case fn := <-queued:
		fn()
		tt.Frame()
	case <-time.After(3 * time.Second):
		t.Fatal("agents not loaded")
	}
	snapshot(t, tt, "launcher-compact")
	for _, label := range []string{"Customer platform frontend worker", "Recent projects", "Agent or bot", "Send", "Host", "New file"} {
		if r, ok := tt.Find(label); !ok || r.W <= 0 || r.X < 0 || r.X+r.W > 360 {
			t.Fatalf("missing or clipped %q: %+v %v", label, r, tt.Texts())
		}
	}
	if err := tt.Focus("Chat"); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		key   ui.Key
		label string
	}{{ui.KeyDown, "Customer platform frontend worker"}, {ui.KeyRight, "Recent projects"}, {ui.KeyRight, "Chat"}, {ui.KeyLeft, "Recent projects"}, {ui.KeyUp, "Chat"}} {
		tt.Key(0, step.key)
		tt.Frame()
		if !tt.Focused(step.label) {
			t.Fatalf("project row key %v failed to focus %s", step.key, step.label)
		}
	}
	if err := tt.Click("Customer platform frontend worker"); err != nil || app.threads.launcher.workspace != "" {
		t.Fatalf("failed to clear selected project: %v", err)
	}
	tt.Frame()
	mod := ui.Ctrl
	if runtime.GOOS == "darwin" {
		mod = ui.Cmd
	}
	tt.Key(mod, ui.Key1)
	tt.Frame()
	if app.threads.launcher.workspace != "one" {
		t.Fatal("first shortcut did not target visible project")
	}
	for _, key := range []ui.Key{ui.Key2, ui.Key2, ui.Key1} {
		tt.Key(mod, key)
		tt.Frame()
		want := "two"
		if key == ui.Key1 {
			want = "one"
		}
		if app.threads.launcher.workspace != want {
			t.Fatalf("compact project shortcut selected %q, want %q", app.threads.launcher.workspace, want)
		}
	}
	tt.Key(mod|ui.Shift, ui.KeyN)
	tt.Frame()
	if app.threads.launcher.workspace != "" {
		t.Fatal("chat shortcut left a project selected")
	}
	tt.Key(mod, ui.KeyN)
	tt.Frame()
	if !tt.Focused("Search projects") {
		t.Fatal("search did not open", tt.Texts())
	}
	tt.Type("frontend customer")
	tt.Advance(time.Second)
	tt.Frame()
	snapshot(t, tt, "launcher-project-search")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if app.threads.launcher.workspace != "three" || !tt.Focused("Message") {
		t.Fatal("search did not restore composer", app.threads.launcher.workspace, tt.Texts())
	}
	if err := tt.Click("Recent projects"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Type("unmatched")
	tt.Frame()
	if !tt.HasText("No matching projects") || !tt.HasText("Add project") || !tt.HasText("Manage projects") {
		t.Fatal(tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if app.threads.launcher.workspace != "three" || tt.Focused("Search projects") {
		t.Fatal("escape changed the project")
	}
	if err := tt.Focus("Recent projects"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Advance(time.Second)
	tt.Frame()
	snapshot(t, tt, "launcher-project-list")
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if app.threads.launcher.workspace != "one" {
		t.Fatal("arrow navigation did not follow the visible project order")
	}
}

func TestThreadLauncherCenterAndClose(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	app.settings.ThemeMode = theme.ModeDark
	queued := make(chan func(), 8)
	app.PostUI = func(fn func()) { queued <- fn }
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	app.machineOrder = []string{""}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{"": {Name: "This computer", Status: "Connected", Spaces: []state.Worktree{
		{ID: "folder:desktop", Name: "Desktop"}, {ID: "folder:design", Name: "Design system"},
	}}}
	now := time.Now()
	app.threads.history = map[string]threadHistory{"": {next: now.Add(time.Hour), rows: []orcarpc.AgentHistoryThread{
		{WorktreeID: "folder:desktop", SessionID: "one", Agent: "codex", Title: "Review the release notes", UpdatedAt: now.Add(-5 * time.Minute), TabOpen: true},
		{WorktreeID: "folder:design", SessionID: "two", Agent: "omp", Title: "Tighten toolbar spacing", UpdatedAt: now.Add(-time.Hour), TabOpen: true},
	}}}
	app.ConnectMachine = func(context.Context, string) (*orcarpc.Client, error) {
		return newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
			if req.Method == "agentSession.agents" {
				return []orcarpc.RegisteredAgent{{Agent: "codex", Name: "Codex"}}, nil
			}
			return map[string]any{}, nil
		}), nil
	}
	tt := newAppTester(app, app.View, 1100, 780)
	tt.Frame()
	if err := tt.Click("New thread"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	deadline := time.After(3 * time.Second)
	for !tt.HasText("Codex") {
		select {
		case fn := <-queued:
			fn()
			tt.Frame()
		case <-deadline:
			t.Fatal("no agent", tt.Texts())
		}
	}
	snapshot(t, tt, "launcher-429")
	title, found := tt.Find("What should we work on?")
	if !found || title.Y < 190 || title.Y > 280 {
		t.Fatal(tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyW)
	tt.Frame()
	if tt.HasText("What should we work on?") {
		t.Fatal("launcher did not close")
	}
}
