package shell

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The default profile takes over Orca completely, pairings included, as if Orca itself reopened.
// While Orca still runs, setup shows one screen asking the user to quit it and finishes on its own.

const (
	orcaHandoffPollInterval = 2 * time.Second
	// Each attempt with busy Orca terminals copies the profile again before it can tell, so retry more slowly.
	orcaTerminalsRetryInterval = 6 * time.Second
	orcaImportNotice           = "Your Orca profile is ready in GOrca, including paired phones and remote servers."
)

// waitingForOrca reports whether setup is only waiting for the user to quit Orca.
func waitingForOrca(reason string) bool {
	return reason == orcarpc.MigrationReasonOrcaRunning || reason == orcarpc.MigrationReasonOrcaTerminalsBusy
}

// defaultHandoffReason reports whether setup belongs to the default profile, which always moves pairings.
func defaultHandoffReason(reason string) bool {
	return waitingForOrca(reason) || reason == orcarpc.MigrationReasonChooseSource
}

// migrationReasonForRPC maps an import error to the setup reason it leaves behind.
func migrationReasonForRPC(code, current string) string {
	switch code {
	case "source_orca_busy":
		return orcarpc.MigrationReasonOrcaRunning
	case "source_terminals_busy":
		return orcarpc.MigrationReasonOrcaTerminalsBusy
	}
	return current
}

// startOrcaHandoffWait checks for Orca in the background and finishes setup once it has quit.
// It runs at most once per setup state and stops when setup completes or the runtime changes.
func (a *App) startOrcaHandoffWait() {
	a.mu.Lock()
	cl, m := a.client, a.Migration
	if cl == nil || !m.Required || !waitingForOrca(m.Reason) || m.waitingForOrca {
		a.mu.Unlock()
		return
	}
	m.waitingForOrca = true
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			m.waitingForOrca = false
			a.mu.Unlock()
		}()
		ticker := time.NewTicker(orcaHandoffPollInterval)
		defer ticker.Stop()
		for {
			a.checkOrcaHandoff(cl, m)
			<-ticker.C
			a.mu.RLock()
			done := a.client != cl || a.Migration != m || !m.Required || !waitingForOrca(m.Reason)
			a.mu.RUnlock()
			if done {
				return
			}
		}
	}()
}

// checkOrcaHandoff looks for a running Orca once and starts the import when Orca has quit.
func (a *App) checkOrcaHandoff(cl *orcarpc.Client, m *MigrationModalState) {
	a.mu.RLock()
	busy := m.Action != "" || m.Loading
	src := m.SelectedRoot
	retryAfter := m.lastHandoffAttempt.Add(orcaTerminalsRetryInterval)
	terminalsBusy := m.Reason == orcarpc.MigrationReasonOrcaTerminalsBusy
	a.mu.RUnlock()
	if busy || (terminalsBusy && time.Now().Before(retryAfter)) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	prev, err := cl.ProfilePreviewImport(ctx, src)
	cancel()

	a.mu.Lock()
	if a.client != cl || a.Migration != m || !m.Required {
		a.mu.Unlock()
		return
	}
	if err != nil {
		m.PreviewError = err.Error()
		a.mu.Unlock()
		a.InvalidateViews()
		return
	}
	m.PreviewError = ""
	m.Preview = prev
	if prev.SourceRoot != "" {
		m.SelectedRoot = prev.SourceRoot
	}
	orcaRunning := len(prev.LiveBlockers) > 0
	if orcaRunning {
		m.Reason = orcarpc.MigrationReasonOrcaRunning
	}
	m.ConfirmCutover = true
	ready := !orcaRunning && canImportPreview(prev)
	if ready {
		m.lastHandoffAttempt = time.Now()
	}
	a.mu.Unlock()
	a.InvalidateViews()
	if ready {
		a.runMigration(false)
	}
}

// quitOrcaAndImport stops verified background Orca / orcad / terminal-daemon processes holding the
// source Orca profile (including tray-minimized Orca.exe helpers on Windows) and completes import.
func (a *App) quitOrcaAndImport(closeTerminals bool) {
	a.mu.Lock()
	cl, m := a.client, a.Migration
	if cl == nil || !m.Open || m.Action != "" || m.Loading {
		a.mu.Unlock()
		return
	}
	src := m.SelectedRoot
	confirmCutover := m.ConfirmCutover || m.Required
	m.Action = "Quitting Orca…"
	m.NeedsRuntimeRestart = false
	m.ActionError = ""
	a.mu.Unlock()
	a.InvalidateViews()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		_, quitErr := cl.ProfileQuitSourceOrca(ctx, src, closeTerminals)
		if quitErr != nil {
			var rpcErr *orcarpc.RPCError
			hasRPCError := errors.As(quitErr, &rpcErr)
			a.mu.Lock()
			if a.client == cl && a.Migration == m {
				m.Action = ""
				m.ActionError = quitErr.Error()
				if hasRPCError {
					m.Reason = migrationReasonForRPC(rpcErr.Code, m.Reason)
				}
			}
			a.mu.Unlock()
			a.InvalidateViews()
			a.loadMigrationPreview(src)
			return
		}

		a.mu.Lock()
		if a.client != cl || a.Migration != m {
			a.mu.Unlock()
			return
		}
		m.Action = "Importing…"
		a.mu.Unlock()
		a.InvalidateViews()

		plist, err := cl.ProfileRunImportWithOptions(ctx, src, confirmCutover)
		var rpcErr *orcarpc.RPCError
		hasRPCError := errors.As(err, &rpcErr)
		a.mu.Lock()
		if a.client != cl || a.Migration != m {
			a.mu.Unlock()
			return
		}
		m.Action = ""
		if err != nil {
			m.ActionError = err.Error()
			if hasRPCError {
				m.Reason = migrationReasonForRPC(rpcErr.Code, m.Reason)
			}
			waiting := m.Required && waitingForOrca(m.Reason)
			a.mu.Unlock()
			a.InvalidateViews()
			if waiting {
				a.startOrcaHandoffWait()
			} else {
				a.loadMigrationPreview(src)
			}
			return
		}
		m.revision++
		m.ActiveProfileID = plist.ActiveProfileID
		m.Profiles = plist.Profiles
		m.Required = plist.MigrationRequired
		m.Reason = ""
		m.Open = m.Required
		m.Loading = false
		m.ConfirmCutover = false
		m.Preview = nil
		m.SelectedRoot = ""
		a.mu.Unlock()
		if confirmCutover {
			a.PostToast(orcaImportNotice)
		} else {
			a.PostToast("Imported Orca profile into GOrca")
		}
		a.RefreshInitialData(context.Background())
	}()
}

