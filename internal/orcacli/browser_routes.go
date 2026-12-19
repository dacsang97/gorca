package orcacli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var browserRPCMethods = map[string]string{
	"extension list":          "browser.extensionList",
	"extension reload":        "browser.extensionReload",
	"open-url":                "browser.openUrl",
	"snapshot":                "browser.snapshot",
	"screenshot":              "browser.screenshot",
	"goto":                    "browser.goto",
	"back":                    "browser.back",
	"reload":                  "browser.reload",
	"forward":                 "browser.forward",
	"eval":                    "browser.eval",
	"scroll":                  "browser.scroll",
	"wait":                    "browser.wait",
	"pdf":                     "browser.pdf",
	"full-screenshot":         "browser.fullScreenshot",
	"click":                   "browser.click",
	"dblclick":                "browser.dblclick",
	"fill":                    "browser.fill",
	"type":                    "browser.type",
	"select":                  "browser.select",
	"check":                   "browser.check",
	"uncheck":                 "browser.check",
	"focus":                   "browser.focus",
	"clear":                   "browser.clear",
	"select-all":              "browser.selectAll",
	"keypress":                "browser.keypress",
	"hover":                   "browser.hover",
	"drag":                    "browser.drag",
	"upload":                  "browser.upload",
	"scrollintoview":          "browser.scrollIntoView",
	"get":                     "browser.get",
	"is":                      "browser.is",
	"inserttext":              "browser.keyboardInsertText",
	"mouse click":             "browser.mouseClick",
	"mouse move":              "browser.mouseMove",
	"mouse down":              "browser.mouseDown",
	"mouse up":                "browser.mouseUp",
	"mouse wheel":             "browser.mouseWheel",
	"find":                    "browser.find",
	"download":                "browser.download",
	"highlight":               "browser.highlight",
	"tab list":                "browser.tabList",
	"tabs":                    "browser.tabList",
	"tab show":                "browser.tabShow",
	"tab annotations":         "browser.tabAnnotations",
	"tab current":             "browser.tabCurrent",
	"tab switch":              "browser.tabSwitch",
	"tab create":              "browser.tabCreate",
	"tab new":                 "browser.tabCreate",
	"tab close":               "browser.tabClose",
	"exec":                    "browser.exec",
	"tab profile list":        "browser.profileList",
	"tab profile create":      "browser.profileCreate",
	"tab profile delete":      "browser.profileDelete",
	"tab profile set-default": "browser.profileSetDefault",
	"tab profile set":         "browser.tabSetProfile",
	"tab profile show":        "browser.tabProfileShow",
	"tab profile clone":       "browser.tabProfileClone",
	"cookie get":              "browser.cookie.get",
	"cookie set":              "browser.cookie.set",
	"cookie delete":           "browser.cookie.delete",
	"cookie sources":          "browser.profileDetectBrowsers",
	"cookie import":           "browser.profileImportSitesFromBrowser",
	"cookie refresh":          "browser.profileRefreshCookies",
	"intercept enable":        "browser.intercept.enable",
	"intercept disable":       "browser.intercept.disable",
	"intercept list":          "browser.intercept.list",
	"capture start":           "browser.capture.start",
	"capture stop":            "browser.capture.stop",
	"console":                 "browser.console",
	"network":                 "browser.network",
	"viewport":                "browser.viewport",
	"geolocation":             "browser.geolocation",
	"set device":              "browser.setDevice",
	"set offline":             "browser.setOffline",
	"set headers":             "browser.setHeaders",
	"set credentials":         "browser.setCredentials",
	"set media":               "browser.setMedia",
	"clipboard read":          "browser.clipboardRead",
	"clipboard write":         "browser.clipboardWrite",
	"dialog accept":           "browser.dialogAccept",
	"dialog dismiss":          "browser.dialogDismiss",
	"storage local get":       "browser.storage.local.get",
	"storage local set":       "browser.storage.local.set",
	"storage local clear":     "browser.storage.local.clear",
	"storage session get":     "browser.storage.session.get",
	"storage session set":     "browser.storage.session.set",
	"storage session clear":   "browser.storage.session.clear",
	"browser identity get":    "browser.identity.get",
	"browser identity show":   "browser.identity.get",
	"browser identity set":    "browser.identity.set",
}

