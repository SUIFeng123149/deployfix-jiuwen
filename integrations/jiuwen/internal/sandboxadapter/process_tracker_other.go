//go:build !windows

package sandboxadapter

import "os/exec"

type windowsProcessTracker struct{}

func newWindowsProcessTracker() (*windowsProcessTracker, error) {
	return &windowsProcessTracker{}, nil
}

func (t *windowsProcessTracker) configure(*exec.Cmd)     {}
func (t *windowsProcessTracker) release(*exec.Cmd) error { return nil }
func (t *windowsProcessTracker) attach(*exec.Cmd) error  { return nil }
func (t *windowsProcessTracker) rootIdentity() windowsProcessIdentity {
	return windowsProcessIdentity{}
}
func (t *windowsProcessTracker) terminateIdentity(windowsProcessIdentity) error {
	return nil
}
func (t *windowsProcessTracker) terminateTreeOnly() error { return nil }
func (t *windowsProcessTracker) cleanupTree() error       { return nil }
func (t *windowsProcessTracker) inspectCleanup() (processCleanupReport, []trackedProcessLiveState) {
	return processCleanupReport{status: cleanupVerified, detail: "no tracked Windows process"}, nil
}
func processIdentityAlive(uint32, uint64) bool { return false }
func (t *windowsProcessTracker) close()        {}
func (t *windowsProcessTracker) stopScan()     {}
func (t *windowsProcessTracker) monitor(*exec.Cmd, windowsProcessIdentity) cleanupMonitorResult {
	return cleanupMonitorResult{}
}
