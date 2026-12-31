package orcarpc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type HostDescriptor struct {
	InstallationID string `json:"installationId"`
	MachineBinding string `json:"machineBinding,omitempty"`
}

type RemoteUpdateSupport struct {
	InstallMode string `json:"installMode"`
	Automatic   bool   `json:"automatic"`
	Reason      string `json:"reason"`
}

type StatusResult struct {
	RuntimeID                         string               `json:"runtimeId"`
	PID                               int                  `json:"pid,omitempty"`
	AppVersion                        string               `json:"appVersion,omitempty"`
	Version                           string               `json:"version,omitempty"`
	HostPlatform                      string               `json:"hostPlatform,omitempty"`
	TerminalWindowsShell              string               `json:"terminalWindowsShell,omitempty"`
	MachineName                       string               `json:"machineName,omitempty"`
	UserDataDir                       string               `json:"userDataPath,omitempty"`
	DeviceScope                       string               `json:"deviceScope,omitempty"`
	PairedDeviceID                    string               `json:"pairedDeviceId,omitempty"`
	HostDescriptor                    *HostDescriptor      `json:"hostDescriptor,omitempty"`
	RemoteUpdateSupport               *RemoteUpdateSupport `json:"remoteUpdateSupport,omitempty"`
	DesktopWindowStatus               string               `json:"desktopWindowStatus,omitempty"`
	FloatingWorkspaceEnabled          bool                 `json:"floatingWorkspaceEnabled"`
	RendererGraphEpoch                int                  `json:"rendererGraphEpoch"`
	GraphStatus                       string               `json:"graphStatus,omitempty"`
	AuthoritativeWindowID             int                  `json:"authoritativeWindowId"`
	LiveTabCount                      int                  `json:"liveTabCount"`
	LiveLeafCount                     int                  `json:"liveLeafCount"`
	RuntimeProtocolVersion            int                  `json:"runtimeProtocolVersion,omitempty"`
	ProtocolVersion                   int                  `json:"protocolVersion,omitempty"`
	MinCompatibleRuntimeClientVersion int                  `json:"minCompatibleRuntimeClientVersion,omitempty"`
	MinCompatibleMobileVersion        int                  `json:"minCompatibleMobileVersion,omitempty"`
	Capabilities                      []string             `json:"capabilities,omitempty"`
}