func browserRoute(key string, parsed ParsedArgs, p map[string]any) (string, bool) {
	key = strings.TrimSpace(key)
	if key == "browser" {
		key = "tabs"
	} else if strings.HasPrefix(key, "browser ") {
		if _, ok := browserRPCMethods[key]; !ok {
			key = strings.TrimPrefix(key, "browser ")
		}
	}
	if key == "tab profile use-default" {
		if parsed.HasFlag("page") && !parsed.HasFlag("worktree") {
			delete(p, "worktree")
		}
		return "", false
	}
	method, ok := browserRPCMethods[key]
	if !ok || p == nil {
		return "", false
	}

	params := make(map[string]any)
	copyBrowserParams := func(names ...string) {
		for _, name := range names {
			if value, exists := p[name]; exists {
				params[name] = value
			}
		}
	}
	copyTarget := func(allowExpectURL bool) {
		copyBrowserParams("page")
		if parsed.HasFlag("worktree") || params["page"] == nil {
			copyBrowserParams("worktree")
		}
		if worktree, _ := params["worktree"].(string); worktree == "all" && key != "tab list" && key != "tab current" {
			delete(params, "worktree")
		}
		if page, isString := params["page"].(string); isString {
			params["page"] = normalizeBrowserPageReference(page)
		}
		if allowExpectURL {
			copyBrowserParams("expectUrl")
		}
	}
	copyWorktree := func() {
		copyBrowserParams("worktree")
		if worktree, _ := params["worktree"].(string); worktree == "all" && key != "tab list" && key != "tab current" {
			delete(params, "worktree")
		}
	}
	copyNumber := func(name string) {
		if value, exists := p[name]; exists {
			params[name] = browserNumber(value)
		}
	}
	copyBool := func(name string) {
		if p[name] == true {
			params[name] = true
		}
	}
	copyElement := func() {
		if value, exists := p["element"]; exists {
			params["element"] = value
		} else if value, exists := p["selector"]; exists {
			params["element"] = value
		}
	}

	switch key {
	case "tabs", "tab list", "tab current":
		copyWorktree()
	case "open-url":
		copyBrowserParams("url")
		copyWorktree()
		if fromTabID := strings.TrimSpace(os.Getenv("ORCA_TAB_ID")); fromTabID != "" {
			params["fromTabId"] = fromTabID
		}
	case "snapshot":
		copyBrowserParams("selector")
		copyNumber("depth")
		for _, flag := range []string{"interactive", "compact", "urls", "delta", "full"} {
			copyBool(flag)
		}
		copyTarget(false)
	case "screenshot":
		copyBrowserImageFormat("format", p, params, false)
		copyBool("ifChanged")
		copyBool("annotate")
		copyTarget(false)
	case "full-screenshot":
		copyBrowserImageFormat("format", p, params, true)
		copyTarget(false)
	case "goto":
		copyBrowserParams("url")
		copyTarget(true)
	case "back", "reload", "forward":
		copyTarget(true)
	case "pdf":
		copyTarget(false)
	case "eval":
		copyBrowserParams("expression")
		copyTarget(true)
	case "scroll":
		copyBrowserParams("direction")
		copyNumber("amount")
		copyTarget(true)
	case "wait":
		copyBrowserParams("selector", "text", "url", "load", "fn", "state")
		copyNumber("timeout")
		copyTarget(false)
	case "click", "dblclick", "focus", "clear", "select-all", "hover", "scrollintoview":
		copyElement()
		copyTarget(true)
	case "fill":
		copyElement()
		copyBrowserParams("value")
		copyTarget(true)
	case "type":
		copyBrowserParams("input")
		copyTarget(true)
	case "select":
		copyElement()
		copyBrowserParams("value")
		copyTarget(true)
	case "check", "uncheck":
		copyElement()
		if key == "check" {
			params["checked"] = true
		} else {
			params["checked"] = false
		}
		copyTarget(true)
	case "keypress":
		copyBrowserParams("key")
		copyTarget(true)
	case "drag":
		copyBrowserParams("from", "to")
		copyTarget(true)
	case "upload":
		copyElement()
		params["files"] = browserCSV(p["files"])
		copyTarget(true)
	case "get", "is":
		copyBrowserParams("what")
		copyElement()
		if element, exists := params["element"]; exists {
			params["selector"] = element
			delete(params, "element")
		}
		copyTarget(false)
	case "inserttext":
		copyBrowserParams("text")
		copyTarget(true)
	case "mouse click":
		copyNumber("x")
		copyNumber("y")
		copyBrowserMouseClickButton(p, params)
		copyTarget(true)
	case "mouse move":
		copyNumber("x")
		copyNumber("y")
		copyTarget(true)
	case "mouse down", "mouse up":
		copyBrowserMouseButton(p, params)
		if _, hasX := p["x"]; hasX {
			if _, hasY := p["y"]; hasY {
				copyNumber("x")
				copyNumber("y")
			}
		}
		copyTarget(true)
	case "mouse wheel":
		copyNumber("dx")
		copyNumber("dy")
		copyTarget(true)
	case "find":
		copyBrowserParams("locator", "value", "action", "text")
		copyTarget(true)
	case "download":
		copyBrowserParams("selector", "path")
		copyTarget(true)
	case "highlight":
		copyBrowserParams("selector")
		copyTarget(false)
	case "tab show", "tab annotations", "tab switch", "tab close", "tab profile set", "tab profile show", "tab profile clone":
		copyTarget(false)
		switch key {
		case "tab switch":
			copyNumber("index")
			copyBool("focus")
		case "tab close":
			copyNumber("index")
		case "tab profile set", "tab profile clone":
			copyBrowserParams("profileId")
		}
	case "tab create", "tab new":
		copyBrowserParams("url", "profileId", "split")
		copyWorktree()
		if p["headless"] == true {
			params["placement"] = map[string]any{"kind": "server"}
		}
		if p["focus"] == true {
			params["activate"] = true
			params["navigation"] = "all"
		}
		if split, _ := params["split"].(string); split != "" {
			if callerTabID := strings.TrimSpace(os.Getenv("ORCA_TAB_ID")); callerTabID != "" {
				params["splitFromTabId"] = callerTabID
			}
		}
	case "exec":
		copyBrowserParams("command")
		copyTarget(false)
	case "tab profile list":
	case "tab profile create":
		copyBrowserParams("label")
		if scope, exists := p["scope"]; exists {
			params["scope"] = scope
		} else {
			params["scope"] = "isolated"
		}
	case "tab profile delete", "tab profile set-default":
		copyBrowserParams("profileId")
	case "cookie get":
		copyBrowserParams("url")
		copyTarget(false)
	case "cookie set":
		copyBrowserParams("name", "value", "domain", "path", "sameSite")
		copyNumber("expires")
		copyBool("secure")
		copyBool("httpOnly")
		copyTarget(false)
	case "cookie delete":
		copyBrowserParams("name", "domain", "url")
		copyTarget(false)
	case "cookie sources":
	case "cookie import":
		profileID, hasProfile := p["profileId"]
		if !hasProfile || strings.TrimSpace(browserString(profileID)) == "" {
			if parsed.HasFlag("page") && !parsed.HasFlag("worktree") {
				delete(p, "worktree")
			}
			return "", false
		}
		copyBrowserParams("profileId", "browserProfile")
		domains := parsed.StringSliceFlag("domain")
		if len(domains) == 0 {
			domains = browserRepeated(p["domain"])
		}
		params["browserFamily"] = p["from"]
		params["sites"] = domains
		if page, exists := p["page"]; exists {
			params["browserPageId"] = normalizeBrowserPageReference(browserString(page))
		}
	case "cookie refresh":
		profileID, hasProfile := p["profileId"]
		if !hasProfile || strings.TrimSpace(browserString(profileID)) == "" {
			if parsed.HasFlag("page") && !parsed.HasFlag("worktree") {
				delete(p, "worktree")
			}
			return "", false
		}
		params["profileId"] = profileID
		if page, exists := p["page"]; exists {
			params["browserPageId"] = normalizeBrowserPageReference(browserString(page))
		}
		copyBoolTo(params, "includeChanged", p["includeChanged"])
	case "intercept enable":
		if patterns, ok := p["patterns"]; ok {
			if patternText, isString := patterns.(string); isString && patternText != "" {
				parts := strings.Split(patternText, ",")
				for i := range parts {
					parts[i] = strings.TrimSpace(parts[i])
				}
				params["patterns"] = parts
			} else if values, isSlice := patterns.([]string); isSlice && len(values) > 0 {
				params["patterns"] = values
			}
		}
		copyTarget(false)
	case "intercept disable", "intercept list", "capture start", "capture stop":
		copyTarget(false)
	case "console", "network":
		copyNumber("limit")
		copyTarget(false)
	case "viewport":
		copyTarget(false)
		if p["reset"] == true {
			params["reset"] = true
		} else {
			copyNumber("width")
			copyNumber("height")
			params["hold"] = true
			copyNumberTo(params, "deviceScaleFactor", p, "scale")
			copyBoolTo(params, "mobile", p["mobile"])
		}
	case "geolocation":
		for _, name := range []string{"latitude", "longitude", "accuracy"} {
			copyNumber(name)
		}
		copyTarget(false)
	case "set device":
		copyBrowserParams("name")
		copyTarget(false)
	case "set offline":
		copyBrowserParams("state")
		copyTarget(false)
	case "set headers":
		copyBrowserParams("headers")
		copyTarget(false)
	case "set credentials":
		copyBrowserParams("user", "pass")
		copyTarget(false)
	case "set media":
		copyBrowserParams("colorScheme", "reducedMotion")
		copyTarget(false)
	case "clipboard read", "dialog dismiss":
		copyTarget(false)
	case "clipboard write":
		copyBrowserParams("text")
		copyTarget(false)
	case "dialog accept":
		copyBrowserParams("text")
		copyTarget(false)
	case "storage local get", "storage session get":
		copyBrowserParams("key")
		copyTarget(false)
	case "storage local set", "storage session set":
		copyBrowserParams("key", "value")
		copyTarget(true)
	case "storage local clear", "storage session clear":
		copyTarget(true)
	case "extension list":
		copyBrowserParams("profileId")
	case "extension reload":
		copyBrowserParams("extensionId", "path")
	case "browser identity get", "browser identity show":
	case "browser identity set":
		copyBrowserParams("mode")
		copyBool("reset")
	}

	for name := range p {
		delete(p, name)
	}
	for name, value := range params {
		p[name] = value
	}
	return method, true
}

