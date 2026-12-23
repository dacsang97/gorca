//go:build !windows

package orcadserver

import "context"

// nativeOwnerDialog: macOS asks through osascript (ownerDialog), and Linux has no dialog.
func nativeOwnerDialog(context.Context, string, string) error { return errNoOwnerDialog }
