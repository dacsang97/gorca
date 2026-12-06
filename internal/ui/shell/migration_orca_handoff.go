package shell

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

// renderOrcaHandoffWait is the only setup screen while Orca blocks the default profile handoff.
func (a *App) renderOrcaHandoffWait(c *ui.Context, p theme.Palette, m MigrationModalState) {
	moving := m.Action == "Importing…"
	status := "Orca is still open."
	if m.Preview != nil && len(m.Preview.LiveBlockers) > 0 {
		pids := make([]string, 0, len(m.Preview.LiveBlockers))
		for _, b := range m.Preview.LiveBlockers {
			pids = append(pids, fmt.Sprintf("%s, PID %d", b.Role, b.PID))
		}
		status = "Orca is still open (" + strings.Join(pids, "; ") + ")."
	}
	if m.Reason == orcarpc.MigrationReasonOrcaTerminalsBusy {
		status = "Orca's terminals are still running. Close them in Orca, then quit Orca."
	}
	if moving {
		status = "Moving your Orca profile…"
	}

	ui.Column(c).FillWidth().Gap(12).Children(func() {
		ui.Text(c, "GOrca is taking over your Orca profile: projects, tabs, and your Orca Mobile and Remote Server pairings, so paired devices reconnect without pairing again. Orca has to be closed while this happens.").
			FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
		ui.Row(c).FillWidth().Gap(10).Padding(10, 12).AlignItems(ui.Center).Radius(theme.RadiusMD).
			Background(p.BgSurface).Border(1, p.BorderSubtle).Role(ui.RoleStatus).Label(status).Children(func() {
			uikit.Spinner(c, 14, p.Accent)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, status).FontSize(theme.FontSM).FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary).Wrap()
				if !moving {
					ui.Text(c, "GOrca continues automatically once Orca has quit.").FontSize(theme.FontSM).TextColor(p.TextSecondary).Wrap()
				}
			})
		})
		if m.ActionError != "" && !moving && !waitingForOrcaError(m.ActionError) {
			uikit.Alert(c, "Could not finish moving Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: m.ActionError})
		}
		if m.PreviewError != "" {
			uikit.Alert(c, "Could not check Orca", p, uikit.AlertProps{Tone: uikit.ToneDanger, Description: m.PreviewError})
		}
	})
	theme.HDivider(c, p.BorderSubtle)
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0)
		if uikit.Button(c, "Check now", p, uikit.ButtonProps{
			Variant: uikit.BtnDefault, Icon: icons.Refresh, Disabled: moving || m.Loading,
		}).Clicked() {
			a.mu.Lock()
			a.Migration.lastHandoffAttempt = time.Time{}
			cl, mm := a.client, a.Migration
			a.mu.Unlock()
			if cl != nil {
				go a.checkOrcaHandoff(cl, mm)
			}
		}
	})
}

// waitingForOrcaError hides the raw "Orca is active" errors: the status line already says it.
func waitingForOrcaError(msg string) bool {
	return strings.Contains(msg, "source Orca is currently active") || strings.Contains(msg, "terminal daemon still owns active sessions")
}