func browserRuntimeCommand(ctx context.Context, tr *cliTransport, key string, p map[string]any, cwd string, stdin io.Reader) (json.RawMessage, string, *CLIError, bool) {
	_ = stdin
	key = browserRuntimeKey(key)
	if p == nil {
		p = make(map[string]any)
	}
	if key == "tab profile delete" && strings.TrimSpace(browserProfileID(p)) == "" {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing required --profile", nil), true
	}
	switch key {
	case "cookie import":
		raw, runtimeID, err := browserCookieImport(ctx, tr, p, cwd)
		return raw, runtimeID, err, true
	case "cookie refresh":
		raw, runtimeID, err := browserCookieRefresh(ctx, tr, p, cwd)
		return raw, runtimeID, err, true
	case "tab profile use-default":
		raw, runtimeID, err := browserTabProfileUseDefault(ctx, tr, p, cwd)
		return raw, runtimeID, err, true
	}
	if _, ok := browserRPCMethods[key]; !ok {
		return nil, "", nil, false
	}
	if err := prepareBrowserRuntimeCapabilities(ctx, tr, key, p); err != nil {
		return nil, browserRuntimeID(tr), err, true
	}
	if browserNeedsTarget(key) {
		if err := prepareBrowserTarget(ctx, tr, key, p, cwd); err != nil {
			return nil, browserRuntimeID(tr), err, true
		}
	}
	switch key {
	case "exec":
		if tr.isRemote {
			delete(p, "cwd")
			delete(p, "wslDistro")
		} else {
			p["cwd"] = effectiveCWD(cwd)
			if distro := browserCallerWSLDistro(cwd); distro != "" {
				p["wslDistro"] = distro
			}
		}
	case "upload":
		if !tr.isRemote {
			files, _ := p["files"].([]string)
			resolved := make([]string, 0, len(files))
			for _, file := range files {
				resolved = append(resolved, browserResolveLocalPath(file, cwd))
			}
			p["files"] = resolved
		}
	case "download":
		if path, ok := p["path"].(string); ok {
			resolved, err := browserResolvePath(path, cwd, tr.isRemote, "Remote browser download")
			if err != nil {
				return nil, browserRuntimeID(tr), err, true
			}
			p["path"] = resolved
		}
	case "extension reload":
		if path, ok := p["path"].(string); ok {
			resolved, err := browserResolvePath(path, cwd, tr.isRemote, "Remote extension source")
			if err != nil {
				return nil, browserRuntimeID(tr), err, true
			}
			p["path"] = resolved
		}
	}
	return nil, "", nil, false
}

