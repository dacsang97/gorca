package orcarpc

import (
	"context"
	"strings"

	"github.com/dacsang97/gorca/internal/orcaskills"
)

// DeveloperLogFile is one log `orca debug` can read.
type DeveloperLogFile struct {
	Name       string `json:"name"`
	About      string `json:"about,omitempty"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
}

// DeveloperStatus is Developer Mode and the debug skill of one Orcad profile.
type DeveloperStatus struct {
	DeveloperMode bool `json:"developerMode"`
	// Build is "production" for a packaged profile and "development" for `ns dev`.
	Build string             `json:"build"`
	Logs  []DeveloperLogFile `json:"logs,omitempty"`
	// DebugSkill is where the gorca-debug agent skill is installed.
	DebugSkill *orcaskills.Status `json:"debugSkill,omitempty"`
}

// DeveloperPatch changes Developer Mode settings. Nil fields stay unchanged.
type DeveloperPatch struct {
	DeveloperMode *bool `json:"developerMode,omitempty"`
	// DebugSkillInstalled installs or removes the gorca-debug agent skill.
	DebugSkillInstalled *bool `json:"debugSkillInstalled,omitempty"`
}

// DebugRPCMethods are the read-only runtime calls `orca debug rpc` may make,
// with what each returns. Orcad enforces this list; the CLI prints it as help.
var DebugRPCMethods = map[string]string{
	"status.get":           "Runtime status: version, host, terminal counts.",
	"gorca.tailnet.status": "Embedded Tailscale node state (this computer only).",
	"repo.list":            "Registered repositories.",
	"worktree.list":        "Worktrees of the registered repositories.",
	"folderWorkspace.list": "Folder workspaces.",
	"session.tabs.listAll": "Open workspace tabs of every worktree.",
	"session.tabs.list":    "Open tabs of one worktree; params {\"worktree\": \"<worktree id>\"}.",
	"terminal.list":        "Terminals and their handles; params {\"worktree\": \"<worktree id>\"} optional.",
	"terminal.read":        "Screen and scrollback of one terminal; params {\"terminal\": \"<handle>\", \"scrollbackRows\": 200}.",
	"agent.list":           "Running and recent coding agents.",
}

func isDeveloperOwnerMethod(method string) bool { return strings.HasPrefix(method, "gorca.developer.") }

// DeveloperStatus reads Developer Mode over the local owner socket.
func (c *LocalClient) DeveloperStatus(ctx context.Context) (*DeveloperStatus, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st DeveloperStatus
	if err := c.Call(ctx, "gorca.developer.status", map[string]any{}, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// ConfigureDeveloper applies patch over the local owner socket and returns the new status.
func (c *LocalClient) ConfigureDeveloper(ctx context.Context, patch DeveloperPatch) (*DeveloperStatus, error) {
	if c == nil {
		return nil, ErrOwnerLocalUnavailable
	}
	var st DeveloperStatus
	if err := c.Call(ctx, "gorca.developer.configure", patch, &st); err != nil {
		return nil, err
	}
	return &st, nil
}
