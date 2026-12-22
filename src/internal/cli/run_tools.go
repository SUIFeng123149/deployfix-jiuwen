package cli

import (
	"slices"
	"strings"

	"deployfix/src/internal/toolchain"
)

// ── `tools install` / `tools remove`（`cli/main.py` 1470–1521）─────────────────
//
// 两条命令体的分支**顺序**是契约：
//
//	install  ① 未知 key → 红字 + 1；② 多版本工具且没给 `--version` → 两行"怎么选版本"；
//	         ③ 给了不支持的版本 → 红字 + 1；④ 把 `--offline-dir` / `--version` 写进配置的
//	         `[toolchain]` 段（**参考实现就是就地改内存里的 config**）；
//	         ⑤ 安装失败（`RuntimeError`）→ 红字 + 1；⑥ 成功两行。
//	remove   一行：删掉了打 `✓ 已删除`，没有可删的打 `没有可删除的安装`（**不带 key**，
//	         参考实现的原话就是这样）。
func commandToolsInstall(deps Deps, values map[string][]string) int {
	key := firstValue(values, "key")
	version := firstValue(values, "version")
	offlineDir := firstValue(values, "offline_dir")

	spec, found := deps.ToolSpec(key)
	if !found {
		writeConsole(deps, unknownToolchainText(deps, key))
		return ExitBusiness
	}
	versions := deps.ToolVersions(spec)
	if len(versions) > 0 && version == "" {
		writeConsole(deps, spec.Title+" 支持多个版本："+strings.Join(versions, "、")+"\n")
		writeConsole(deps, "不带 --version 将安装默认版本 "+spec.Version+
			"；要指定请用 `--version <版本>`\n")
	}
	if version != "" && len(versions) > 0 && !slices.Contains(versions, version) {
		writeConsole(deps, spec.Title+" 不支持版本 "+version+
			"（可用："+strings.Join(versions, "、")+"）\n")
		return ExitBusiness
	}

	config, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if config == nil {
		config = map[string]any{}
	}
	// 参考实现：`app_cfg.setdefault("toolchain", {})["offline_dir"] = offline_dir`
	// —— `java_version` 那条同理（让 `toolchain_env()` 之后按这个版本选 JAVA_HOME）。
	section, _ := config["toolchain"].(map[string]any)
	if section == nil {
		section = map[string]any{}
		config["toolchain"] = section
	}
	if offlineDir != "" {
		section["offline_dir"] = offlineDir
	}
	if version != "" {
		section["java_version"] = version
	}

	dest, err := deps.ToolInstall(spec, config, toolchain.InstallOptions{
		Version:  version,
		Progress: func(message string) { writeConsole(deps, message+"\n") },
	})
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	shown := version
	if shown == "" {
		shown = spec.Version
	}
	writeConsole(deps, "✓ "+spec.Title+" "+shown+" → "+dest+"\n")
	writeConsole(deps, "DeployFix 派发的命令已自动把它加到 PATH；你的 shell 不受影响\n")
	return ExitOK
}

// commandToolsRemove `cli/main.py::tools_remove`（1513–1521）。
func commandToolsRemove(deps Deps, values map[string][]string) int {
	config, err := deps.LoadConfig()
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	removed, err := deps.ToolRemove(firstValue(values, "key"), config)
	if err != nil {
		writeConsole(deps, err.Error()+"\n")
		return ExitBusiness
	}
	if removed {
		writeConsole(deps, "✓ 已删除\n")
	} else {
		writeConsole(deps, "没有可删除的安装\n")
	}
	return ExitOK
}

// unknownToolchainText 拼「未知工具链」那句话（v0.56.171，CURRENT.md 下一轮候选 ②b）。
//
// 参考实现把可用清单硬编码成 `maven / gradle / java`（`python-reference/src/deployfix/cli/main.py:1486`）。
// 表里长到 9 条以后那句话就开始撒谎：用户照着表敲 `tools install python`，被回「未知工具链」。
// 现在清单由 `ToolKeys` 现取（与 `tools list` 同一份进程级缓存），不在这里手写第二份。
// 键读不出来时只说「未知工具链: <key>」—— 不在错误信息里编一份清单（宁缺勿编）。
func unknownToolchainText(deps Deps, key string) string {
	text := "未知工具链: " + key
	if keys := deps.ToolKeys(); len(keys) > 0 {
		text += "（可用：" + strings.Join(keys, " / ") + "）"
	}
	return text + "\n"
}

// systemTools 装配 `tools install|remove` 的四条钩子（判据层 `internal/toolchain` 的安装面）。
//
// 三处**刻意分家**（与参考实现同一形状）：`ToolSpec` 走**进程级那一份** specs 缓存
// （`SystemSpecsState()`，`tools list` 读的也是它）；`ToolInstall` 只接 `GateEnv` + `Progress`
// （下载器 / 解压器 / 超时都留 `internal/toolchain` 的缺省 —— 它们的闸门也在那一层）。
func systemTools(deps *Deps, ctx systemFacts) {
	toolDeps := toolchain.System(toolchain.SystemOptions{Specs: nil, GateEnv: ctx.Environ})

	deps.ToolKeys = func() []string {
		state := toolchain.SystemSpecsState()
		if state == nil {
			return nil
		}
		specs, err := state.Specs()
		if err != nil {
			return nil
		}
		return append([]string{}, specs.Keys...)
	}
	deps.ToolSpec = func(key string) (*toolchain.Spec, bool) {
		state := toolchain.SystemSpecsState()
		if state == nil {
			return nil, false
		}
		spec, err := state.Get(key)
		if err != nil || spec == nil {
			return nil, false
		}
		return spec, true
	}
	deps.ToolVersions = func(spec *toolchain.Spec) []string {
		return toolchain.SupportedVersions(spec)
	}
	deps.ToolInstall = func(spec *toolchain.Spec, config map[string]any,
		opts toolchain.InstallOptions) (string, error) {
		opts.GateEnv = ctx.Environ
		return toolchain.Install(toolDeps, spec, config, opts)
	}
	deps.ToolRemove = func(key string, config map[string]any) (bool, error) {
		return toolchain.Remove(toolDeps, key, config)
	}
}
