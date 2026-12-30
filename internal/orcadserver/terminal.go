package orcadserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Match CSI and OSC before generic escapes so their payloads are not left in the text.
var ansiEscapePattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|(?:\[[0-?]*[ -/]*|[ -/]*)$|[ -/]*[0-~])`)

type terminals struct {
	server               *runtimeServer
	host                 *ptyhost.Client
	listSessionsOverride func(context.Context) ([]ptyhost.Session, error)
	dir                  string
	inputSessions        *inputSessionLedger
	backgroundReplies    terminalBackgroundReplies
	mu                   sync.Mutex

	diskCacheMu sync.RWMutex
	diskCache   map[string]orcarpc.TerminalInfo
}

func (t *terminals) cacheDiskRecord(handle string, rec orcarpc.TerminalInfo) {
	t.diskCacheMu.Lock()
	if t.diskCache == nil {
		t.diskCache = make(map[string]orcarpc.TerminalInfo)
	}
	t.diskCache[handle] = rec
	t.diskCacheMu.Unlock()
}

func (t *terminals) evictDiskRecord(handle string) {
	t.diskCacheMu.Lock()
	delete(t.diskCache, handle)
	t.diskCacheMu.Unlock()
	if t.server != nil {
		t.server.inputGate.forget(handle)
	}
}

func (t *terminals) loadDiskRecord(handle string) (orcarpc.TerminalInfo, bool) {
	t.diskCacheMu.RLock()
	if t.diskCache != nil {
		if rec, ok := t.diskCache[handle]; ok {
			t.diskCacheMu.RUnlock()
			return rec, true
		}
	}
	t.diskCacheMu.RUnlock()

	b, err := os.ReadFile(filepath.Join(t.dir, handle+".json"))
	var rec orcarpc.TerminalInfo
	if err != nil || json.Unmarshal(b, &rec) != nil || rec.Handle != handle {
		return orcarpc.TerminalInfo{}, false
	}
	t.cacheDiskRecord(handle, rec)
	return rec, true
}

func (t *terminals) hasLiveHost() bool {
	return t != nil && (t.host != nil || t.listSessionsOverride != nil)
}

func (t *terminals) listSessions(ctx context.Context) (ptyhost.ListResult, error) {
	if t != nil && t.listSessionsOverride != nil {
		list, err := t.listSessionsOverride(ctx)
		return ptyhost.ListResult{Sessions: list}, err
	}
	if t == nil || t.host == nil {
		return ptyhost.ListResult{}, os.ErrInvalid
	}
	return t.host.ListSessions(ctx)
}

func (t *terminals) dispatch(ctx context.Context, principal *paired.Principal, req localrpc.Request, cat catalog) (any, *orcarpc.RPCError) {
	if t == nil {
		return nil, rpcError("runtime_error", "Native terminal host is not configured")
	}
	var p struct {
		orcarpc.TerminalCreateParams
		TerminalFork   *orcarpc.ChatTerminalFork `json:"terminalFork"`
		Terminal       string                    `json:"terminal"`
		Text           string                    `json:"text"`
		Enter          bool                      `json:"enter"`
		Interrupt      bool                      `json:"interrupt"`
		Screen         bool                      `json:"screen"`
		ScrollbackRows int                       `json:"scrollbackRows"`
		Condition      string                    `json:"condition"`
		For            string                    `json:"for"`
		TimeoutMS      int                       `json:"timeoutMs"`
		Limit          int                       `json:"limit"`
		InputKind      string                    `json:"inputKind"`
		InputSequence  *struct {
			SessionID string `json:"sessionId"`
			Seq       uint64 `json:"seq"`
		} `json:"inputSequence"`
		Client *struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		} `json:"client"`
	}
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid terminal parameters")
	}

	if req.Method == "terminal.create" && p.TerminalFork != nil {
		if t.server == nil {
			return nil, rpcError("runtime_error", "Chat host unavailable")
		}
		launch, err := t.server.agentSessions.terminalForkLaunch(p.Worktree, p.TerminalFork)
		if err != nil {
			return nil, err
		}
		p.TerminalCreateParams = launch
	}

	if req.Method == "terminal.wait" {
		cond := p.Condition
		if cond == "" {
			cond = p.For
		}
		return t.waitTerminal(ctx, p.Terminal, cond, p.TimeoutMS)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if req.Method == "terminal.create" {
		record, rpcErr := t.createLocked(ctx, p.TerminalCreateParams, cat, "", "", nil)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return map[string]any{"terminal": record}, nil
	}

	sessions, err := t.listSessions(ctx)
	if err != nil {
		if t.server != nil {
			t.server.logDiag("pty_error", map[string]any{
				"op":     "ListSessions",
				"method": req.Method,
				"error":  err.Error(),
			})
		}
		return nil, ptyFailure(err)
	}
	if req.Method == "terminal.list" {
		items := []orcarpc.TerminalInfo{}
		aliveIDs := make(map[string]bool, len(sessions.Sessions))
		wantWT := strings.TrimPrefix(p.Worktree, "id:")
		for _, session := range sessions.Sessions {
			if session.IsAlive {
				aliveIDs[session.SessionID] = true
			}
			if record, ok := t.record(session); ok && (wantWT == "" || record.WorktreeID == wantWT) {
				items = append(items, record)
			}
		}
		// Preserve owned terminal sidecars until the exit handler can use them
		// to retire their corresponding worktree rows.
		if t.server != nil && t.server.agentHooks != nil {
			t.server.agentHooks.PruneDeadHandles(aliveIDs)
		}
		total := len(items)
		truncated := false
		if p.Limit > 0 && p.Limit < total {
			items = items[:p.Limit]
			truncated = true
		}
		return map[string]any{
			"terminals":  items,
			"total":      total,
			"totalCount": total,
			"truncated":  truncated,
			"hostScope":  defaultLocalHostScope(),
		}, nil
	}
	for _, session := range sessions.Sessions {
		if !session.IsAlive || session.SessionID != p.Terminal {
			continue
		}
		if record, ok := t.record(session); ok {
			switch req.Method {
			case "terminal.show":
				return map[string]any{"terminal": record}, nil
			case "terminal.send":
				payloadSHA := computeTerminalInputSHA(p.Text, p.Enter, p.Interrupt)
				if p.InputSequence != nil {
					if principal == nil {
						if pCtx, hasP := paired.PrincipalFromContext(ctx); hasP {
							principal = &pCtx
						}
					}
					if principal == nil || principal.Scope != "mobile" || t.inputSessions == nil || (p.Client != nil && p.Client.Type != "" && p.Client.Type != "mobile") {
						return map[string]any{"send": map[string]any{"handle": record.Handle, "accepted": false, "bytesWritten": 0}}, nil
					}
					prevRec, decision := t.inputSessions.checkBeforeWrite(
						p.InputSequence.SessionID,
						p.InputSequence.Seq,
						principal.DeviceID,
						record,
						payloadSHA,
					)
					switch decision {
					case inputWriteNew:
						// Write below.
					case inputWriteRetry:
						return map[string]any{"send": map[string]any{"handle": record.Handle, "accepted": true, "bytesWritten": prevRec.BytesWritten, "deduplicated": true}}, nil
					default:
						if decision == inputWriteGap || decision == inputWriteConflict {
							t.server.logTerminalInputBlocked(record.Handle, string(decision), p.InputSequence.Seq)
						}
						return map[string]any{"send": map[string]any{"handle": record.Handle, "accepted": false, "bytesWritten": 0}}, nil
					}
				}
				suffix := ""
				if p.Enter {
					suffix += "\r"
				}
				if p.Interrupt {
					suffix += "\x03"
				}
				combinedPayload := p.Text + suffix
				bytesWritten := len(combinedPayload)
				isQueryReply := p.InputKind == "query-reply"
				if isQueryReply && osc11Reply.MatchString(combinedPayload) && !t.backgroundReplies.take(session.SessionID) {
					// Acknowledging an ignored reply stops retries on the mobile input session.
					combinedPayload = ""
					bytesWritten = 0
				}
				if !isQueryReply && t.server != nil && !t.server.inputGate.observe(session.SessionID, combinedPayload) {
					return nil, rpcError("terminal_not_found", "The automation terminal is closing")
				}
				if combinedPayload != "" {
					if err := t.host.Write(ctx, session.SessionID, combinedPayload); err != nil {
						if p.InputSequence != nil && t.inputSessions != nil {
							// Ambiguous delivery: mark seq as delivery-unknown & block session so retry NEVER double-writes!
							t.inputSessions.recordDeliveryUnknown(p.InputSequence.SessionID, p.InputSequence.Seq, payloadSHA)
							t.server.logTerminalInputBlocked(record.Handle, "delivery_unknown", p.InputSequence.Seq)
							return map[string]any{"send": map[string]any{"handle": record.Handle, "accepted": false, "bytesWritten": 0}}, nil
						}
						return nil, ptyFailure(err)
					}
				}
				if p.InputSequence != nil && t.inputSessions != nil {
					t.inputSessions.recordApplied(p.InputSequence.SessionID, p.InputSequence.Seq, payloadSHA, bytesWritten)
				}
				if !isQueryReply && t.server != nil && t.server.mux != nil {
					clientType := ""
					clientID := ""
					if p.Client != nil {
						clientType = p.Client.Type
						clientID = p.Client.ID
					}
					if isMobileCaller(principal, clientType) {
						t.server.mux.markMobileActor(ctx, session.SessionID, resolveMobileClientID(principal, clientID), int(session.Cols), int(session.Rows))
					}
				}
				return map[string]any{"send": map[string]any{"handle": record.Handle, "accepted": true, "bytesWritten": bytesWritten}}, nil
			case "terminal.resize":
				if p.Cols <= 0 || p.Cols > 1000 || p.Rows <= 0 || p.Rows > 500 {
					return nil, rpcError("invalid_argument", "Invalid terminal dimensions")
				}
				var mux *multiplex
				if t.server != nil {
					mux = t.server.mux
				}
				release := mux.holdOutput(session.SessionID)
				if err := t.host.Resize(ctx, session.SessionID, uint16(p.Cols), uint16(p.Rows)); err != nil {
					release()
					return nil, ptyFailure(err)
				}
				go func() {
					defer release()
					mux.notifyTerminalResized(context.Background(), session.SessionID, p.Cols, p.Rows, "terminal-resize")
				}()
				return map[string]any{"resized": true, "cols": p.Cols, "rows": p.Rows}, nil
			case "terminal.read":
				return t.readTerminalSnapshot(ctx, record, p.Screen, p.ScrollbackRows)
			case "terminal.close":
				if t.server != nil {
					if raw, sErr := t.host.Snapshot(ctx, session.SessionID, 2000); sErr == nil {
						var snap struct {
							ScrollbackANSI string `json:"scrollbackAnsi"`
							SnapshotANSI   string `json:"snapshotAnsi"`
						}
						if json.Unmarshal(raw, &snap) == nil && (snap.ScrollbackANSI != "" || snap.SnapshotANSI != "") {
							histDir := filepath.Join(t.server.root, "terminal-history")
							_ = orcad.EnsurePrivateDir(histDir)
							_ = orcad.WritePrivateFileAtomic(filepath.Join(histDir, session.SessionID+".txt"), []byte(snap.ScrollbackANSI+snap.SnapshotANSI))
						}
					}
				}
				if err := t.host.Kill(ctx, session.SessionID); err != nil {
					return nil, ptyFailure(err)
				}
				t.backgroundReplies.forget(session.SessionID)
				if t.server != nil && t.server.mux != nil {
					t.server.mux.clearTerminalMobileState(session.SessionID)
				}
				if t.server != nil && t.server.streamTokens != nil {
					t.server.streamTokens.forgetPty(session.SessionID)
				}
				if t.server != nil && t.server.agentHooks != nil {
					t.server.agentHooks.RevokeHandle(session.SessionID)
				}
				_ = os.Remove(filepath.Join(t.dir, session.SessionID+".json"))
				t.evictDiskRecord(session.SessionID)
				if t.server != nil && record.WorktreeID != "" && !strings.HasPrefix(req.ID, "tab-close-") {
					wt := record.WorktreeID
					go t.server.broadcastSessionTabsUpdated(wt)
				}
				return map[string]any{"close": map[string]any{"handle": record.Handle, "closed": true}}, nil
			}
		}
	}
	return nil, rpcError("terminal_not_found", "Terminal not found")
}

// createLocked is shared by ordinary creation, saved pane recovery, and
// journal-driven wake. Only wake supplies a preallocated handle.
func (t *terminals) createLocked(ctx context.Context, p orcarpc.TerminalCreateParams, cat catalog, handle, history string, resumeFrom *ptyhost.ResumeSource) (orcarpc.TerminalInfo, *orcarpc.RPCError) {
	var empty orcarpc.TerminalInfo
	cwd, worktreeID := p.Cwd, strings.TrimPrefix(p.Worktree, "id:")
	worktreeHostKind := ""
	if strings.HasPrefix(p.Worktree, "path:") {
		cwd = strings.TrimPrefix(p.Worktree, "path:")
		worktreeID = ""
	} else if !strings.HasPrefix(p.Worktree, "id:") && filepath.IsAbs(p.Worktree) {
		cwd = p.Worktree
		worktreeID = ""
	} else if worktreeID != "" {
		w, rpcErr := cat.resolveWorktree(ctx, worktreeID)
		if rpcErr != nil {
			return empty, rpcErr
		}
		worktreeID = w.ID
		worktreeHostKind = w.HostKind
		if handle == "" {
			if sleeping, err := t.hasSleepingWorkspace(worktreeID); err != nil {
				return empty, rpcError("runtime_error", "Could not read workspace sleep state")
			} else if sleeping {
				return empty, rpcError("worktree_terminals_sleeping", "Open the workspace before starting terminals")
			}
		}
		if cwd == "" {
			cwd = w.Path
		}
	}
	if cwd == "" {
		return empty, rpcError("invalid_argument", "A local worktree or absolute cwd is required")
	}
	if st, err := os.Stat(cwd); err != nil || !st.IsDir() || !filepath.IsAbs(cwd) {
		return empty, rpcError("invalid_argument", "Terminal cwd is not an accessible local directory")
	}
	// An Orca bot home imported with the profile stays Orca's: no shell (or agent) runs in it.
	if t.server != nil && t.server.pathUnderOrcaBots(cwd) {
		return empty, rpcError("folder_read_only_imported", "This folder is an Orca bot's home; GOrca does not run terminals in it.")
	}
	cols, rows := p.Cols, p.Rows
	if cols <= 0 || cols > 1000 {
		cols = 80
	}
	if rows <= 0 || rows > 500 {
		rows = 24
	}
	if handle == "" {
		handle = "term_" + rand.Text()
	}
	// Resolved per create so `chsh` applies to the next terminal; the disk record keeps
	// only the caller's override so wake/restore re-resolve too.
	var winShellCfg hostWindowsShellSettings
	if runtime.GOOS == "windows" && t.server != nil {
		winShellCfg = t.server.readHostWindowsShellSettings(ctx)
	}
	reqShell := strings.TrimSpace(p.Shell)
	if reqShell != "" && strings.EqualFold(worktreeHostKind, "ssh") {
		return empty, rpcError("invalid_argument", "This workspace runs over SSH, so shell "+reqShell+" cannot be applied. Omit shell.")
	}
	if runtime.GOOS == "windows" {
		if reqShell != "" {
			if canon, ok := orcad.CanonicalizeWindowsShellOverride(reqShell); ok {
				reqShell = canon
			}
			if _, _, isWSLPath := orcad.ParseWSLUNCPath(cwd); isWSLPath && !orcad.IsWSLShellName(reqShell) {
				return empty, rpcError("invalid_argument", "This terminal runs inside WSL, so shell "+reqShell+" cannot be applied. Use wsl.exe or omit shell.")
			}
		} else if winShellCfg.DefaultShell != "" {
			if canon, ok := orcad.CanonicalizeWindowsShellOverride(winShellCfg.DefaultShell); ok {
				if orcad.IsWindowsGitBashShell(canon) && orcad.ResolveGitBashPath() == "" {
					reqShell = orcad.WindowsShellPowerShell
				} else {
					reqShell = canon
				}
			}
		}
	}
	shell := resolveTerminalShell(reqShell)
	recordedShell := p.Shell
	if runtime.GOOS == "windows" && reqShell != "" {
		recordedShell = reqShell
	}
	var envMap map[string]string
	var envToDelete []string
	var hookAuth, hookDiscovery, hookHelper string
	var hookGen uint64
	if t.server != nil {
		if t.server.agentHooks != nil {
			hookAuth, hookDiscovery, hookHelper, hookGen = t.server.agentHooks.PrepareChildBinding()
		}
		instID := ""
		if ident := t.server.currentIdentity(); ident != nil {
			instID = ident.InstallationID
		}
		envMap, envToDelete = BuildChildProcessEnv(ChildEnvParams{
			UserDataRoot:      t.server.root,
			LauncherPath:      t.server.cliLauncher,
			InstallationID:    instID,
			RuntimeID:         t.server.id,
			TerminalHandle:    handle,
			WorktreeID:        worktreeID,
			ShellOverride:     shell,
			Command:           p.Command,
			HookAuth:          hookAuth,
			HookDiscoveryPath: hookDiscovery,
			HookHelperPath:    hookHelper,
			ExtraEnv:          p.Env,
		})
	} else {
		envMap = make(map[string]string, len(p.Env)+1)
		for k, v := range p.Env {
			envMap[k] = v
		}
		envMap["ORCA_TERMINAL_HANDLE"] = handle
	}
	if t.server != nil {
		if tok := t.server.terminalToken(handle); tok != "" {
			envMap[terminalTokenEnv] = tok
		}
	}
	if _, explicit := p.Env["SHELL"]; shell != "" && !explicit {
		envMap["SHELL"] = shell
	}
	// Send graphics defaults with the create request: a detached PTY worker
	// can outlive the runtime binary that originally started it.
	// Skip forcing Kitty graphics on Windows inbox ConPTY (kernel32.dll), which
	// strips ESC _ and prints APC payloads like "Ga=d,d=A,q=2" as visible text.
	if ptyhost.SupportsKittyGraphics() {
		for _, pair := range [][2]string{{"PI_FORCE_IMAGE_PROTOCOL", "kitty"}, {"PI_KITTY_PLACEHOLDERS", "1"}} {
			key, fallback := pair[0], pair[1]
			_, explicit := envMap[key]
			if !explicit && runtime.GOOS == "windows" {
				for name := range envMap {
					if strings.EqualFold(name, key) {
						explicit = true
						break
					}
				}
			}
			if !explicit {
				value, inherited := os.LookupEnv(key)
				if !inherited {
					value = fallback
				}
				envMap[key] = value
			}
		}
	}

	launchAg := normalizeAgentSlug(firstNonempty(p.LaunchAgent, classifyAgentFromArgs(p.Command, p.Command)))
	title := strings.TrimSpace(p.Title)
	record := orcarpc.TerminalInfo{
		Handle:        handle,
		PtyID:         handle,
		TabID:         p.TabID,
		LeafID:        firstNonempty(p.LeafID, p.TabID),
		Cwd:           cwd,
		WorktreeID:    worktreeID,
		Title:         title,
		CustomTitle:   title,
		Shell:         recordedShell,
		Command:       p.Command,
		LaunchAgent:   launchAg,
		AgentIdentity: launchAg,
		Connected:     true,
	}
	path := filepath.Join(t.dir, handle+".json")
	launch := terminalDiskRecord{TerminalInfo: record, HasCustomEnv: len(p.Env) != 0}
	initialBytes, _ := json.Marshal(launch)
	if err := orcad.WritePrivateFileAtomic(path, initialBytes); err != nil {
		return empty, rpcError("runtime_error", "Could not save terminal identity")
	}
	t.cacheDiskRecord(handle, record)

	var wslDistro string
	if runtime.GOOS == "windows" {
		if distro, _, ok := orcad.ParseWSLUNCPath(cwd); ok {
			wslDistro = distro
		}
	}
	res, err := t.host.CreateOrAttach(ctx, ptyhost.CreateRequest{
		SessionID:                               handle,
		CWD:                                     cwd,
		Cols:                                    uint16(cols),
		Rows:                                    uint16(rows),
		ShellOverride:                           shell,
		TerminalWindowsWSLDistro:                wslDistro,
		TerminalWindowsPowerShellImplementation: winShellCfg.PowerShellImpl,
		Command:                                 p.Command,
		LaunchAgent:                             launchAg,
		Env:                                     envMap,
		EnvToDelete:                             envToDelete,
		HistorySeed:                             history,
		ResumeFrom:                              resumeFrom,
	})
	if err != nil {
		if t.server != nil {
			t.server.logDiag("pty_error", map[string]any{
				"op":     "CreateOrAttach",
				"handle": handle,
				"cwd":    cwd,
				"error":  err.Error(),
			})
		}
		if ctx.Err() == nil {
			if _, rejected := errors.AsType[*ptyhost.RPCError](err); rejected {
				_ = os.Remove(path)
			}
		}
		return empty, ptyFailure(err)
	}
	if res.IsNew && t.server != nil && t.server.inputGate != nil {
		t.server.inputGate.recordSpawn(handle)
	}
	record.IncarnationID = res.IncarnationID
	record.PID = res.PID
	record.PIDStartIdentity = res.PIDStartIdentity
	if res.PID != nil && *res.PID > 0 {
		if startedMS, ok := orcad.ProcessStartTimeMS(int(*res.PID)); ok {
			record.StartedAtMS = startedMS
		}
	}
	launch.TerminalInfo = record
	if updatedBytes, err := json.Marshal(launch); err == nil {
		_ = orcad.WritePrivateFileAtomic(path, updatedBytes)
	}
	t.cacheDiskRecord(handle, record)
	if t.server != nil && t.server.agentHooks != nil && hookAuth != "" {
		t.server.agentHooks.CommitChildBinding(handle, record.IncarnationID, record.PID, record.StartedAtMS, worktreeID, hookAuth, hookGen)
	}
	// An OSC title already in the spawn snapshot is display-only, not launch state.
	if record.CustomTitle == "" {
		var snapshot struct {
			LastTitle string `json:"lastTitle"`
		}
		if json.Unmarshal(res.Snapshot, &snapshot) == nil {
			record.Title = strings.TrimSpace(snapshot.LastTitle)
		}
	}
	return record, nil
}

type visibleTerminalSnapshot struct {
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	LastTitle      string `json:"lastTitle"`
	AgentStatus    string `json:"agentStatus"`
	OutputSequence uint64 `json:"outputSequence"`
	OutputAtMS     int64  `json:"outputAtMs"`
	TitleAtMS      int64  `json:"titleAtMs"`
	StatusAtMS     int64  `json:"statusAtMs"`
	CommandAtMS    int64  `json:"commandAtMs"`
	CommandPainted *bool  `json:"commandPainted"`
	Modes          struct {
		AlternateScreen bool `json:"alternateScreen"`
	} `json:"modes"`
	VisibleProjection struct {
		Lines  []string                       `json:"lines"`
		Cursor *orcarpc.TerminalCursorContext `json:"cursor"`
	} `json:"visibleProjection"`
}

func (t *terminals) visibleSnapshot(ctx context.Context, sessionID string) (visibleTerminalSnapshot, error) {
	return t.readVisibleSnapshot(ctx, sessionID, 0)
}

func (t *terminals) readVisibleSnapshot(ctx context.Context, sessionID string, radius int) (visibleTerminalSnapshot, error) {
	var result struct {
		Snapshot visibleTerminalSnapshot `json:"snapshot"`
	}
	err := t.host.ForSession(sessionID).Call(ctx, "getSnapshot", struct {
		SessionID         string `json:"sessionId"`
		VisibleProjection bool   `json:"visibleProjection"`
		CursorRadius      int    `json:"cursorRadius,omitempty"`
	}{sessionID, true, radius}, &result)
	return result.Snapshot, err
}

func (t *terminals) readTerminalSnapshot(ctx context.Context, record orcarpc.TerminalInfo, screenOnly bool, scrollbackRows int) (any, *orcarpc.RPCError) {
	if screenOnly {
		screen, err := t.visibleSnapshot(ctx, record.PtyID)
		if err != nil {
			return nil, ptyFailure(err)
		}
		return map[string]any{
			"terminal": map[string]any{
				"handle": record.Handle,
				"ptyId":  record.PtyID,
				"pid":    record.PID,
				"source": "screen",
				"cols":   screen.Cols,
				"rows":   screen.Rows,
				"seq":    screen.OutputSequence,
				"tail":   screen.VisibleProjection.Lines,
			},
		}, nil
	}
	if scrollbackRows <= 0 {
		scrollbackRows = 2000
	}
	raw, err := t.host.Snapshot(ctx, record.PtyID, scrollbackRows)
	if err != nil {
		return nil, ptyFailure(err)
	}
	var snap struct {
		SnapshotANSI   string `json:"snapshotAnsi"`
		ScrollbackANSI string `json:"scrollbackAnsi"`
		Cols           int    `json:"cols"`
		Rows           int    `json:"rows"`
		OutputSequence uint64 `json:"outputSequence"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, rpcError("runtime_error", "Invalid terminal snapshot")
	}
	combined := snap.ScrollbackANSI + snap.SnapshotANSI
	plain := ansiEscapePattern.ReplaceAllString(combined, "")
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.ReplaceAll(plain, "\r", "\n")
	lines := strings.Split(plain, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return map[string]any{
		"terminal": map[string]any{
			"handle": record.Handle,
			"ptyId":  record.PtyID,
			"pid":    record.PID,
			"source": "headless",
			"cols":   snap.Cols,
			"rows":   snap.Rows,
			"seq":    snap.OutputSequence,
			"tail":   lines,
		},
	}, nil
}

