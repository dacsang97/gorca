package codex

import (
	"bytes"
	"errors"
	"strings"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// SeedCatalog is the models offered before a probe has answered.
func SeedCatalog() agentwire.Catalog {
	ladder := []string{"minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	seed := func(id, label string, ceiling int) agentwire.Model {
		return agentwire.Model{
			ID: id, Label: label, Efforts: agentwire.Efforts(ladder[:ceiling]...), DefaultEffort: "medium", Fast: true,
		}
	}
	return agentwire.Catalog{Models: []agentwire.Model{
		seed("gpt-5.6-sol", "GPT-5.6 Sol", 7),
		seed("gpt-5.6-terra", "GPT-5.6 Terra", 7),
		seed("gpt-5.6-luna", "GPT-5.6 Luna", 6),
		seed("gpt-5.5", "GPT-5.5", 5),
		seed("gpt-5.2-codex", "GPT-5.2 Codex", 5),
	}}
}

// modelListID is the id of the probe's model/list request.
const modelListID = "2"

// ModelProbe lists the models of the signed-in account. The config
// overrides disable plugins and project-root discovery. The probe starts no
// turn; on-request replaces legacy values without rejecting managed policies.
func ModelProbe() agentwire.Probe {
	frames := []string{
		agentwire.Frame(request{Method: reqInitialize, ID: 1, Params: initialize("")}),
		initialized,
		`{"method":"model/list","id":` + modelListID + `,"params":{"limit":100,"includeHidden":false}}`,
	}
	return agentwire.Probe{
		Args: []string{
			"-c", "approval_policy=on-request",
			"-c", "features.plugins=false",
			"-c", "project_root_markers=[]",
			"app-server",
		},
		Stdin: strings.Join(frames, "\n") + "\n",
	}
}

// ParseModels reads the model/list response out of a probe's stdout.
func ParseModels(stdout []byte) (agentwire.Catalog, error) {
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		m := parse(line)
		if string(m.raw("id")) != modelListID || m.str("method") != "" {
			continue
		}
		if e := m.obj("error"); e != nil {
			return agentwire.Catalog{}, errors.New("codex model/list failed: " + e.str("message"))
		}
		var c agentwire.Catalog
		for _, raw := range m.obj("result").arr("data") {
			if model, ok := modelOf(parse(raw)); ok {
				c.Models = append(c.Models, model)
			}
		}
		return c, nil
	}
	return agentwire.Catalog{}, errors.New("codex did not answer model/list")
}

func modelOf(row obj) (agentwire.Model, bool) {
	id := row.str("model")
	if id == "" {
		id = row.str("id")
	}
	if id == "" || row.flag("hidden") {
		return agentwire.Model{}, false
	}
	m := agentwire.Model{
		ID:            id,
		Label:         row.str("displayName"),
		Description:   row.str("description"),
		Default:       row.flag("isDefault"),
		DefaultEffort: row.str("defaultReasoningEffort"),
	}
	if m.Label == "" {
		m.Label = id
	}
	for _, raw := range row.arr("supportedReasoningEfforts") {
		if effort := parse(raw).str("reasoningEffort"); effort != "" {
			m.Efforts = append(m.Efforts, agentwire.Choice{ID: effort, Label: agentwire.EffortLabel(effort)})
		}
	}
	for _, raw := range row.arr("serviceTiers") {
		tier := parse(raw)
		m.Fast = m.Fast || strings.EqualFold(tier.str("id"), "fast") || strings.EqualFold(tier.str("name"), "fast")
	}
	// Older catalogs list tier names only.
	for _, raw := range row.arr("additionalSpeedTiers") {
		m.Fast = m.Fast || strings.EqualFold(strings.Trim(string(raw), `"`), "fast")
	}
	return m, true
}
