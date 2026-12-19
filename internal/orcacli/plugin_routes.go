package orcacli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// pluginLocalCommands are commands the reference Orca CLI handles without
// dispatching a single runtime RPC. GOrca does not yet include the plugin
// authoring toolchain, so runLocalPluginCommand reports that explicitly.
var pluginLocalCommands = map[string]bool{
	"plugin check":         true,
	"plugin create":        true,
	"plugin inspect":       true,
	"plugin release-entry": true,
	"plugin test":          true,
	"plugin types":         true,
	"plugin validate":      true,
	"plugin dev watch":     true,
}

// isLocalPluginCommand reports commands handled by the CLI on this machine,
// before any Orca runtime connection is opened.
func isLocalPluginCommand(key string) bool {
	return pluginLocalCommands[key]
}

// runLocalPluginCommand keeps local authoring commands from falling through to
// the generic plugin RPC route. These operations need Orca's plugin authoring
// toolchain, which GOrca does not currently ship.
func runLocalPluginCommand(key string) (int, *CLIError, bool) {
	if !isLocalPluginCommand(key) {
		return 0, nil, false
	}
	message := fmt.Sprintf("`%s` is handled locally by Orca and is not implemented by GOrca.", key)
	if key == "plugin dev watch" {
		message = "`plugin dev watch` needs Orca's local plugin file watcher, which GOrca does not implement."
	}
	return 1, newCLIError("unsupported", message, nil), true
}

// mcpLocalCommands are local process bridges rather than one-shot runtime RPCs.
// GOrca cannot start or bridge the configured agent-side MCP process yet.
var mcpLocalCommands = map[string]bool{
	"mcp connect": true,
	"mcp env":     true,
	"mcp exec":    true,
}

func isLocalMcpCommand(key string) bool {
	return mcpLocalCommands[key]
}

func runLocalMcpCommand(key string) (int, *CLIError, bool) {
	if !isLocalMcpCommand(key) {
		return 0, nil, false
	}
	return 1, newCLIError("unsupported", fmt.Sprintf("`%s` runs a local agent MCP bridge, which GOrca does not implement.", key), nil), true
}

