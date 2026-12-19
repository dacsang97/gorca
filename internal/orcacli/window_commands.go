package orcacli

import (
	"context"
	"encoding/json"
	"strings"
)

type windowEntry struct{ WindowKey, Title string }

func selectWindow(windows []windowEntry, selector string) (windowEntry, *CLIError) {
	query := strings.TrimSpace(selector)
	if query == "" {
		return windowEntry{}, newCLIError("invalid_argument", "Specify a window title or key.", nil)
	}
	if strings.EqualFold(query, "main") {
		return windowEntry{"main", "Main Window"}, nil
	}
	for _, match := range []func(windowEntry) bool{
		func(w windowEntry) bool { return w.WindowKey == query },
		func(w windowEntry) bool { return strings.HasPrefix(w.WindowKey, query) },
		func(w windowEntry) bool { return strings.EqualFold(w.Title, query) },
	} {
		var selected windowEntry
		for _, w := range windows {
			if !match(w) {
				continue
			}
			if selected.WindowKey != "" {
				return windowEntry{}, newCLIError("invalid_argument", "Ambiguous window selector. Use an exact key from window list.", nil)
			}
			selected = w
		}
		if selected.WindowKey != "" {
			return selected, nil
		}
	}
	return windowEntry{}, newCLIError("window_not_found", "Window not found.", nil)
}

func focusWindow(ctx context.Context, tr *cliTransport, p map[string]any) (json.RawMessage, string, *CLIError) {
	raw, id, err := tr.callFn(ctx, "window.list", nil)
	if err != nil {
		return nil, id, err
	}
	var listed struct{ Windows []windowEntry }
	if json.Unmarshal(raw, &listed) != nil {
		return nil, id, newCLIError("runtime_error", "Invalid window inventory.", nil)
	}
	query, _ := p["window"].(string)
	w, err := selectWindow(listed.Windows, query)
	if err != nil {
		return nil, id, err
	}
	raw, id, err = tr.callFn(ctx, "window.focus", map[string]string{"windowKey": w.WindowKey})
	if err != nil {
		return nil, id, err
	}
	var result struct{ Focused bool }
	if json.Unmarshal(raw, &result) != nil || !result.Focused {
		return nil, id, newCLIError("window_not_found", "Could not focus "+w.Title, nil)
	}
	out, _ := json.Marshal(map[string]any{"windowKey": w.WindowKey, "title": w.Title, "focused": true})
	return out, id, nil
}