func (t *terminals) waitTerminal(ctx context.Context, handle, condition string, timeoutMS int) (any, *orcarpc.RPCError) {
	if handle == "" {
		return nil, rpcError("invalid_argument", "Missing terminal handle")
	}
	if timeoutMS <= 0 || timeoutMS > 300_000 {
		timeoutMS = 15_000
		if condition == "tui-idle" {
			timeoutMS = 300_000
		}
	}
	waitCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutMS)*time.Millisecond)
	defer cancel()
	if condition == "tui-idle" {
		return t.waitTUIIdle(waitCtx, handle)
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		sessions, err := t.host.ListSessions(waitCtx)
		if err != nil {
			return nil, ptyFailure(err)
		}
		alive := false
		for _, s := range sessions.Sessions {
			if s.SessionID == handle && s.IsAlive {
				alive = true
				break
			}
		}
		if !alive {
			w := map[string]any{"satisfied": true, "status": "exited"}
			return map[string]any{"wait": w, "satisfied": true, "status": "exited"}, nil
		}
		if condition == "ready" || condition == "prompt" || condition == "idle" {
			w := map[string]any{"satisfied": true, "status": "ready"}
			return map[string]any{"wait": w, "satisfied": true, "status": "ready"}, nil
		}
		select {
		case <-waitCtx.Done():
			w := map[string]any{"satisfied": false, "status": "timeout"}
			return map[string]any{"wait": w, "satisfied": false, "status": "timeout"}, nil
		case <-ticker.C:
		}
	}
}

