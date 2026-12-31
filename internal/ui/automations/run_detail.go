package automations

import (
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func runTimeRange(r orcarpc.AutomationRunItem, ago func(int64) string) string {
	stamp := func(ms int64) string {
		text := FormatTimestampFull(ms)
		if ms > 0 && time.Since(time.UnixMilli(ms)) < 14*24*time.Hour {
			text += " (" + ago(ms) + ")"
		}
		return text
	}
	slot := r.ScheduledFor
	if slot <= 0 {
		slot = r.CreatedAt
	}
	if r.OccurrenceCount > 1 {
		span := FormatTimestampFull(slot)
		if last := r.LastOccurrenceAt; last != nil && *last > slot {
			span += " – " + stamp(*last)
		}
		return fmt.Sprintf("%d occurrences · %s", r.OccurrenceCount, span)
	}
	if started := runLaunchTime(r); started != nil && r.ScheduledFor > 0 {
		if drift := *started - slot; drift >= 60_000 || drift <= -60_000 {
			return "Scheduled " + FormatTimestampFull(slot) + "  ·  Started " + stamp(*started)
		}
	}
	return stamp(slot)
}

// Older failed chat launches stamped dispatchedAt even if no session started.
// Skips have observation times, not launch times.
func runLaunchTime(r orcarpc.AutomationRunItem) *int64 {
	if strings.HasPrefix(r.Status, "skipped") {
		return nil
	}
	if r.LaunchedAt != nil {
		return r.LaunchedAt
	}
	switch r.Status {
	case "completed", "dispatched":
	case "dispatch_failed":
		if r.SessionKind == "chat" {
			if r.ChatSessionID == nil || *r.ChatSessionID == "" {
				return nil
			}
		} else if r.TerminalPaneKey == nil || *r.TerminalPaneKey == "" {
			return r.DispatchedAt
		}
	default:
		return nil
	}
	if r.DispatchedAt != nil {
		return r.DispatchedAt
	}
	return r.StartedAt
}

func hasSavedOutput(r orcarpc.AutomationRunItem) bool {
	return r.OutputSnapshot != nil && strings.TrimSpace(r.OutputSnapshot.Content) != ""
}

func runErrorText(r orcarpc.AutomationRunItem) string {
	if r.Error == nil {
		return ""
	}
	return strings.TrimSpace(*r.Error)
}

// Failed launches and credential prompts have their own notices. Don't print
// the failure as if it were agent output or lose a skipped run's explanation.
func runFallbackOutput(r orcarpc.AutomationRunItem) string {
	if IsActiveRunStatus(r.Status) {
		return ""
	}
	var reason, output string
	if strings.HasPrefix(r.Status, "skipped") && r.Status != "skipped_needs_interactive_auth" {
		reason = runErrorText(r)
	}
	if pc := r.PrecheckResult; pc != nil {
		output = strings.TrimSpace(pc.Stderr)
		if stdout := strings.TrimSpace(pc.Stdout); stdout != "" {
			if output != "" {
				output += "\n\n"
			}
			output += stdout
		}
		if output == "" && pc.Error != nil {
			output = strings.TrimSpace(*pc.Error)
		}
	}
	if output == "" {
		return reason
	}
	if r.Status == "skipped_unavailable" && reason != "" && !strings.Contains(output, reason) {
		return reason + "\n\n" + output
	}
	return output
}

func runProviderDetail(r orcarpc.AutomationRunItem, banner string) string {
	detail := strings.TrimSpace(r.ProviderDetail)
	for len(detail) >= len("Error:") && strings.EqualFold(detail[:len("Error:")], "Error:") {
		detail = strings.TrimSpace(detail[len("Error:"):])
	}
	needle := strings.TrimRight(strings.Join(strings.Fields(detail), " "), ". ")
	if needle == "" {
		return ""
	}
	shown := func(text string) bool {
		// Hidden Markdown comments don't make a provider error visible.
		var visible strings.Builder
		for {
			before, rest, ok := strings.Cut(text, "<!--")
			if !ok {
				break
			}
			visible.WriteString(before)
			visible.WriteByte(' ')
			_, text, _ = strings.Cut(rest, "-->")
		}
		if visible.Len() > 0 {
			visible.WriteString(text)
			text = visible.String()
		}
		return strings.Contains(text, needle) || strings.Contains(needle, " ") && strings.Contains(strings.Join(strings.Fields(text), " "), needle)
	}
	if shown(banner) || hasSavedOutput(r) && shown(r.OutputSnapshot.Content) ||
		r.PrecheckResult != nil && (shown(r.PrecheckResult.Stdout) || shown(r.PrecheckResult.Stderr)) {
		return ""
	}
	lower := strings.ToLower(detail)
	if strings.HasPrefix(lower, "api error") || strings.HasPrefix(lower, "error ") {
		return detail
	}
	return "Error: " + detail
}

func (v *view) runFailureNotice() {
	type notice struct {
		title, body, detail string
		tone                uikit.Tone
	}
	current := ui.NewMemo(func() notice {
		r := v.currentRun()
		body := runErrorText(r)
		switch r.Status {
		case "skipped_needs_interactive_auth":
			if body == "" {
				body = firstNonEmptyStr(v.selected.Get().MachineName, "This host") + " needs credentials to reconnect, so this run did not start."
			}
			return notice{"Sign-in required", body, "", uikit.ToneWarning}
		case "dispatch_failed":
			if r.ErrorCode == "runCancelled" {
				return notice{"Run cancelled", body, "", uikit.ToneNeutral}
			}
			if r.SessionKind == "chat" && body == "The bot's turn ended without finishing (failure)." {
				body = "The bot’s turn failed."
				if r.ProviderDetail == "" {
					body += " This run didn’t save the provider’s error. The original chat may contain more details."
				}
			}
			if body == "" {
				body = firstNonEmptyStr(r.ProviderDetail, "No failure reason was recorded.")
			}
			return notice{"Run failed", body, runProviderDetail(r, body), uikit.ToneDanger}
		}
		return notice{}
	})
	ui.DynamicOn(current.Get, func(n notice) {
		if n.title == "" {
			return
		}
		props := uikit.AlertProps{Tone: n.tone, Description: func() string { return current.Get().body }}
		if n.detail == "" {
			uikit.Alert(n.title, v.p, props)
			return
		}
		expanded := ui.NewSignal(false)
		props.Actions = func() {
			uikit.Button(func() string {
				if expanded.Get() {
					return "Hide details"
				}
				return "Details"
			}, v.p, uikit.ButtonProps{Size: theme.SizeSM, Variant: uikit.BtnDefault}).Key("provider-details").
				OnClick(func() { expanded.Set(!expanded.Peek()) })
		}
		ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
			uikit.Alert(n.title, v.p, props)
			ui.Show(expanded.Get, func() {
				ui.Text(n.detail).Style(style.Width(style.Fill), style.Padding(8, 12), style.FontSize(theme.FontSM), style.TextColor(v.p.TextSecondary)).Selectable()
			})
		})
	})
}
