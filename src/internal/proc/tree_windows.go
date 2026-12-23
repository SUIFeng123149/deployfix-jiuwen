//go:build windows

package proc

import (
	"os/exec"

	"golang.org/x/sys/windows"
)

// Windows 侧：**Job Object** 就是「那棵树」。
//
// 为什么不走 CREATE_SUSPENDED + ResumeThread（教科书做法）：os/exec 只交出**进程**句柄、
// 不交线程句柄，要 resume 还得再找 ntdll 的 NtResumeProcess。这里改为「先起、再绑」：
// AssignProcessToJobObject 对**已经在跑**的进程同样有效（Win8+ 支持嵌套 job），中间那几
// 毫秒的窗口里后代也会被绑定后的 job 收进来。
//
// ⚠ **有意不设** JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE：那会让「命令正常退出、后代继续跑」
// （nohup server & / start /b）变成「后代一起死」。我们只要**超时那一刀**。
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
	// 兜底（job 没绑上，例如权限/系统不支持）：至少把**直接子进程**收掉 ——
	// 与 POSIX 的 kill(pid) 对齐，别因为这一层失败就变成"谁都不杀"。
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
