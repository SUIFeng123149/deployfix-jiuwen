//go:build !windows

package jiuwenbridge

import "os"

func killProcessTree(process *os.Process) error {
	if process == nil || process.Pid <= 0 {
		return nil
	}
	return process.Kill()
}
