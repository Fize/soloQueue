//go:build !windows

package harnesstest

import "syscall"

// Running reports whether pid exists.
func Running(pid int) bool { return syscall.Kill(pid, 0) == nil }
