package cli

import (
	"slices"
	"strings"

	"deployfix/src/internal/toolchain"
)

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

func unknownToolchainText(deps Deps, key string) string {
	text := "未知工具链: " + key
	if keys := deps.ToolKeys(); len(keys) > 0 {
		text += "（可用：" + strings.Join(keys, " / ") + "）"
	}
	return text + "\n"
}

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
