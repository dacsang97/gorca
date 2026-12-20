package pirpc

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

const (
	probeStateID  = "gorca-probe-state"
	probeModelsID = "gorca-probe-models"
)

// stateData is the part of a get_state response the driver reads.
type stateData struct {
	Model *struct {
		Provider text `json:"provider"`
		ID       text `json:"id"`
	} `json:"model"`
	ThinkingLevel text `json:"thinkingLevel"`
	// ConfiguredThinkingLevel is omp's: the level asked for, where
	// thinkingLevel is the one it resolved to for the last request.
	ConfiguredThinkingLevel text `json:"configuredThinkingLevel"`
	SessionFile             text `json:"sessionFile"`
	IsStreaming             bool `json:"isStreaming"`
	IsCompacting            bool `json:"isCompacting"`
	// Pi counts waiting messages in pendingMessageCount, omp in
	// queuedMessageCount.
	PendingMessageCount int `json:"pendingMessageCount"`
	QueuedMessageCount  int `json:"queuedMessageCount"`
	// IsSettled is omp's own word on whether the run is over.
	IsSettled *bool `json:"isSettled"`
}

func (s *stateData) signedOut() bool {
	return s.Model != nil && s.Model.Provider == "unknown"
}

func (s *stateData) model() string {
	if s.Model == nil || s.Model.Provider == "" || s.Model.ID == "" || s.signedOut() {
		return ""
	}
	return string(s.Model.Provider) + "/" + string(s.Model.ID)
}

func (s *stateData) idle() bool {
	return !s.IsStreaming && !s.IsCompacting && s.PendingMessageCount == 0 && s.QueuedMessageCount == 0 &&
		(s.IsSettled == nil || *s.IsSettled)
}

type modelsData struct {
	Models []modelData `json:"models"`
}

type modelData struct {
	Provider  text            `json:"provider"`
	ID        text            `json:"id"`
	Name      text            `json:"name"`
	Reasoning json.RawMessage `json:"reasoning"`
	// ThinkingLevelMap is Pi's: a level mapped to null is not offered.
	ThinkingLevelMap map[string]json.RawMessage `json:"thinkingLevelMap"`
	// Thinking is omp's: the levels offered besides off.
	Thinking *struct {
		Efforts []string `json:"efforts"`
	} `json:"thinking"`
}

var thinkingLevels = [...]string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

func (m *modelData) efforts() []agentwire.Choice {
	if string(m.Reasoning) != "true" {
		return nil
	}
	var ids []string
	if m.ThinkingLevelMap == nil && m.Thinking != nil && len(m.Thinking.Efforts) > 0 {
		ids = append(ids, "off")
		for _, id := range m.Thinking.Efforts {
			if id != "off" && id != "" {
				ids = append(ids, id)
			}
		}
		return agentwire.Efforts(ids...)
	}
	for _, level := range thinkingLevels {
		mapped, present := m.ThinkingLevelMap[level]
		if present && (len(mapped) == 0 || string(mapped) == "null") {
			continue
		}
		// The two highest levels exist only on models that name them.
		if !present && (level == "xhigh" || level == "max") {
			continue
		}
		ids = append(ids, level)
	}
	return agentwire.Efforts(ids...)
}

func catalogModels(listed []modelData) []agentwire.Model {
	models := make([]agentwire.Model, 0, len(listed))
	for i := range listed {
		m := &listed[i]
		if m.Provider == "" || m.ID == "" {
			continue
		}
		label := string(m.Name)
		if label == "" {
			label = string(m.ID)
		}
		models = append(models, agentwire.Model{
			ID:      string(m.Provider) + "/" + string(m.ID),
			Label:   label,
			Efforts: m.efforts(),
		})
	}
	return models
}

// ModelProbe lists Pi's models without opening a session.
func ModelProbe() agentwire.Probe {
	return agentwire.Probe{
		Args: []string{"--mode", "rpc", "--no-session"},
		Env:  map[string]string{"PI_NO_PTY": "1"},
		Stdin: agentwire.Frame(command{Type: "get_state", ID: probeStateID}) + "\n" +
			agentwire.Frame(command{Type: "get_available_models", ID: probeModelsID}) + "\n",
	}
}

// ParseModels reads the stdout of a ModelProbe run. The Catalog names the
// model and level Pi is configured to start on.
func ParseModels(stdout []byte) (agentwire.Catalog, error) {
	var (
		st       stateData
		listed   modelsData
		answered bool
		refusal  string
	)
	for line := range bytes.SplitSeq(stdout, []byte("\n")) {
		var f frame
		if json.Unmarshal(line, &f) != nil || f.Type != "response" {
			continue
		}
		var id string
		_ = json.Unmarshal(f.ID, &id)
		switch id {
		case probeStateID:
			if !f.failed() {
				_ = json.Unmarshal(f.Data, &st)
			}
		case probeModelsID:
			answered = true
			if f.failed() || json.Unmarshal(f.Data, &listed) != nil {
				refusal = string(f.Error)
				listed.Models = nil
			}
		}
	}
	models := catalogModels(listed.Models)
	switch {
	case len(models) > 0:
		return agentwire.Catalog{Models: models, Model: st.model(), Effort: string(st.ThinkingLevel)}, nil
	case st.signedOut() || signInError(refusal):
		return agentwire.Catalog{}, errors.New(signInHint)
	case !answered:
		return agentwire.Catalog{}, errors.New("pi did not list its models")
	case refusal != "":
		return agentwire.Catalog{}, errors.New("pi did not list its models: " + refusal)
	}
	return agentwire.Catalog{}, errors.New("pi listed no models")
}
