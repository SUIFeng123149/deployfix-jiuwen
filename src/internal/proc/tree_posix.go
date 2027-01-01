//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

type treeHandle struct{}

func prepareTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func attachTree(cmd *exec.Cmd) (treeHandle, error) { return treeHandle{}, nil }

func killTree(_ treeHandle, pid int) {
	if pid <= 0 {
		return
	}
	victims := descendantsOf(pid)
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	for _, victim := range victims {
		if victim != pid {
			_ = syscall.Kill(victim, syscall.SIGKILL)
		}
	}
}

func releaseTree(_ treeHandle) {}

func descendantsOf(root int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]int, len(entries))
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if parent, ok := parentOf(pid); ok {
			children[parent] = append(children[parent], pid)
		}
	}
	var out []int
	queue := []int{root}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current] {
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out
}

// parentOf 读 /proc/<pid>/stat 的第 4 个字段（ppid）。comm 里可能有空格/括号，
// 所以从最后一个 ")" 之后切（与 internal/winhost 的 posixCreated 同一手法）。
func parentOf(pid int) (int, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, false
	}
	text := string(raw)
	index := strings.LastIndex(text, ")")
	if index < 0 {
		return 0, false
	}
	fields := strings.Fields(text[index+1:])
	if len(fields) < 2 { // fields[0] = state，fields[1] = ppid
		return 0, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, false
	}
	return parent, true
}
