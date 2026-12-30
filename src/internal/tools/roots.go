package tools

import (
	"sync"

	"deployfix/src/internal/hostpath"
)

// RootSet 是**本会话可写/可执行的根集合**（v0.56.60，用户第 2 条：前后端分离两个仓库）。
//
// # 为什么要有这一层
//
// 改之前"项目根"是**唯一**一个字符串（`ToolContext.Project.Root`），`exec_command` 的 cwd
// 必须落在它里面。前后端分离是**两个仓库**、两个目录 ⇒ 要么放宽成"根集合"，要么让第二个
// 仓库的每条命令都被拒。这里选前者，但**只放宽"有哪些根"，不放宽"怎么判"**：
//   - 每个根仍是**绝对路径**（`hostpath.Resolve` 归一，`..` 在这里就被消掉）；
//   - 判定仍是 `hostpath.IsRelativeTo`（纯词法前缀，与 `Path.is_relative_to` 同一口径）；
//   - cwd 必须落在**某个**根里，落在集合外**照样拒绝** —— 不新增"任意路径可写"的口子。
//
// **单根 = 老行为**：`NewRootSet(主根)` 只有一个根时，`Contains` 与原来那句
// `hostpath.IsRelativeTo(cwd, hostpath.Resolve(Project.Root))` 逐字等价
// （`RootList()` 也把主根放在第一位），所以既有单仓项目的判据一个字节都没变。
//
// **并发**：attach（HTTP 那条 goroutine）会加根，agent（工具执行那条）会读根 ⇒ 上锁；
// 读写都是短临界区。
type RootSet struct {
	mu    sync.RWMutex
	roots []string
}

// Clone returns an independently mutable copy. Long-lived tool contexts can
// be shared by concurrent callers; cloning keeps attach operations local to
// one call while preserving the current root membership.
func (s *RootSet) Clone() *RootSet {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return &RootSet{roots: append([]string(nil), s.roots...)}
}

// NewRootSet 造一个只含主根的集合（主根为空 → 空集合，`Contains` 恒假）。
func NewRootSet(primary string) *RootSet {
	set := &RootSet{}
	set.Add(primary)
	return set
}

// Add 追加一个根（返回 true = 这次真的加进去了；重复/空 → false）。
//
// 归一：`hostpath.Resolve`（消 `.` / `..`，词法，不碰文件系统）。
// 重复判定用 `hostpath.Equal`（Windows 上大小写不敏感，与 `IsRelativeTo` 同一口径）。
func (s *RootSet) Add(root string) bool {
	if s == nil {
		return false
	}
	normalized := hostpath.Resolve(root)
	if normalized == "" || normalized == "." {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, item := range s.roots {
		if hostpath.Equal(item, normalized) {
			return false
		}
	}
	s.roots = append(s.roots, normalized)
	return true
}

// List 返回**归一后**的根（副本；调用方随便改）。
func (s *RootSet) List() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.roots...)
}

// Contains 判 `path` 是否落在**任意一个**根里（`path` 会先归一）。
func (s *RootSet) Contains(path string) bool {
	if s == nil {
		return false
	}
	target := hostpath.Resolve(path)
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, root := range s.roots {
		if hostpath.IsRelativeTo(target, root) {
			return true
		}
	}
	return false
}

// Roots 返回会话的根集合（**nil 时按单根退化**：`[Resolve(Project.Root)]`）。
//
// 这一格是"单根 = 老行为"的落点：`ToolContext` 由字面量构造（金标 / 单测 / 老装配）时
// `RootSet` 是 nil，此时**必须**与"只有 Project.Root"逐字一致。
func (c *ToolContext) Roots() []string {
	if c == nil {
		return nil
	}
	if c.RootSet != nil {
		return c.RootSet.List()
	}
	return []string{hostpath.Resolve(c.Project.Root)}
}

// ContainsRoot 判 cwd 是否落在会话的某个根里（`exec_command` 的 cwd 白名单判据）。
func (c *ToolContext) ContainsRoot(path string) bool {
	if c == nil {
		return false
	}
	if c.RootSet != nil {
		return c.RootSet.Contains(path)
	}
	return hostpath.IsRelativeTo(hostpath.Resolve(path), hostpath.Resolve(c.Project.Root))
}

// v0.56.93：`ToolContext.AddRoot` 已删 —— 它是**死代码**（全仓 grep 只有定义与两条测试调用）。
// 加根的生产路径一直是 `LiveSession.AddComponent` / `SetProjectRoot` 里的 `rootSet.Add(root)`
// （`internal/web/live.go:262` / `:223`），不经过 `ToolContext`。
// ⚠ 也没有"就地建集合"的必要：`NewToolContext`（`internal/tools/ctx.go:186`）在生产路径上
// **建好非 nil** 的 `RootSet`；字面量造 `ToolContext` 的老路径走 `ContainsRoot` 的 nil 退化分支
// （见上面那两处），本来就不加根。
