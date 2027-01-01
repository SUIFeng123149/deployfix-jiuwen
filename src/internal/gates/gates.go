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

func Names() []string {
	return []string{
		// ── 引擎那一层（`client` / 双击）：起 `engine serve` 子进程、探端口、写 engine.json。
		// （子进程这一道同时罩着安装的装后自检、建快捷方式那一次 powershell、发布层的版本自检。）
		engine.EnvAllowSubprocess,
		engine.EnvAllowNetwork,
		engine.EnvAllowWrite,

		llm.EnvAllowNetwork,
		intake.EnvAllowLLM,

		agent.EnvAllowWrite,

		// ── 项目接入那一层：从 URL/仓库克隆（`up <url>`、界面里填仓库地址）。
		intake.EnvAllowClone,

		// ── 能力表 / 自检：容器后端探测、本机 Ollama 探测、自动修复写盘（端口冲突改写 compose）。
		// 少了容器探测，界面上"Docker 可用吗"永远停在"未探明"。
		capabilities.EnvAllowContainer,
		capabilities.EnvAllowLocalHTTP,
		selfcheck.EnvAllowNetwork,
		selfcheck.EnvAllowWrite,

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

func Exclusions() map[string]string {
	return map[string]string{
		win.EnvAllowNet:              "下载 Docker Desktop 安装器（几十 MB 出网 + 提权安装）= 另一次明确的同意",
		packaging.EnvAllowWrite:      "构建机路径（`packaging build` 由发行配方调用，产物落仓库 dist/）",
		installlinux.EnvAllowNetwork: "构建机路径（Linux deb/AppImage 打包）",
		installlinux.EnvAllowWrite:   "构建机路径（Linux deb/AppImage 打包）",
	}
}

func DeployVerbs(verb string) bool {
	switch verb {
	case "up", "diagnose", "resume", "ask":
		return true
	}
	return false
}
