package acp

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// option is a select among a session's configOptions.
type option struct {
	ID       string
	Category string
	Current  string
	Choices  []choice
}

type choice struct {
	Value       string
	Name        string
	Description string
}

// modelList is the models a session lists apart from its options.
type modelList struct {
	Available []choice
	Current   string
}

type wireChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Options makes the entry a named group of choices.
	Options []wireChoice `json:"options"`
}

// parseOptions reads a configOptions list, keeping its selects. The second
// result is false when raw is no list.
func parseOptions(raw json.RawMessage) ([]option, bool) {
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var wire []struct {
		ID           string          `json:"id"`
		Category     string          `json:"category"`
		Type         string          `json:"type"`
		CurrentValue json.RawMessage `json:"currentValue"`
		Options      []wireChoice    `json:"options"`
	}
	decode(raw, &wire)
	options := make([]option, 0, len(wire))
	for _, w := range wire {
		if w.Type != "select" {
			continue
		}
		opt := option{ID: w.ID, Category: w.Category}
		opt.Current, _ = text(w.CurrentValue)
		var groups []string
		for _, c := range w.Options {
			if c.Options == nil {
				opt.Choices = append(opt.Choices, choice{Value: c.Value, Name: c.Name, Description: c.Description})
				groups = append(groups, "")
				continue
			}
			for _, member := range c.Options {
				opt.Choices = append(opt.Choices, choice{Value: member.Value, Name: member.Name, Description: member.Description})
				groups = append(groups, c.Name)
			}
		}
		// A name two groups share is told apart by its group.
		names := map[string]int{}
		for _, c := range opt.Choices {
			names[c.Name]++
		}
		for i, c := range opt.Choices {
			if groups[i] != "" && names[c.Name] > 1 {
				opt.Choices[i].Name = c.Name + " (" + groups[i] + ")"
			}
		}
		options = append(options, opt)
	}
	return options, true
}

