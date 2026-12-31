//go:build !windows

package orcadserver

import "syscall"

var testDiskFullErrno error = syscall.ENOSPC
