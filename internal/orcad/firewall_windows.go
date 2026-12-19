//go:build windows

package orcad

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const GorcaWindowsFirewallRulePrefix = "Gorca Native Orcad"

// WindowsFirewallRuleSpec describes a Private/Domain-scoped inbound TCP rule bound to Go `gorcad.exe`.
type WindowsFirewallRuleSpec struct {
	RuleName    string   `json:"ruleName"`
	ProgramPath string   `json:"programPath"`
	LocalPort   int      `json:"localPort"`
	Profiles    []string `json:"profiles"`
}

// BuildWindowsPrivateFirewallRuleSpec builds a strictly Private+Domain-scoped inbound TCP rule
// bound to the exact native Go `gorcad.exe` executable and WebSocket port (never `public` or `Orca.exe`).
func BuildWindowsPrivateFirewallRuleSpec(exePath string, port int) (WindowsFirewallRuleSpec, error) {
	if strings.TrimSpace(exePath) == "" || !filepath.IsAbs(exePath) {
		return WindowsFirewallRuleSpec{}, errors.New("orcad/firewall: absolute Go gorcad.exe path is required")
	}
	cleanExe := filepath.Clean(exePath)
	if !strings.EqualFold(filepath.Base(cleanExe), "gorcad.exe") {
		return WindowsFirewallRuleSpec{}, fmt.Errorf("orcad/firewall: firewall rule must bind strictly to Go gorcad.exe, got %s", cleanExe)
	}
	if port <= 0 || port > 65535 {
		return WindowsFirewallRuleSpec{}, fmt.Errorf("orcad/firewall: invalid TCP port %d", port)
	}
	return WindowsFirewallRuleSpec{
		RuleName:    fmt.Sprintf("%s (TCP %d)", GorcaWindowsFirewallRulePrefix, port),
		ProgramPath: cleanExe,
		LocalPort:   port,
		Profiles:    []string{"private", "domain"},
	}, nil
}

// NetshAddFirewallRuleArgs returns prefix-matchable `netsh advfirewall firewall add rule` arguments
// scoped strictly to `profile=private,domain` (never `public`).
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

// EnsureWindowsPrivateFirewallRule ensures a Private/Domain-scoped inbound rule exists for Go `gorcad.exe` + `port`.
func EnsureWindowsPrivateFirewallRule(ctx context.Context, exePath string, port int) (WindowsFirewallRuleSpec, error) {
	spec, err := BuildWindowsPrivateFirewallRuleSpec(exePath, port)
	if err != nil {
		return WindowsFirewallRuleSpec{}, err
	}
	if _, sErr := os.Stat(spec.ProgramPath); sErr != nil {
		return WindowsFirewallRuleSpec{}, fmt.Errorf("orcad/firewall: executable missing: %w", sErr)
	}
	if ok, _ := InspectWindowsPrivateFirewallRule(ctx, spec.ProgramPath, spec.LocalPort); ok {
		return spec, nil
	}
	delCmd := exec.CommandContext(ctx, "netsh", "advfirewall", "firewall", "delete", "rule", "name="+spec.RuleName)
	HideConsoleWindow(delCmd)
	_ = delCmd.Run()

	addCmd := exec.CommandContext(ctx, "netsh", NetshAddFirewallRuleArgs(spec)...)
	HideConsoleWindow(addCmd)
	out, err := addCmd.CombinedOutput()
	if err != nil {
		return spec, fmt.Errorf("orcad/firewall: netsh add rule failed (%v): %s", err, strings.TrimSpace(string(out)))
	}
	return spec, nil
}

// InspectWindowsPrivateFirewallRule checks Windows Firewall rules and returns true ONLY when an enabled
// Allow rule matches the exact `exePath`, TCP `port` (or Any), and excludes the `Public` profile.
func InspectWindowsPrivateFirewallRule(ctx context.Context, exePath string, port int) (bool, error) {
	cleanExe := filepath.Clean(exePath)
	psScript := fmt.Sprintf(`
$ErrorActionPreference = 'SilentlyContinue'
$targetProg = [System.IO.Path]::GetFullPath(%q)
$targetPort = '%d'
$matched = $false
Get-NetFirewallRule -Enabled True -Direction Inbound -Action Allow | ForEach-Object {
  $rule = $_
  $prof = $rule.Profile.ToString()
  if ($prof -match 'Public' -or $prof -eq 'Any') { return }
  $app = Get-NetFirewallApplicationFilter -AssociatedNetFirewallRule $rule
  if (-not $app -or -not $app.Program) { return }
  $progFull = try { [System.IO.Path]::GetFullPath([Environment]::ExpandEnvironmentVariables($app.Program)) } catch { $app.Program }
  if ($progFull -ieq $targetProg) {
    $pf = Get-NetFirewallPortFilter -AssociatedNetFirewallRule $rule
    if ($pf.Protocol -eq 'TCP' -and ($pf.LocalPort -eq $targetPort -or $pf.LocalPort -eq 'Any')) {
      $matched = $true
    }
  }
}
if ($matched) { Write-Output 'MATCH_PRIVATE_GO_ORCAD' } else { Write-Output 'NO_MATCH' }
`, cleanExe, port)
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", psScript)
	HideConsoleWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return false, err
	}
	return strings.Contains(string(out), "MATCH_PRIVATE_GO_ORCAD"), nil
}
