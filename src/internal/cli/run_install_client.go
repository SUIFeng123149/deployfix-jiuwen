package cli

import (
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

// ── `install-client` / `uninstall-client`（第十二批 · S2 轨）─────────────────────
//
// 判据层整份在 `internal/install`（`client_installer` 的对位：`ClientPlanInstall` /
// `ClientInstall` / `ClientUninstall`），本层只做"读 flag → 调包 → 打那几行 → 回码"。
//
// ⚠ **三条都会真写安装目录**（写盘闸门 `DEPLOYFIX_INSTALL_ALLOW_WRITE`、
// 子进程闸门 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`、快捷方式闸门
// `DEPLOYFIX_INSTALL_ALLOW_SHORTCUT` 全部留在 `internal/install` 的生产原语上，
// 本层**一个闸门都不新增**）。真机验收一律用**临时 `--root`**：
// **绝不许碰用户的真安装目录**（DECISIONS D52：Python 版那份产物是保留备份）。

// commandInstallClient `cli/main.py::install_client`（1739–1770）。
//
// 两条路：
//
//	--dry-run   只打计划（`ClientPlanInstall` 的 `steps`，逐行 `  · …`），**不动磁盘**、退出码 0；
//	正常        装 + 自检，成功打六行（安装完成 / 程序 / 入口 / 快捷方式 / 数据目录 / 自检）。
func commandInstallClient(deps Deps, values map[string][]string) int {
	source := firstValue(values, "source")
	root := stringValue(values, "root", "")

	if flagValue(values, "dry_run") {
		plan, err := deps.ClientPlanInstall(source, root)
		if err != nil {
			writeConsole(deps, err.Error()+"\n")
			return ExitBusiness
		}
		writeConsole(deps, "安装计划（未做任何改动）：\n")
		for _, step := range asList(rowGet(plan, "steps")) {
			writeConsole(deps, "  · "+pyStr(step)+"\n")
		}
		return ExitOK
	}

	result, err := deps.ClientInstall(source, install.ClientInstallOptions{
		Root:     root,
		Force:    flagValue(values, "force"),
		Shortcut: flagValue(values, "shortcut"),
		// `verify=not no_verify`。
		Verify: !flagValue(values, "no_verify"),
		// `timeout: int = 300`（参考实现 `client_installer.install` 的默认值）。
		Timeout: clientInstallTimeoutS,
		Say:     func(message string) { writeConsole(deps, message+"\n") },
	})
	if err != nil {
		// `except ci.ClientInstallError` → 「✗ 安装失败：…」+ 退出码 1。
		// **别样的错误也非 0**（闸门关着那一档点名的就是环境变量 —— 与"装到一半失败"分开）。
		writeConsole(deps, "✗ 安装失败："+err.Error()+"\n")
		return ExitBusiness
	}
	if result == nil {
		writeConsole(deps, "安装没有回结果（`internal/install.ClientInstall` 回了 nil）\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 安装完成："+result.Root+"\n")
	writeConsole(deps, "  程序："+result.Exe+"（"+orVersionUnknown(result.Version)+"）\n")
	writeConsole(deps, "  入口："+joinStrings(result.Launchers, "、")+"\n")
	if len(result.Shortcuts) > 0 {
		writeConsole(deps, "  快捷方式："+joinStrings(result.Shortcuts, "、")+"\n")
	}
	writeConsole(deps, "  数据目录（不动）："+result.DataDir+"\n")
	writeConsole(deps, "  自检："+verifyText(result)+"\n")
	return ExitOK
}

// commandUninstallClient `cli/main.py::uninstall_client`（1773–1788）。
//
// **默认保留数据目录**（`--purge` 才删，危险动作显式给）。
func commandUninstallClient(deps Deps, values map[string][]string) int {
	result, err := deps.ClientUninstall(install.ClientUninstallOptions{
		Root:  stringValue(values, "root", ""),
		Purge: flagValue(values, "purge"),
		Say:   func(message string) { writeConsole(deps, message+"\n") },
	})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if result == nil {
		writeConsole(deps, "卸载没有回结果（`internal/install.ClientUninstall` 回了 nil）\n")
		return ExitBusiness
	}
	if !truthy(rowGet(result, "removed")) {
		// `if not result.get("removed")` → 「未安装（检查位置：…）」+ **退出码 1**。
		writeConsole(deps, "未安装（检查位置："+pyStr(rowGet(result, "root"))+"）\n")
		return ExitBusiness
	}
	writeConsole(deps, "✓ 已卸载："+pyStr(rowGet(result, "root"))+"\n")
	if purged := rowGet(result, "purged"); truthy(purged) {
		writeConsole(deps, "  数据目录已一并删除："+pyStr(purged)+"\n")
	}
	return ExitOK
}

// clientInstallTimeoutS 是 `client_installer.install(timeout=300)` 的默认值。
const clientInstallTimeoutS = 300

// orVersionUnknown 复刻 `result.version or "版本未知"`。
func orVersionUnknown(version string) string {
	if version == "" {
		return "版本未知"
	}
	return version
}

// verifyText 复刻 `'通过' if result.verified else result.verify_output`。
func verifyText(result *install.ClientInstallResult) string {
	if result.Verified {
		return "通过"
	}
	return result.VerifyOutput
}

// joinStrings 是 `"、".join(items)` / `"；".join(items)` 的对位（空表 → 空串）。
func joinStrings(items []string, separator string) string {
	if len(items) == 0 {
		return ""
	}
	out := items[0]
	for _, item := range items[1:] {
		out += separator + item
	}
	return out
}

// systemClientInstall 装配 `install-client` / `uninstall-client` 的三条钩子
// （判据层 `internal/install`；闸门与落痕哨兵都在那一层的生产原语上）。
func systemClientInstall(depsOut *Deps, ctx systemFacts) {
	installDeps := install.System(install.SystemOptions{GateEnv: ctx.Environ})

	depsOut.ClientPlanInstall = func(source string, root string) (*pyjson.Object, error) {
		return install.ClientPlanInstall(installDeps, source, root, "")
	}
	depsOut.ClientInstall = func(source string,
		opts install.ClientInstallOptions) (*install.ClientInstallResult, error) {
		return install.ClientInstall(installDeps, source, opts)
	}
	depsOut.ClientUninstall = func(opts install.ClientUninstallOptions) (*pyjson.Object, error) {
		return install.ClientUninstall(installDeps, opts)
	}
}
