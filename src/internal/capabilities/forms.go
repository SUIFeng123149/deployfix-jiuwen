package capabilities

import (
	"deployfix/src/internal/pyjson"
)

// 形态探测面 —— `src/deployfix/capabilities.py` 的第五批（前半）：`_forms`。
//
// 七个形态是 UI 的**主要分支依据**（模块 docstring 的表）：
//
//	compose     容器守护进程可用 **且** compose 兼容层探测通过（能否解析版本串不影响可用性）
//	dockerfile  container.daemon（docker build / podman build / nerdctl build 都算）
//	local       平台能原生构建启动（linux/macOS/WSL）**且**工具链不是"全不可用"
//	script      与 local 同一个平台判定（原生 Windows 没有 sh 语义）
//	systemd     services.systemd（有 systemctl 且**真的在跑 systemd**）
//	helm        PATH 上有 helm
//	k8s         PATH 上有 kubectl（"有没有集群"不进能力表 —— 那是运行时问题）
//
// `_forms` 本身是纯函数（吃的是前四批的结论），但 `helm` / `k8s` 两项走 `CLIPresent` ——
// 那会读环境指纹与 PATH，所以这一层照样要 `HostDeps`（金标把"读了什么"记进 calls）。
//
// **登记在案的有意差异**：参考实现用 `row.get("kind")` 遍历 `toolchains.values()`，行不是
// dict（含 `None`）时直接抛 AttributeError；Go 侧按"这一行不参与判定"跳过。真装配下
// `ToolchainRows` 交出来的每一行都是保序对象，故未进金标。

// Forms §2.4 的 `forms` 对象（`_forms`）。
//
// 键序 = 参考实现 dict 字面量的顺序（compose / dockerfile / local / script / systemd /
// helm / k8s，与常量 `FORM_KEYS` 一致）—— 它最终原样进 `/api/v1/capabilities` 的 JSON，
// 所以这里用保序对象（docs §10.4 第 49 条：map 一律不许流到"要比字节"的输出上）。
//
// `toolchains` 的**顺序**不进本函数的判定（只问"有没有一行 kind != none"），但入参仍旧
// 原样吃 `*pyjson.Object`（与 `ToolchainRows` 的输出同形）。
func Forms(deps HostDeps, env any, osName string, isWSL bool, container any, composeOK bool,
	services any, toolchains any) *pyjson.Object {
	deps = deps.require()
	// platformLocal =「这台机器能原生构建并启动项目」。
	//
	// 原生 Windows 也必须算：P3 之后 local 与 script 两种形态在它上面**真跑过**
	// （docs/ops/windows.md 的六项真机验收里就有两条），能力表却一直照参考实现
	// 只认 linux / darwin / WSL ⇒ 用户看到「本机不支持」，而实际支持（审查 §7.1，P1）。
	// script 的判据与 local 同一个平台判定（Windows 上有 Git Bash / WSL 之外的
	// `.cmd`、`.bat` 启动脚本，且 local 形态本身会挑工具链），所以两者一起改。
	platformWinNative := osName == "windows" && !isWSL
	platformLocal := osName == "linux" || osName == "darwin" || isWSL || platformWinNative
	usable := toolchainsUsable(toolchains)
	daemon := truthy(asTable(container).get("daemon"))
	systemd := truthy(asTable(services).get("systemd"))
	return pyjson.NewObjectFrom(
		pyjson.F("compose", daemon && composeOK),
		pyjson.F("dockerfile", daemon),
		pyjson.F("local", platformLocal && usable),
		pyjson.F("script", platformLocal),
		pyjson.F("systemd", systemd),
		pyjson.F("helm", CLIPresent(deps, env, "helm")),
		pyjson.F("k8s", CLIPresent(deps, env, "kubectl")),
	)
}

// toolchainsUsable 复刻 `any(row.get("kind") != "none" for row in toolchains.values())`。
//
// 注意判据是 **`!= "none"`** 而不是"等于某个可用值"：字段**缺失**（`None != "none"`）、
// `null`、数字、`"container"` / `"install"` / `"host"` / `"wrapper"` 全都算"可用"
// （金标 `forms_toolchain_kind_null_counts_usable` 钉住 `null` 这一条）。
func toolchainsUsable(toolchains any) bool {
	table := asTable(toolchains)
	for _, key := range table.keys() {
		row, ok := dictTable(table.get(key))
		if !ok {
			continue // 参考实现会抛 AttributeError（登记在案的有意差异）
		}
		kind, present := row.lookupOK("kind")
		if !present {
			kind = nil // `row.get("kind")` 缺键 → None
		}
		if pyStr(kind) != "none" {
			return true
		}
	}
	return false
}
