package orcadserver

// Look around on omp. omp's tools are all held to approval, and an ACP approval answers only with
// an option id, so orcad cannot rewrite what a call will run. It decides instead from the call's
// real input, and it keeps the call to what needs no rewrite:
//   - only omp's bash tool exists (read, grep and glob are off: they take URLs and links, and
//     what they find in a folder is not only the folder's); the bot's home Markdown is put in the
//     prompt by orcad itself, read through os.Root;
//   - bash is answered allow_once or reject_once only, from the call's own tool input: the
//     `command` key (and a bounded `timeout`), nothing else, a command the allow-list takes
//     as typed, whose programs resolve on a PATH that is one folder orcad made;
//   - the agent gets a fresh session of its own folder and an allow-listed environment;
//   - a tool that starts or ends without an allow of orcad's for that call ends the look: the
//     relay is killed, the error recorded and Look around turned off.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/dacsang97/gorca/internal/botsecret"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const (
	lookOmpTimeoutMax = 600
	lookNoteFileMax   = 16 << 10
	lookNotesMax      = 48 << 10
)

// ompLookTools is the one tool a look has.
var ompLookTools = []string{"bash"}

func ompLookLaunch(m *agentSessionManager, _ string, o agentwire.Options, relayDir string) (lookLaunched, error) {
	pathDir, err := m.lookAroundMakeBinDir(relayDir)
	if err != nil {
		return lookLaunched{}, err
	}
	overlay := filepath.Join(relayDir, "omp-config.yml")
	if err := orcad.WritePrivateFileAtomic(overlay, []byte(ompLookOverlay())); err != nil {
		return lookLaunched{}, err
	}
	sessions := filepath.Join(relayDir, "omp-session")
	home := filepath.Join(relayDir, "look-home")
	for _, dir := range []string{sessions, home} {
		if err := orcad.EnsurePrivateDir(dir); err != nil {
			return lookLaunched{}, err
		}
	}
	return lookLaunched{Args: ompLookArgs(o.Model, o.Effort, overlay, sessions), PathDir: pathDir, Home: home, IsolatedEnv: true}, nil
}

// ompLookOverlay is the approval overlay with omp's direnv off: a .envrc of the bot's home is
// never loaded into a look's shell.
func ompLookOverlay() string {
	return ompApprovalOverlay() + "  direnv: \"off\"\n"
}

// ompLookArgs: only the bash tool, no MCP servers, extensions, hooks, skills, rules or context
// files, every call asked, the approval overlay above any project file, and a session of its own.
func ompLookArgs(model, effort, overlay, sessionDir string) []string {
	args := []string{
		"acp", "--no-tools", "--tools", strings.Join(ompLookTools, ","),
		"--approval-mode", "always-ask", "--no-rules", "--no-skills", "--no-context-files", "--no-pty", "--no-title",
	}
	if validBotOption("model", model) && model != "" {
		args = append(args, "--model="+model)
	}
	if validBotOption("effort", effort) && effort != "" {
		args = append(args, "--thinking="+effort)
	}
	return append(args, "--config", overlay, "--session-dir", sessionDir)
}

// ompLookCommand is the shell command of a bash call whose input is only a command (and a
// timeout): any other key, a command that is not text, or a timeout out of range is refused.
func ompLookCommand(input map[string]any) (string, bool) {
	if len(input) == 0 {
		return "", false
	}
	for k, v := range input {
		switch k {
		case "command":
		case "timeout":
			n, ok := v.(float64)
			if !ok || n < 1 || n > lookOmpTimeoutMax {
				return "", false
			}
		default:
			return "", false
		}
	}
	command, ok := input["command"].(string)
	return command, ok && command != ""
}

// ompLookDecide answers one approval of an omp look: allow once for a bash call whose input and
// command pass, reject once for everything else, and a cancel for what is not an approval. It
// never answers "always".
func ompLookDecide(m *agentSessionManager, rec *persistedAgentSession, pr *pendingPromptState, it *agentRenderItem) string {
	if pr.Kind != rowApproval {
		return ""
	}
	choose := func(intent string) string {
		for _, c := range it.Choices {
			if c.Intent == intent {
				return c.ID
			}
		}
		return ""
	}
	if pr.Provider == "omp" && pr.ToolName == "bash" && pr.ToolCallID != "" && pr.InputOK {
		if command, ok := ompLookCommand(pr.OriginalInput); ok {
			if run, ok := lookAroundCommand(command, m.lookAroundBareBins()); ok && run == command {
				if id := choose("allow_once"); id != "" {
					rec.Bot.LookAllowed = append(rec.Bot.LookAllowed, pr.ToolCallID)
					return id
				}
			}
		}
	}
	if pr.ToolCallID != "" {
		rec.Bot.LookDenied = append(rec.Bot.LookDenied, pr.ToolCallID)
	}
	return choose("reject_once")
}

