package agent

import (
	"strings"

	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

// 会话首条消息里的两段"用户要求"（`prompt.md` §3.11 的 context 组装）。
//
// 参考实现在 `Agent.run()` 里**现场**调用两个纯函数：
// `intake.deploy_options.requirements_block(ctx.deploy_options)` 与
// `deploy_mode.requirement_block(ctx.deploy_mode, ctx.project.deploy_method)`。
//
// # P3 第十块：`RequirementsBlock` 收敛回原模块（**两份实现 → 一份**）
//
// P3 第四块在这份文件里"最小移植"了 `requirements_block`（当时原模块还没迁，而这两段
// 文本**逐字进首条用户消息**）。**P3 第十块把 `intake/deploy_options.py` 整模块迁进了
// `internal/intake`** ⇒ 按当时自己写下的第 3 条纪律，这里改成**单行转发**
// （判据只剩 `internal/intake.RequirementsBlock` 一份，`go-lessons.md` 第 198 条）。
//
// # 仍留在本文件的 `DeployModeBlock`（如实登记，**不是漏掉**）
//
// `deploy_mode.py` 的实现落在 `internal/web/deploymode.go`，而 `internal/web` 反过来
// **import `internal/agent`**（`web/run.go` 要起 Agent 主循环）⇒ `agent → web` 是**循环**，
// 搬不过去。它要收敛，得先给 `deploy_mode` 找一个两层都能 import 的落点（或把它并进
// `internal/intake` —— 但参考实现里 `deploy_mode.py` **不在** `intake/` 包下，
// 硬塞进去等于造一条参考实现里不存在的依赖，D29 判据分叉纪律）。
// 这一段由本轮 `_scratch/round_p3_10/docs_section.md` ⑧ 点名登记。
// 它自身有金标 `text_blocks` 组逐字对账（真参考实现），所以"两份实现"不会静默分叉。

// RequirementsBlock 复刻 `intake.deploy_options.requirements_block(opts)`（**转发**）。
//
// `opts` 为 nil / 空 → `""`（不干扰模型）；只有 `deploy_dir` / `port` / `reuse` 三段。
func RequirementsBlock(opts *pyjson.Object) string { return intake.RequirementsBlock(opts) }

// DeployModeBlock 复刻 `deploy_mode.requirement_block(mode, deploy_method="")`。
//
// `auto` → `""`（不干扰）；其余两档逐字照抄。
func DeployModeBlock(mode string, deployMethod string) string {
	if mode == "auto" {
		return ""
	}
	lines := []string{"# 部署方式要求（用户设置，硬性）"}
	if mode == "container" {
		lines = append(lines,
			"- 用户要求**容器化部署**：用 compose / Dockerfile 起服务；"+
				"不要把项目改成「源码直跑」来绕过容器问题。",
			"- 容器不可用（docker 守护进程/ compose 缺失）时：如实说明并 mark_stuck，"+
				"不要偷偷退回本机直跑。",
		)
	} else {
		lines = append(lines,
			"- 用户要求**本地部署**：用本机运行时直跑（node/java/python/go…），"+
				"**不要** docker build / docker compose up；",
			"- 本机缺运行时/依赖时装或换版本要说明清楚（能自动装的走工具链，"+
				"系统包安装不在你能力内 → mark_stuck 讲清缺什么）。",
		)
	}
	if deployMethod != "" {
		lines = append(lines, "- 项目形态（探测）："+deployMethod)
	}
	return strings.Join(lines, "\n")
}

// objectValue 取 `*pyjson.Object` 的一个键（缺失 / 不是对象 → nil）。
func objectValue(obj *pyjson.Object, key string) any {
	if obj == nil {
		return nil
	}
	value, _ := obj.Get(key)
	return value
}

// objectStr 取字符串键（缺失 / 空 / 非字符串 → `""`，复刻 `data.get(k)` 的假值表）。
func objectStr(obj *pyjson.Object, key string) string {
	value := objectValue(obj, key)
	if isFalsy(value) {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyStr(value)
}
