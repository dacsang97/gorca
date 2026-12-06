//go:build !unix

package orcad

// RaiseNofileLimit is a no-op on non-Unix platforms.
func RaiseNofileLimit() {}
