//go:build !windows

package orcad

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

const GorcaWindowsFirewallRulePrefix = "Gorca Native Orcad"

type WindowsFirewallRuleSpec struct {
	RuleName    string   `json:"ruleName"`
	ProgramPath string   `json:"programPath"`
	LocalPort   int      `json:"localPort"`
	Profiles    []string `json:"profiles"`
}

func BuildWindowsPrivateFirewallRuleSpec(exePath string, port int) (WindowsFirewallRuleSpec, error) {
	if strings.TrimSpace(exePath) == "" {
		return WindowsFirewallRuleSpec{}, errors.New("orcad/firewall: executable path is required")
	}
	cleanExe := filepath.Clean(exePath)
	if !strings.EqualFold(filepath.Base(cleanExe), "gorcad.exe") {
		return WindowsFirewallRuleSpec{}, fmt.Errorf("orcad/firewall: firewall rule must bind strictly to Go gorcad.exe, got %s", exePath)
	}
	if port <= 0 || port > 65535 {
		return WindowsFirewallRuleSpec{}, fmt.Errorf("orcad/firewall: invalid TCP port %d", port)
	}
	return WindowsFirewallRuleSpec{
		RuleName:    fmt.Sprintf("%s (TCP %d)", GorcaWindowsFirewallRulePrefix, port),
		ProgramPath: filepath.Clean(exePath),
		LocalPort:   port,
		Profiles:    []string{"private", "domain"},
	}, nil
}

func NetshAddFirewallRuleArgs(spec WindowsFirewallRuleSpec) []string {
	return []string{
		"advfirewall", "firewall", "add", "rule",
		"name=" + spec.RuleName,
		"dir=in",
		"action=allow",
		"program=" + spec.ProgramPath,
		"enable=yes",
		"profile=private,domain",
		"protocol=TCP",
		"localport=" + strconv.Itoa(spec.LocalPort),
	}
}

func EnsureWindowsPrivateFirewallRule(_ context.Context, exePath string, port int) (WindowsFirewallRuleSpec, error) {
	return BuildWindowsPrivateFirewallRuleSpec(exePath, port)
}

func InspectWindowsPrivateFirewallRule(_ context.Context, _ string, _ int) (bool, error) {
	return true, nil
}
