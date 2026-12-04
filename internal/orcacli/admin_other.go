//go:build !windows

package orcacli

import "os"

func currentProcessAdminStatus() string {
	if os.Geteuid() == 0 {
		return "elevated"
	}
	return "unelevated"
}