// pluginRoute maps commands that make a direct runtime call to the exact RPC
// method used by Orca's CLI. It also replaces the generic CLI flag map with the
// RPC's parameter shape. Local authoring and bridge commands deliberately
// return false so their local handlers can run before connecting to a host.
func pluginRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	switch key {
	case "mcp list":
		replaceParams(p, nil)
		return "mcpServers.list", true
	case "skills installed":
		replaceParams(p, nil)
		return "skills.discover", true
	case "skills share":
		params := map[string]any{}
		if values := stringList(p["skill"]); len(values) > 0 {
			params["skillSelectors"] = values
		}
		copyStringParam(params, "bundleName", p, "bundleName")
		copyStringParam(params, "releaseNotes", p, "releaseNotes")
		replaceParams(p, params)
		return "skills.share", true
	case "plugin list":
		replaceParams(p, nil)
		return "plugins.list", true
	case "plugin logs":
		replaceParams(p, pluginParams(p, "pluginKey"))
		return "plugins.getLogs", true
	case "plugin restart":
		replaceParams(p, pluginParams(p, "pluginKey"))
		return "plugins.restart", true
	case "plugin enable", "plugin disable":
		params := pluginParams(p, "pluginKey")
		params["enabled"] = key == "plugin enable"
		if key == "plugin enable" {
			copyStringParam(params, "approvalFingerprint", p, "approve")
		}
		replaceParams(p, params)
		return "plugins.setEnabled", true
	case "plugin system on", "plugin system off":
		replaceParams(p, map[string]any{"enabled": key == "plugin system on"})
		return "plugins.setSystemEnabled", true
	case "plugin dev load":
		params := map[string]any{}
		copyStringParam(params, "path", p, "dir")
		copyStringParam(params, "approvalFingerprint", p, "approve")
		replaceParams(p, params)
		return "plugins.devLoad", true
	case "plugin dev reload":
		params := map[string]any{}
		if stringParam(p, "dir") != "" {
			copyStringParam(params, "path", p, "dir")
			copyStringParam(params, "approvalFingerprint", p, "approve")
			replaceParams(p, params)
			return "plugins.devLoad", true
		}
		replaceParams(p, nil)
		return "plugins.refresh", true
	case "plugin dev inspect":
		replaceParams(p, pluginParams(p, "pluginKey"))
		return "plugins.devInspect", true
	case "plugin dev unload":
		replaceParams(p, map[string]any{"pluginTarget": stringParam(p, "target")})
		return "plugins.devUnload", true
	case "plugin dev emit", "plugin dev hook":
		params := map[string]any{"pluginTarget": stringParam(p, "target")}
		copyStringParam(params, "event", p, "event")
		copyStringParam(params, "payloadJSON", p, "data")
		replaceParams(p, params)
		if key == "plugin dev hook" {
			return "plugins.devHook", true
		}
		return "plugins.devEmit", true
	case "plugin dev request":
		params := map[string]any{"pluginTarget": stringParam(p, "target")}
		copyStringParam(params, "name", p, "name")
		copyStringParam(params, "inputJSON", p, "data")
		copyStringParam(params, "panel", p, "panel")
		if v, ok := p["timeoutMs"]; ok {
			params["timeoutMs"] = v
		}
		replaceParams(p, params)
		return "plugins.devRequest", true
	case "plugin catalog list":
		replaceParams(p, nil)
		return "plugins.catalogList", true
	case "plugin catalog add":
		params := map[string]any{}
		copyStringParam(params, "input", p, "source")
		copyStringParam(params, "ref", p, "ref")
		copyStringParam(params, "approvalFingerprint", p, "approve")
		replaceParams(p, params)
		return "plugins.catalogAdd", true
	case "plugin catalog rm", "plugin catalog remove":
		replaceParams(p, map[string]any{"catalog": stringParam(p, "catalog")})
		return "plugins.catalogRemove", true
	case "plugin install":
		params := map[string]any{"sourceInput": stringParam(p, "source")}
		copyStringParam(params, "catalog", p, "catalog")
		copyStringParam(params, "ref", p, "ref")
		copyStringParam(params, "approvalFingerprint", p, "approve")
		replaceParams(p, params)
		return "plugins.install", true
	case "plugin update":
		if parsed.BoolFlag("all") {
			params := map[string]any{"all": true}
			if value, ok := p["plugin"]; ok {
				params["pluginKey"] = value
			}
			replaceParams(p, params)
			return "plugins.update", true
		}
		params := pluginParams(p, "pluginKey")
		copyStringParam(params, "approvalFingerprint", p, "approve")
		replaceParams(p, params)
		return "plugins.update", true
	case "plugin uninstall", "plugin rm":
		replaceParams(p, pluginParams(p, "pluginKey"))
		return "plugins.uninstall", true
	case "plugin open":
		params := pluginParams(p, "pluginKey")
		copyStringParam(params, "panelId", p, "panel")
		copyStringParam(params, "filePath", p, "editor")
		replaceParams(p, params)
		return "plugins.open", true
	case "plugin shot":
		return pluginShotRoute(parsed, p)
	}
	return "", false
}

func pluginShotRoute(parsed ParsedArgs, p map[string]any) (string, bool) {
	params := map[string]any{}
	copyStringParam(params, "pluginKey", p, "plugin")
	copyStringParam(params, "colorScheme", p, "theme")
	if message := pluginShotFlagError(parsed); message != "" {
		params["invalidShotFlags"] = message
	}
	if parsed.BoolFlag("status-bar") {
		params["region"] = "status-bar"
		replaceParams(p, params)
		return "plugins.shotChrome", true
	}
	if parsed.BoolFlag("window") {
		params["region"] = "window"
		replaceParams(p, params)
		return "plugins.shotChrome", true
	}
	if stringParam(p, "editor") != "" {
		copyStringParam(params, "filePath", p, "editor")
		if value, ok := p["width"]; ok {
			params["width"] = value
		}
		if value, ok := p["height"]; ok {
			params["height"] = value
		}
		if value, ok := p["act"]; ok {
			params["actsJSON"] = value
		}
		if parsed.BoolFlag("in-place") {
			params["inPlace"] = true
		}
		replaceParams(p, params)
		return "plugins.shotEditor", true
	}
	if stringParam(p, "scenario") != "" {
		copyStringParam(params, "panelId", p, "panel")
		if value, ok := p["width"]; ok {
			params["width"] = value
		}
		copyStringParam(params, "scenario", p, "scenario")
		replaceParams(p, params)
		return "plugins.shotReplay", true
	}
	copyStringParam(params, "panelId", p, "panel")
	if value, ok := p["width"]; ok {
		params["width"] = value
	}
	if value, ok := p["act"]; ok {
		params["actsJSON"] = value
	}
	replaceParams(p, params)
	return "plugins.shot", true
}

