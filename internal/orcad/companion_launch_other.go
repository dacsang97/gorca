//go:build !darwin

package orcad

import "os/exec"

func launchCompanion(cmd *exec.Cmd, _, _ string, _ func(string, ...any)) (*companionProcess, error) {
	return startChildCompanion(cmd)
}
