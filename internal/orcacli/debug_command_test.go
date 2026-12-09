package orcacli

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestDebugRequestMapsCommands(t *testing.T) {
	cases := []struct {
		argv   []string
		method string
		check  func(map[string]any) bool
	}{
		{[]string{"status"}, "gorca.debug.status", nil},
		{[]string{"logs", "--build", "dev"}, "gorca.debug.listLogs", nil},
		{[]string{"log", "--name=desktop", "--lines", "50", "--contains", "error", "--since", "15m"}, "gorca.debug.readLog", func(p map[string]any) bool {
			return p["name"] == "desktop" && p["lines"] == 50 && p["contains"] == "error" && p["since"] == "15m"
		}},
		{[]string{"rpc", "terminal.list", "--params", `{"worktree":"w1"}`, "--environment", "box"}, "gorca.debug.rpc", func(p map[string]any) bool {
			inner, _ := p["params"].(map[string]any)
			return p["method"] == "terminal.list" && inner["worktree"] == "w1"
		}},
	}
	for _, tc := range cases {
		a, err := parseDebugArgs(tc.argv)
		if err != nil {
			t.Fatalf("%v: %v", tc.argv, err)
		}
		method, params, rErr := debugRequest(a)
		if rErr != nil || method != tc.method || (tc.check != nil && !tc.check(params)) {
			t.Fatalf("%v: method=%s params=%v err=%v", tc.argv, method, params, rErr)
		}
	}
}

func TestDebugCommandRejectsBadInput(t *testing.T) {
	for _, argv := range [][]string{
		{"restart"},
		{"status", "--lines", "5"},
		{"log", "--lines", "zero"},
		{"rpc"},
		{"rpc", "terminal.list", "--params", "[1]"},
		{"status", "--build", "dev", "--environment", "box"},
		{"status", "--build", "staging"},
		{"status", "--force"},
	} {
		var out, errOut bytes.Buffer
		if code := Run(context.Background(), append([]string{"debug"}, argv...), ".", nil, &out, &errOut); code == 0 {
			t.Fatalf("orca debug %v should fail: %s", argv, out.String())
		}
	}
}

func TestDebugHelpListsReadOnlyMethods(t *testing.T) {
	var out bytes.Buffer
	if code := Run(context.Background(), []string{"debug", "rpc", "--help"}, ".", nil, &out, &out); code != 0 {
		t.Fatalf("rpc help exit=%d", code)
	}
	if !strings.Contains(out.String(), "terminal.read") || strings.Contains(out.String(), "terminal.send") {
		t.Fatalf("rpc help = %s", out.String())
	}
	out.Reset()
	if code := Run(context.Background(), []string{"debug"}, ".", nil, &out, &out); code != 0 || !strings.Contains(out.String(), "--build prod|dev") {
		t.Fatalf("debug help exit=%d out=%s", code, out.String())
	}
}
