package ptyhost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// CreateRequest describes a terminal creation or attachment. SessionID, Cols,
// and Rows are required by the native host.
type CreateRequest struct {
	SessionID                               string            `json:"sessionId"`
	Cols                                    uint16            `json:"cols"`
	Rows                                    uint16            `json:"rows"`
	CWD                                     string            `json:"cwd,omitempty"`
	Env                                     map[string]string `json:"env,omitempty"`
	EnvToDelete                             []string          `json:"envToDelete,omitempty"`
	Command                                 string            `json:"command,omitempty"`
	AttachOnly                              bool              `json:"attachOnly,omitempty"`
	ShellOverride                           string            `json:"shellOverride,omitempty"`
	TerminalShellArgs                       []string          `json:"terminalShellArgs,omitempty"`
	TerminalWindowsWSLDistro                string            `json:"terminalWindowsWslDistro,omitempty"`
	TerminalWindowsPowerShellImplementation string            `json:"terminalWindowsPowerShellImplementation,omitempty"`
	LaunchAgent                             string            `json:"launchAgent,omitempty"`
	HistorySeed                             string            `json:"historySeed,omitempty"`
	ResumeFrom                              *ResumeSource     `json:"resumeFrom,omitempty"`
}

// ResumeSource identifies a previous-host terminal, never a command or token.
type ResumeSource struct {
	Handle        string `json:"handle"`
	IncarnationID string `json:"incarnationId"`
}

type CreateResult struct {
	IsNew               bool            `json:"isNew"`
	Snapshot            json.RawMessage `json:"snapshot"`
	PID                 *uint32         `json:"pid"`
	PIDStartIdentity    string          `json:"pidStartIdentity,omitempty"`
	ShellState          string          `json:"shellState"`
	HistorySeeded       bool            `json:"historySeeded,omitempty"`
	LaunchAgent         string          `json:"launchAgent,omitempty"`
	LaunchNote          json.RawMessage `json:"launchNote"`
	WSLDistro           *string         `json:"wslDistro"`
	IncarnationID       string          `json:"incarnationId"`
	CWDReadableByDaemon bool            `json:"cwdReadableByDaemon"`
}

type Session struct {
	ForegroundProcess  string            `json:"foregroundProcess,omitempty"`
	FgPgid             int32             `json:"fgPgid,omitempty"`
	SessionID          string            `json:"sessionId"`
	IncarnationID      string            `json:"incarnationId"`
	State              string            `json:"state"`
	ShellState         string            `json:"shellState"`
	AtPrompt           bool              `json:"atPrompt,omitempty"`
	IsAlive            bool              `json:"isAlive"`
	TerminalHandle     string            `json:"terminalHandle,omitempty"`
	PaneKey            string            `json:"paneKey,omitempty"`
	WSLDistro          *string           `json:"wslDistro"`
	PID                *uint32           `json:"pid"`
	CWD                *string           `json:"cwd"`
	Cols               uint16            `json:"cols"`
	Rows               uint16            `json:"rows"`
	CreatedAt          uint64            `json:"createdAt"`
	LastTitle          string            `json:"lastTitle,omitempty"`
	AgentStatus        string            `json:"agentStatus,omitempty"`
	AgentSessionOwners []json.RawMessage `json:"agentSessionOwners"`
}

type ListResult struct {
	Sessions      []Session `json:"sessions"`
	LiveRelays    int       `json:"liveRelays"`
	RunningRelays int       `json:"runningRelays"`
}

// ExitCause is explicit PTY exit evidence, never inferred from an absent session.
type ExitCause struct {
	ExitCode *int `json:"exitCode"`
	Signal   *int `json:"signal"`
	Closed   bool `json:"closed,omitempty"`
}

