package orcarpc

import (
	"context"
	"strings"
)

// DeveloperLogFile is one log the developer MCP server can read.
type DeveloperLogFile struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
}

// DeveloperStatus is Developer Mode and the local MCP debug server of one Orcad profile.
type DeveloperStatus struct {
	DeveloperMode bool `json:"developerMode"`
	// Build is "production" for a packaged profile and "development" for `ns dev`.
	Build          string `json:"build"`
	MCPEnabled     bool   `json:"mcpEnabled"`
	MCPPort        int    `json:"mcpPort"`
	MCPDefaultPort int    `json:"mcpDefaultPort"`
	MCPTailnet     bool   `json:"mcpTailnet"`
	MCPToken       string `json:"mcpToken,omitempty"`
	MCPListening   bool   `json:"mcpListening"`
	MCPLocalURL    string `json:"mcpLocalUrl,omitempty"`
	MCPError       string `json:"mcpError,omitempty"`
	// MCPTailnetURL is set while the MCP server also listens on the embedded Tailscale node.
	MCPTailnetURL   string             `json:"mcpTailnetUrl,omitempty"`
	MCPTailnetError string             `json:"mcpTailnetError,omitempty"`
	Logs            []DeveloperLogFile `json:"logs,omitempty"`
}

// DeveloperPatch changes Developer Mode settings. Nil fields stay unchanged.
type DeveloperPatch struct {
	DeveloperMode *bool `json:"developerMode,omitempty"`
	MCPEnabled    *bool `json:"mcpEnabled,omitempty"`
	// MCPPort 0 restores the build's default port.
	MCPPort     *int  `json:"mcpPort,omitempty"`
	MCPTailnet  *bool `json:"mcpTailnet,omitempty"`
	RotateToken bool  `json:"rotateToken,omitempty"`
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