func browserCookieImport(ctx context.Context, tr *cliTransport, p map[string]any, cwd string) (json.RawMessage, string, *CLIError) {
	profileID := browserProfileID(p)
	if profileID == "" && hasBrowserParam(p, "profileId") {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing value for --profile", nil)
	}
	browserPageID := browserString(p["browserPageId"])
	if page, exists := p["page"]; exists {
		if browserString(page) == "" {
			return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing value for --page", nil)
		}
		browserPageID = normalizeBrowserPageReference(browserString(page))
	}
	if profileID == "" {
		resolvedProfile, resolvedPage, _, err := browserResolveCookieProfileTarget(ctx, tr, p, cwd)
		if err != nil {
			return nil, browserRuntimeID(tr), err
		}
		profileID, browserPageID = resolvedProfile, resolvedPage
	}
	browserFamily := browserString(p["browserFamily"])
	if browserFamily == "" {
		browserFamily = browserString(p["from"])
	}
	if browserFamily == "" {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing required --from", nil)
	}
	browserProfile := browserString(p["browserProfile"])
	if browserProfile == "" && hasBrowserParam(p, "browserProfile") {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing value for --browser-profile", nil)
	}
	sites, hasSites := p["sites"].([]string)
	if !hasSites {
		sites = browserRepeated(p["domain"])
	}
	if len(sites) == 0 || hasBlankString(sites) {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Pass at least one --domain (up to 10 sites) to import cookies.", nil)
	}
	if len(sites) > 10 {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "You can import at most 10 sites at once.", nil)
	}
	params := map[string]any{
		"profileId":     profileID,
		"browserFamily": browserFamily,
		"sites":         sites,
	}
	if browserProfile != "" {
		params["browserProfile"] = browserProfile
	}
	if browserPageID != "" {
		params["browserPageId"] = browserPageID
	}
	callCtx, cancel := context.WithTimeout(ctx, 155*time.Second)
	defer cancel()
	return tr.callFn(callCtx, "browser.profileImportSitesFromBrowser", params)
}

