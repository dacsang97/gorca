// Package orcaskills ships the Orca agent skills GOrca supports: the discovery
// stubs agents install, and the version-matched guides `orca skills get` prints.
//
// The Markdown under assets/ comes from Orca (MIT, see NOTICE). Keep it verbatim
// so agents read the same contract Orca documents; GOrca-only differences belong
// in code, such as the host-capability gate below.
package orcaskills

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
)

//go:embed assets
var assets embed.FS

// Reference is one bundled reference document of a guide.
type Reference struct {
	Name     string `json:"name"`
	Markdown string `json:"markdown"`
}

// Guide is a version-matched skill guide served by `orca skills get <topic>`.
type Guide struct {
	Name        string
	Description string
	Markdown    string
	References  []Reference
}

// ErrInvalidArgument marks errors that come from the caller's selection.
var ErrInvalidArgument = errors.New("invalid argument")

// hostCapabilityBlock matches sections Orca serves only when the host enables a
// feature. GOrca has none of them (artifact and skill publishing need Orca's
// cloud), so they are withheld rather than advertising commands that fail.
var hostCapabilityBlock = regexp.MustCompile(`(?s)<!-- host-capability: [a-z0-9-]+ -->.*?<!-- /host-capability -->\n?`)

func gate(markdown string) string {
	return hostCapabilityBlock.ReplaceAllString(markdown, "")
}

// Guides returns every bundled guide sorted by name.
func Guides() []Guide {
	entries, _ := fs.ReadDir(assets, "assets/guides")
	var out []Guide
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".md")
		raw, err := assets.ReadFile("assets/guides/" + e.Name())
		if err != nil {
			continue
		}
		g := Guide{Name: name, Markdown: gate(string(raw)), Description: frontmatterDescription(string(raw))}
		refDir := path.Join("assets/guides", name, "references")
		refs, _ := fs.ReadDir(assets, refDir)
		for _, r := range refs {
			if r.IsDir() || !strings.HasSuffix(r.Name(), ".md") {
				continue
			}
			body, err := assets.ReadFile(path.Join(refDir, r.Name()))
			if err != nil {
				continue
			}
			md := gate(string(body))
			if strings.TrimSpace(md) == "" {
				continue
			}
			g.References = append(g.References, Reference{Name: strings.TrimSuffix(r.Name(), ".md"), Markdown: md})
		}
		sort.Slice(g.References, func(i, j int) bool { return g.References[i].Name < g.References[j].Name })
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Topics lists the guide names for error messages.
func Topics() []string {
	var names []string
	for _, g := range Guides() {
		names = append(names, g.Name)
	}
	return names
}

// Lookup finds a guide by topic.
func Lookup(topic string) (Guide, error) {
	topic = strings.TrimSpace(topic)
	available := strings.Join(Topics(), ", ")
	if topic == "" {
		return Guide{}, fmt.Errorf("%w: Missing skill topic. Available topics: %s", ErrInvalidArgument, available)
	}
	for _, g := range Guides() {
		if g.Name == topic {
			return g, nil
		}
	}
	return Guide{}, fmt.Errorf("%w: Unknown skill topic %q. Available topics: %s", ErrInvalidArgument, topic, available)
}

// ReferenceNames lists a guide's references, or errors when it has none.
func (g Guide) ReferenceNames() ([]string, error) {
	if len(g.References) == 0 {
		return nil, fmt.Errorf("%w: Guide %q has no bundled references.", ErrInvalidArgument, g.Name)
	}
	names := make([]string, 0, len(g.References))
	for _, r := range g.References {
		names = append(names, r.Name)
	}
	return names, nil
}

// Reference accepts `references/<file>.md` exactly as the guide's gate table prints it.
func (g Guide) Reference(selector string) (Reference, error) {
	names, err := g.ReferenceNames()
	if err != nil {
		return Reference{}, err
	}
	want := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(selector), "references/"), ".md")
	for _, r := range g.References {
		if r.Name == want {
			return r, nil
		}
	}
	return Reference{}, fmt.Errorf("%w: Unknown reference %q for %s. Available: %s", ErrInvalidArgument, selector, g.Name, strings.Join(names, ", "))
}

// Full appends every reference to the guide, as `skills get --full` prints it.
func (g Guide) Full() string {
	if len(g.References) == 0 {
		return g.Markdown
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(g.Markdown, "\n"))
	b.WriteString("\n\n---\n\n# Bundled references\n\nThese references belong to the version-matched guide above. Read only the documents named by its action gates.\n")
	for _, r := range g.References {
		fmt.Fprintf(&b, "\n<!-- bundled-reference: references/%s.md -->\n\n%s\n", r.Name, strings.TrimRight(r.Markdown, "\n"))
	}
	return b.String()
}

// frontmatterDescription reads a folded `description: >-` value from YAML frontmatter.
func frontmatterDescription(markdown string) string {
	lines := strings.Split(markdown, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var parts []string
	in := false
	for _, line := range lines[1:] {
		if strings.TrimSpace(line) == "---" {
			break
		}
		if v, ok := strings.CutPrefix(line, "description:"); ok {
			v = strings.TrimSpace(v)
			if v != ">-" && v != ">" && v != "|" && v != "" {
				return v
			}
			in = true
			continue
		}
		if in {
			if !strings.HasPrefix(line, " ") {
				break
			}
			parts = append(parts, strings.TrimSpace(line))
		}
	}
	return strings.Join(parts, " ")
}
