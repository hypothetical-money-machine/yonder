//go:build !windows

package runner

import "syscall"

// processAlive reports whether a pid is a live process on this host. Signal 0
// performs the permission/existence check without delivering a signal: nil or
// EPERM means alive, ESRCH means gone.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
