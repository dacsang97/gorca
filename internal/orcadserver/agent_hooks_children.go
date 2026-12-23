package orcadserver

import (
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
)

const maxPaneHookChildren = 64

type paneHookChild struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Label string `json:"label,omitempty"`
	Since int64  `json:"since"`
	// Started records lifecycle evidence for the child, so its stop event can be expected.
	Started bool `json:"started,omitempty"`
}

func (b *paneHookBinding) applyChildUpdate(ev agenthooks.EventRequest, sessionID string) (bool, bool, string) {
	root := agenthooks.SanitizeOpaqueID(firstNonempty(ev.ChildParentSessionID, sessionID), agenthooks.MaxOpaqueIDBytes)
	if root == "" || root != b.ActiveSessionID || ev.Provider != b.AgentType || !b.Active {
		return false, false, ""
	}
	id := agenthooks.SanitizeOpaqueID(ev.ChildID, agenthooks.MaxOpaqueIDBytes)
	if id == "" && ev.Provider == agenthooks.ProviderClaude && ev.ChildState == "idle" && ev.ChildTeammateName != "" {
		prefix := "a" + ev.ChildTeammateName + "-"
		for _, child := range b.Children {
			suffix, ok := strings.CutPrefix(child.ID, prefix)
			if !ok || suffix == "" || strings.Contains(suffix, "-") {
				continue
			}
			if id != "" {
				return false, false, "" // Names alone cannot resolve an ambiguous replacement.
			}
			id = child.ID
		}
	}
	if id == "" {
		return false, false, ""
	}
	index := slices.IndexFunc(b.Children, func(child paneHookChild) bool { return child.ID == id })
	started := !ev.ChildToolActivity || (index >= 0 && b.Children[index].Started)
	state := ev.ChildState
	if !started && state == "working" {
		// Claude's built-in helpers (web-fetch) send tool hooks but no SubagentStart or
		// SubagentStop, so a working row would never clear. List them only while they wait
		// for the user.
		state = "done"
	}
	switch state {
	case "done":
		if index < 0 {
			return false, false, ""
		}
		b.Children = slices.Delete(slices.Clone(b.Children), index, index+1)
	case "working", "waiting", "idle":
		if ev.ChildState == "idle" && index < 0 {
			return false, false, ""
		}
		label := agenthooks.TruncateUTF8(strings.Join(strings.Fields(ev.ChildLabel), " "), agenthooks.MaxToolNameBytes)
		child := paneHookChild{ID: id, State: ev.ChildState, Label: label, Since: time.Now().UnixMilli(), Started: started}
		if index < 0 {
			if len(b.Children) == maxPaneHookChildren {
				return false, false, ""
			}
			b.Children = append(slices.Clone(b.Children), child)
		} else {
			prev := b.Children[index]
			if label == "" {
				child.Label = prev.Label
			}
			if child.State == prev.State {
				child.Since = prev.Since
				if child.Label == prev.Label && child.Started == prev.Started {
					return false, false, ""
				}
			}
			b.Children = slices.Clone(b.Children)
			b.Children[index] = child
		}
	default:
		return false, false, ""
	}
	if b.State == "done" && b.ChildCompletionPending && !b.hasOpenChildren() {
		b.StateStartedAtMS = time.Now().UnixMilli()
		b.ChildCompletionPending = false
		return true, true, "done"
	}
	return true, true, ""
}

// dropUnstartedChildren forgets Claude helpers that no stop event will ever clear, such as a
// web-fetch whose permission request was denied. It reports whether any row was removed.
func (b *paneHookBinding) dropUnstartedChildren() bool {
	kept := slices.DeleteFunc(slices.Clone(b.Children), func(child paneHookChild) bool { return !child.Started })
	if len(kept) == len(b.Children) {
		return false
	}
	b.Children = kept
	return true
}

func (b *paneHookBinding) hasOpenChildren() bool {
	return slices.ContainsFunc(b.Children, func(child paneHookChild) bool {
		return child.State == "working" || child.State == "waiting"
	})
}