func browserCookieRefresh(ctx context.Context, tr *cliTransport, p map[string]any, cwd string) (json.RawMessage, string, *CLIError) {
	profileID := browserProfileID(p)
	if profileID == "" && hasBrowserParam(p, "profileId") {
		return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing value for --profile", nil)
	}
	browserPageID := browserString(p["browserPageId"])
	if page, exists := p["page"]; exists {
		if browserString(page) == "" {
			return nil, browserRuntimeID(tr), newCLIError("invalid_argument", "Missing value for --page", nil)
		}
		browserPageID = normalizeBrowserPageReference(browserString(page))
	}
	if profileID == "" {
		resolvedProfile, resolvedPage, _, err := browserResolveCookieProfileTarget(ctx, tr, p, cwd)
		if err != nil {
			return nil, browserRuntimeID(tr), err
		}
		profileID, browserPageID = resolvedProfile, resolvedPage
	}
	_, _, _ = tr.callFn(ctx, "browser.profileCookieRefreshSource", map[string]any{"profileId": profileID})
	params := map[string]any{"profileId": profileID}
	if browserPageID != "" {
		params["browserPageId"] = browserPageID
	}
	if p["includeChanged"] == true {
		params["includeChanged"] = true
	}
	callCtx, cancel := context.WithTimeout(ctx, 155*time.Second)
	defer cancel()
	return tr.callFn(callCtx, "browser.profileRefreshCookies", params)
}

func browserResolveCookieProfileTarget(ctx context.Context, tr *cliTransport, p map[string]any, cwd string) (string, string, string, *CLIError) {
	page := browserString(p["page"])
	if page == "" && hasBrowserParam(p, "page") {
		return "", "", "", newCLIError("invalid_argument", "Missing value for --page", nil)
	}
	target, err := browserCommandTarget(ctx, tr, "cookie import", p, cwd, true)
	if err != nil {
		return "", "", "", err
	}
	method := "browser.tabCurrent"
	if page != "" {
		method = "browser.tabProfileShow"
	}
	raw, runtimeID, rpcErr := tr.callFn(ctx, method, target)
	if rpcErr != nil {
		return "", "", runtimeID, rpcErr
	}
	var current struct {
		ProfileID     *string `json:"profileId"`
		BrowserPageID string  `json:"browserPageId"`
		Tab           struct {
			ProfileID     *string `json:"profileId"`
			BrowserPageID string  `json:"browserPageId"`
		} `json:"tab"`
	}
	if err := json.Unmarshal(raw, &current); err != nil {
		return "", "", runtimeID, newCLIError("invalid_runtime_response", "The runtime returned an invalid browser profile target.", nil)
	}
	profile := current.ProfileID
	pageID := current.BrowserPageID
	if method == "browser.tabCurrent" {
		profile = current.Tab.ProfileID
		pageID = current.Tab.BrowserPageID
	}
	profileID := "default"
	if profile != nil && strings.TrimSpace(*profile) != "" {
		profileID = *profile
	}
	return profileID, pageID, runtimeID, nil
}

