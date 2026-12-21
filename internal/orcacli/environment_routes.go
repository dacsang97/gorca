package orcacli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/text/unicode/norm"
)

// environmentRoute maps the environment, host, profile, and port commands
// whose behavior is backed by a runtime RPC. Commands that read or update the
// local saved-environment catalog are handled separately.
func environmentRoute(key string, parsed ParsedArgs, params map[string]any) (string, bool) {
	switch key {
	case "environment doctor":
		return "environment.doctor", true
	case "environment status", "environment update", "environment rollback", "environment recover", "environment stop", "environment forget", "environment cancel-stop":
		if selector, ok := parsed.StringFlag("environment"); ok {
			params["selector"] = selector
		}
		delete(params, "environment")
		delete(params, "yes")
		if key == "environment update" {
			if parsed.BoolFlag("force") && parsed.BoolFlag("yes") {
				params["endInProcessTerminals"] = true
			}
		}
		return managedEnvironmentMethod(key), true
	case "host name":
		if name, ok := parsed.StringFlag("name"); ok {
			delete(params, "name")
			params["machineName"] = name
			return "settings.update", true
		}
		return "status.get", true
	case "host rm":
		host, _ := parsed.StringFlag("host")
		delete(params, "host")
		targetID, ok := strings.CutPrefix(strings.TrimSpace(host), "ssh:")
		if !ok {
			targetID = ""
		}
		params["targetId"] = targetID
		return "ssh.removeTarget", true
	case "ports":
		return "workspacePorts.scanHost", true
	case "profile list":
		return "profile.list", true
	case "profile use", "profile select":
		profileID, ok := parsed.StringFlag("profile")
		if !ok {
			profileID, _ = parsed.StringFlag("id")
		}
		delete(params, "profile")
		delete(params, "id")
		params["profileId"] = profileID
		return "profile.setActive", true
	default:
		return "", false
	}
}

func managedEnvironmentMethod(key string) string {
	switch key {
	case "environment status":
		return "managedServer.status"
	case "environment update":
		return "managedServer.update"
	case "environment rollback":
		return "managedServer.rollback"
	case "environment recover":
		return "managedServer.recover"
	case "environment stop":
		return "managedServer.stop"
	case "environment forget":
		return "managedServer.forget"
	case "environment cancel-stop":
		return "managedServer.cancelStop"
	default:
		return ""
	}
}

// isLocalEnvironmentCommand marks commands whose selector or catalog belongs
// to this CLI's profile, regardless of ORCA_ENVIRONMENT or pairing variables.
func isLocalEnvironmentCommand(key string) bool {
	switch key {
	case "environment add", "environment list", "environment show", "environment rm", "host list", "profile state exports", "profile state rollback":
		return true
	default:
		return false
	}
}

