package cli

import (
	"deployfix/src/internal/install"
	"deployfix/src/internal/pyjson"
)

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
		Verify:  !flagValue(values, "no_verify"),
		Timeout: clientInstallTimeoutS,
		Say:     func(message string) { writeConsole(deps, message+"\n") },
	})
	if err != nil {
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

func orVersionUnknown(version string) string {
	if version == "" {
		return "版本未知"
	}
	return version
}

func verifyText(result *install.ClientInstallResult) string {
	if result.Verified {
		return "通过"
	}
	return result.VerifyOutput
}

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
