// Package gates —— 产品入口要补的闸门清单（**唯一一份**，别处只许引用）。
//
// # 为什么要有这个包（而不是留在某个入口里）
//
// 闸门这一族**参考实现里 0 命中**（`src/deployfix/**` grep `DEPLOYFIX_*_ALLOW_*`），它是 Go 迁移期
// 给自动化通路（单测 / 验收 / CI）加的保险。**产品入口 = 用户自己双击/敲命令那一次**，语义是
// 「用户点了一下 = 同意」⇒ 凡是用户可见路径会撞上的闸门，入口都要替用户补上，漏一道就等于
// 「Go 版产品比 Python 版少做一截」。
//
// 这份清单原先住在 `cmd/deployfix-client/main.go` 里。v0.56.156 起它有两个使用者：
//   - `cmd/deployfix-client`（双击 / 客户端壳）；
//   - `cmd/deployfix`（**裸 CLI 的部署类命令**，v0.56.156 起在「人敲的」情况下也补，见
//     `cmd/deployfix/main.go::engineGateDefaults`）—— 否则装完直接 `deployfix up demo` 会回
//     「写会话目录未执行（闸门未开：DEPLOYFIX_AGENT_ALLOW_WRITE=1）」，一条命令都跑不下去。
//
// **抄两份必然分叉**（`DECISIONS` D34）：所以搬到这里，两个入口都引用同一份；
// `cmd/deployfix-client` 里保留的 `productGateNames()` / `productGateExclusions()` 只是一行转发
// （既有守卫 `TestProductGateNamesCoverEveryAllowGate` 仍然按名字调它们）。
package gates

import (
	"deployfix/src/internal/agent"
	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/checker"
	"deployfix/src/internal/deps"
	"deployfix/src/internal/doctor"
	"deployfix/src/internal/engine"
	"deployfix/src/internal/eval"
	"deployfix/src/internal/install"
	installlinux "deployfix/src/internal/install/linux"
	"deployfix/src/internal/install/win"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/packaging"
	"deployfix/src/internal/release"
	"deployfix/src/internal/selfcheck"
	"deployfix/src/internal/setupwizard"
	"deployfix/src/internal/toolchain"
	"deployfix/src/internal/tools"
	"deployfix/src/internal/winservice"
)