func browserTabProfileUseDefault(ctx context.Context, tr *cliTransport, p map[string]any, cwd string) (json.RawMessage, string, *CLIError) {
	target, err := browserCommandTarget(ctx, tr, "tab profile use-default", p, cwd, true)
	if err != nil {
		return nil, browserRuntimeID(tr), err
	}
	profileID := "default"
	raw, runtimeID, rpcErr := tr.callFn(ctx, "browser.profileList", nil)
	if rpcErr == nil {
		var profiles struct {
			DefaultProfileID string `json:"defaultProfileId"`
		}
		if json.Unmarshal(raw, &profiles) == nil && strings.TrimSpace(profiles.DefaultProfileID) != "" {
			profileID = profiles.DefaultProfileID
		}
	} else if rpcErr.Code != "browser_profile_unavailable" && rpcErr.Code != "forbidden" && rpcErr.Code != "method_not_found" {
		return nil, runtimeID, rpcErr
	}
	params := map[string]any{"profileId": profileID}
	for key, value := range target {
		params[key] = value
	}
	result, runtimeID, rpcErr := tr.callFn(ctx, "browser.tabSetProfile", params)
	if rpcErr != nil && profileID != "default" && rpcErr.Code == "invalid_argument" && strings.Contains(rpcErr.Message, "use the Default profile") {
		params["profileId"] = "default"
		return tr.callFn(ctx, "browser.tabSetProfile", params)
	}
	return result, runtimeID, rpcErr
}

func browserCommandTarget(ctx context.Context, tr *cliTransport, key string, p map[string]any, cwd string, scoped bool) (map[string]any, *CLIError) {
	target := make(map[string]any)
	page := browserString(p["page"])
	if page == "" && hasBrowserParam(p, "page") {
		return nil, newCLIError("invalid_argument", "Missing value for --page", nil)
	}
	if page != "" {
		target["page"] = normalizeBrowserPageReference(page)
	}
	worktree := browserString(p["worktree"])
	if worktree == "" && hasBrowserParam(p, "worktree") {
		return nil, newCLIError("invalid_argument", "Missing value for --worktree", nil)
	}
	explicitAll := worktree == "all"
	if explicitAll {
		delete(p, "worktree")
		worktree = ""
	}
	if worktree == "current" || worktree == "active" {
		resolved, err := resolveCurrentOrActiveSelector(ctx, tr, cwd)
		if err != nil {
			return nil, err
		}
		worktree = resolved
		p["worktree"] = resolved
	}
	if worktree != "" {
		target["worktree"] = worktree
	} else if page == "" && !explicitAll && !tr.isRemote {
		resolved, err := resolveCurrentOrActiveSelector(ctx, tr, cwd)
		if err == nil {
			worktree = resolved
			target["worktree"] = resolved
			p["worktree"] = resolved
		} else if err.Code != "selector_not_found" {
			return nil, err
		}
	}
	if scoped && tr.isRemote && page == "" && worktree == "" {
		return nil, newCLIError("invalid_argument", "Remote browser commands need --page <browserPageId> or a server-side --worktree <selector> (not `all`); without one they would act on the tab the user is looking at. Nothing was sent.", nil)
	}
	if expectURL, exists := p["expectUrl"]; exists {
		if strings.TrimSpace(browserString(expectURL)) == "" {
			return nil, newCLIError("invalid_argument", "Missing value for --expect-url", nil)
		}
		target["expectUrl"] = expectURL
	}
	_ = key
	return target, nil
}

func prepareBrowserTarget(ctx context.Context, tr *cliTransport, key string, p map[string]any, cwd string) *CLIError {
	target, err := browserCommandTarget(ctx, tr, key, p, cwd, browserRequiresScopedTarget(key, p))
	if err != nil {
		return err
	}
	delete(p, "page")
	delete(p, "worktree")
	delete(p, "expectUrl")
	for name, value := range target {
		p[name] = value
	}
	return nil
}

func browserNeedsTarget(key string) bool {
	return browserPageTargetKeys[key] || key == "open-url" || key == "tab create" || key == "tab new" || key == "tabs" || key == "tab list" || key == "tab current"
}

func browserRequiresScopedTarget(key string, p map[string]any) bool {
	if browserPageTargetKeys[key] || key == "open-url" || key == "tab create" || key == "tab new" || key == "tab profile use-default" {
		return true
	}
	if key == "cookie import" || key == "cookie refresh" {
		return strings.TrimSpace(browserProfileID(p)) == ""
	}
	return false
}

var browserPageTargetKeys = map[string]bool{
	"snapshot": true, "screenshot": true, "goto": true, "back": true, "reload": true, "forward": true, "eval": true, "scroll": true, "wait": true, "pdf": true, "full-screenshot": true,
	"click": true, "dblclick": true, "fill": true, "type": true, "select": true, "check": true, "uncheck": true, "focus": true, "clear": true, "select-all": true, "keypress": true, "hover": true, "drag": true, "upload": true, "scrollintoview": true, "get": true, "is": true, "inserttext": true, "mouse click": true, "mouse move": true, "mouse down": true, "mouse up": true, "mouse wheel": true, "find": true, "download": true, "highlight": true,
	"tab show": true, "tab annotations": true, "tab switch": true, "tab close": true, "tab profile set": true, "tab profile show": true, "tab profile clone": true, "exec": true,
	"cookie get": true, "cookie set": true, "cookie delete": true,
	"intercept enable": true, "intercept disable": true, "intercept list": true, "capture start": true, "capture stop": true, "console": true, "network": true,
	"viewport": true, "geolocation": true, "set device": true, "set offline": true, "set headers": true, "set credentials": true, "set media": true, "clipboard read": true, "clipboard write": true, "dialog accept": true, "dialog dismiss": true,
	"storage local get": true, "storage local set": true, "storage local clear": true, "storage session get": true, "storage session set": true, "storage session clear": true,
}

