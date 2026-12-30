package orcarpc

import (
	"context"
	"errors"
)

// ChatTerminalFork identifies the exact opening and provider conversation being copied.
// Queue IDs, not prompt contents, bind a confirmation to the prompts the user saw.
type ChatTerminalFork struct {
	SessionID         string   `json:"sessionId"`
	WorktreeID        string   `json:"worktreeId"`
	TabID             string   `json:"tabId"`
	Agent             string   `json:"agent"`
	ProviderSessionID string   `json:"providerSessionId"`
	TranscriptID      string   `json:"transcriptId,omitempty"`
	Epoch             string   `json:"epoch"`
	Queue             []string `json:"queue"`
}

// TerminalForkPrefix only includes CLIs with a copy operation taking a provider ID.
func TerminalForkPrefix(agent string) string {
	switch agent {
	case "codex":
		return "codex fork "
	case "omp":
		return "omp --fork="
	case "pi":
		return "pi --fork "
	}
	return ""
}

func (c *Client) PrepareChatTerminalFork(ctx context.Context, source ChatTerminalFork) (*ChatTerminalFork, error) {
	var result struct {
		Fork *ChatTerminalFork `json:"terminalFork"`
	}
	if err := c.Call(ctx, "agentSession.history", map[string]any{"sessionId": source.SessionID, "terminalFork": true}, &result); err != nil {
		return nil, err
	}
	f := result.Fork
	if f == nil {
		return nil, errors.New("this host does not support terminal copies")
	}
	if source.TabID == "agent-session:"+source.SessionID && f.TabID == source.SessionID {
		source.TabID = source.SessionID
	}
	if f.SessionID != source.SessionID || f.WorktreeID != source.WorktreeID || f.Agent != source.Agent ||
		f.TabID != source.TabID || f.Epoch == "" || f.ProviderSessionID == "" ||
		source.ProviderSessionID != "" && f.ProviderSessionID != source.ProviderSessionID {
		return nil, errors.New("the source chat changed; open it again")
	}
	return f, nil
}

func (c *Client) ForkChatTerminal(ctx context.Context, source ChatTerminalFork) (*TerminalInfo, error) {
	return c.callTerminal(ctx, "terminal.create", map[string]any{"worktree": WorktreeSelector(source.WorktreeID), "terminalFork": source})
}