// Names 是产品入口要补的闸门清单，**按"哪一层要用"分组**（每一道都点名用途）。
//
// ⚠ 这条口径是**用户报的缺陷逼出来的**（2026-09-23 第十九条轨道）：第十七条轨道的名单只有八道
// （引擎 / 安装 / 发布 / 注册表），**没有 `DEPLOYFIX_LLM_ALLOW_NETWORK`** ⇒ 装出来的客户端一进
// 部署会话就回「⚠ 意图判定已降级为关键词规则（模型调用失败（<EXC>））」—— 配了 api_key 也一次
// 都没真调过大模型。同族的还有 `agent.EnvAllowWrite`（建会话目录）等，一并补全。
//
// ⚠ `engine.EnvAllowSubprocess` / `install.EnvAllowSubprocess` / `release.EnvAllowSubprocess`
// 以及 `deps.EnvAllowNetwork` / `verify.EnvAllowNetwork` 是**同一个环境变量**
// （`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` / `DEPLOYFIX_VERIFY_ALLOW_NETWORK`）—— 全树共用一份原语
// 口径，重写一个名字就是判据分叉 ⇒ 名单里**只列一次**（`FillGateDefaults` 另有去重兜底，
// `TestProductGateNamesCoverEveryAllowGate` 按清单不变式对账）。
func Names() []string {
	return []string{
		// ── 引擎那一层（`client` / 双击）：起 `engine serve` 子进程、探端口、写 engine.json。
		// （子进程这一道同时罩着安装的装后自检、建快捷方式那一次 powershell、发布层的版本自检。）
		engine.EnvAllowSubprocess,
		engine.EnvAllowNetwork,
		engine.EnvAllowWrite,

		// ── 大模型那一层：意图判定、Agent 主循环、`ask`、`doctor` 的连通性体检。
		// 第 ① 道是**真调大模型**（第十九条轨道的成因）；`DEPLOYFIX_INTAKE_ALLOW_LLM` 是"模板没覆盖时
		// 让 LLM 生成 compose"（`[scaffold].llm_fallback = true` 是参考实现的默认值）。
		llm.EnvAllowNetwork,
		intake.EnvAllowLLM,

		// ── 会话那一层：建会话目录（`mkdir -p`）与 `transcript.jsonl`。
		// 少了它，`diagnose` / `up` 这类带会话的命令第一步就回「未执行（闸门未开）」。
		agent.EnvAllowWrite,

		// ── 项目接入那一层：从 URL/仓库克隆（`up <url>`、界面里填仓库地址）。
		intake.EnvAllowClone,

		// ── 能力表 / 自检：容器后端探测、本机 Ollama 探测、自动修复写盘（端口冲突改写 compose）。
		// 少了容器探测，界面上"Docker 可用吗"永远停在"未探明"。
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		selfcheck.EnvAllowNetwork,
		selfcheck.EnvAllowWrite,

		// ── 依赖编排 / 工具链对齐（`[toolchain].auto_install = true` 是参考实现的默认值）──
		deps.EnvAllowNetwork, // 与 `verify.EnvAllowNetwork` 同一个变量：只列一次
		deps.EnvAllowWrite,
		toolchain.EnvAllowProbe,
		toolchain.EnvAllowInstall,
		tools.EnvAllowNetwork,

		// ── 排障 / 体检那一层 ──
		doctor.EnvAllowNetwork,
		checker.EnvAllowNetwork,
		checker.EnvAllowWrite,

		// ── 知识库（`kb sync` 真出网 + 成功案例落库）──
		kb.EnvAllowNetwork,
		kb.EnvAllowWrite,

		// ── 服务 / 自启项（`service install`；免提权那档写的是启动文件夹）──
		winservice.EnvAllowWrite,

		// ── 安装 / 更新 / 卸载那一层 ──
		install.EnvAllowWrite,
		install.EnvAllowShortcut,
		release.EnvAllowWrite,
		release.EnvAllowNetwork,
		win.EnvAllowRegistry,

		// ── 开箱向导（`client --setup`：把 api_key 写进 `config.toml`）──
		setupwizard.EnvAllowWrite,

		// ── 评测集（`eval`：真 LLM + 真 Docker；占端口是它自己的判据之一）──
		eval.EnvAllowWrite,
		eval.EnvAllowPortOccupy,
	}
}

// Exclusions 是**产品入口刻意不补**的闸门（值 = 理由；守卫按"清单不变式"对账：全树每一道
// `EnvAllow*` 常量要么在 `Names()` 里、要么在这里）。
//
// 为什么要有这张表（而不是"漏了就漏了"）：`docs/dev/go-lessons.md` 第 224 条 —— 正确的守卫形状是
// **可达清单不变式**（"每条缝要么真实现、要么响亮登记"），而不是抄第二份名单。将来谁新增一道闸门，
// `TestProductGateNamesCoverEveryAllowGate` 会当场红着问它属于哪一边。
func Exclusions() map[string]string {
	return map[string]string{
		// 装 Docker Desktop：几十 MB 出网 + 提权安装，属于"另一次明确的同意"（D55 ③）。
		win.EnvAllowNet: "下载 Docker Desktop 安装器（几十 MB 出网 + 提权安装）= 另一次明确的同意",
		// 构建机路径：这两条是**发行配方**调的命令（产物落仓库 `dist/`），不是装机后的用户路径。
		packaging.EnvAllowWrite:      "构建机路径（`packaging build` 由发行配方调用，产物落仓库 dist/）",
		installlinux.EnvAllowNetwork: "构建机路径（Linux deb/AppImage 打包）",
		installlinux.EnvAllowWrite:   "构建机路径（Linux deb/AppImage 打包）",
	}
}

// DeployVerbs 是**裸 CLI 里「让产品动手干活」的那几条命令**：只有它们（且是"人敲的"）会补闸门。
//
// 为什么不给整个 `cmd/deployfix` 一刀切开：那个二进制里还有 `eval`（真 Docker + 占端口）、
// `service install`（写注册表）、`kb sync`（大批出网）这类命令 —— 替用户一次性同意那么多件事，
// 就是"伪造的同意"。这几条的共同点是：**用户的意图就是"让它去动这个项目"**，
// 与 `client` 双击那一下同义。
func DeployVerbs(verb string) bool {
	switch verb {
	case "up", "diagnose", "resume", "ask":
		return true
	}
	return false
}
