package orcadserver

// Look around, per agent. A look runs only on an agent that declares how it is launched read-only
// and how orcad answers each of its approvals; any other agent declares why it cannot. Every entry
// of botAgents must have one (TestEveryBotAgentDeclaresItsLookAround), so a new agent cannot be
// added without either.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// lookLaunched is what a look's agent is started with.
type lookLaunched struct {
	Args []string
	// PathDir, with IsolatedEnv: the one folder on the agent's PATH (orcad made it; it holds only
	// the programs a look may run) and the agent gets an allow-listed environment.
	PathDir     string
	Home        string // the empty HOME of an isolated environment
	IsolatedEnv bool
}

type lookAgent struct {
	// launch builds the agent's read-only launch; nil when the agent cannot look.
	launch func(m *agentSessionManager, binPath string, o agentwire.Options, relayDir string) (lookLaunched, error)
	// decide answers one approval of a look: the option to choose, or "" to cancel the prompt.
	decide func(m *agentSessionManager, rec *persistedAgentSession, pr *pendingPromptState, it *agentRenderItem) string
	// check says why the agent cannot look right now (its version has not passed the live
	// read-only test), or "".
	check func(m *agentSessionManager) string
	// why is shown, and recorded, where the agent cannot look.
	why string
}

var lookAgents = map[string]lookAgent{
	"claude": {launch: claudeLookLaunch, decide: claudeLookDecide},
	"omp":    {launch: ompLookLaunch, decide: ompLookDecide, check: ompLookCheck},
	"codex": {why: "Codex can't look around yet: its read-only mode can't switch off your MCP servers, apps and plugins, " +
		"its shell commands don't go through GOrca's read check, and it has no way to keep secret folders unread."},
	"antigravity": {why: "Antigravity can't look around yet: its ACP launch has not passed GOrca's isolated read-only shell and MCP check."},
	"pi":          {why: "Pi can't look around: Pi runs tools without approval prompts, so GOrca cannot enforce read-only command checks."},
}

// lookAgentWhy is "" when Look around can run on agent now, else the reason it cannot.
func (m *agentSessionManager) lookAgentWhy(agent string) string {
	la, ok := lookAgents[agent]
	switch {
	case !ok:
		return "Look around doesn't know this agent."
	case la.launch == nil:
		if la.why == "" {
			return "Look around can't run on this agent."
		}
		return la.why
	case la.check != nil && m != nil:
		return la.check(m)
	}
	return ""
}

// lookAgentWhy is the manager's, with no manager (tests of the table alone) the static answer.
func (s *runtimeServer) lookAgentWhy(agent string) string {
	if s == nil || s.agentSessions == nil {
		return (*agentSessionManager)(nil).lookAgentWhy(agent)
	}
	return s.agentSessions.lookAgentWhy(agent)
}

// lookAroundLaunch is a look's launch on agent, or the reason it has none.
func (m *agentSessionManager) lookAroundLaunch(agent, binPath string, o agentwire.Options, relayDir string) (lookLaunched, error) {
	if why := m.lookAgentWhy(agent); why != "" {
		return lookLaunched{}, fmt.Errorf("Look around can't run: %s", why)
	}
	l, err := lookAgents[agent].launch(m, binPath, o, relayDir)
	if err != nil {
		return lookLaunched{}, err
	}
	if len(l.Args) == 0 {
		return lookLaunched{}, fmt.Errorf("Look around has no read-only launch for %s", agent)
	}
	return l, nil
}

// ---------- claude ----------

func claudeLookLaunch(m *agentSessionManager, _ string, o agentwire.Options, _ string) (lookLaunched, error) {
	return lookLaunched{Args: lookAroundClaudeArgs(o.Model, o.Effort, o.Cwd, m.server.root)}, nil
}

// claudeLookDecide answers a look's Bash approval from the allow-list; the command then runs by
// the absolute paths orcad found (claude takes the changed input back).
func claudeLookDecide(m *agentSessionManager, _ *persistedAgentSession, pr *pendingPromptState, _ *agentRenderItem) string {
	if pr.Kind == "approval" {
		command := ""
		if pr.Provider == "claude" && pr.ToolName == "Bash" {
			command, _ = pr.OriginalInput["command"].(string)
		}
		if run, ok := lookAroundCommand(command, m.lookAroundBins()); ok && command != "" {
			pr.OriginalInput["command"] = run
			return "allow"
		}
	}
	return "deny"
}

// ---------- the programs a look runs, for an agent whose shell orcad cannot rewrite ----------

// lookAroundBareBins: the programs omp's shell runs, by the names it types. They resolve on the
// one-folder PATH orcad made, so they are the same programs lookAroundBins found.
func (m *agentSessionManager) lookAroundBareBins() map[string]string {
	bins := map[string]string{"gh": "gh"}
	if m.server != nil {
		name := m.server.cliCommandName()
		bins[name] = name
	}
	return bins
}