func prepareBrowserRuntimeCapabilities(ctx context.Context, tr *cliTransport, key string, p map[string]any) *CLIError {
	capability := ""
	message := ""
	if key == "mouse click" {
		capability = "browser.mouse-click-expect-url.v1"
	} else if key == "mouse down" || key == "mouse up" {
		_, hasX := p["x"]
		_, hasY := p["y"]
		if hasX != hasY {
			return newCLIError("invalid_argument", "Mouse position requires both --x and --y", nil)
		}
		if hasX {
			capability = "browser.mouse-click-expect-url.v1"
		}
	}
	if expectURL, exists := p["expectUrl"]; exists {
		if strings.TrimSpace(browserString(expectURL)) == "" {
			return newCLIError("invalid_argument", "Missing value for --expect-url", nil)
		}
		if key == "mouse click" {
			capability = "browser.mouse-click-expect-url.v1"
		} else {
			capability = "browser.expect-url.v1"
		}
		message = "This Orca runtime cannot check --expect-url yet. Update Orca on it or drop the flag."
	}
	if strings.HasPrefix(key, "browser identity ") {
		status, err := browserRuntimeStatus(ctx, tr)
		if err != nil {
			return err
		}
		if slices.Contains(status.Capabilities, "browser.identity.v1") {
			return nil
		}
		if slices.Contains(status.Capabilities, "browser.desktopBridge.v1") {
			return newCLIError("desktop_browser_bridge_not_forwarded", "Browser identity is a setting of the Orca desktop app, and this host's Orca server has none. Change it on your desktop in Settings › Browser.", nil)
		}
		return newCLIError("incompatible_runtime", "The running Orca runtime does not support browser identity management. Update or restart Orca and try again.", nil)
	}
	if capability == "" {
		return nil
	}
	status, err := browserRuntimeStatus(ctx, tr)
	if err != nil {
		return err
	}
	if slices.Contains(status.Capabilities, capability) {
		return nil
	}
	if message != "" {
		return newCLIError("incompatible_runtime", message, nil)
	}
	if key == "mouse click" {
		return newCLIError("incompatible_runtime", "This Orca runtime is too old for atomic `"+InvokedCLICommandName()+" mouse click`. Update Orca on it or use `"+InvokedCLICommandName()+" mouse move`, `mouse down`, and `mouse up`.", nil)
	}
	return newCLIError("incompatible_runtime", "This Orca runtime is too old for positioned mouse down/up. Update Orca on it or run `"+InvokedCLICommandName()+" mouse move` first.", nil)
}

func browserRuntimeStatus(ctx context.Context, tr *cliTransport) (orcarpc.StatusResult, *CLIError) {
	raw, runtimeID, err := tr.callFn(ctx, "status.get", map[string]any{})
	if err != nil {
		return orcarpc.StatusResult{}, err
	}
	var status orcarpc.StatusResult
	if json.Unmarshal(raw, &status) != nil {
		return orcarpc.StatusResult{}, newCLIError("invalid_runtime_response", "The runtime returned an invalid status response.", nil)
	}
	if status.RuntimeID == "" {
		status.RuntimeID = runtimeID
	}
	return status, nil
}

func browserResolvePath(input, cwd string, remote bool, subject string) (string, *CLIError) {
	if remote {
		if !browserAbsoluteServerPath(input) {
			return "", newCLIError("invalid_argument", subject+" requires --path to be an absolute path on the remote server.", nil)
		}
		return input, nil
	}
	return browserResolveLocalPath(input, cwd), nil
}

func browserAbsoluteServerPath(input string) bool {
	return strings.HasPrefix(input, "/") || isWindowsAbsolutePathLike(input) || strings.HasPrefix(input, `\\`) || strings.HasPrefix(input, `//`)
}

