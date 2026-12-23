package verify

import (
	"strings"

	"deployfix/src/internal/containercli"
)

// containerBackend 取「这次要跟哪个容器后端说话」的**完整结论**（P4′ · M1 的唯一取值点）。
//
// 三档取值顺序（**都不起子进程**：本函数只读注入面，探测在装配那一层）：
//
//  1. `deps.Container`：显式注入的完整结论（含 compose 命令前缀）—— 单测/验收/需要
//     指定后端的调用方走这一档；
//  2. `deps.ContainerBackend`：只给名字的惰性缝（生产 `System()` 接这一档；
//     它背后就是 `compose.ProbeCompose` 的结论）—— 有了名字就能造出该后端的 argv；
//  3. 都没有 ⇒ `containercli.Default()` = **改造前的 docker 字面量**（缝为空 = 老路径，
//     金标 `compose` / `dockerfile` 域 `calls` 逐字节不变）。
//
// 第二个返回值是「**这个后端真能拿去执行吗**」：认不出来的后端名（例如将来某个新 CLI）
// ⇒ false，调用方必须**如实降级**（说「不知道该用哪条命令」），不许按 docker 静默跑。
//
// 3 的存在就是「不猜」：拿不到结论时保持今天的行为，而不是随手挑一个后端。
func containerBackend(deps Deps) (containercli.Backend, bool) {
	if deps.Container != nil {
		backend := *deps.Container
		if containercli.Known(backend.Name) || backend.Name == "" {
			return backend, true
		}
		return backend, false
	}
	if name := containerBackendOf(deps); name != "" {
		if !containercli.Known(name) {
			// 认不出来的名字要**原样带回**给调用方（降级说明里要点名它），因此不能走
			// BackendFromName（那一档会把它折成 Default）。
			return containercli.Backend{Name: name}, false
		}
		return containercli.BackendFromName(name), true
	}
	return containercli.Default(), true
}

// containerBackendOf 问一次「本机 compose 后端是什么」（缝为空 ⇒ 回空串 = 不知道）。
//
// 归一的口径只在 `compose.BackendName` 那一份 —— 这一层不另抄一张表。
func containerBackendOf(deps Deps) string {
	if deps.ContainerBackend == nil {
		return ""
	}
	return strings.TrimSpace(deps.ContainerBackend())
}
