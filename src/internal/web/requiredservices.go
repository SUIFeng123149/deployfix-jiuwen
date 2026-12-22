package web

// 「这个工程还需要哪些外部服务」在 **web 层**的合成与投递（P0-④，v0.56.103）。
//
// # 它补的是时机那一半
//
// P0-① 给了台账的形状（`internal/agent.RequiredServices`）、P0-② 给了只读探测
// （`internal/deps.ProbeServices`）、P0-③ 给了另外两路证据
// （`intake.ProxyTargets` / `intake.CapabilityEvidence`），可**它们在什么时候跑**才是
// 真实事故里那一格：`run.go` 起跑时项目目录**是空的**（用户给的是一个待 clone 的空目录），
// 那一刻形态是 `unknown`、探测一无所获；源码由 agent 在**会话进行中** clone 进来，
// 而"再探一次"这件事**从来没有人做**。
//
// 本文件的落点是那个"再探一次"：
//
//	① 起跑那一刻探一次（源码可能早就在手）⇒ `agentCtx.RequiredServices`（首条上下文消息）；
//	② 会话进行中**源码一落地就再探一次** ⇒ `StartScopeWatcher` 的第二条探针
//	   （见 `run.go`）把结果作为一条**用户消息**推给模型（走既有的"中途插话"通道，
//	   agent 每轮抽干一次）。
//
// # 为什么不写 `agentCtx` 字段（**登记在案的有意取舍**）
//
// ②是另一条 goroutine 在跑。写 `agentCtx.RequiredServices` 会重演 v0.56.79 那次真实竞态
// （watcher 写 vs `agent.(*Agent).contextObject()` 裸字段读，`-race` 12 连跑命中 2 次）
// ⇒ **只推消息，不写字段**，与 `scopewatch.go` 对 `SiblingRepos` 的处置逐字同一条纪律。
//
// # 为什么"源码落地"要单独判
//
// 探测会 `RGlob` Spring 配置（`application*.yml`）—— 在 `node_modules` 那类体量上，
// 每 15 秒跑一次是不可接受的。所以先做一个**便宜**的落地判据（几个 `IsFile`），
// 落地了才真去探。

import (
	"strings"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// requiredServicesLandingMarkers 是"源码已经就位"的**便宜判据**（一次 `IsFile` 一个）。
//
// 顺序即契约（先命中的先算）；取的是各语言项目一定会有的构建标记 —— 与
// `intake.LocalMarkers` 同一族事实，但这里**不关心是哪一种**，只关心"盘上有没有东西了"。
var requiredServicesLandingMarkers = []string{
	"package.json", "pom.xml", "build.gradle", "build.gradle.kts", "go.mod",
	"requirements.txt", "pyproject.toml", "setup.py", "composer.json", "Cargo.toml",
}

// requiredServicesLanded 如实地回答"这个工程的源码到了没有"。
//
// 只看 root 与 `intake.LocalSubdirs` 那一层（`backend/` / `server/` / `frontend/` …）——
// 与依赖探测扫的面**同一层**，不多不少。`detectFS` 为 nil（没挂只读文件系统问法）⇒
// **回 false**（判不出来就说判不出来，不当成"到了"）。
func requiredServicesLanded(detectFS intake.DetectFS, root string) bool {
	if detectFS == nil || root == "" {
		return false
	}
	bases := append([]string{root}, subdirPaths(root, intake.LocalSubdirs)...)
	for _, base := range bases {
		for _, marker := range requiredServicesLandingMarkers {
			if detectFS.IsFile(hostpath.Concat(base, marker)) {
				return true
			}
		}
	}
	return false
}

// subdirPaths 把子目录名挂到 root 上（**不判存在**：`IsFile` 探测本身就会挡住不存在的目录，
// 多判一次只会多一次读盘 —— 而这条路每 15 秒要跑一次）。
func subdirPaths(root string, names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, hostpath.Concat(root, name))
	}
	return out
}

