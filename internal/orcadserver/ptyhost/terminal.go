package ptyhost

import (
	"context"
	"encoding/json"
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
	SessionID          string            `json:"sessionId"`
	IncarnationID      string            `json:"incarnationId"`
	State              string            `json:"state"`
	ShellState         string            `json:"shellState"`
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

type KillResult struct {
	Outcome string `json:"outcome,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (c *Client) CreateOrAttach(ctx context.Context, request CreateRequest) (CreateResult, error) {
	var result CreateResult
	err := c.Call(ctx, "createOrAttach", request, &result)
	return result, err
}

func (c *Client) ListSessions(ctx context.Context) (ListResult, error) {
	var result ListResult
	err := c.Call(ctx, "listSessions", struct{}{}, &result)
	return result, err
}

func (c *Client) Write(ctx context.Context, sessionID, data string) error {
	return c.Call(ctx, "write", struct {
		SessionID string `json:"sessionId"`
		Data      string `json:"data"`
	}{sessionID, data}, nil)
}

func (c *Client) Resize(ctx context.Context, sessionID string, cols, rows uint16) error {
	return c.Call(ctx, "resize", struct {
		SessionID string `json:"sessionId"`
		Cols      uint16 `json:"cols"`
		Rows      uint16 `json:"rows"`
	}{sessionID, cols, rows}, nil)
}

func (c *Client) Detach(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "detach", struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

func (c *Client) Kill(ctx context.Context, sessionID string) error {
	return c.Call(ctx, "kill", struct {
		SessionID string `json:"sessionId"`
	}{sessionID}, nil)
}

// KillFenced only kills the requested incarnation and can additionally refuse
// terminals that have an agent owner or another attached client.
func (c *Client) KillFenced(ctx context.Context, sessionID, incarnationID string, requireNoAgentOwner, requireUnattached bool) (KillResult, error) {
	var result KillResult
	err := c.Call(ctx, "kill", struct {
		SessionID           string `json:"sessionId"`
		IncarnationID       string `json:"expectedIncarnationId"`
		RequireNoAgentOwner bool   `json:"requireNoAgentOwner"`
		RequireUnattached   bool   `json:"requireUnattached"`
	}{sessionID, incarnationID, requireNoAgentOwner, requireUnattached}, &result)
	return result, err
}

func (c *Client) Snapshot(ctx context.Context, sessionID string, scrollbackRows int) (json.RawMessage, error) {
	var result struct {
		Snapshot json.RawMessage `json:"snapshot"`
	}
	err := c.Call(ctx, "getSnapshot", struct {
		SessionID      string `json:"sessionId"`
		ScrollbackRows int    `json:"scrollbackRows,omitempty"`
	}{sessionID, scrollbackRows}, &result)
	return result.Snapshot, err
}
