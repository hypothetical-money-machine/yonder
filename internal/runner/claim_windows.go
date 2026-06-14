//go:build windows

package runner

import "os"

// processAlive on Windows: FindProcess succeeds for any pid, so liveness is
// checked by opening the process handle. A full implementation will use
// OpenProcess + GetExitCodeProcess; for now, a failed FindProcess (rare) means
// gone, otherwise assume alive (conservative — never double-run).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if _, err := os.FindProcess(pid); err != nil {
		return false
	}
	return true
}