func browserResolveLocalPath(input, cwd string) string {
	cwd = effectiveCWD(cwd)
	distro := browserCallerWSLDistro(cwd)
	if runtime.GOOS == "windows" && distro != "" && strings.HasPrefix(input, "/") && !strings.HasPrefix(input, "//") {
		clean := filepath.ToSlash(filepath.Clean(input))
		if len(clean) >= 6 && strings.HasPrefix(clean, "/mnt/") && ((clean[5] >= 'a' && clean[5] <= 'z') || (clean[5] >= 'A' && clean[5] <= 'Z')) && (len(clean) == 6 || clean[6] == '/') {
			drive := strings.ToUpper(clean[5:6]) + ":"
			tail := strings.ReplaceAll(clean[6:], "/", `\`)
			if tail == "" {
				tail = `\`
			}
			return drive + tail
		}
		tail := strings.TrimPrefix(clean, "/")
		if tail == "" {
			return `\\wsl.localhost\` + distro + `\`
		}
		return `\\wsl.localhost\` + distro + `\` + strings.ReplaceAll(tail, "/", `\`)
	}
	if filepath.IsAbs(input) {
		return filepath.Clean(input)
	}
	resolved, err := filepath.Abs(filepath.Join(cwd, input))
	if err != nil {
		return filepath.Clean(filepath.Join(cwd, input))
	}
	return resolved
}

func browserCallerWSLDistro(cwd string) string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if distro := strings.TrimSpace(os.Getenv("ORCA_CLI_WSL_DISTRO")); distro != "" {
		return distro
	}
	distro, _, ok := orcad.ParseWSLUNCPath(cwd)
	if ok {
		return distro
	}
	return ""
}

func browserProfileID(p map[string]any) string {
	if profileID := browserString(p["profileId"]); profileID != "" {
		return profileID
	}
	return browserString(p["profile"])
}

func hasBrowserParam(p map[string]any, name string) bool {
	_, ok := p[name]
	return ok
}

func hasBlankString(values []string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return true
		}
	}
	return false
}

func browserRuntimeID(tr *cliTransport) string {
	if tr == nil {
		return ""
	}
	return tr.runtimeID
}

func browserRuntimeKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "browser" {
		return "tabs"
	}
	if strings.HasPrefix(key, "browser ") {
		if _, ok := browserRPCMethods[key]; !ok {
			return strings.TrimPrefix(key, "browser ")
		}
	}
	return key
}

func copyBrowserImageFormat(name string, p, params map[string]any, defaultPNG bool) {
	value, exists := p[name]
	if !exists {
		if defaultPNG {
			params[name] = "png"
		}
		return
	}
	format := strings.ToLower(browserString(value))
	if format == "jpg" {
		format = "jpeg"
	}
	params[name] = format
}

func copyBrowserMouseButton(p, params map[string]any) {
	if value, exists := p["button"]; exists {
		params["button"] = strings.ToLower(browserString(value))
	}
}

func copyBrowserMouseClickButton(p, params map[string]any) {
	copyBrowserMouseButton(p, params)
}

func copyNumberTo(params map[string]any, target string, p map[string]any, source string) {
	if value, exists := p[source]; exists {
		params[target] = browserNumber(value)
	}
}

func copyBoolTo(params map[string]any, target string, value any) {
	if value == true {
		params[target] = true
	} else if value == false {
		params[target] = false
	}
}

func browserNumber(value any) any {
	text, isString := value.(string)
	if !isString {
		return value
	}
	text = strings.TrimSpace(text)
	if integer, err := strconv.Atoi(text); err == nil {
		return integer
	}
	if number, err := strconv.ParseFloat(text, 64); err == nil {
		return number
	}
	return value
}

func browserCSV(value any) []string {
	switch typed := value.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	case string:
		parts := strings.Split(typed, ",")
		out := make([]string, 0, len(parts))
		for _, item := range parts {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out
	default:
		return nil
	}
}

func browserRepeated(value any) []string {
	switch typed := value.(type) {
	case []string:
		return append([]string(nil), typed...)
	case string:
		return strings.Split(typed, RepeatedFlagSeparator)
	default:
		return nil
	}
}

func browserString(value any) string {
	text, _ := value.(string)
	return text
}

func normalizeBrowserPageReference(page string) string {
	original := page
	for _, line := range strings.Split(original, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), ":")
		if found && strings.EqualFold(strings.TrimSpace(key), "browserPageId") && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	tabID := strings.TrimSpace(original)
	for _, line := range strings.Split(original, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), ":")
		if found && strings.EqualFold(strings.TrimSpace(key), "orcaTabId") && strings.TrimSpace(value) != "" {
			tabID = strings.TrimSpace(value)
			break
		}
	}
	if isBrowserTabUUID(tabID) {
		return strings.ToLower(tabID)
	}
	return original
}

func isBrowserTabUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}
