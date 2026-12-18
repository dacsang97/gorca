//go:build windows

package orcadserver

// ownedByRoot: on Windows an installed desktop counts only by the runtime image's record.
func ownedByRoot(string) bool { return false }