func parseModels(raw json.RawMessage) *modelList {
	var wire struct {
		AvailableModels []struct {
			ModelID     string `json:"modelId"`
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"availableModels"`
		CurrentModelID string `json:"currentModelId"`
	}
	decode(raw, &wire)
	list := &modelList{Current: wire.CurrentModelID}
	for _, m := range wire.AvailableModels {
		if m.ModelID != "" {
			list.Available = append(list.Available, choice{Value: m.ModelID, Name: m.Name, Description: m.Description})
		}
	}
	return list
}

// option finds the select behind a choice: the model's is the first of
// category or id "model", the effort's the thought_level select offering the
// most levels, the mode's that of category or id "mode".
func (st *state) option(name string) *option {
	var found *option
	for i := range st.Options {
		opt := &st.Options[i]
		switch name {
		case choiceModel:
			if opt.Category == "model" || opt.ID == "model" {
				return opt
			}
		case choiceEffort:
			if opt.Category == "thought_level" && (found == nil || len(opt.Choices) > len(found.Choices)) {
				found = opt
			}
		case choiceMode:
			if opt.Category == "mode" {
				return opt
			}
			if opt.ID == "mode" && found == nil {
				found = opt
			}
		}
	}
	return found
}

// inForce is where a choice is written and its value now. Without a model
// option the model list stands in, under an empty config id.
func (st *state) inForce(name string) (configID, current string, ok bool) {
	if opt := st.option(name); opt != nil {
		return opt.ID, opt.Current, true
	}
	if name == choiceModel && st.Models != nil && len(st.Models.Available) > 0 {
		return "", st.Models.Current, true
	}
	return "", "", false
}

func (st *state) offers(name, value string) bool {
	opt := st.option(name)
	return opt != nil && slices.ContainsFunc(opt.Choices, func(c choice) bool { return c.Value == value })
}

// catalog is the models and efforts the conversation reports. A session
// tells its efforts once, for the model in force, so every model gets them.
func (st *state) catalog() agentwire.Catalog {
	var cat agentwire.Catalog
	var efforts []agentwire.Choice
	if opt := st.option(choiceEffort); opt != nil {
		cat.Effort = opt.Current
		for _, c := range opt.Choices {
			// OMP names its levels by their ids.
			name := c.Name
			if name == "" || strings.EqualFold(name, c.Value) {
				name = agentwire.EffortLabel(c.Value)
			}
			efforts = append(efforts, agentwire.Choice{ID: c.Value, Label: name})
		}
	}
	var models []choice
	if opt := st.option(choiceModel); opt != nil {
		models, cat.Model = opt.Choices, opt.Current
	} else if st.Models != nil {
		models = st.Models.Available
	}
	if cat.Model == "" && st.Models != nil {
		cat.Model = st.Models.Current
	}
	for _, m := range models {
		cat.Models = append(cat.Models, agentwire.Model{
			ID:          m.Value,
			Label:       label(m.Name, m.Value),
			Description: m.Description,
			Efforts:     efforts,
		})
	}
	return cat
}

// adoptOptions replaces the stored option list, and the model list when
// given, and reports the catalog when that changed it.
func (d *driver) adoptOptions(o *out, rawOptions, rawModels json.RawMessage) {
	st := &d.st
	before := st.catalog()
	if options, ok := parseOptions(rawOptions); ok {
		st.Options = options
	}
	if present(rawModels) {
		st.Models = parseModels(rawModels)
	}
	if !reflect.DeepEqual(before, st.catalog()) {
		d.catalogChanged(o)
	}
}

func (d *driver) catalogChanged(o *out) {
	cat := d.st.catalog()
	o.event(agentwire.Event{Kind: agentwire.CatalogChanged, Catalog: &cat})
}

// ModelProbe is the run that lists the dialect's models without a session.
func ModelProbe(d Dialect) agentwire.Probe {
	if d.kind == kindAntigravity {
		return agentwire.Probe{Args: []string{"models"}, Env: map[string]string{"AGY_CLI_DISABLE_AUTO_UPDATE": "true"}}
	}
	return agentwire.Probe{Args: []string{"models", "--json"}}
}

// ParseModels reads the stdout of the dialect's ModelProbe.
func ParseModels(d Dialect, stdout []byte) (agentwire.Catalog, error) {
	var models []agentwire.Model
	if d.kind == kindAntigravity {
		models = agyModels(string(stdout))
	} else {
		var err error
		if models, err = ompModels(stdout); err != nil {
			return agentwire.Catalog{}, err
		}
	}
	if len(models) == 0 {
		return agentwire.Catalog{}, errors.New("acp: " + d.name() + " listed no models")
	}
	return agentwire.Catalog{Models: models}, nil
}

// ompModels reads `omp models --json`. Update and extension notices can
// surround the listing, so it is the outermost object of stdout.
func ompModels(stdout []byte) ([]agentwire.Model, error) {
	start, end := strings.IndexByte(string(stdout), '{'), strings.LastIndexByte(string(stdout), '}')
	if start < 0 || end < start {
		return nil, errors.New("acp: OMP's model listing holds no JSON object")
	}
	var listing struct {
		Models []struct {
			Provider string   `json:"provider"`
			ID       string   `json:"id"`
			Selector string   `json:"selector"`
			Name     string   `json:"name"`
			Thinking []string `json:"thinking"`
		} `json:"models"`
	}
	if err := json.Unmarshal(stdout[start:end+1], &listing); err != nil {
		var mistyped *json.UnmarshalTypeError
		if !errors.As(err, &mistyped) {
			return nil, errors.New("acp: OMP's model listing is not JSON: " + err.Error())
		}
	}
	var models []agentwire.Model
	seen := map[string]bool{}
	for _, m := range listing.Models {
		// Bare ids collide across providers; the selector is what --model
		// and the session's model option take.
		id := strings.TrimSpace(m.Selector)
		if id == "" && m.Provider != "" && m.ID != "" {
			id = m.Provider + "/" + m.ID
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		model := agentwire.Model{ID: id, Label: label(strings.TrimSpace(m.Name), label(m.ID, id)), Description: m.Provider}
		if len(m.Thinking) > 0 {
			levels := slices.DeleteFunc(slices.Clone(m.Thinking), func(level string) bool { return level == "off" })
			model.Efforts = agentwire.Efforts(append([]string{"off"}, levels...)...)
		}
		models = append(models, model)
	}
	return models, nil
}

// agyLevels are Antigravity's reasoning levels, weakest first.
var agyLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}

var (
	// agyLeveled splits a model id that ends in a level: `-` on built-in
	// models, `:` on gateway ones.
	agyLeveled    = regexp.MustCompile(`^(.+)([-:])(` + strings.Join(agyLevels, "|") + `)$`)
	agyLevelLabel = regexp.MustCompile(` \([^()]*\)$`)
)

// agyModels reads `agy models`: one `<id>\t<name>` a line, each level of a
// model listed as its own id. The levels of one model collapse into a single
// entry, the family, with the levels as its efforts.
func agyModels(stdout string) []agentwire.Model {
	type row struct{ id, name string }
	var rows []row
	plain := map[string]bool{}
	for line := range strings.Lines(stdout) {
		// Lines without a tab are progress notes.
		id, name, ok := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if !ok || id == "" {
			continue
		}
		rows = append(rows, row{id, name})
		if !agyLeveled.MatchString(id) {
			plain[id] = true
		}
	}
	var models []agentwire.Model
	index := map[string]int{}
	levels := map[string][]string{}
	for _, r := range rows {
		id, name, level := r.id, r.name, ""
		// A hyphenated id next to a model named like its stem is a model of
		// its own, not a level of that one.
		if m := agyLeveled.FindStringSubmatch(r.id); m != nil && (m[2] == ":" || !plain[m[1]]) {
			id, level = m[1], m[3]
			name = agyLevelLabel.ReplaceAllString(name, "")
		}
		i, known := index[id]
		if !known {
			i = len(models)
			index[id] = i
			models = append(models, agentwire.Model{ID: id, Label: label(name, id)})
		} else if level == "" {
			models[i].Label = label(name, id)
		}
		if level != "" && !slices.Contains(levels[id], level) {
			levels[id] = append(levels[id], level)
		}
	}
	for i := range models {
		seen := levels[models[i].ID]
		if len(seen) == 0 {
			continue
		}
		slices.SortFunc(seen, func(a, b string) int { return slices.Index(agyLevels, a) - slices.Index(agyLevels, b) })
		models[i].Efforts = agentwire.Efforts(seen...)
	}
	return models
}
