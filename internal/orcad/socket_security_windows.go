//go:build windows

package orcad

// ValidateUnixSocketPath is a no-op on Windows where Named Pipes are used.
func ValidateUnixSocketPath(string) error {
	return nil
}