func (t *terminals) record(session ptyhost.Session) (orcarpc.TerminalInfo, bool) {
	record, ok := t.liveRecord(session)
	if !ok {
		return record, false
	}
	if det := resolveLiveTerminalAgent(t.server, session, record, false); det != nil && det.AgentType != "" {
		record.AgentIdentity = det.AgentType
	}
	return record, true
}

// liveRecord verifies the PTY incarnation without probing its foreground job.
// Tab snapshots resolve status once, and only for the worktree being shown.
func (t *terminals) liveRecord(session ptyhost.Session) (orcarpc.TerminalInfo, bool) {
	var record orcarpc.TerminalInfo
	if !session.IsAlive || !strings.HasPrefix(session.SessionID, "term_") || strings.ContainsAny(session.SessionID, `/\`) {
		return record, false
	}
	record, ok := t.loadDiskRecord(session.SessionID)
	if !ok {
		return record, false
	}
	// Verify incarnation and OS PID+CreationTime continuity across Go orcad restarts.
	if record.IncarnationID != "" && session.IncarnationID != "" && record.IncarnationID != session.IncarnationID {
		return record, false
	}
	if record.PID != nil && session.PID != nil && *record.PID != *session.PID {
		return record, false
	}
	if record.PID != nil && *record.PID > 0 && record.StartedAtMS > 0 {
		if !orcad.IsSameLiveProcess(int(*record.PID), record.StartedAtMS) {
			return record, false
		}
	}
	record.IncarnationID = session.IncarnationID
	if session.PID != nil {
		record.PID = session.PID
	}
	if session.CWD != nil && *session.CWD != "" {
		record.Cwd = *session.CWD
	}
	if record.CustomTitle != "" {
		record.Title = record.CustomTitle
	} else if title := strings.TrimSpace(session.LastTitle); title != "" {
		record.Title = title
	}
	if record.TabID == "" {
		record.TabID = record.Handle
	}
	if record.LeafID == "" {
		record.LeafID = firstNonempty(record.TabID, record.Handle)
	}
	if record.PaneKey == "" {
		if session.PaneKey != "" {
			record.PaneKey = session.PaneKey
		} else {
			record.PaneKey = record.TabID + ":" + record.LeafID
		}
	}
	record.Connected = true
	return record, true
}

func ptyFailure(err error) *orcarpc.RPCError {
	return rpcError("runtime_error", "Native terminal host: "+err.Error())
}

func (t *terminals) lookupLiveRecord(ctx context.Context, handle string) (orcarpc.TerminalInfo, *orcarpc.RPCError) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sessions, err := t.listSessions(ctx)
	if err != nil {
		return orcarpc.TerminalInfo{}, ptyFailure(err)
	}
	for _, s := range sessions.Sessions {
		if s.IsAlive && s.SessionID == handle {
			if rec, ok := t.record(s); ok {
				return rec, nil
			}
		}
	}
	return orcarpc.TerminalInfo{}, rpcError("terminal_not_found", "Terminal not found")
}
