package orcaskills

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// OrchestratorSkills are installed together: the orchestration stub sends
// hand-offs and terminal control to `orca-cli`.
var OrchestratorSkills = []string{"orchestration", "orca-cli"}

// DebugSkills is the read-only debugging skill installed from Settings →
// Developer. Its name is prefixed so it never collides with a user's own
// generic "debug" skill, which installOne would refuse to replace.
var DebugSkills = []string{"gorca-debug"}

// managedMarker marks a skill folder GOrca wrote, so Remove never deletes a
// folder the user or another tool owns.
const managedMarker = ".gorca-managed"

// Root is one global skills folder and the agents that read it.
type Root struct {
	Path   string   `json:"path"`
	Agents []string `json:"agents"`
	// Shared is ~/.agents/skills, the folder most agent CLIs read.
	Shared bool `json:"shared,omitempty"`
}

// RootStatus reports one folder's install state.
type RootStatus struct {
	Root
	Installed bool `json:"installed"`
	// Managed is true when GOrca wrote every installed skill folder here.
	Managed bool `json:"managed"`
	// Current is true when the installed stubs match this build.
	Current bool `json:"current"`
}

// AgentStatus reports whether one detected agent CLI can load the skill.
type AgentStatus struct {
	Agent     string `json:"agent"`
	Path      string `json:"path,omitempty"`
	Installed bool   `json:"installed"`
	// Unsupported agents have no global skills folder.
	Unsupported bool `json:"unsupported,omitempty"`
}

// Status is the Orchestrator integration state shown in Settings.
type Status struct {
	Installed bool          `json:"installed"`
	Current   bool          `json:"current"`
	Roots     []RootStatus  `json:"roots"`
	Agents    []AgentStatus `json:"agents"`
	Skills    []string      `json:"skills"`
	Detail    string        `json:"detail,omitempty"`
}

// Env abstracts the environment so tests and the daemon resolve roots alike.
type Env struct {
	Home string
	// Getenv may be nil.
	Getenv func(string) string
}

func (e Env) get(k string) string {
	if e.Getenv == nil {
		return ""
	}
	return strings.TrimSpace(e.Getenv(k))
}

// agentRoot returns the global skills folder an agent reads, mirroring Orca's
// provider table for the agents GOrca launches. Empty means no skills support.
func (e Env) agentRoot(agent string) string {
	switch agent {
	case "claude":
		if dir := e.get("CLAUDE_CONFIG_DIR"); dir != "" && filepath.IsAbs(dir) {
			return filepath.Join(dir, "skills")
		}
		return filepath.Join(e.Home, ".claude", "skills")
	case "codebuddy":
		if dir := e.get("CODEBUDDY_CONFIG_DIR"); filepath.IsAbs(dir) {
			return filepath.Join(dir, "skills")
		}
		return filepath.Join(e.Home, ".codebuddy", "skills")
	case "cursor":
		return filepath.Join(e.Home, ".cursor", "skills")
	case "aider":
		return ""
	default:
		return filepath.Join(e.Home, ".agents", "skills")
	}
}

// Roots lists the folders Install writes: the shared folder always, and each
// agent-specific folder whose config home exists or whose agent is detected.
func (e Env) Roots(detected []string) []Root {
	shared := filepath.Join(e.Home, ".agents", "skills")
	roots := []Root{{Path: shared, Shared: true}}
	add := func(agent string) {
		p := e.agentRoot(agent)
		if p == "" {
			return
		}
		for i := range roots {
			if samePath(roots[i].Path, p) {
				if !contains(roots[i].Agents, agent) {
					roots[i].Agents = append(roots[i].Agents, agent)
				}
				return
			}
		}
		roots = append(roots, Root{Path: p, Agents: []string{agent}})
	}
	for _, agent := range []string{"claude", "codebuddy", "cursor"} {
		if contains(detected, agent) || dirExists(filepath.Dir(e.agentRoot(agent))) {
			add(agent)
		}
	}
	for _, agent := range detected {
		add(agent)
	}
	return roots
}

func stub(name string) ([]byte, error) {
	raw, err := assets.ReadFile("assets/stubs/" + name + "/SKILL.md")
	if err != nil {
		return nil, err
	}
	// Keep upstream assets verbatim and resolve installed commands for GOrca.
	text := strings.ReplaceAll(string(raw), "ORCA_CLI_COMMAND", "GORCA_CLI_COMMAND")
	if before, rest, ok := strings.Cut(text, "- If the `GORCA_CLI_COMMAND`"); ok {
		if _, after, ok := strings.Cut(rest, "Below, `ORCA`"); ok {
			text = before + "- Use `GORCA_CLI_COMMAND` when set. Otherwise use `gorca` for production or `gorca-dev` for development.\n\nBelow, `ORCA`" + after
		}
	}
	return []byte(text), nil
}