// preparePluginRouteParams resolves values that need the local host selection
// or current working directory after pluginRoute has selected the RPC method.
func preparePluginRouteParams(_ context.Context, tr *cliTransport, key string, params map[string]any, cwd string) *CLIError {
	switch key {
	case "skills installed":
		if err := requireLocalSkillFilesystem(tr, "installed"); err != nil {
			return err
		}
		params["cwd"] = effectiveCWD(cwd)
	case "skills share":
		if err := requireLocalSkillFilesystem(tr, "share"); err != nil {
			return err
		}
		selectors := stringList(params["skillSelectors"])
		for _, selector := range selectors {
			if selector == "" {
				return newCLIError("invalid_argument", "Missing value for --skill", nil)
			}
		}
		if len(selectors) == 0 {
			return newCLIError("invalid_argument", "Select at least one installed skill with --skill. Run `"+InvokedCLICommandName()+" skills installed` to list them.", nil)
		}
		label := stringParam(params, "bundleName")
		if label == "" {
			return newCLIError("invalid_argument", "Missing required --bundle-name.", nil)
		}
		bundleName := normalizeSkillBundleName(label)
		if bundleName == "" {
			return newCLIError("invalid_argument", "--bundle-name must contain at least one English letter or number.", nil)
		}
		params["skillSelectors"] = selectors
		params["bundleName"] = bundleName
		if _, ok := params["releaseNotes"]; !ok {
			params["releaseNotes"] = ""
		}
		params["target"] = map[string]any{"cwd": effectiveCWD(cwd)}
	case "plugin install":
		source, err := resolvePluginInstallSource(tr, params, cwd)
		if err != nil {
			return err
		}
		delete(params, "sourceInput")
		delete(params, "catalog")
		delete(params, "ref")
		params["source"] = source
	case "plugin dev load", "plugin dev reload":
		if key == "plugin dev load" && stringParam(params, "path") == "" {
			return newCLIError("invalid_argument", "Missing required --dir.", nil)
		}
		if path, ok := params["path"].(string); ok && strings.TrimSpace(path) != "" {
			resolved, err := resolveHostPluginPath(tr, path, cwd)
			if err != nil {
				return err
			}
			params["path"] = resolved
		}
	case "plugin dev emit", "plugin dev hook", "plugin dev request", "plugin dev unload":
		if err := preparePluginTarget(tr, params, cwd); err != nil {
			return err
		}
		switch key {
		case "plugin dev emit", "plugin dev hook":
			if stringParam(params, "event") == "" {
				return newCLIError("invalid_argument", "Missing required event name.", nil)
			}
		case "plugin dev request":
			if stringParam(params, "name") == "" {
				return newCLIError("invalid_argument", "Missing required request name.", nil)
			}
			if value, ok := params["timeoutMs"]; ok {
				parsed, err := strconv.Atoi(fmt.Sprint(value))
				if err != nil || parsed < 1 {
					return newCLIError("invalid_argument", "--timeout-ms must be a positive integer.", nil)
				}
				params["timeoutMs"] = parsed
			}
		}
		if raw, ok := params["payloadJSON"].(string); ok {
			payload, err := parsePluginJSONFlag("--data", raw)
			if err != nil {
				return err
			}
			delete(params, "payloadJSON")
			params["payload"] = payload
		}
		if raw, ok := params["inputJSON"].(string); ok {
			input, err := parsePluginJSONFlag("--data", raw)
			if err != nil {
				return err
			}
			delete(params, "inputJSON")
			params["input"] = input
		}
	case "plugin open":
		if err := requirePluginKeyParam(params); err != nil {
			return err
		}
		if stringParam(params, "panelId") != "" && stringParam(params, "filePath") != "" {
			return newCLIError("invalid_argument", "Pass --panel or --editor, not both.", nil)
		}
		if path, ok := params["filePath"].(string); ok && strings.TrimSpace(path) != "" {
			resolved, err := resolveHostPluginPath(tr, path, cwd)
			if err != nil {
				return err
			}
			params["filePath"] = resolved
		}
	case "plugin shot":
		return preparePluginShotParams(tr, params, cwd)
	case "plugin catalog add":
		if input := stringParam(params, "input"); input == "" {
			return newCLIError("invalid_argument", "Missing required plugin catalog source.", nil)
		}
	case "plugin catalog rm", "plugin catalog remove":
		if stringParam(params, "catalog") == "" {
			return newCLIError("invalid_argument", "Missing required catalog selector.", nil)
		}
	case "plugin update":
		if params["all"] == true {
			if value := stringParam(params, "pluginKey"); value != "" {
				return newCLIError("invalid_argument", "Pass a plugin key or --all, not both.", nil)
			}
			replaceParams(params, map[string]any{"all": true})
			return nil
		}
		if err := requirePluginKeyParam(params); err != nil {
			return err
		}
	case "plugin logs", "plugin restart", "plugin dev inspect", "plugin enable", "plugin disable", "plugin uninstall":
		if err := requirePluginKeyParam(params); err != nil {
			return err
		}
		if err := requirePluginKeyParam(params); err != nil {
			return err
		}
	}
	return nil
}

