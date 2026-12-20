package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// SeedCatalog is the model list to offer before the CLI was asked for its
// own.
func SeedCatalog() agentwire.Catalog {
	efforts := func() []agentwire.Choice {
		return agentwire.Efforts("low", "medium", "high", "xhigh", "max")
	}
	return agentwire.Catalog{Models: []agentwire.Model{
		{ID: "fable", Label: "Fable", Efforts: efforts(), DefaultEffort: "high"},
		{ID: "opus", Label: "Opus", Efforts: efforts(), DefaultEffort: "high", Fast: true},
		{ID: "sonnet", Label: "Sonnet", Default: true, Efforts: efforts(), DefaultEffort: "high"},
		{ID: "haiku", Label: "Haiku"},
	}}
}

// ModelProbe asks the CLI for its model list without starting a
// conversation: the control request is answered before any prompt is read.
func ModelProbe() agentwire.Probe {
	return agentwire.Probe{
		Args:  []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"},
		Env:   map[string]string{"CLAUDE_CODE_ENTRYPOINT": "gorca"},
		Stdin: `{"type":"control_request","request_id":"gorca-model-discovery","request":{"subtype":"list_models"}}` + "\n",
	}
}

type listedModel struct {
	Value          string   `json:"value"`
	DisplayName    string   `json:"displayName"`
	Description    string   `json:"description"`
	ResolvedModel  string   `json:"resolvedModel"`
	SupportsEffort bool     `json:"supportsEffort"`
	EffortLevels   []string `json:"supportedEffortLevels"`
	SupportsFast   bool     `json:"supportsFastMode"`
	Disabled       bool     `json:"disabled"`
}

// ParseModels reads the stdout of ModelProbe. Rows are keyed by the versioned
// model they run, so a pick is the id the CLI reports in a turn; the
// "default" row is not a model of its own and only marks which one is.
func ParseModels(stdout []byte) (agentwire.Catalog, error) {
	for line := range bytes.Lines(stdout) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var f struct {
			Type     string `json:"type"`
			Response struct {
				Subtype  string `json:"subtype"`
				Response struct {
					Models []json.RawMessage `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(line, &f) != nil || f.Type != "control_response" || f.Response.Subtype != "success" {
			continue
		}
		var models []agentwire.Model
		defaultID := ""
		for _, raw := range f.Response.Response.Models {
			var row listedModel
			if json.Unmarshal(raw, &row) != nil || row.Value == "" || row.Disabled {
				continue
			}
			if row.Value == "default" {
				defaultID = row.ResolvedModel
				continue
			}
			id := row.ResolvedModel
			if id == "" {
				id = row.Value
			}
			if slices.ContainsFunc(models, func(m agentwire.Model) bool { return m.ID == id }) {
				continue
			}
			m := agentwire.Model{ID: id, Label: modelLabel(row.DisplayName), Description: row.Description, Fast: row.SupportsFast}
			if m.Label == "" {
				m.Label = id
			}
			if row.SupportsEffort {
				m.Efforts = agentwire.Efforts(row.EffortLevels...)
				if slices.Contains(row.EffortLevels, "high") {
					m.DefaultEffort = "high"
				}
			}
			models = append(models, m)
		}
		if len(models) == 0 {
			continue
		}
		for i := range models {
			models[i].Default = models[i].ID == defaultID
		}
		return agentwire.Catalog{Models: models}, nil
	}
	return agentwire.Catalog{}, errors.New("claude: no model list in the probe output")
}

// modelLabel drops the vendor from a "Claude <family> <version>" name: the
// list already sits under the Claude agent. A custom name ("Claude via
// Gateway") stays whole.
func modelLabel(displayName string) string {
	rest, ok := strings.CutPrefix(displayName, "Claude ")
	if !ok {
		return displayName
	}
	family, version, ok := strings.Cut(rest, " ")
	if !ok || family == "" || version == "" || version[0] < '0' || version[0] > '9' {
		return displayName
	}
	for _, r := range family {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return displayName
		}
	}
	return rest
}