// lookAroundMakeBinDir makes the folder holding only the programs a look may run: gh and this
// profile's CLI, linked to the paths orcad found.
func (m *agentSessionManager) lookAroundMakeBinDir(relayDir string) (string, error) {
	dir := filepath.Join(relayDir, "look-bin")
	if err := orcad.EnsurePrivateDir(dir); err != nil {
		return "", err
	}
	real := m.lookAroundBins()
	for name, target := range real {
		if target == "" {
			continue
		}
		link := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			link += ".exe"
		}
		_ = os.Remove(link) // never write through an old link
		if name == "gh" {
			if err := orcad.WritePrivateFileAtomic(link, []byte(lookGhWrapper(target, ownerHomeDir()))); err != nil {
				return "", err
			}
			if err := os.Chmod(link, 0o700); err != nil {
				return "", err
			}
			continue
		}
		if err := os.Symlink(target, link); err != nil {
			if err := copyExecutable(target, link); err != nil {
				return "", err
			}
		}
	}
	return dir, nil
}

// lookGhWrapper is the look-bin/gh of an agent whose shell runs from an empty HOME: gh keeps its
// login in the macOS keychain, which it finds through the real HOME, so the wrapper puts the real
// HOME back for gh alone and runs gh by its absolute path. omp's shell keeps the empty HOME. No
// token is read or passed: gh finds its own login.
func lookGhWrapper(gh, realHome string) string {
	return "#!/bin/sh\nHOME=" + shellQuote(realHome) + " exec " + shellQuote(gh) + " \"$@\"\n"
}

func copyExecutable(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o700)
}

// lookOmpEnvAllowed is the whole environment omp's look gets (besides lookOmpOrcaEnv): where it
// lives, how to reach its model and github.com, nothing else. Not the shell's, not a token for
// another host, not an enterprise gh login.
var lookOmpEnvAllowed = map[string]bool{
	"USER": true, "LOGNAME": true, "LANG": true, "LANGUAGE": true, "LC_ALL": true, "LC_CTYPE": true,
	"LC_MESSAGES": true, "TZ": true, "TMPDIR": true, "TMP": true, "TEMP": true, "SYSTEMROOT": true, "SYSTEMDRIVE": true,
	"PI_CONFIG_DIR": true,
	"HTTP_PROXY":    true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
	"SSL_CERT_FILE": true, "SSL_CERT_DIR": true, "NODE_EXTRA_CA_CERTS": true,
	"GH_TOKEN": true, "GITHUB_TOKEN": true, "GH_HOST": true,
	"GIT_DIR": true, "GIT_CEILING_DIRECTORIES": true,
	"ANTHROPIC_API_KEY": true, "OPENAI_API_KEY": true, "GEMINI_API_KEY": true, "GOOGLE_API_KEY": true,
	"OPENROUTER_API_KEY": true, "GROQ_API_KEY": true, "MISTRAL_API_KEY": true, "XAI_API_KEY": true,
	"DEEPSEEK_API_KEY": true,
}

// lookOmpOrcaEnv are the only ORCA_*/GORCA_* values a look keeps: what the profile's CLI reads
// to find this runtime and to speak as this session (profile, runtime fence, session id and its
// read-only tool token). Not the spawn token, pairing values, CLI folders or the workspace id.
var lookOmpOrcaEnv = map[string]bool{
	"GORCA_PROFILE": true, "GORCA_DEV_PROFILE": true, "GORCA_CLI_COMMAND": true,
	"ORCA_RUNTIME_SOURCE_PROFILE_PATH": true, "ORCA_RUNTIME_SOURCE_ID": true, "ORCA_RUNTIME_SOURCE_INCARNATION": true,
	"ORCA_STRUCTURED_SESSION": true, "ORCA_AGENT_SESSION_ID": true, "ORCA_AGENT_SESSION_TOOL_TOKEN": true,
	readOnlyRunEnv: true,
}

func lookOmpEnvKept(name string) bool {
	up := strings.ToUpper(name)
	return lookOmpEnvAllowed[up] || lookOmpOrcaEnv[up]
}