func runLocalEnvironmentCommand(ctx context.Context, key string, parsed ParsedArgs, userDataPath string, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
	switch key {
	case "environment list":
		catalog, err := readEnvironmentCatalog(userDataPath)
		if err != nil {
			return 1, environmentCatalogError(err), true
		}
		environments := catalog.Summaries()
		if jsonOut {
			writeCLISuccess(stdout, "local", "local", mustJSON(map[string]any{"environments": environments}), true)
		} else {
			fmt.Fprintln(stdout, formatEnvironmentSummaries(environments))
		}
		return 0, nil, true
	case "environment show":
		selector, ok := parsed.StringFlag("environment")
		if !ok || strings.TrimSpace(selector) == "" {
			return 1, newCLIError("invalid_argument", "Missing required --environment", nil), true
		}
		if isLocalEnvironmentSelector(selector) {
			return 1, newCLIError("invalid_argument", "--environment local names this machine's own Orca, not a saved environment.", nil), true
		}
		catalog, err := readEnvironmentCatalog(userDataPath)
		if err != nil {
			return 1, environmentCatalogError(err), true
		}
		environment, ok := findSavedEnvironment(catalog.Summaries(), selector)
		if !ok {
			return 1, newCLIError("selector_not_found", "Saved environment not found: "+selector, nil), true
		}
		if jsonOut {
			writeCLISuccess(stdout, "local", "local", mustJSON(map[string]any{"environment": environment}), true)
		} else {
			fmt.Fprintln(stdout, formatEnvironmentSummary(environment))
		}
		return 0, nil, true
	case "environment rm":
		selector, ok := parsed.StringFlag("environment")
		if !ok || strings.TrimSpace(selector) == "" {
			return 1, newCLIError("invalid_argument", "Missing required --environment", nil), true
		}
		if isLocalEnvironmentSelector(selector) {
			return 1, newCLIError("invalid_argument", "--environment local names this machine's own Orca, not a saved environment.", nil), true
		}
		catalog, err := readEnvironmentCatalog(userDataPath)
		if err != nil {
			return 1, environmentCatalogError(err), true
		}
		environment, ok := findSavedEnvironment(catalog.Summaries(), selector)
		if !ok {
			return 1, newCLIError("selector_not_found", "Saved environment not found: "+selector, nil), true
		}
		if err := orcarpc.RemoveSavedRemote(userDataPath, environment.ID); err != nil {
			return 1, environmentCatalogError(err), true
		}
		if jsonOut {
			writeCLISuccess(stdout, "local", "local", mustJSON(map[string]any{"removed": environment}), true)
		} else {
			fmt.Fprintf(stdout, "Removed environment %s (%s).\n", environment.Name, environment.ID)
		}
		return 0, nil, true
	case "environment add":
		name, ok := parsed.StringFlag("name")
		if !ok || strings.TrimSpace(name) == "" {
			return 1, newCLIError("invalid_argument", "Missing required --name", nil), true
		}
		if isLocalEnvironmentSelector(name) {
			return 1, newCLIError("invalid_argument", "`local` is reserved: --environment local always means this machine's own Orca. Save the environment under another name.", nil), true
		}
		pairingCode, ok := parsed.StringFlag("pairing-code")
		if !ok || strings.TrimSpace(pairingCode) == "" {
			return 1, newCLIError("invalid_argument", "Missing required --pairing-code", nil), true
		}
		if err := os.MkdirAll(userDataPath, 0o700); err != nil {
			return 1, newCLIError("runtime_error", err.Error(), nil), true
		}
		endpoint, err := orcarpc.RemoteAccessLinkEndpoint(pairingCode)
		if err != nil {
			return 1, newCLIError("invalid_argument", err.Error(), nil), true
		}
		summary, err := orcarpc.AddRemoteAccessLinkWithName(ctx, userDataPath, pairingCode, name, orcarpc.ConnectOptions{
			RemoteHTTPClient: orcarpc.TailnetHTTPClient(endpoint, userDataPath, nil),
		})
		if err != nil {
			return 1, pairingAddError(err), true
		}
		if jsonOut {
			writeCLISuccess(stdout, "local", "local", mustJSON(map[string]any{"environment": summary}), true)
		} else {
			fmt.Fprintf(stdout, "Saved environment %s (%s).\n", summary.Name, summary.ID)
		}
		return 0, nil, true
	case "profile state exports", "profile state rollback":
		return 1, newCLIError("unsupported_operation", "GOrca does not support Orca profile-state exports or rollback for this profile format.", nil), true
	default:
		return 0, nil, false
	}
}

func validateEnvironmentCommand(key string, parsed ParsedArgs) *CLIError {
	switch key {
	case "environment status", "environment update", "environment rollback", "environment recover", "environment stop", "environment forget", "environment cancel-stop":
		selector, ok := parsed.StringFlag("environment")
		if !ok || strings.TrimSpace(selector) == "" {
			return newCLIError("invalid_argument", "Missing required --environment", nil)
		}
		if isLocalEnvironmentSelector(selector) {
			return newCLIError("invalid_argument", "--environment local names this machine's own Orca, not a managed server.", nil)
		}
	case "host rm":
		host, ok := parsed.StringFlag("host")
		if !ok || !strings.HasPrefix(strings.TrimSpace(host), "ssh:") || strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(host), "ssh:")) == "" {
			return newCLIError("invalid_argument", "host rm requires --host ssh:<target-id>.", nil)
		}
	}
	switch key {
	case "environment stop", "environment forget":
		if !parsed.BoolFlag("yes") {
			return newCLIError("confirmation_required", "Re-run with --yes to confirm this environment action.", nil)
		}
	case "environment recover":
		if parsed.BoolFlag("accept-changed-state") && !parsed.BoolFlag("yes") {
			return newCLIError("confirmation_required", "Re-run with --accept-changed-state --yes to confirm recovery.", nil)
		}
	}
	return nil
}

