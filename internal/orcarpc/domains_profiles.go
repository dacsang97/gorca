package orcarpc

import "context"

type ProfileSummaryItem struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	Active       bool   `json:"active"`
	CreatedAt    int64  `json:"createdAt"`
	UpdatedAt    int64  `json:"updatedAt"`
	LastOpenedAt int64  `json:"lastOpenedAt"`
}

type ProfileListResult struct {
	ActiveProfileID   string `json:"activeProfileId"`
	MigrationRequired bool   `json:"migrationRequired"`
	MigrationError    string `json:"migrationError,omitempty"`
	// MigrationReason says why setup is waiting: one of the MigrationReason constants.
	MigrationReason string `json:"migrationReason,omitempty"`
	// ImportedFromOrca reports that the runtime moved the Orca profile in when it started.
	ImportedFromOrca bool                 `json:"importedFromOrca,omitempty"`
	Profiles         []ProfileSummaryItem `json:"profiles"`
}

// Reasons the default profile is still waiting for setup.
const (
	// MigrationReasonOrcaRunning: Orca is open and must quit before its pairings can move.
	MigrationReasonOrcaRunning = "orca_running"
	// MigrationReasonOrcaTerminalsBusy: Orca's terminal daemon still runs shells that must close.
	MigrationReasonOrcaTerminalsBusy = "orca_terminals_busy"
	// MigrationReasonChooseSource: more than one Orca data folder was found.
	MigrationReasonChooseSource = "choose_source"
	// MigrationReasonFailed: Orca's data could not be imported.
	MigrationReasonFailed = "failed"
)

type DiscoveredRootItem struct {
	Path      string `json:"path"`
	Source    string `json:"source"`
	HasIndex  bool   `json:"hasIndex"`
	HasLegacy bool   `json:"hasLegacy"`
}

type DiscoverRootsResult struct {
	Roots     []DiscoveredRootItem `json:"roots"`
	Ambiguous bool                 `json:"ambiguous"`
}

type ProfilePreviewEntry struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	Active          bool   `json:"active"`
	AuthorityKind   string `json:"authorityKind"`
	Revision        int64  `json:"revision"`
	RepoCount       int    `json:"repoCount"`
	FolderCount     int    `json:"folderCount"`
	WorktreeCount   int    `json:"worktreeCount"`
	BrowserTabCount int    `json:"browserTabCount"`
	Error           string `json:"error,omitempty"`
}

type LiveBlockerItem struct {
	Role   string `json:"role"`
	PID    int    `json:"pid"`
	Host   string `json:"host"`
	Source string `json:"source"`
}

type CredentialSummaryItem struct {
	HasOutgoingEnvironments bool `json:"hasOutgoingEnvironments"`
	HasHostIdentityKeypair  bool `json:"hasHostIdentityKeypair"`
	HasPairedDevices        bool `json:"hasPairedDevices"`
	HasAccountSession       bool `json:"hasAccountSession"`
}

type MigrationPreviewResult struct {
	SourceRoot         string                `json:"sourceRoot"`
	AmbiguousRoots     []DiscoveredRootItem  `json:"ambiguousRoots,omitempty"`
	ActiveProfileID    string                `json:"activeProfileId"`
	Profiles           []ProfilePreviewEntry `json:"profiles"`
	PendingMoveIntents int                   `json:"pendingMoveIntents"`
	LiveBlockers       []LiveBlockerItem     `json:"liveBlockers,omitempty"`
	Credentials        CredentialSummaryItem `json:"credentials"`
}

func (c *Client) ProfileList(ctx context.Context) (*ProfileListResult, error) {
	var res ProfileListResult
	if err := c.Call(ctx, "profile.list", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfileSetActive(ctx context.Context, profileID string) (*ProfileListResult, error) {
	var res ProfileListResult
	if err := c.Call(ctx, "profile.setActive", map[string]any{"profileId": profileID}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfileDiscoverRoots(ctx context.Context) (*DiscoverRootsResult, error) {
	var res DiscoverRootsResult
	if err := c.Call(ctx, "profile.discoverRoots", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfilePreviewImport(ctx context.Context, sourceRoot string) (*MigrationPreviewResult, error) {
	var res MigrationPreviewResult
	if err := c.Call(ctx, "profile.previewImport", map[string]any{"sourceRoot": sourceRoot}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfileRunImport(ctx context.Context, sourceRoot string) (*ProfileListResult, error) {
	return c.ProfileRunImportWithOptions(ctx, sourceRoot, false)
}

func (c *Client) ProfileRunImportWithOptions(ctx context.Context, sourceRoot string, confirmCutover bool) (*ProfileListResult, error) {
	var res ProfileListResult
	if err := c.Call(ctx, "profile.runImport", map[string]any{
		"sourceRoot":     sourceRoot,
		"confirmCutover": confirmCutover,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfileStartFresh(ctx context.Context) (*ProfileListResult, error) {
	var res ProfileListResult
	if err := c.Call(ctx, "profile.startFresh", nil, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

type QuitSourceOrcaResult struct {
	OK               bool   `json:"ok"`
	SourceRoot       string `json:"sourceRoot"`
	StoppedProcesses int    `json:"stoppedProcesses"`
	TerminalsOutcome string `json:"terminalsOutcome"`
}

func (c *Client) ProfileQuitSourceOrca(ctx context.Context, sourceRoot string, closeTerminals bool) (*QuitSourceOrcaResult, error) {
	var res QuitSourceOrcaResult
	if err := c.Call(ctx, "profile.quitSourceOrca", map[string]any{
		"sourceRoot":     sourceRoot,
		"closeTerminals": closeTerminals,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) ProfileRollbackCutover(ctx context.Context, sourceRoot string) error {
	return c.Call(ctx, "profile.rollbackCutover", map[string]any{"sourceRoot": sourceRoot}, nil)
}

func (c *Client) RemotesList(ctx context.Context) ([]SavedRemoteSummary, error) {
	var res struct {
		Remotes []SavedRemoteSummary `json:"remotes"`
	}
	if err := c.Call(ctx, "remotes.list", map[string]any{}, &res); err != nil {
		return nil, err
	}
	return res.Remotes, nil
}
