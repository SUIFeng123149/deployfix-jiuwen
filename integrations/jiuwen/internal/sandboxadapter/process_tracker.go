package sandboxadapter

import "os/exec"

type processCleanupReport struct {
	status string
	reason string
	detail string
	done   chan struct{}
}

const (
	cleanupVerified = "verified"
	cleanupRefused  = "not-confirmed"
)

func (r processCleanupReport) hasLiveProcess() bool {
	return r.status != cleanupVerified
}

func (r processCleanupReport) String() string {
	if r.status == cleanupVerified {
		return "cleanup=verified"
	}
	detail := r.reason
	if detail == "" {
		detail = r.detail
	}
	if detail == "" {
		detail = "cleanup status unavailable"
	}
	return "cleanup=not-confirmed detail=" + detail
}

type sandboxProcessTracker interface {
	configure(*exec.Cmd)
	release(*exec.Cmd) error
	attach(*exec.Cmd) error
	rootIdentity() windowsProcessIdentity
	terminateIdentity(windowsProcessIdentity) error
	terminateTreeOnly() error
	cleanupTree() error
	inspectCleanup() (processCleanupReport, []trackedProcessLiveState)
	close()
}

type sandboxProcessMonitor interface {
	monitor(*exec.Cmd, windowsProcessIdentity) cleanupMonitorResult
}

type trackedProcessLiveState struct {
	pid   uint32
	alive bool
}

type cleanupLease interface {
	identities() []windowsProcessIdentity
	stop()
}

type trackedProcessIdentity struct {
	pid          uint32
	creationTime uint64
}

type cleanupMonitorResult struct {
	report *processCleanupReport
	signal chan struct{}
	stop   chan struct{}
	lease  cleanupLease
}

type newSandboxProcessTrackerFunc func() (sandboxProcessTracker, sandboxProcessMonitor, error)

func defaultSandboxProcessTracker() (sandboxProcessTracker, sandboxProcessMonitor, error) {
	tracker, err := newWindowsProcessTracker()
	if err != nil {
		return nil, nil, err
	}
	return tracker, tracker, nil
}

var _ sandboxProcessTracker = (*windowsProcessTracker)(nil)