func runEnvironmentRuntimeCommand(ctx context.Context, tr *cliTransport, key string, parsed ParsedArgs, userDataPath string, jsonOut bool, stdout io.Writer) (int, *CLIError, bool) {
	if key == "host list" {
		result, runtimeID, err := localHostList(ctx, tr, userDataPath)
		if err != nil {
			return 1, err, true
		}
		if jsonOut {
			writeCLISuccess(stdout, "local", runtimeID, result, true)
			return 0, nil, true
		}
		var payload struct {
			Hosts []localHostEntry `json:"hosts"`
		}
		if json.Unmarshal(result, &payload) != nil {
			return 1, newCLIError("invalid_runtime_response", "The local host list was malformed.", nil), true
		}
		fmt.Fprintln(stdout, formatLocalHostList(payload.Hosts))
		return 0, nil, true
	}
	if key != "host name" {
		return 0, nil, false
	}
	if name, ok := parsed.StringFlag("name"); ok {
		if _, _, cErr := tr.callFn(ctx, "settings.update", map[string]any{"machineName": name}); cErr != nil {
			return 1, cErr, true
		}
	}
	raw, runtimeID, cErr := tr.callFn(ctx, "status.get", map[string]any{})
	if cErr != nil {
		return 1, cErr, true
	}
	var status orcarpc.StatusResult
	if json.Unmarshal(raw, &status) != nil {
		return 1, newCLIError("invalid_runtime_response", "The runtime returned an invalid status.", nil), true
	}
	result := struct {
		MachineName string `json:"machineName,omitempty"`
		Platform    string `json:"platform,omitempty"`
	}{MachineName: status.MachineName, Platform: status.HostPlatform}
	encoded, _ := json.Marshal(result)
	if jsonOut {
		writeCLISuccess(stdout, "status.get", runtimeID, encoded, true)
	} else {
		name := result.MachineName
		if name == "" {
			name = "unknown"
		}
		if result.Platform != "" {
			fmt.Fprintf(stdout, "%s (%s)\n", name, result.Platform)
		} else {
			fmt.Fprintln(stdout, name)
		}
	}
	return 0, nil, true
}

type localHostEntry struct {
	Kind             string `json:"kind"`
	Name             string `json:"name"`
	ID               string `json:"id"`
	Selector         string `json:"selector"`
	Platform         string `json:"platform,omitempty"`
	MachineName      string `json:"machineName,omitempty"`
	Connected        *bool  `json:"connected,omitempty"`
	ConnectionStatus string `json:"connectionStatus,omitempty"`
}

func localHostList(ctx context.Context, tr *cliTransport, userDataPath string) (json.RawMessage, string, *CLIError) {
	rawTargets, _, callErr := tr.callFn(ctx, "ssh.listTargets", map[string]any{})
	if callErr != nil {
		return nil, "", callErr
	}
	var targets struct {
		Targets []struct {
			ID               string `json:"id"`
			Label            string `json:"label"`
			Host             string `json:"host"`
			Connected        *bool  `json:"connected"`
			ConnectionStatus string `json:"connectionStatus,omitempty"`
			RemotePlatform   string `json:"remotePlatform,omitempty"`
		} `json:"targets"`
	}
	if json.Unmarshal(rawTargets, &targets) != nil {
		return nil, "", newCLIError("invalid_runtime_response", "The runtime returned an invalid SSH host list.", nil)
	}
	statusRaw, runtimeID, callErr := tr.callFn(ctx, "status.get", map[string]any{})
	if callErr != nil {
		return nil, "", callErr
	}
	var status orcarpc.StatusResult
	if json.Unmarshal(statusRaw, &status) != nil {
		return nil, "", newCLIError("invalid_runtime_response", "The runtime returned an invalid status.", nil)
	}
	catalog, err := readEnvironmentCatalog(userDataPath)
	if err != nil {
		return nil, "", environmentCatalogError(err)
	}
	hosts := []localHostEntry{{
		Kind:        "local",
		Name:        "this machine",
		ID:          "local",
		Selector:    "--host local",
		Platform:    firstNonEmptyStr(status.HostPlatform, runtime.GOOS),
		MachineName: status.MachineName,
	}}
	for _, target := range targets.Targets {
		name := target.Label
		if name == "" {
			name = target.Host
		}
		hosts = append(hosts, localHostEntry{
			Kind:             "ssh",
			Name:             name,
			ID:               target.ID,
			Selector:         "--host ssh:" + target.ID,
			Platform:         target.RemotePlatform,
			Connected:        target.Connected,
			ConnectionStatus: target.ConnectionStatus,
		})
	}
	for _, environment := range catalog.Summaries() {
		hosts = append(hosts, localHostEntry{
			Kind:     "environment",
			Name:     environment.Name,
			ID:       environment.ID,
			Selector: "--environment " + strconv.Quote(environment.Name),
			Platform: environment.HostPlatform,
		})
	}
	encoded, err := json.Marshal(map[string]any{"hosts": hosts})
	if err != nil {
		return nil, "", newCLIError("runtime_error", err.Error(), nil)
	}
	return encoded, firstNonEmptyStr(runtimeID, status.RuntimeID, tr.runtimeID), nil
}