// GetStatus inspects every root for the Orchestrator skills.
func (e Env) GetStatus(detected []string) Status { return e.SkillsStatus(OrchestratorSkills, detected) }

// Install writes the Orchestrator skills; see InstallSkills.
func (e Env) Install(detected []string) (Status, error) {
	return e.InstallSkills(OrchestratorSkills, detected)
}

// Remove deletes the Orchestrator skills GOrca installed.
func (e Env) Remove(detected []string) (Status, error) {
	return e.RemoveSkills(OrchestratorSkills, detected)
}

// SkillsStatus inspects every root for one set of bundled skills.
func (e Env) SkillsStatus(skills, detected []string) Status {
	st := Status{Skills: append([]string(nil), skills...), Installed: true, Current: true}
	for _, root := range e.Roots(detected) {
		rs := RootStatus{Root: root, Installed: true, Managed: true, Current: true}
		for _, name := range skills {
			dir := filepath.Join(root.Path, name)
			have, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
			if err != nil {
				rs.Installed, rs.Managed, rs.Current = false, false, false
				continue
			}
			if !fileExists(filepath.Join(dir, managedMarker)) {
				rs.Managed = false
			}
			if want, _ := stub(name); !bytes.Equal(normalize(have), normalize(want)) {
				rs.Current = false
			}
		}
		if !rs.Installed {
			rs.Current = false
		}
		st.Installed = st.Installed && rs.Installed
		st.Current = st.Current && rs.Current
		st.Roots = append(st.Roots, rs)
	}
	for _, agent := range detected {
		p := e.agentRoot(agent)
		as := AgentStatus{Agent: agent, Path: p, Unsupported: p == ""}
		for _, rs := range st.Roots {
			if p != "" && samePath(rs.Path, p) {
				as.Installed = rs.Installed
			}
		}
		st.Agents = append(st.Agents, as)
	}
	return st
}

// InstallSkills writes the stubs of skills into every root. A folder that
// already holds a different skill of the same name is replaced only when GOrca
// owns it or it is an Orca discovery stub; otherwise it is left alone and reported.
func (e Env) InstallSkills(skills, detected []string) (Status, error) {
	var errs []error
	for _, root := range e.Roots(detected) {
		for _, name := range skills {
			if err := installOne(root.Path, name); err != nil {
				errs = append(errs, err)
			}
		}
	}
	st := e.SkillsStatus(skills, detected)
	if len(errs) > 0 {
		st.Detail = errors.Join(errs...).Error()
	}
	return st, errors.Join(errs...)
}

func installOne(root, name string) error {
	want, err := stub(name)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, name)
	skillFile := filepath.Join(dir, "SKILL.md")
	if have, err := os.ReadFile(skillFile); err == nil && !fileExists(filepath.Join(dir, managedMarker)) && !isOrcaStub(have) {
		return errors.New(skillFile + " belongs to another skill; leaving it unchanged")
	}
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// Orca links agent folders to the shared slot; replace the link with a copy.
		if err := os.Remove(dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := writeAtomic(skillFile, want); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, managedMarker), []byte("Installed by GOrca Settings.\n"), 0o644)
}

// RemoveSkills deletes only the folders of skills that GOrca installed.
func (e Env) RemoveSkills(skills, detected []string) (Status, error) {
	var errs []error
	for _, root := range e.Roots(detected) {
		for _, name := range skills {
			dir := filepath.Join(root.Path, name)
			if !fileExists(filepath.Join(dir, managedMarker)) {
				continue
			}
			if err := os.RemoveAll(dir); err != nil {
				errs = append(errs, err)
			}
		}
	}
	st := e.SkillsStatus(skills, detected)
	if len(errs) > 0 {
		st.Detail = errors.Join(errs...).Error()
	}
	return st, errors.Join(errs...)
}

// isOrcaStub recognizes a discovery stub Orca installed, which GOrca may refresh.
func isOrcaStub(b []byte) bool {
	return bytes.Contains(b, []byte("This discovery stub loads the version-matched guide from the Orca executable"))
}

func normalize(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".skill-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return strings.EqualFold(ca, cb)
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