// handoffStatus says how far the move is, and what the button that closes Orca reads.
func handoffStatus(m MigrationModalState) (status, quitLabel string) {
	status, quitLabel = "Orca is still open.", "Quit Orca"
	if m.Preview != nil && len(m.Preview.LiveBlockers) > 0 {
		pids := make([]string, 0, len(m.Preview.LiveBlockers))
		for _, b := range m.Preview.LiveBlockers {
			pids = append(pids, fmt.Sprintf("%s, PID %d", b.Role, b.PID))
		}
		status = "Orca is still running in the background (" + strings.Join(pids, "; ") + ")."
	}
	if m.Reason == orcarpc.MigrationReasonOrcaTerminalsBusy {
		status, quitLabel = "Orca's background terminal daemon is still running active shells.", "Quit Orca & close terminals"
	}
	switch m.Action {
	case "Quitting Orca…":
		return "Closing background Orca processes…", "Quitting Orca…"
	case "Importing…":
		status = "Moving your Orca profile…"
	}
	return status, quitLabel
}

// renderOrcaHandoffWait is the only setup screen while Orca blocks the default profile handoff.
func (a *App) renderOrcaHandoffWait(p theme.Palette, m migrationMemo) {
	quitting := func() bool { return m.Get().Action == "Quitting Orca…" }
	working := func() bool { return quitting() || m.Get().Action == "Importing…" }
	busy := func() bool { return working() || m.Get().Loading }
	status := func() string { text, _ := handoffStatus(m.Get()); return text }

	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Text("GOrca is taking over your Orca profile: projects, tabs, and your Orca Mobile and Remote Server pairings, so paired devices reconnect without pairing again. Orca has to be closed while this happens.").
			Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
		ui.Row().Style(s.Width(s.Fill), s.Gap(10), s.Padding(10, 12), s.Align(s.Center), s.Radius(theme.RadiusMD), s.Background(p.BgSurface), s.BorderWidth(1), s.BorderColor(p.BorderSubtle)).Role(ui.RoleStatus).Label(status).Children(func() {
			uikit.Spinner(14, p.Accent)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(status).Style(s.FontSize(theme.FontSM), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary))
				ui.Show(rx.Not(working), func() {
					ui.Text(func() string {
						if m.Get().Reason == orcarpc.MigrationReasonOrcaTerminalsBusy {
							return "If Orca's window is already closed, click Quit Orca & close terminals to shut down leftover background shells and continue."
						}
						return "GOrca continues automatically once Orca exits, or click Quit Orca to close remaining tray and background helper processes."
					}).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary))
				})
			})
		})
		ui.Show(func() bool {
			v := m.Get()
			return v.ActionError != "" && !working() && !waitingForOrcaError(v.ActionError)
		}, func() {
			uikit.Alert("Could not finish moving Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: func() string { return m.Get().ActionError }})
		})
		ui.Show(func() bool { return m.Get().PreviewError != "" }, func() {
			uikit.Alert("Could not check Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: func() string { return m.Get().PreviewError }})
		})
	})
	theme.HDivider(p.BorderSubtle)
	ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Grow(1), s.MinWidth(0))
		uikit.Button("Check now", p, uikit.ButtonProps{
			Variant: uikit.BtnDefault, Icon: icons.Refresh, Disabled: busy,
		}).OnClick(func() {
			a.mu.Lock()
			a.Migration.lastHandoffAttempt = time.Time{}
			cl, mm := a.client, a.Migration
			a.mu.Unlock()
			if cl != nil {
				go a.checkOrcaHandoff(cl, mm)
			}
		})
		uikit.Button(func() string { _, label := handoffStatus(m.Get()); return label }, p, uikit.ButtonProps{
			Variant: uikit.BtnPrimary, Disabled: busy, Loading: quitting,
		}).OnClick(func() { a.quitOrcaAndImport(true) })
	})
}

// waitingForOrcaError hides the raw "Orca is active" errors: the status line already says it.
func waitingForOrcaError(msg string) bool {
	return strings.Contains(msg, "source Orca is currently active") || strings.Contains(msg, "terminal daemon still owns active sessions")
}
