//go:build !linux && !windows

package orcadserver

import "context"

// nativeOwnerDialog: macOS asks through osascript (ownerDialog); other systems have no dialog.
func nativeOwnerDialog(context.Context, string, string) error { return errNoOwnerDialog }