func (c *Client) StatusGet(ctx context.Context) (*StatusResult, error) {
	var res StatusResult
	if err := c.Call(ctx, "status.get", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type RepoInfo struct {
	WorktreeBaseRef            string `json:"worktreeBaseRef,omitempty"`
	ExternalWorktreeVisibility string `json:"externalWorktreeVisibility,omitempty"`
	BrowserProfileID           string `json:"browserProfileId,omitempty"`
	HiddenAt                   *int64 `json:"hiddenAt,omitempty"`
	ProjectGroupID             string `json:"projectGroupId,omitempty"`
	ProjectGroupOrder          int    `json:"projectGroupOrder,omitempty"`
	ID                         string `json:"id"`
	Name                       string `json:"name,omitempty"`
	DisplayName                string `json:"displayName"`
	Path                       string `json:"path"`
	Kind                       string `json:"kind,omitempty"`
	ExecutionHostID            string `json:"executionHostId,omitempty"`
	ConnectionID               string `json:"connectionId,omitempty"`
	HostLabel                  string `json:"hostLabel,omitempty"`
	// BadgeColor is Orca's persisted project color (#rrggbb), synced with the profile.
	BadgeColor string `json:"badgeColor,omitempty"`
}

func (r RepoInfo) Label() string {
	if r.DisplayName != "" {
		return r.DisplayName
	}
	if r.Name != "" {
		return r.Name
	}
	return r.Path
}

func (r RepoInfo) DerivedHostKind() string {
	return deriveHostKind(r.ExecutionHostID, r.ConnectionID, r.Path)
}

type WorkspaceProvenance struct {
	AutomationID string `json:"automationId,omitempty"`
	Kind         string `json:"kind"`
	DeviceID     string `json:"deviceId,omitempty"`
	CreatedAt    int64  `json:"createdAt,omitempty"`
}

// WorktreeBotOwner mirrors Orca's WorkspaceBotOwner stamp on bot-created or bot-adopted workspaces.
type WorktreeBotOwner struct {
	InstallationID      string `json:"installationId,omitempty"`
	BotID               string `json:"botId"`
	How                 string `json:"how,omitempty"`       // "created" | "handed-over"
	Placement           string `json:"placement,omitempty"` // "top-level" when explicitly unnested
	OriginChatSessionID string `json:"originChatSessionId,omitempty"`
	Released            bool   `json:"released,omitempty"`
}

// WorktreeParentRef identifies a parent on another installation. Its workspace
// key alone must never be resolved against the child's local catalog.
type WorktreeParentRef struct {
	InstallationID string `json:"installationId"`
	WorkspaceKey   string `json:"workspaceKey"`
	InstanceID     string `json:"instanceId"`
	BotOwned       bool   `json:"botOwned,omitempty"`
}

type WorktreeInfo struct {
	Comment              string               `json:"comment,omitempty"`
	PRState              string               `json:"prState,omitempty"`
	Head                 string               `json:"head,omitempty"`
	Sleeping             bool                 `json:"sleeping,omitempty"`
	CreatorProvenance    *WorkspaceProvenance `json:"creatorProvenance,omitempty"`
	CLIProvenance        *WorkspaceProvenance `json:"cliProvenance,omitempty"`
	AutomationProvenance *WorkspaceProvenance `json:"automationProvenance,omitempty"`
	BotOwner             *WorktreeBotOwner    `json:"botOwner,omitempty"`
	LastActivityAt       int64                `json:"lastActivityAt,omitempty"`
	WorkspaceStatus      string               `json:"workspaceStatus,omitempty"`
	ID                   string               `json:"id"`
	RepoID               string               `json:"repoId"`
	RepoName             string               `json:"repoName,omitempty"`
	Name                 string               `json:"name,omitempty"`
	DisplayName          string               `json:"displayName"`
	Branch               string               `json:"branch"`
	Path                 string               `json:"path"`
	HostID               string               `json:"hostId,omitempty"`
	HostKind             string               `json:"hostKind,omitempty"` // fallback if populated
	ParentWorktreeID     string               `json:"parentWorktreeId,omitempty"`
	CrossStoreParent     *WorktreeParentRef   `json:"crossStoreParent,omitempty"`
	IsMainWorktree       bool                 `json:"isMainWorktree"`
	Archived             bool                 `json:"archived,omitempty"`
	IsArchived           bool                 `json:"isArchived"`
	IsPinned             bool                 `json:"isPinned,omitempty"`
	CreatedByAutomation  bool                 `json:"createdByAutomation,omitempty"`
	AutomationID         string               `json:"automationId,omitempty"`
	Active               bool                 `json:"active,omitempty"`
	DiffComments         json.RawMessage      `json:"diffComments,omitempty"`
}

func (w WorktreeInfo) Label() string {
	if w.DisplayName != "" {
		return w.DisplayName
	}
	if w.Name != "" {
		return w.Name
	}
	if w.Branch != "" {
		return w.Branch
	}
	return w.Path
}

func (w WorktreeInfo) ArchivedFlag() bool {
	return w.Archived || w.IsArchived
}

func (w WorktreeInfo) DerivedHostKind() string {
	if w.HostKind != "" {
		return w.HostKind
	}
	return deriveHostKind(w.HostID, "", w.Path)
}

func deriveHostKind(hostID, connID, path string) string {
	if strings.HasPrefix(hostID, "ssh:") || connID != "" {
		return "ssh"
	}
	if strings.HasPrefix(hostID, "wsl:") || strings.HasPrefix(strings.ToLower(path), `\\wsl`) {
		return "wsl"
	}
	return "local"
}

// RepoAdd registers a local git repository or plain project folder with orcad.
// If auto-detection rejects a non-git directory, it retries with kind="folder".
func (c *Client) RepoAdd(ctx context.Context, path string) (*RepoInfo, error) {
	var wrapped struct {
		Repo RepoInfo `json:"repo"`
	}
	if err := c.Call(ctx, "repo.add", map[string]any{"path": path}, &wrapped); err != nil {
		// Retry as a plain folder workspace if the chosen directory is not a git repo.
		if err2 := c.Call(ctx, "repo.add", map[string]any{"path": path, "kind": "folder"}, &wrapped); err2 != nil {
			return nil, err
		}
	}
	return &wrapped.Repo, nil
}

// ThreadHome returns the workspace ID of the host's Home, the folder where a
// thread starts outside any project, creating it the first time.
func (c *Client) ThreadHome(ctx context.Context) (string, error) {
	var wrapped struct {
		Folder struct {
			ID string `json:"id"`
		} `json:"folder"`
	}
	if err := c.Call(ctx, "folderWorkspace.create", map[string]any{"projectGroupId": "orca:thread-home"}, &wrapped); err != nil {
		return "", err
	}
	if wrapped.Folder.ID == "" {
		return "", errors.New("the host did not return Home")
	}
	return "folder:" + wrapped.Folder.ID, nil
}

func (c *Client) RepoRemove(ctx context.Context, repoID string) error {
	return c.Call(ctx, "repo.rm", map[string]any{"repo": repoID}, nil)
}

// RepoSetBadgeColor stores a project's color in Orca's repos domain, the same
// field Orca's own color picker writes, so every machine sharing the profile sees it.
func (c *Client) RepoSetBadgeColor(ctx context.Context, repoID, color string) error {
	return c.Call(ctx, "repo.update", map[string]any{
		"repo":    "id:" + repoID,
		"updates": map[string]any{"badgeColor": color},
	}, nil)
}

func (c *Client) RepoList(ctx context.Context) ([]RepoInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "repo.list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []RepoInfo
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Repos []RepoInfo `json:"repos"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Repos, nil
}

func (c *Client) WorktreeList(ctx context.Context) ([]WorktreeInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "worktree.list", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var direct []WorktreeInfo
	if json.Unmarshal(raw, &direct) == nil && direct != nil {
		return direct, nil
	}
	var wrapped struct {
		Worktrees []WorktreeInfo `json:"worktrees"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, err
	}
	return wrapped.Worktrees, nil
}

func WorktreeSelector(worktreeID string) string {
	if worktreeID == "" {
		return ""
	}
	if len(worktreeID) >= 3 && worktreeID[:3] == "id:" {
		return worktreeID
	}
	if worktreeID[0] == '/' || worktreeID[0] == '\\' || (len(worktreeID) >= 2 && worktreeID[1] == ':') {
		return worktreeID
	}
	return "id:" + worktreeID
}

func (c *Client) WorktreeShow(ctx context.Context, worktreeID string) (*WorktreeInfo, error) {
	return c.callWorktree(ctx, "worktree.show", map[string]any{"worktree": WorktreeSelector(worktreeID)})
}

func (c *Client) callWorktree(ctx context.Context, method string, params any) (*WorktreeInfo, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, method, params, &raw); err != nil {
		return nil, err
	}
	var wrapped struct {
		Worktree *WorktreeInfo `json:"worktree"`
	}
	if json.Unmarshal(raw, &wrapped) == nil && wrapped.Worktree != nil && wrapped.Worktree.ID != "" {
		return wrapped.Worktree, nil
	}
	var res WorktreeInfo
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

const WorkspaceModeSharedFolder = "shared-folder"

// SharedFolderSpaceCapability indicates that worktree.create honors the shared-folder mode.
const SharedFolderSpaceCapability = "gorca.workspace.shared-folder.v1"

type WorktreeCreateParams struct {
	Repo               string `json:"repo"`
	Name               string `json:"name,omitempty"`
	BranchNameOverride string `json:"branchNameOverride,omitempty"`
	BaseBranch         string `json:"baseBranch,omitempty"`
	RepoHostID         string `json:"repoHostId,omitempty"`
	WorkspaceMode      string `json:"workspaceMode,omitempty"`
}

func (c *Client) WorktreeCreate(ctx context.Context, params WorktreeCreateParams) (*WorktreeInfo, error) {
	return c.callWorktree(ctx, "worktree.create", params)
}

// WorkspaceCreate creates a separate session in the project directory unless a Git worktree is requested.
func (c *Client) WorkspaceCreate(ctx context.Context, repoID, name, baseBranch string, gitWorktree bool) (*WorktreeInfo, error) {
	params := WorktreeCreateParams{Repo: "id:" + strings.TrimPrefix(repoID, "id:"), Name: name}
	if gitWorktree {
		params.BaseBranch = baseBranch
	} else {
		status, err := c.StatusGet(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(status.Capabilities, SharedFolderSpaceCapability) {
			return nil, errors.New("this runtime does not support shared-folder spaces")
		}
		params.WorkspaceMode = WorkspaceModeSharedFolder
	}
	return c.WorktreeCreate(ctx, params)
}

func (c *Client) WorktreeRemove(ctx context.Context, worktreeID string, force bool) error {
	return c.Call(ctx, "worktree.rm", map[string]any{"worktree": WorktreeSelector(worktreeID), "force": force}, nil)
}

// UpdateWorkspace applies a sidebar edit to the backing workspace record.
func (c *Client) UpdateWorkspace(ctx context.Context, id, field string, value any) error {
	switch field {
	case "isPinned", "isArchived", "workspaceStatus":
	default:
		return errors.New("unsupported workspace edit")
	}
	if folder, ok := strings.CutPrefix(strings.TrimPrefix(id, "id:"), "folder:"); ok {
		var result struct {
			Folder json.RawMessage `json:"folderWorkspace"`
		}
		if err := c.Call(ctx, "folderWorkspace.update", map[string]any{
			"folderWorkspaceId": folder, "requireUniqueId": true, "updates": map[string]any{field: value},
		}, &result); err != nil {
			return err
		}
		if len(result.Folder) == 0 || string(result.Folder) == "null" {
			return errors.New("folder workspace not found")
		}
		return nil
	}
	if field == "isArchived" {
		archived, ok := value.(bool)
		if !ok {
			return errors.New("invalid archive flag")
		}
		return c.WorktreeArchive(ctx, id, archived)
	}
	return c.Call(ctx, "worktree.set", map[string]any{"worktree": WorktreeSelector(id), field: value}, nil)
}

func (c *Client) WorktreeArchive(ctx context.Context, worktreeID string, archived bool) error {
	method := "worktree.archive"
	if !archived {
		method = "worktree.restore"
	}
	return c.Call(ctx, method, map[string]any{"worktree": WorktreeSelector(worktreeID)}, nil)
}

func (c *Client) WorktreeActivate(ctx context.Context, worktreeID string) error {
	return c.Call(ctx, "worktree.activate", map[string]any{"worktree": WorktreeSelector(worktreeID)}, nil)
}

// WorktreeSetDiffComments updates persistent inline review comments synced with Orca, CLI, and Mobile.
func (c *Client) WorktreeSetDiffComments(ctx context.Context, worktreeID string, diffComments any, base any) error {
	params := map[string]any{
		"worktree":     WorktreeSelector(worktreeID),
		"diffComments": diffComments,
	}
	if base != nil {
		params["diffCommentsBase"] = base
	}
	return c.Call(ctx, "worktree.set", params, nil)
}

func (c *Client) SubscribeClientEvents(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "runtime.clientEvents.subscribe", map[string]any{})
}

func (c *Client) SubscribeAllSessionTabs(ctx context.Context) (<-chan json.RawMessage, error) {
	return c.WS.Subscribe(ctx, "session.tabs.subscribeAll", map[string]any{})
}

type WSLDistro struct {
	Name    string `json:"name"`
	State   string `json:"state,omitempty"`
	Default bool   `json:"default,omitempty"`
	Version int    `json:"version,omitempty"`
}

func (c *Client) HostWSLListDistros(ctx context.Context) ([]WSLDistro, error) {
	var raw json.RawMessage
	if err := c.Call(ctx, "host.wsl.listDistros", map[string]any{}, &raw); err != nil {
		return nil, err
	}
	var names []string
	if json.Unmarshal(raw, &names) == nil && names != nil {
		out := make([]WSLDistro, 0, len(names))
		for _, n := range names {
			out = append(out, WSLDistro{Name: n, State: "available"})
		}
		return out, nil
	}
	var res struct {
		Distros []WSLDistro `json:"distros"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Distros, nil
}

// RenameWorkspace renames a sidebar Space as Orca's sidebar does. A worktree
// gets `worktree.set {worktree, displayName}`; a folder workspace
// (`folder:<id>`) gets `folderWorkspace.update` with the name, which also
// cancels a pending automatic rename from the first agent message. The name is
// trimmed; an empty name is refused.
func (c *Client) RenameWorkspace(ctx context.Context, worktreeID, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("name is required")
	}
	folderID, isFolder := strings.CutPrefix(strings.TrimPrefix(worktreeID, "id:"), "folder:")
	if !isFolder {
		return c.Call(ctx, "worktree.set", map[string]any{"worktree": WorktreeSelector(worktreeID), "displayName": name}, nil)
	}
	var out struct {
		FolderWorkspace json.RawMessage `json:"folderWorkspace"`
	}
	err := c.Call(ctx, "folderWorkspace.update", map[string]any{
		"folderWorkspaceId": folderID,
		// Twins on two hosts can share a folder id; refuse rather than rename both.
		"requireUniqueId": true,
		"updates": map[string]any{
			"name":                           name,
			"pendingFirstAgentMessageRename": false,
			"firstAgentMessageRenameError":   nil,
		},
	}, &out)
	var rpcErr *RPCError
	if errors.As(err, &rpcErr) && rpcErr.Code == "invalid_argument" && rpcErr.Message == "id is required" {
		// An older GOrca runtime knows only its own {id, name} shape.
		return c.Call(ctx, "folderWorkspace.update", map[string]any{"id": folderID, "name": name}, nil)
	}
	if err != nil {
		return err
	}
	if len(out.FolderWorkspace) == 0 || string(out.FolderWorkspace) == "null" {
		return errors.New("this workspace no longer exists")
	}
	return nil
}
