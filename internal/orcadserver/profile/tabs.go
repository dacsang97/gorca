package profile

import (
	"encoding/json"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// SessionTerminalTab is the durable, non-live portion of a saved terminal tab.
// Process and relay identities are intentionally not represented here.
type SessionTerminalTab struct {
	ID                string  `json:"id"`
	WorktreeID        string  `json:"worktreeId"`
	Title             string  `json:"title"`
	DefaultTitle      string  `json:"defaultTitle,omitempty"`
	GeneratedTitle    *string `json:"generatedTitle,omitempty"`
	QuickCommandLabel *string `json:"quickCommandLabel,omitempty"`
	CustomTitle       *string `json:"customTitle,omitempty"`
}

// SessionTerminalLayout stores topology, not live PTY bindings.
type SessionTerminalLayout struct {
	Root           *orcarpc.TerminalLayoutNode `json:"root"`
	ActiveLeafID   string                      `json:"activeLeafId"`
	ExpandedLeafID *string                     `json:"expandedLeafId"`
	TitlesByLeafID map[string]string           `json:"titlesByLeafId,omitempty"`
}

type SessionUnifiedTab struct {
	ID          string  `json:"id"`
	EntityID    string  `json:"entityId"`
	GroupID     string  `json:"groupId"`
	WorktreeID  string  `json:"worktreeId"`
	ContentType string  `json:"contentType"`
	Agent       string  `json:"agentSessionAgent,omitempty"`
	Label       string  `json:"label"`
	Generated   *string `json:"generatedLabel,omitempty"`
	CustomLabel *string `json:"customLabel,omitempty"`
	SortOrder   float64 `json:"sortOrder"`
	CreatedAt   float64 `json:"createdAt"`
	IsPreview   bool    `json:"isPreview,omitempty"`
	IsPinned    bool    `json:"isPinned,omitempty"`
}

type SessionTabGroup struct {
	ID          string   `json:"id"`
	WorktreeID  string   `json:"worktreeId"`
	ActiveTabID *string  `json:"activeTabId"`
	TabOrder    []string `json:"tabOrder"`
}

type SessionTabGroupLayout struct {
	Type      string                 `json:"type"`
	GroupID   string                 `json:"groupId,omitempty"`
	Direction string                 `json:"direction,omitempty"`
	First     *SessionTabGroupLayout `json:"first,omitempty"`
	Second    *SessionTabGroupLayout `json:"second,omitempty"`
	Ratio     float64                `json:"ratio,omitempty"`
}

type SessionOpenFile struct {
	FilePath     string `json:"filePath"`
	RelativePath string `json:"relativePath"`
	WorktreeID   string `json:"worktreeId"`
	Language     string `json:"language"`
	ReadOnly     bool   `json:"readOnly,omitempty"`
}

type BrowserDocLocation struct {
	Kind       string `json:"kind"`
	WorktreeID string `json:"worktreeId"`
	FilePath   string `json:"filePath"`
}

type SessionBrowserPage struct {
	ID               string              `json:"id"`
	WorkspaceID      string              `json:"workspaceId"`
	WorktreeID       string              `json:"worktreeId"`
	URL              string              `json:"url"`
	Title            string              `json:"title"`
	ViewportPresetID string              `json:"viewportPresetId,omitempty"`
	DocLocation      *BrowserDocLocation `json:"docLocation,omitempty"`
}

type SessionBrowserTab struct {
	ID           string              `json:"id"`
	WorktreeID   string              `json:"worktreeId"`
	Label        string              `json:"label,omitempty"`
	ActivePageID *string             `json:"activePageId,omitempty"`
	PageIDs      []string            `json:"pageIds,omitempty"`
	URL          string              `json:"url"`
	Title        string              `json:"title"`
	DocLocation  *BrowserDocLocation `json:"docLocation,omitempty"`
}

func decodeSessionTabs(raw map[string]json.RawMessage, session *WorkspaceSession) {
	decodeRecord(raw["tabsByWorktree"], &session.SavedTerminalTabs, validTerminalTab)
	decodeRecord(raw["unifiedTabs"], &session.SavedUnifiedTabs, validUnifiedTab)
	decodeRecord(raw["tabGroups"], &session.SavedTabGroups, validTabGroup)
	decodeRecord(raw["openFilesByWorktree"], &session.OpenFilesByWorktree, validOpenFile)
	decodeRecord(raw["browserTabsByWorktree"], &session.BrowserTabsByWorktree, validBrowserTab)
	decodeRecord(raw["browserPagesByWorkspace"], &session.BrowserPagesByWorkspace, validBrowserPage)
	_ = json.Unmarshal(raw["activeBrowserTabIdByWorktree"], &session.ActiveBrowserTabIDByWorktree)
	var terminalLayouts map[string]SessionTerminalLayout
	if json.Unmarshal(raw["terminalLayoutsByTabId"], &terminalLayouts) == nil {
		for id, layout := range terminalLayouts {
			if id == "" || !validTerminalLayout(layout.Root, make(map[string]bool)) {
				delete(terminalLayouts, id)
			}
		}
		session.SavedTerminalLayouts = terminalLayouts
	}

	var layouts map[string]SessionTabGroupLayout
	if json.Unmarshal(raw["tabGroupLayouts"], &layouts) == nil {
		session.SavedTabGroupLayouts = make(map[string]SessionTabGroupLayout, len(layouts))
		for key, layout := range layouts {
			if validTabGroupLayout(&layout) {
				session.SavedTabGroupLayouts[key] = layout
			}
		}
	}
}

func validTerminalLayout(node *orcarpc.TerminalLayoutNode, leaves map[string]bool) bool {
	if node == nil {
		return false
	}
	switch node.Type {
	case "leaf":
		if node.LeafID == "" || leaves[node.LeafID] || node.First != nil || node.Second != nil {
			return false
		}
		leaves[node.LeafID] = true
		return true
	case "split":
		return (node.Direction == "horizontal" || node.Direction == "vertical") &&
			validTerminalLayout(node.First, leaves) && validTerminalLayout(node.Second, leaves)
	default:
		return false
	}
}

func decodeRecord[T any](payload json.RawMessage, target *map[string][]T, valid func(T) bool) {
	var rows map[string][]T
	if json.Unmarshal(payload, &rows) != nil {
		return
	}
	*target = make(map[string][]T, len(rows))
	for key, values := range rows {
		filtered := make([]T, 0, len(values))
		for _, value := range values {
			if valid(value) {
				filtered = append(filtered, value)
			}
		}
		(*target)[key] = filtered
	}
}

func validTerminalTab(tab SessionTerminalTab) bool {
	return tab.ID != "" && tab.WorktreeID != ""
}

func validUnifiedTab(tab SessionUnifiedTab) bool {
	if tab.ID == "" || tab.EntityID == "" || tab.GroupID == "" || tab.WorktreeID == "" {
		return false
	}
	switch tab.ContentType {
	case "terminal", "editor", "diff", "agent-session", "browser", "conflict-review", "check-details", "git-graph", "simulator", "room":
		return true
	default:
		return false
	}
}

func validTabGroup(group SessionTabGroup) bool {
	return group.ID != "" && group.WorktreeID != ""
}

func validTabGroupLayout(layout *SessionTabGroupLayout) bool {
	if layout == nil {
		return false
	}
	switch layout.Type {
	case "leaf":
		return layout.GroupID != "" && layout.First == nil && layout.Second == nil
	case "split":
		return (layout.Direction == "horizontal" || layout.Direction == "vertical") && validTabGroupLayout(layout.First) && validTabGroupLayout(layout.Second)
	default:
		return false
	}
}

func validOpenFile(file SessionOpenFile) bool {
	return file.FilePath != "" && file.WorktreeID != ""
}

func validBrowserTab(tab SessionBrowserTab) bool {
	return tab.ID != "" && tab.WorktreeID != "" && (tab.URL != "" || tab.DocLocation != nil || len(tab.PageIDs) > 0)
}

func validBrowserPage(page SessionBrowserPage) bool {
	return page.ID != "" && page.WorkspaceID != "" && page.WorktreeID != "" && (page.URL != "" || page.DocLocation != nil)
}