type KillResult struct {
	Outcome string `json:"outcome,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (c *Client) CreateOrAttach(ctx context.Context, request CreateRequest) (CreateResult, error) {
	var result CreateResult
	owner := c.ForSession(request.SessionID)
	if owner != c {
		// An exit can race the attach. Never spawn on a draining worker.
		request.AttachOnly = true
	} else if c.managed != nil && !request.AttachOnly {
		return c.managed.create(ctx, request)
	}
	err := owner.Call(ctx, "createOrAttach", request, &result)
	return result, err
}

func (c *Client) ListSessions(ctx context.Context) (ListResult, error) {
	var result ListResult
	err := c.Call(ctx, "listSessions", struct{}{}, &result)
	if err != nil || c.draining == nil {
		return result, err
	}
	for _, old := range c.draining.hosts {
		if err := old.appendSessions(ctx, &result); err != nil {
			// Partial inventory would make the desktop recreate live panes.
			return ListResult{}, err
		}
	}
	return result, nil
}

func (c *Client) Write(ctx context.Context, sessionID, data string) error {
	return c.ForSession(sessionID).Call(ctx, "write", struct {
		SessionID string `json:"sessionId"`
		Data      string `json:"data"`
	}{sessionID, data}, nil)
}

func (c *Client) Resize(ctx context.Context, sessionID string, cols, rows uint16) error {
	return c.ForSession(sessionID).Call(ctx, "resize", struct {
		SessionID string `json:"sessionId"`
		Cols      uint16 `json:"cols"`
		Rows      uint16 `json:"rows"`
	}{sessionID, cols, rows}, nil)
}

func (c *Client) Detach(ctx context.Context, sessionID string) error {
	return c.ForSession(sessionID).Call(ctx, "detach", struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

func (c *Client) Kill(ctx context.Context, sessionID string) error {
	return c.ForSession(sessionID).Call(ctx, "kill", struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

// KillFenced only targets the requested incarnation and requests optional
// owner/viewer protection. Providers without those inventories may refuse it.
// A stock Rust host reports the kill request outcome, not verified process exit.
func (c *Client) KillFenced(ctx context.Context, sessionID, incarnationID string, requireNoAgentOwner, requireUnattached bool) (KillResult, error) {
	if strings.TrimSpace(incarnationID) == "" {
		return KillResult{}, errors.New("expectedIncarnationId is required for fenced kill")
	}
	var result KillResult
	request := struct {
		SessionID           string `json:"sessionId"`
		IncarnationID       string `json:"expectedIncarnationId"`
		RequireNoAgentOwner bool   `json:"requireNoAgentOwner"`
		RequireUnattached   bool   `json:"requireUnattached"`
	}{sessionID, incarnationID, requireNoAgentOwner, requireUnattached}
	method := "kill"
	if requireNoAgentOwner || requireUnattached {
		// Older Go workers silently ignored the guard flags on "kill".
		method = "killFenced"
	}
	c = c.ForSession(sessionID)
	err := c.Call(ctx, method, request, &result)
	var rpcErr *RPCError
	if method == "killFenced" && errors.As(err, &rpcErr) && rpcErr.Message == "Unsupported daemon request: killFenced" {
		// The stock Rust daemon identifies its unsupported method explicitly
		// and implements both guards on the original wire method.
		err = c.Call(ctx, "kill", request, &result)
	}
	// The stock Rust daemon uses different names for the same wire outcomes.
	switch result.Outcome {
	case "ended":
		result.Outcome = "killed"
	case "already_exited":
		result.Outcome = "already_gone"
	case "refused":
		result.Outcome = "skipped"
		if result.Reason == "replaced" {
			result.Reason = "incarnation_mismatch"
		}
	}
	return result, err
}

func (c *Client) Snapshot(ctx context.Context, sessionID string, scrollbackRows int) (json.RawMessage, error) {
	var result struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	err := c.ForSession(sessionID).Call(ctx, "getSnapshot", struct {
		SessionID      string `json:"sessionId"`
		ScrollbackRows int    `json:"scrollbackRows,omitempty"`
	}{sessionID, scrollbackRows}, &result)
	return result.Snapshot, err
}
