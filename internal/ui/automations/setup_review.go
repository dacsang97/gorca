package automations

import (
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

func pinnedSetup(a orcarpc.AutomationItem) bool {
	return a.Bot == nil && a.WorkspaceMode == "new_per_run" && a.SetupDecision == "run" && strings.TrimSpace(a.SetupTrustHash) != ""
}

func skippedHash(content *orcarpc.AutomationSetupMismatch) string {
	if content == nil {
		return ""
	}
	return firstNonEmptyStr(content.TrustHash, content.ContentHash)
}

// List rows may have only a summary and a synthetic latest run. Once history
// advances, never attach an older summary's warning to a different run.
func latestSetupSkip(row HostAutomationRow) (runID, hash string, skipped bool) {
	s, r := row.UsageSummary, row.LatestRun
	if r != nil && (s == nil || s.LastRunID != "" && r.ID != s.LastRunID || r.SetupSkippedReason != "") {
		return r.ID, skippedHash(r.SetupSkippedContent), r.SetupSkippedReason == "setup-changed"
	}
	if s == nil {
		return "", "", false
	}
	return s.LastRunID, skippedHash(s.LastRunSetupSkippedContent), s.LastRunSetupSkipped
}

func pendingSetupReview(row HostAutomationRow) bool {
	a := row.Automation
	if !pinnedSetup(a) {
		return false
	}
	id, hash, skipped := latestSetupSkip(row)
	return skipped && (id == "" || id != a.SetupReviewedRunID) && !strings.EqualFold(hash, a.SetupTrustHash)
}

func (v *view) setupWarning() {
	uikit.Alert("Setup skipped", v.p, uikit.AlertProps{
		Tone:        uikit.ToneWarning,
		Description: rx.Const("The worktree’s orca.yaml commands changed. Review the current setup to allow it on later runs."),
		Actions: func() {
			uikit.Button("Review setup", v.p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).
				Key("review-setup").OnClick(func() {
				if row := v.selected.Get(); pendingSetupReview(row) {
					v.openEdit(row)
				}
			})
		},
	})
}

func (v *view) runSetupNotice(run func() orcarpc.AutomationRunItem) {
	ui.Show(func() bool { return run().SetupSkippedReason != "" }, func() {
		ui.DynamicOn(func() string {
			r, row := run(), v.selected.Get()
			if r.SetupSkippedReason != "setup-changed" {
				return "orca.yaml setup did not run (" + r.SetupSkippedReason + ")."
			}
			a := row.Automation
			if v.s.ArchivedRun == nil && r.AutomationID == a.ID && pinnedSetup(a) {
				id, hash, _ := latestSetupSkip(row)
				if r.ID == id && pendingSetupReview(row) {
					return ""
				}
				if r.ID != id || r.SetupSkippedContent != nil {
					hash = skippedHash(r.SetupSkippedContent)
				}
				if strings.EqualFold(hash, a.SetupTrustHash) {
					return "Setup did not run here. These commands have since been approved for later runs."
				}
				if r.ID != "" && r.ID == a.SetupReviewedRunID {
					return "Setup did not run here. The current setup has since been reviewed."
				}
			}
			return "This worktree’s orca.yaml commands differed from the approved setup."
		}, func(message string) {
			if message == "" {
				v.setupWarning()
				return
			}
			uikit.Alert("Setup skipped", v.p, uikit.AlertProps{Tone: uikit.ToneNeutral, Description: rx.Const(message)})
		})
	})
}