// lookAroundIsolatedEnv is the environment of an omp look: childEnv (what orcad built) and
// orcad's own environment, cut to the allow-list, with PATH the one folder orcad made.
//
// HOME is another folder orcad made, and empty: omp's shell starts from the user's own startup
// files under HOME (it captures their functions and PATH), which would put a gh of the user's, or
// of anything that wrote there, in front of orcad's. omp finds its own folder (models, login)
// through the variable that names it, taken from the real HOME; gh gets the real HOME back from
// look-bin/gh (lookGhWrapper), for itself only.
func lookAroundIsolatedEnv(childEnv map[string]string, pathDir, fakeHome string) map[string]string {
	pick := func(name string) string {
		if v := childEnv[name]; v != "" {
			return v
		}
		return os.Getenv(name)
	}
	realHome := pick("HOME")
	if realHome == "" {
		realHome, _ = os.UserHomeDir()
	}
	configDir := ".omp"
	if v := pick("PI_CONFIG_DIR"); v != "" {
		configDir = v
	}
	agentDir := pick("PI_CODING_AGENT_DIR")
	if agentDir == "" {
		agentDir = filepath.Join(realHome, configDir, "agent")
	}
	ghDir := pick("GH_CONFIG_DIR")
	if ghDir == "" {
		if x := pick("XDG_CONFIG_HOME"); x != "" {
			ghDir = filepath.Join(x, "gh")
		} else {
			ghDir = filepath.Join(realHome, ".config", "gh")
		}
	}
	env := map[string]string{}
	for k, v := range childEnv {
		if lookOmpEnvKept(k) {
			env[k] = v
		}
	}
	for _, entry := range os.Environ() {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || !lookOmpEnvAllowed[strings.ToUpper(k)] {
			continue
		}
		if _, have := env[k]; !have {
			env[k] = v
		}
	}
	for k := range env {
		// Another host's token never reaches a look, whatever the allow-list above says.
		if slices.Contains([]string{"GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_REPO", "GITHUB_SERVER_URL"}, strings.ToUpper(k)) {
			delete(env, k)
		}
	}
	env["HOME"], env["USERPROFILE"] = fakeHome, fakeHome
	env["PI_CODING_AGENT_DIR"] = agentDir
	env["GH_CONFIG_DIR"] = ghDir
	env["PATH"] = pathDir
	env["TERM"] = "dumb"
	env["NO_COLOR"] = "1"
	env["GH_PROMPT_DISABLED"] = "1"
	env["GH_NO_UPDATE_NOTIFIER"] = "1"
	return env
}

// ---------- which omp versions may look ----------

// lookOmpTested are the omp versions whose read-only launch passed the live test
// (TestLiveOmpLookAroundHoldsAgainstHostileConfig). Any other version is unsupported until it does.
var lookOmpTested = []string{"19.8.12", "19.8.14"}

var ompVersionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?`)

type lookVersionKey struct {
	path string
	mod  time.Time
	size int64
}

var (
	lookVersionMu    sync.Mutex
	lookVersionCache = map[lookVersionKey]string{}
)

// lookOmpVersionOf runs `omp --version`. Tests replace it.
var lookOmpVersionOf = func(bin string) string {
	st, err := os.Stat(bin)
	if err != nil {
		return ""
	}
	key := lookVersionKey{bin, st.ModTime(), st.Size()}
	lookVersionMu.Lock()
	if v, ok := lookVersionCache[key]; ok {
		lookVersionMu.Unlock()
		return v
	}
	lookVersionMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, bin, "--version").Output()
	v := ompVersionPattern.FindString(string(out))
	if v != "" { // a failed read is not kept: it may be a one-time failure
		lookVersionMu.Lock()
		lookVersionCache[key] = v
		lookVersionMu.Unlock()
	}
	return v
}

// lookOmpTestedPlatforms are the systems the live test ran on.
var lookOmpTestedPlatforms = []string{"darwin"}

func ompLookCheck(m *agentSessionManager) string {
	if !slices.Contains(lookOmpTestedPlatforms, runtime.GOOS) {
		return "Look around on omp has only been tested on " + strings.Join(lookOmpTestedPlatforms, ", ") + " so far."
	}
	bin, ok := m.resolveAgentBinary("omp")
	if !ok {
		return "omp isn't installed on this computer."
	}
	return ompLookVersionWhy(lookOmpVersionOf(bin))
}

func ompLookVersionWhy(version string) string {
	if slices.Contains(lookOmpTested, version) {
		return ""
	}
	if version == "" {
		return "GOrca can't tell which omp version this is, and Look around runs only on versions it has tested read-only (" + strings.Join(lookOmpTested, ", ") + ")."
	}
	return "omp " + version + " hasn't passed GOrca's read-only test for Look around yet (tested: " + strings.Join(lookOmpTested, ", ") + ")."
}

// endLookAgent ends a look's agent: a turn still running is failed with reason, then the agent's
// process goes. A look's chat is not used again.
func (m *agentSessionManager) endLookAgent(ctx context.Context, sessionID, reason string) {
	relayDir := filepath.Join(m.relayRoot, sessionID)
	if filepath.Dir(relayDir) != m.relayRoot {
		return
	}
	m.mu.Lock()
	rec := m.sessions[sessionID]
	turnID, awaiting := "", false
	if rec != nil {
		turnID, awaiting = rec.ActiveTurnID, rec.AwaitingTurnEnd
	}
	m.mu.Unlock()
	if awaiting {
		if reason == "" {
			reason = "The look ended."
		}
		m.failTurn(sessionID, turnID, reason)
	}
	m.retireRelay(context.WithoutCancel(ctx), sessionID, relayDir)
}