func preparePluginShotParams(tr *cliTransport, params map[string]any, cwd string) *CLIError {
	if message := stringParam(params, "invalidShotFlags"); message != "" {
		return newCLIError("invalid_argument", message, nil)
	}
	delete(params, "invalidShotFlags")
	if _, scenario := params["scenario"]; scenario {
		return newCLIError("unsupported", "`plugin shot --scenario` needs Orca's local plugin renderer, which GOrca does not implement.", nil)
	}
	pluginKey := stringParam(params, "pluginKey")
	if _, localManifestLookup := params["region"]; localManifestLookup && localPluginFolderExists(tr, cwd, pluginKey) {
		return newCLIError("unsupported", "GOrca cannot read an Orca plugin folder to resolve the key for a chrome shot.", nil)
	}
	if _, localManifestLookup := params["filePath"]; localManifestLookup && localPluginFolderExists(tr, cwd, pluginKey) {
		return newCLIError("unsupported", "GOrca cannot read an Orca plugin folder to resolve the key for an editor shot.", nil)
	}
	if !isQualifiedPluginKey(pluginKey) {
		return newCLIError("invalid_argument", "Pass a plugin key such as acme.dusk; `"+InvokedCLICommandName()+" plugin list` shows them.", nil)
	}
	if scheme := stringParam(params, "colorScheme"); scheme != "" && scheme != "light" && scheme != "dark" {
		return newCLIError("invalid_argument", "--theme takes light or dark.", nil)
	}
	if _, region := params["region"]; region {
		if _, bad := params["panelId"]; bad {
			return newCLIError("invalid_argument", "--panel is not for a --status-bar or --window shot; it takes --theme and --out.", nil)
		}
		if _, bad := params["filePath"]; bad {
			return newCLIError("invalid_argument", "--editor is not for a --status-bar or --window shot; it takes --theme and --out.", nil)
		}
		for _, flag := range []string{"width", "height", "actsJSON", "inPlace"} {
			if _, bad := params[flag]; bad {
				return newCLIError("invalid_argument", "--"+camelToKebab(flag)+" is not for a --status-bar or --window shot; it takes --theme and --out.", nil)
			}
		}
	}
	if _, editor := params["filePath"]; editor {
		if _, bad := params["panelId"]; bad {
			return newCLIError("invalid_argument", "Pass --panel or --editor, not both.", nil)
		}
	} else if _, height := params["height"]; height {
		return newCLIError("invalid_argument", "--height is for an editor shot (--editor).", nil)
	}
	for _, key := range []string{"width", "height"} {
		if raw, ok := params[key]; ok {
			value, err := strconv.Atoi(fmt.Sprint(raw))
			if err != nil || value < 1 {
				return newCLIError("invalid_argument", "--"+camelToKebab(key)+" must be a positive integer.", nil)
			}
			params[key] = value
		}
	}
	if raw, ok := params["actsJSON"].(string); ok {
		var acts []any
		if err := json.Unmarshal([]byte(raw), &acts); err != nil {
			return newCLIError("invalid_argument", fmt.Sprintf("--act must be a JSON array: %v", err), nil)
		}
		delete(params, "actsJSON")
		params["acts"] = acts
	}
	if editor := stringParam(params, "filePath"); editor != "" {
		resolved, err := resolveHostPluginPath(tr, editor, cwd)
		if err != nil {
			return err
		}
		params["filePath"] = resolved
	}
	return nil
}

func localPluginFolderExists(tr *cliTransport, cwd, target string) bool {
	if tr.isRemote {
		return false
	}
	candidate := target
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(effectiveCWD(cwd), candidate)
	}
	info, err := os.Stat(candidate)
	return err == nil && info.IsDir()
}

