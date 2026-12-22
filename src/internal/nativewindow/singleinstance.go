package nativewindow

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Instance 是"同一份客户端只许有一个"那条判定（用户 2026-09-27 第 3 条的配套账）。
//
// # 为什么需要它
//
// "关窗 = 收进托盘"落地之后，客户端**会继续活着**（窗口藏起来、引擎还在跑）。这时用户再双击
// 一次图标，按老形状就会出现**第二个客户端**：多一个窗口 + 多一个托盘图标（引擎是幂等的，
// 所以不会起第二个引擎 —— 这正是最难查的那种"看起来只是有点乱"）。`handoff/GUI-PLAN.md`
// 早就把这条登记成缺失。
//
// # 口径（两条，都不许含糊）
//
//   - **名字按数据目录派生**（`InstanceNameFor`）：同一份配置目录 = 同一个应用实例；
//     临时 `DEPLOYFIX_HOME`（探针 / 双开自测）⇒ **天然互不干扰**，不会把用户真装的那一个
//     顶掉、也不会被它顶掉。硬编码一个全局名字会让"用临时 HOME 做的真机探针"直接失效。
//   - **不是锁文件、不写盘**：Windows 上用命名互斥体（`CreateMutexW`，内核对象，进程一退
//     自动消失 —— 不存在"崩了之后留下一个假锁"）。非 Windows 回**诚实 stub**：这一档不存在
//     （第 ⓪ 档内嵌窗口本来就只有 Windows 有），`IsFirst()` 恒 true ⇒ 老形状一个字不变。
type Instance struct {
	// first 表示"这一份就是那一个"（false ⇒ 已经有一个在跑，本进程该把人家叫到前面然后退）。
	first bool
	// name 是内核对象名（诊断用；`Release` 之后仍然可读）。
	name string
	// handle 是那个互斥体的句柄（非 Windows 恒 0 —— 这一档不存在）。
	handle uintptr
	// pid 是**那一个实例**的进程号（第一份 = 自己；第二份 = 从 `instance.pid` 读到的）。
	// 0 ⇒ 不知道（那时 `ActivateExisting` 如实回 false，**绝不按标题去猜**别人家的窗口）。
	pid int
	// dataPath 是 pid 文件的落点（`<数据目录>/webview2`）。
	dataPath string
}

// FirstPID 回**那一个实例**的 pid（0 = 不知道）。诊断与真机探针用它。
func (i *Instance) FirstPID() int {
	if i == nil {
		return 0
	}
	return i.pid
}

// instancePrefix 是所有互斥体名共用的前缀（便于在 Process Explorer / `handle.exe` 里认出来）。
const instancePrefix = "DeployFix.Client."

// InstanceNameFor 按**数据目录**派生实例名（同一个 home ⇒ 同一个名字；不同 home ⇒ 不同名字）。
//
// 为什么用散列而不是把路径直接拼进去：Windows 的内核对象名**不许出现反斜杠**
// （`\` 是 `Global\` / `Local\` 命名空间的分隔符）⇒ 直接把 `C:\Users\…` 拼上会得到
// 一个建不出来的名字（`CreateMutexW` 回 ERROR_INVALID_NAME，而"建不出来"会被误读成
// "没有别的实例在跑"）。散列之后只剩十六进制字符，跟路径长什么样无关。
func InstanceNameFor(home string) string {
	normalized := strings.ToLower(strings.TrimSpace(home))
	normalized = strings.ReplaceAll(normalized, "/", `\`)
	normalized = strings.TrimRight(normalized, `\`)
	sum := sha256.Sum256([]byte(normalized))
	return instancePrefix + hex.EncodeToString(sum[:8])
}

// IsFirst 回"这一份就是那一个"吗。
//
// nil（非 Windows、或没建起来）⇒ **true**：宁可少拦一次，也不许因为"拿不到判定"把用户
// 拦在门外（那会变成"双击没反应"）。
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
