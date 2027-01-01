package nativewindow

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

type Instance struct {
	first bool
	// name 是内核对象名（诊断用；`Release` 之后仍然可读）。
	name   string
	handle uintptr
	pid    int
	// dataPath 是 pid 文件的落点（`<数据目录>/webview2`）。
	dataPath string
}

func (i *Instance) FirstPID() int {
	if i == nil {
		return 0
	}
	return i.pid
}

// instancePrefix 是所有互斥体名共用的前缀（便于在 Process Explorer / `handle.exe` 里认出来）。
const instancePrefix = "DeployFix.Client."

func InstanceNameFor(home string) string {
	normalized := strings.ToLower(strings.TrimSpace(home))
	normalized = strings.ReplaceAll(normalized, "/", `\`)
	normalized = strings.TrimRight(normalized, `\`)
	sum := sha256.Sum256([]byte(normalized))
	return instancePrefix + hex.EncodeToString(sum[:8])
}

func (i *Instance) IsFirst() bool {
	if i == nil {
		return true
	}
	return i.first
}

// Name 是内核对象名（诊断/日志用）。
func (i *Instance) Name() string {
	if i == nil {
		return ""
	}
	return i.name
}
