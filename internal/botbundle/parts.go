package botbundle

import (
	"path"
	"slices"
	"strings"
)

// Skill is one folder under skills/, with its files.
type Skill struct {
	Name  string
	Files []string
}

// Skills are the bundle's skills by name.
func (b Bundle) Skills() []Skill {
	var out []Skill
	for _, name := range sortedKeys(b.Files) {
		rest, ok := strings.CutPrefix(name, "skills/")
		if !ok {
			continue
		}
		skill, _, _ := strings.Cut(rest, "/")
		if i := slices.IndexFunc(out, func(s Skill) bool { return s.Name == skill }); i >= 0 {
			out[i].Files = append(out[i].Files, name)
		} else {
			out = append(out, Skill{Name: skill, Files: []string{name}})
		}
	}
	return out
}

// Memory are the bundle's memory files: MEMORY.md first, then its topics.
func (b Bundle) Memory() []string {
	var out []string
	if _, ok := b.Files[MemoryName]; ok {
		out = append(out, MemoryName)
	}
	for _, name := range sortedKeys(b.Files) {
		if strings.HasPrefix(name, "memory/") {
			out = append(out, name)
		}
	}
	return out
}

// Omit is what the owner unticked: skills and tools by name, memory files by path, automations by
// their place, as two may share a name. The empty Omit leaves nothing out.
type Omit struct {
	Skills, Memory, Tools map[string]bool
	Automations           map[int]bool
}

// Without is the bundle with what the owner unticked taken out.
func (b Bundle) Without(o Omit) Bundle {
	out := b
	out.Files = make(map[string][]byte, len(b.Files))
	for name, data := range b.Files {
		skill := ""
		if rest, ok := strings.CutPrefix(name, "skills/"); ok {
			skill, _, _ = strings.Cut(rest, "/")
		}
		if skill != "" && o.Skills[skill] || o.Memory[name] {
			continue
		}
		out.Files[name] = data
	}
	out.Tools = slices.DeleteFunc(slices.Clone(b.Tools), func(t Tool) bool { return o.Tools[t.Name] })
	out.Automations = nil
	for i, a := range b.Automations {
		if !o.Automations[i] {
			out.Automations = append(out.Automations, a)
		}
	}
	return out
}

// Lines counts a text's lines.
func Lines(text []byte) int {
	s := strings.TrimRight(string(text), "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// Runnable reports whether a skill's file is a program or script rather than text to read.
func Runnable(name string, data []byte) bool {
	if strings.HasPrefix(string(data[:min(len(data), 2)]), "#!") {
		return true
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".sh", ".bash", ".zsh", ".fish", ".ps1", ".bat", ".cmd", ".exe", ".command", ".py", ".rb", ".pl", ".js", ".mjs", ".cjs", ".ts", ".applescript", ".scpt", ".app", ".dylib", ".so", ".dll", ".jar":
		return true
	}
	return false
}
