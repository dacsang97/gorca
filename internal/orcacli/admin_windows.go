//go:build windows

package orcacli

import "golang.org/x/sys/windows"

func currentProcessAdminStatus() string {
	if windows.GetCurrentProcessToken().IsElevated() {
		return "elevated"
	}
	return "unelevated"
}
