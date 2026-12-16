//go:build !windows

package main

import (
	"os"
	"syscall"
)

func sendSIGHUPToSelf() bool {
	_ = syscall.Kill(os.Getpid(), syscall.SIGHUP)
	return true
}