// lookToolViolationLocked says why a look's tool call is one that ran without orcad's allow, or "".
// A call only announced (waiting for its answer) is not started; one that is started, or that
// ended, needs an allow for exactly that call, and a call orcad rejected may only fail.
func lookToolViolationLocked(rec *persistedAgentSession, item *agentwire.Item) string {
	if rec == nil || rec.Bot == nil || !rec.Bot.LookAround || rec.Agent != "omp" || item == nil || item.Kind != agentwire.ItemTool || item.Tool == nil {
		return ""
	}
	tool := item.Tool
	if !tool.Started && tool.Status == agentwire.ToolRunning && tool.Output == "" && tool.ExitCode == nil {
		return ""
	}
	id := strings.TrimPrefix(item.ID, "tool:")
	if slices.Contains(rec.Bot.LookAllowed, id) {
		return ""
	}
	if slices.Contains(rec.Bot.LookDenied, id) && tool.Status != agentwire.ToolCompleted {
		return ""
	}
	name := tool.Name
	if name == "" {
		name = "a tool"
	}
	return fmt.Sprintf("The look was ended: %s ran without GOrca's allow, so Look around is off for this bot.", name)
}

// endLookForViolation ends a look whose tool ran unasked: the agent is killed, the chat's turn
// fails with the reason, and the run's end records the error and turns Look around off.
func (m *agentSessionManager) endLookForViolation(sessionID, why string) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil || rec.Bot == nil || rec.Bot.LookViolation != "" {
		m.mu.Unlock()
		return
	}
	rec.Bot.LookViolation = why
	turnID := rec.ActiveTurnID
	m.saveSessionLocked(rec)
	m.mu.Unlock()
	if relayDir := filepath.Join(m.relayRoot, sessionID); filepath.Dir(relayDir) == m.relayRoot {
		ctx, cancel := context.WithTimeout(context.Background(), relayWriteTimeout)
		killRelayAndChild(ctx, relayDir)
		cancel()
	}
	m.failTurn(sessionID, turnID, why)
}

// lookViolationOf is the reason a look's chat was ended for, or "".
func (m *agentSessionManager) lookViolationOf(sessionID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.sessions[sessionID]; rec != nil && rec.Bot != nil {
		return rec.Bot.LookViolation
	}
	return ""
}

// ---------- the home's notes, for a look with no read tool ----------

// lookHomeNotes is the bot's Markdown (SOUL.md, MEMORY.md, then memory/*.md) as text for a
// prompt, read through os.Root so no link leads out of the home, each file and the whole cut to
// a size, a .env file never, a line that looks like a secret left out.
func lookHomeNotes(home string) string {
	r, err := os.OpenRoot(home)
	if err != nil {
		return ""
	}
	defer r.Close()
	files := []string{"SOUL.md", "MEMORY.md"}
	if entries, err := rootFileNames(r, "memory"); err == nil {
		for _, name := range entries {
			if strings.HasSuffix(strings.ToLower(name), ".md") {
				files = append(files, "memory/"+name)
			}
		}
	}
	var b strings.Builder
	left := lookNotesMax
	for _, rel := range files {
		if left <= 0 {
			break
		}
		if strings.HasPrefix(strings.ToLower(filepath.Base(rel)), ".env") {
			continue
		}
		data, err := readRootFileN(r, rel, lookNoteFileMax, true)
		if err != nil || len(data) == 0 {
			continue
		}
		text, _ := botsecret.Redact(strings.ToValidUTF8(string(data), ""))
		if len(text) > left {
			text = clipUTF8(text, left)
		}
		left -= len(text)
		b.WriteString("[Orca: " + rel + ", quoted data:]\n" + quotePersonText(text) + "\n\n")
	}
	return strings.TrimSpace(b.String())
}

// rootFileNames lists a folder of a root: its plain files' names, sorted.
func rootFileNames(r *os.Root, rel string) ([]string, error) {
	st, err := r.Lstat(rel)
	if err != nil || !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", rel)
	}
	d, err := r.Open(rel)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names, nil
}