func pluginShotFlagError(parsed ParsedArgs) string {
	statusBar := parsed.BoolFlag("status-bar")
	window := parsed.BoolFlag("window")
	if statusBar && window {
		return "Pass --status-bar or --window, not both."
	}
	if statusBar || window {
		for _, flag := range []string{"panel", "editor", "scenario", "act", "width", "height", "in-place"} {
			if parsed.HasFlag(flag) {
				region := "--status-bar"
				if window {
					region = "--window"
				}
				return fmt.Sprintf("--%s is not for a %s shot; it takes --theme and --out.", flag, region)
			}
		}
		return ""
	}
	scenario := parsed.HasFlag("scenario")
	editor := parsed.HasFlag("editor")
	if scenario && editor {
		return "Pass --scenario or --editor, not both."
	}
	if scenario && parsed.HasFlag("act") {
		return "--act drives the live panel and --scenario draws a still frame apart from it; pass one."
	}
	if editor && parsed.HasFlag("panel") {
		return "Pass --panel or --editor, not both."
	}
	if !editor && parsed.HasFlag("height") {
		return "--height is for an editor shot (--editor)."
	}
	if !editor && parsed.BoolFlag("in-place") {
		return "--in-place is for an editor shot (--editor)."
	}
	return ""
}

func preparePluginTarget(tr *cliTransport, params map[string]any, cwd string) *CLIError {
	target := stringParam(params, "pluginTarget")
	if target == "" {
		return newCLIError("invalid_argument", "Missing required plugin target.", nil)
	}
	delete(params, "pluginTarget")
	localExists := false
	if !tr.isRemote {
		candidate := target
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(effectiveCWD(cwd), candidate)
		}
		_, err := os.Stat(candidate)
		localExists = err == nil
	}
	if !localExists && isQualifiedPluginKey(target) {
		params["pluginKey"] = target
		return nil
	}
	path, err := resolveHostPluginPath(tr, target, cwd)
	if err != nil {
		return err
	}
	params["path"] = path
	return nil
}

func resolvePluginInstallSource(tr *cliTransport, params map[string]any, cwd string) (map[string]any, *CLIError) {
	input := strings.TrimSpace(stringParam(params, "sourceInput"))
	if input == "" {
		return nil, newCLIError("invalid_argument", "Missing required plugin source.", nil)
	}
	ref := strings.TrimSpace(stringParam(params, "ref"))
	catalog := strings.TrimSpace(stringParam(params, "catalog"))
	localFolder := false
	if !tr.isRemote {
		candidate := input
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(effectiveCWD(cwd), candidate)
		}
		_, statErr := os.Stat(filepath.Join(candidate, "orca-plugin.json"))
		localFolder = statErr == nil
	}
	isPath := looksLikePluginPath(input) || localFolder
	if isPath {
		if ref != "" || catalog != "" {
			flag := "ref"
			if catalog != "" {
				flag = "catalog"
			}
			return nil, newCLIError("invalid_argument", fmt.Sprintf("--%s does not apply to plugin folder %s.", flag, input), nil)
		}
		path, err := resolveHostPluginPath(tr, input, cwd)
		if err != nil {
			return nil, err
		}
		return map[string]any{"kind": "local-path", "path": path}, nil
	}
	if isQualifiedPluginKey(input) {
		if ref != "" {
			return nil, newCLIError("invalid_argument", "--ref does not apply to a catalog id; use owner/repo for a versioned install.", nil)
		}
		result := map[string]any{"kind": "catalog", "pluginKey": input}
		if catalog != "" {
			result["catalog"] = catalog
		}
		return result, nil
	}
	if catalog != "" {
		return nil, newCLIError("invalid_argument", "--catalog only applies to a catalog id such as acme.dusk.", nil)
	}
	if ref != "" {
		if strings.Contains(input, "#") || pluginSourceHasRef(input) {
			return nil, newCLIError("invalid_argument", "Pass the plugin version once: in the source or with --ref.", nil)
		}
		input += "#" + ref
	} else if match := pluginSourceShorthandRef.FindStringSubmatch(input); len(match) == 3 {
		input = match[1] + "#" + match[2]
	}
	return map[string]any{"kind": "git", "input": input}, nil
}

func resolveHostPluginPath(tr *cliTransport, value, cwd string) (string, *CLIError) {
	if strings.TrimSpace(os.Getenv("ORCA_CLI_CWD")) != "" {
		return "", newCLIError("invalid_environment", "This shell forwards orca to an Orca host on another machine, which cannot read this folder. Run the command on the machine that runs Orca, or pass --environment for an Orca server that has the folder.", nil)
	}
	if filepath.IsAbs(value) || isWindowsAbsolutePathLike(value) {
		return value, nil
	}
	if tr.isRemote {
		return "", newCLIError("invalid_argument", "Pass an absolute path on the Orca server; a relative path names a folder on this machine.", nil)
	}
	resolved, err := filepath.Abs(filepath.Join(effectiveCWD(cwd), value))
	if err != nil {
		return "", newCLIError("invalid_argument", err.Error(), nil)
	}
	return resolved, nil
}

