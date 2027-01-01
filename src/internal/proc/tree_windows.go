//go:build windows

package proc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

type treeHandle struct {
	job   windows.Handle
	valid bool
}

func prepareTree(cmd *exec.Cmd) {}

func attachTree(cmd *exec.Cmd) (treeHandle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return treeHandle{}, err
	}
	process, err := windows.OpenProcess(
		windows.PROCESS_TERMINATE|windows.PROCESS_SET_QUOTA, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return treeHandle{}, err
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		_ = windows.CloseHandle(job)
		return treeHandle{}, err
	}
	return treeHandle{job: job, valid: true}, nil
}

func killTree(handle treeHandle, pid int) {
	if handle.valid {
		_ = windows.TerminateJobObject(handle.job, 1)
		return
	}
	if pid <= 0 {
		return
	}
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(process)
	_ = windows.TerminateProcess(process, 1)
}

func releaseTree(handle treeHandle) {
	if !handle.valid {
		return
	}
	_ = windows.CloseHandle(handle.job)
}
