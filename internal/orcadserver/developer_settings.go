package orcadserver

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
)

const developerConfigFile = "gorca-developer.json"

// developerConfig is gorca-developer.json. Fields of the removed MCP server
// that older builds wrote there are ignored when read and dropped on save.
type developerConfig struct {
	DeveloperMode bool `json:"developerMode"`
}

// developerSettings holds Developer Mode of one Orcad profile. While it is on,
// `orca debug` may read this profile's logs and runtime state, locally and
// from paired desktops.
type developerSettings struct {
	root    string
	nsDev   bool
	started time.Time

	mu  sync.Mutex
	cfg developerConfig
}

func newDeveloperSettings(root string, nsDev bool) *developerSettings {
	d := &developerSettings{root: root, nsDev: nsDev, started: time.Now()}
	if raw, err := os.ReadFile(filepath.Join(root, developerConfigFile)); err == nil {
		_ = json.Unmarshal(raw, &d.cfg)
	}
	return d
}

func (d *developerSettings) build() string {
	if d.nsDev {
		return "development"
	}
	return "production"
}

func (d *developerSettings) enabled() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cfg.DeveloperMode
}

func (d *developerSettings) status() orcarpc.DeveloperStatus {
	return orcarpc.DeveloperStatus{
		DeveloperMode: d.enabled(),
		Build:         d.build(),
		Logs:          developerLogFiles(d.root),
	}
}

func (d *developerSettings) setDeveloperMode(on bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cfg.DeveloperMode == on {
		return nil
	}
	next := d.cfg
	next.DeveloperMode = on
	raw, err := json.Marshal(next)
	if err == nil {
		err = orcad.WritePrivateFileAtomic(filepath.Join(d.root, developerConfigFile), raw)
	}
	if err != nil {
		return errors.New("Could not save Developer settings")
	}
	d.cfg = next
	return nil
}

// developerStatus adds where the gorca-debug skill is installed, for Settings.
func (s *runtimeServer) developerStatus() orcarpc.DeveloperStatus {
	st := s.developer.status()
	if env, detected, rpcErr := orchestrationSkillEnv(); rpcErr == nil {
		skill := env.SkillsStatus(orcaskills.DebugSkills, detected)
		st.DebugSkill = &skill
	}
	return st
}

func (s *runtimeServer) dispatchOwnerDeveloper(req localrpc.Request) (any, *orcarpc.RPCError) {
	if s.developer == nil {
		return nil, rpcError("unavailable", "Developer settings are not available in this runtime")
	}
	switch req.Method {
	case "gorca.developer.status":
	case "gorca.developer.configure":
		var patch orcarpc.DeveloperPatch
		if json.Unmarshal(req.Params, &patch) != nil {
			return nil, rpcError("invalid_argument", "Expected Developer settings")
		}
		if patch.DeveloperMode != nil {
			if err := s.developer.setDeveloperMode(*patch.DeveloperMode); err != nil {
				return nil, rpcError("developer_settings_failed", err.Error())
			}
		}
		if patch.DebugSkillInstalled != nil {
			env, detected, rpcErr := orchestrationSkillEnv()
			if rpcErr != nil {
				return nil, rpcErr
			}
			var err error
			if *patch.DebugSkillInstalled {
				_, err = env.InstallSkills(orcaskills.DebugSkills, detected)
			} else {
				_, err = env.RemoveSkills(orcaskills.DebugSkills, detected)
			}
			if err != nil {
				return nil, rpcError("skill_install_failed", err.Error())
			}
		}
	default:
		return nil, rpcError("method_not_found", "Unknown Developer method")
	}
	return s.developerStatus(), nil
}