func requireLocalSkillFilesystem(tr *cliTransport, command string) *CLIError {
	if strings.TrimSpace(os.Getenv("ORCA_CLI_CWD")) == "" && !tr.isRemote {
		return nil
	}
	return newCLIError("invalid_environment", fmt.Sprintf("gorca skills %s must run on the machine whose installed skills you want to use. Run the command from an Orca terminal on that machine.", command), nil)
}

func requirePluginKeyParam(params map[string]any) *CLIError {
	if isQualifiedPluginKey(stringParam(params, "pluginKey")) {
		return nil
	}
	return newCLIError("invalid_argument", "Pass a plugin key such as acme.dusk; `"+InvokedCLICommandName()+" plugin list` shows them.", nil)
}

func isQualifiedPluginKey(value string) bool {
	parts := strings.Split(value, ".")
	return len(parts) == 2 && isSafePluginID(parts[0]) && isSafePluginID(parts[1])
}

func isSafePluginID(value string) bool {
	if len(value) == 0 || len(value) > 64 || value == "__proto__" || value == "prototype" || value == "constructor" {
		return false
	}
	return safePluginIDPattern.MatchString(value)
}

var safePluginIDPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

var pluginSourceShorthandRef = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+)@([^@\s]+)$`)

func pluginSourceHasRef(value string) bool {
	return len(pluginSourceShorthandRef.FindStringSubmatch(value)) == 3
}

func looksLikePluginPath(value string) bool {
	return strings.HasPrefix(value, ".") || filepath.IsAbs(value) || isWindowsAbsolutePathLike(value)
}

func parsePluginJSONFlag(flag, value string) (any, *CLIError) {
	var parsed any
	if err := json.Unmarshal([]byte(value), &parsed); err != nil {
		return nil, newCLIError("invalid_argument", fmt.Sprintf("%s is not JSON: %v", flag, err), nil)
	}
	return parsed, nil
}

func pluginParams(p map[string]any, key string) map[string]any {
	params := map[string]any{}
	sourceKey := key
	if key == "pluginKey" {
		sourceKey = "plugin"
	}
	if value, ok := p[sourceKey]; ok {
		params[key] = value
	}
	return params
}

func copyStringParam(dst map[string]any, dstKey string, src map[string]any, srcKey string) {
	if value, ok := src[srcKey].(string); ok {
		if value = strings.TrimSpace(value); value != "" {
			dst[dstKey] = value
		}
	}
}

func stringParam(p map[string]any, key string) string {
	value, _ := p[key].(string)
	return strings.TrimSpace(value)
}

func stringList(value any) []string {
	switch values := value.(type) {
	case string:
		parts := strings.Split(values, RepeatedFlagSeparator)
		out := make([]string, len(parts))
		for i, value := range parts {
			out[i] = strings.TrimSpace(value)
		}
		return out
	case []string:
		out := make([]string, 0, len(values))
		for _, value := range values {
			out = append(out, strings.TrimSpace(value))
		}
		return out
	case []any:
		out := make([]string, 0, len(values))
		for _, item := range values {
			if value, ok := item.(string); ok {
				out = append(out, strings.TrimSpace(value))
			}
		}
		return out
	default:
		return nil
	}
}

func replaceParams(dst, values map[string]any) {
	for key := range dst {
		delete(dst, key)
	}
	for key, value := range values {
		dst[key] = value
	}
}

func normalizeSkillBundleName(value string) string {
	value = norm.NFKD.String(value)
	var normalized strings.Builder
	for _, char := range value {
		if char >= '\u0300' && char <= '\u036f' {
			continue
		}
		char = unicode.ToLower(char)
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '.' || char == '-' {
			normalized.WriteRune(char)
		} else {
			normalized.WriteByte('-')
		}
	}
	result := skillBundleRuns.ReplaceAllString(normalized.String(), "-")
	result = strings.Trim(result, "-.")
	if len(result) > 64 {
		result = result[:64]
	}
	return strings.TrimRight(result, "-.")
}

var skillBundleRuns = regexp.MustCompile(`[-.]{2,}`)