// CollectRequiredServices 把三路证据合成一本"待交付的外部服务"台账。
//
// 三路（顺序即 `agent.RequiredServices` 的保序口径：依赖探测 → 后端指针 → 能力页）：
//
//	① `deps.ProbeServices`      —— 项目自己的清单 / 配置说出来的（最精确）；
//	② `intake.ProxyTargets`     —— 前端配置里写死的后端地址（backend 那一格）；
//	③ `intake.CapabilityEvidence` —— 前端带着的管理/监控界面（最弱，条目自带 note）。
//
// **零证据 ⇒ 空切片**（不是 nil）：`agent.contextObject` 里那一格是空数组 ⇒ 首条上下文消息
// 与既有金标逐字节不变（零证据的纯静态站必须一条都不出）。
func CollectRequiredServices(root string, intakeOps intake.Deps, depsOps deps.Deps) []any {
	detected := []agent.DetectedService{}
	for _, item := range deps.ProbeServices(depsOps, root) {
		detected = append(detected, agent.DetectedService{Kind: item.Kind, Port: item.Port,
			Database: item.Database, Source: item.Source})
	}
	backend := backendHintOf(intakeOps, root)
	capabilities := []agent.CapabilityHint{}
	for _, hint := range intakeOps.CapabilityEvidence(root) {
		port := 0
		if row, present := deps.DepKindOf(hint.Kind); present {
			port = row.Port
		}
		capabilities = append(capabilities, agent.CapabilityHint{Kind: hint.Kind, Port: port,
			Source: hint.Source, Evidence: hint.Evidence, Note: hint.Note})
	}
	return agent.RequiredServices(detected, backend, capabilities)
}

// backendHintOf 挑第一条"说得出端口"的后端地址（`node` / `vite` 的惯例是 `localhost:8080`）。
//
// 只说得出**路径前缀**（生产里最常见的 `/prod-api`）的那些不算 —— 它们说不出后端在哪
// （`intake.ProxyTargets` 已按 `Port == 0` 标注），拿它当"后端在这里"就是猜。
func backendHintOf(intakeOps intake.Deps, root string) *agent.BackendHint {
	for _, target := range intakeOps.ProxyTargets(root) {
		if target.Port <= 0 {
			continue
		}
		return &agent.BackendHint{Host: target.Host, Port: target.Port,
			Source: target.Source, Evidence: target.Evidence}
	}
	return nil
}

// requiredServicesObjects 把台账折成 `[]*pyjson.Object`（观察者探针与
// `agent.Context.RequiredServices` 用的是同一份形状）。
func requiredServicesObjects(items []any) []*pyjson.Object {
	out := []*pyjson.Object{}
	for _, item := range items {
		if object, ok := item.(*pyjson.Object); ok {
			out = append(out, object)
		}
	}
	return out
}

// requiredServicesMessage 是"源码落地之后才探出来"的那条系统消息。
//
// 措辞的三条硬要求（与 `scopeDiscoveredMessage` 同一族纪律）：
//
//	① **逐条点名**（模型不能只看见一个数字），每条都带 `文件:行` 证据；
//	② 说明这些是**探测出来的外部依赖**、不是"顺带的东西"，并点名"只起了前端不算做完"；
//	③ 给出**可执行的下一步方向**（该起哪些容器 / 该向用户要什么），
//	   因为真实事故里模型正是因为"无路可走"才去造了一个 nginx 壳。
func requiredServicesMessage(items []*pyjson.Object) string {
	lines := []string{"（系统）**探测到本工程还需要这些外部服务**（源码就位后重新扫出来的，" +
		itoa(len(items)) + " 项）——"}
	for _, item := range items {
		lines = append(lines, "  "+requiredServiceLine(item))
	}
	lines = append(lines,
		"它们**也是本次交付的一部分**：只起了前端 / 只起了服务、中间件一个都没配，**不算部署完成**。",
		"⚠ `mark_done` 之前请逐条交代下场（起了 / 没起 + 原因）。"+
			"「另需 MySQL」「需另行部署后端」这类说法出现在总结里，就说明**没做完**。")
	return strings.Join(lines, "\n")
}

// requiredServiceLine 把一条台账渲染成一行（与 `llm.prompts` 的 `required_services` 段同形）。
func requiredServiceLine(item *pyjson.Object) string {
	entry := ""
	if kind, present := item.Get("kind"); present {
		entry = pyStrOr(kind)
	}
	if port, present := item.Get("port"); present {
		if text := pyStrOr(port); text != "" && text != "0" {
			entry += "（端口 " + text + "）"
		}
	}
	if database, present := item.Get("database"); present {
		if text := pyStrOr(database); text != "" {
			entry += " 库名: " + text
		}
	}
	if source, present := item.Get("source"); present {
		if text := pyStrOr(source); text != "" {
			entry += " 证据: " + text
		}
	}
	if evidence, present := item.Get("evidence"); present {
		if text := pyStrOr(evidence); text != "" {
			entry += "（" + text + "）"
		}
	}
	return entry
}
