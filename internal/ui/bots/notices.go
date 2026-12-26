package bots

import (
	"cmp"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/uikit"
)

// ActionNotice is a structured, human-readable presentation of a bot RPC refusal or error.
type ActionNotice struct {
	Title       string
	Description string
	Toast       string
	Tone        uikit.Tone
	OwnerLocked bool
}

// Short returns a concise one-line summary suitable for compact bars or toasts.
func (n ActionNotice) Short() string {
	if n.Toast != "" {
		return n.Toast
	}
	if n.Title != "" && n.Description != "" {
		return n.Title + " — " + n.Description
	}
	return cmp.Or(n.Title, n.Description)
}

func botHostLabel(b *Bot) string {
	if b == nil || b.MachineID == "" {
		return ""
	}
	return cmp.Or(strings.TrimSpace(b.MachineName), "that computer")
}

// PermissionLockNotice returns the proactive read-only explanation shown in the composer's
// permission menu and Bot Settings -> Permissions when this connection lacks owner-app authority
// (for example, an older remote gorcad before paired-desktop permission parity, or an uninstalled local build).
func PermissionLockNotice(b Bot) (title, detail string) {
	if host := botHostLabel(&b); host != "" {
		return "Managed on " + host,
			"Update GOrca on " + host + " to change permissions from this computer, or change them in GOrca on " + host + " or on your paired phone."
	}
	return "Owner confirmation required",
		"Install GOrca in Applications or use your paired phone to change bot permissions."
}

// IsOwnerAppRefusal reports whether an RPC error message indicates that the connection is not
// recognized as an owner-confirmed app (grant "owner-app", local desktop, or paired phone).
func IsOwnerAppRefusal(raw string) bool {
	code, body := splitWireRPCError(raw)
	lower := strings.ToLower(body)
	if !strings.Contains(lower, "only the owner") {
		return false
	}
	return code == "" || code == "forbidden"
}

// FormatActionProblem turns raw RPC / transport errors (including legacy double-prefixed
// "orca rpc error [forbidden]: Only the owner...") into clean, Orca-style human copy.
func FormatActionProblem(b *Bot, what, raw string) ActionNotice {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ActionNotice{}
	}
	code, body := splitWireRPCError(raw)
	body = cleanOwnerGuidanceStutter(body)
	lower := strings.ToLower(body)
	host := botHostLabel(b)

	if (code == "forbidden" || code == "") && strings.Contains(lower, "only the owner") {
		permRelated := strings.Contains(lower, "permission") || strings.Contains(strings.ToLower(what), "permission")
		if permRelated {
			if host != "" {
				return ActionNotice{
					Title:       "Can’t change permissions on " + host + " from this connection",
					Description: "Change permissions in GOrca on " + host + " or on your paired phone. To allow this computer, pair " + host + " again from GOrca and confirm the prompt.",
					Toast:       "Change permissions on " + host + " or a paired phone, or re-pair " + host + " to approve this computer.",
					Tone:        uikit.ToneWarning,
					OwnerLocked: true,
				}
			}
			desc := "Change permissions in the GOrca app installed in Applications on this computer, or on your paired phone."
			if strings.Contains(lower, "not one gorca recognises") {
				desc = "Install GOrca in Applications on this computer, or change permissions from your paired phone."
			}
			return ActionNotice{
				Title:       "Only the owner can change bot permissions",
				Description: desc,
				Toast:       "Only the owner can change bot permissions — use GOrca in Applications or your paired phone.",
				Tone:        uikit.ToneWarning,
				OwnerLocked: true,
			}
		}
		if host != "" {
			return ActionNotice{
				Title:       "Owner confirmation required on " + host,
				Description: "Run this action in GOrca on " + host + " or on your paired phone, or pair " + host + " again from GOrca to approve this computer.",
				Toast:       "Owner confirmation required — use GOrca on " + host + ", your paired phone, or re-pair " + host + ".",
				Tone:        uikit.ToneWarning,
				OwnerLocked: true,
			}
		}
		return ActionNotice{
			Title:       "Owner confirmation required",
			Description: capitalizeSentence(body),
			Toast:       capitalizeSentence(firstSentence(body)),
			Tone:        uikit.ToneWarning,
			OwnerLocked: true,
		}
	}

	if code == "not_confirmed" {
		title := "Confirmation canceled"
		if what != "" {
			title = what + " canceled"
		}
		return ActionNotice{
			Title:       title,
			Description: capitalizeSentence(body),
			Toast:       title + ".",
			Tone:        uikit.ToneInfo,
		}
	}

	clean := capitalizeSentence(body)
	title := "Couldn’t complete action"
	if what != "" {
		title = what + " failed"
	}
	// Short single-clause errors fit directly as the alert title without redundant body text.
	if len(clean) <= 84 && !strings.Contains(clean, ". ") {
		toast := clean
		if what != "" && !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(what)) {
			toast = what + " failed: " + clean
		}
		return ActionNotice{
			Title: clean,
			Toast: toast,
			Tone:  uikit.ToneDanger,
		}
	}
	toast := title + ": " + firstSentence(clean)
	return ActionNotice{
		Title:       title,
		Description: clean,
		Toast:       toast,
		Tone:        uikit.ToneDanger,
	}
}

func splitWireRPCError(raw string) (code, msg string) {
	s := strings.TrimSpace(raw)
	const prefix = "orca rpc error ["
	for strings.HasPrefix(strings.ToLower(s), prefix) {
		rest := s[len(prefix):]
		idx := strings.Index(rest, "]:")
		if idx < 0 {
			break
		}
		if code == "" {
			code = strings.TrimSpace(rest[:idx])
		}
		s = strings.TrimSpace(rest[idx+2:])
	}
	return code, s
}

func cleanOwnerGuidanceStutter(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "Only the owner changes a bot's permissions: Only the owner does this: ", "Only the owner changes a bot's permissions: ")
	s = strings.ReplaceAll(s, "Only the owner changes a bot's permissions: Only the owner does this, and ", "Only the owner changes a bot's permissions: ")
	return s
}

func capitalizeSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 'a' - 'A'
	}
	return string(r)
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, ". "); idx >= 0 {
		return s[:idx+1]
	}
	return s
}
