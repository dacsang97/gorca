package agenthooks

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed assets/gorca-agent-status-template.ts
var rawExtensionTemplate string

const gorcaExtensionFileName = "gorca-agent-status.ts"

func piAgentDir(provider, homeDir string) string {
	if provider == ProviderOmp {
		if env := strings.TrimSpace(os.Getenv("OMP_CODING_AGENT_DIR")); env != "" && filepath.IsAbs(env) {
			return env
		}
	}
	if env := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); env != "" && filepath.IsAbs(env) {
		return env
	}
	if provider == ProviderOmp {
		if configDir := os.Getenv("PI_CONFIG_DIR"); configDir != "" {
			return filepath.Join(homeDir, configDir, "agent")
		}
		return filepath.Join(homeDir, ".omp", "agent")
	}
	return filepath.Join(homeDir, ".pi", "agent")
}

func piExtensionFilePath(provider, homeDir string) string {
	return filepath.Join(piAgentDir(provider, homeDir), "extensions", gorcaExtensionFileName)
}

// BuiltExtensionSource returns the stamped GOrca TypeScript extension source for `pi` or `omp`.
func BuiltExtensionSource(provider string) string {
	isOmp := "false"
	ownedEnv := EnvPiOwnerPID
	prov := ProviderPi
	if provider == ProviderOmp {
		isOmp = "true"
		ownedEnv = EnvOmpOwnerPID
		prov = ProviderOmp
	}
	toolInputKeys, _ := json.Marshal(toolInputKeysByTool)
	rendered := strings.NewReplacer(
		"__GORCA_PROVIDER__", prov,
		"__GORCA_IS_OMP__", isOmp,
		"__GORCA_OWNED_ENV__", ownedEnv,
		"__GORCA_TOOL_INPUT_KEYS__", string(toolInputKeys),
	).Replace(rawExtensionTemplate)
	return StampManagedArtifact(rendered, "//")
}

// InstallPiFamilyExtension installs or repairs GOrca's standalone extension file
// (`gorca-agent-status.ts`) inside `~/.pi/agent/extensions` or `~/.omp/agent/extensions`,
// never touching `orca-agent-status.ts` or any user extension.
func InstallPiFamilyExtension(provider, homeDir string) error {
	if provider != ProviderPi && provider != ProviderOmp {
		return fmt.Errorf("unsupported pi-family provider %q", provider)
	}
	extPath := piExtensionFilePath(provider, homeDir)
	stamped := BuiltExtensionSource(provider)
	return WriteOwnedArtifact(extPath, []byte(stamped), managedExtensionMarker, 0o600)
}

// RemovePiFamilyExtension removes only GOrca's unmodified `gorca-agent-status.ts` file.
func RemovePiFamilyExtension(provider, homeDir string) error {
	if provider != ProviderPi && provider != ProviderOmp {
		return fmt.Errorf("unsupported pi-family provider %q", provider)
	}
	return RemoveOwnedArtifact(piExtensionFilePath(provider, homeDir), managedExtensionMarker)
}

// InspectPiFamilyStatus reports `not_installed`, `unsupported`, `ready`, `disabled`, or `error`
// for Pi or Oh My Pi without modifying files on disk.
func InspectPiFamilyStatus(provider, homeDir string, enabled bool) ProviderStatus {
	extPath := piExtensionFilePath(provider, homeDir)
	st, ok := inspectProviderPreflight(provider, homeDir, extPath, enabled)
	if !ok {
		return st
	}
	if okArt, detail := inspectManagedRegularArtifact(
		extPath,
		managedExtensionMarker,
		fmt.Sprintf("GOrca %s extension is not installed yet.", st.DisplayName),
		fmt.Sprintf("Refused customized %s extension file; revert or remove %s manually.", st.DisplayName, gorcaExtensionFileName),
	); !okArt {
		st.State = "error"
		st.Detail = detail
		return st
	}
	st.State = "ready"
	return st
}