func formatLocalHostList(hosts []localHostEntry) string {
	labels := map[string]string{"local": "local", "ssh": "ssh target", "environment": "orca server"}
	lines := make([]string, 0, len(hosts))
	for _, host := range hosts {
		line := fmt.Sprintf("%-11s %s", labels[host.Kind], host.Name)
		if host.MachineName != "" {
			line += " (" + host.MachineName + ")"
		}
		platform := host.Platform
		if platform == "" {
			platform = "platform unknown"
		}
		line += "  " + platform
		if host.Kind == "ssh" {
			connection := "connection unknown"
			if host.Connected != nil {
				if *host.Connected {
					connection = "connected"
				} else {
					connection = "not connected"
				}
				if host.ConnectionStatus != "" {
					connection += " (" + host.ConnectionStatus + ")"
				}
			}
			line += "  " + connection
		}
		line += "  ->  " + host.Selector
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func readEnvironmentCatalog(userDataPath string) (orcarpc.SavedRemoteCatalog, error) {
	catalog, err := orcarpc.ReadSavedRemoteCatalog(userDataPath)
	if errors.Is(err, os.ErrNotExist) {
		return orcarpc.SavedRemoteCatalog{}, nil
	}
	return catalog, err
}

func environmentCatalogError(err error) *CLIError {
	code := "runtime_error"
	if strings.Contains(strings.ToLower(err.Error()), "not found") {
		code = "selector_not_found"
	}
	return newCLIError(code, orcarpc.RedactSecrets(err.Error()), nil)
}

func pairingAddError(err error) *CLIError {
	message := orcarpc.RedactSecrets(err.Error())
	if strings.Contains(message, "Invalid or incompatible") || strings.Contains(message, "pairing code") || strings.Contains(message, "access link") || strings.Contains(message, "single unbroken line") || strings.Contains(message, "already saved") || strings.Contains(message, "already uses that name") {
		return newCLIError("invalid_argument", message, nil)
	}
	return newCLIError("runtime_unavailable", message, nil)
}

func findSavedEnvironment(environments []orcarpc.SavedRemoteSummary, selector string) (orcarpc.SavedRemoteSummary, bool) {
	selector = strings.TrimSpace(strings.TrimPrefix(selector, "id:"))
	wantedName := normalizeTypedName(selector)
	for _, environment := range environments {
		if environment.ID == selector || normalizeTypedName(environment.Name) == wantedName {
			return environment, true
		}
	}
	return orcarpc.SavedRemoteSummary{}, false
}

func isLocalEnvironmentSelector(value string) bool {
	return normalizeTypedName(value) == "local"
}

func normalizeTypedName(value string) string {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '\'' || value[0] == '"') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	return norm.NFC.String(strings.ToLower(strings.TrimSpace(value)))
}

func formatEnvironmentSummaries(environments []orcarpc.SavedRemoteSummary) string {
	if len(environments) == 0 {
		return "No saved environments."
	}
	lines := make([]string, 0, len(environments))
	for _, environment := range environments {
		host := environment.Host
		if host == "" {
			host = "no-endpoint"
		}
		lines = append(lines, environment.ID+"  "+environment.Name+"  "+host)
	}
	return strings.Join(lines, "\n")
}

func formatEnvironmentSummary(environment orcarpc.SavedRemoteSummary) string {
	lines := []string{"id: " + environment.ID, "name: " + environment.Name}
	if environment.Host != "" {
		lines = append(lines, "host: "+environment.Host)
	}
	if environment.HostKeyFingerprint != "" {
		lines = append(lines, "hostKeyFingerprint: "+environment.HostKeyFingerprint)
	}
	if environment.Unavailable != "" {
		lines = append(lines, "unavailable: "+environment.Unavailable)
	}
	return strings.Join(lines, "\n")
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("null")
	}
	return encoded
}
