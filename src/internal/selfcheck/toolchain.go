package selfcheck

import (
	"deployfix/src/internal/toolchain"
)

type ToolGates struct {
	// Install 允许自动安装（`toolchain` 的安装闸门开着）。
	Install bool
	// Shim 允许写容器 shim（本层写盘闸门开着）。
	Shim bool
	// InstallNote / ShimNote 是关着时的如实措辞（点名环境变量；开着时为空串）。
	InstallNote string
	ShimNote    string
}

func CheckToolchain(d Deps, root string, config map[string]any, autoFix bool,
	gates ToolGates, say func(string)) []Check {
	if root == "" {
		return []Check{}
	}
	kind := d.DetectLocalKind(root)
	need, present := toolchain.NeedMap[kind]
	if !present {
		return []Check{}
	}
	tools := need.Tools
	if len(tools) == 0 {
		return []Check{}
	}
	checks := []Check{}
	for _, key := range tools {
		spec, _ := d.GetSpec(key)
		plan, planErr := d.ResolveTool(key, root, config)
		if planErr != nil || plan == nil {
			continue
		}
		label := "工具链 " + plan.Title
		if plan.Kind == "wrapper" || plan.Kind == "host" || plan.Kind == "user" {
			checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
				Status: OK, Detail: plan.Detail})
			continue
		}
		if plan.Kind == "install" && spec != nil {
			if autoFix && toolchain.AutoInstallEnabled(config) {
				if !gates.Install {
					checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
						Status: WARN, Detail: plan.Detail + gates.InstallNote,
						Fix: "deployfix tools install " + key +
							"（或允许 [toolchain].auto_install）"})
					continue
				}
				say("正在自动安装 " + plan.Title + " " + spec.Version +
					"（免 root，装到 ~/.deployfix/tools）…")
				dest, installErr := d.InstallTool(spec, config, "", say)
				if installErr == nil {
					checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
						Status: OK, Detail: "本机缺失，已自动安装 " + spec.Key + " " +
							spec.Version + " → " + dest, Fixed: true})
					continue
				}
				say("自动安装失败：" + installErr.Error())
				if spec.ContainerImage != "" && d.Which("docker") != "" {
					if gates.Shim {
						_ = d.PrepareContainerShim(spec, config)
						checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
							Status: WARN, Detail: "自动安装失败（" + installErr.Error() +
								"）；已改为容器构建 " + spec.ContainerImage +
								"（`" + spec.Executable + "` 命令自动走 docker）", Fixed: true})
					} else {
						checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
							Status: WARN, Detail: "自动安装失败（" + installErr.Error() +
								"）；容器构建 shim 未准备" + gates.ShimNote,
							Fix: "启用 [toolchain].auto_install 重试，" +
								"或手动装 " + key + " 后重试"})
					}
					continue
				}
				checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
					Status: BLOCK, Detail: "自动安装失败：" + installErr.Error(),
					Fix: "手动安装 " + plan.Title + " 后重试（sudo 需你自己执行），" +
						"或配置代理/离线包 [toolchain].offline_dir",
					Manual: true})
				continue
			}
			checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
				Status: WARN, Detail: plan.Detail,
				Fix: "deployfix tools install " + key + "（或允许 [toolchain].auto_install）"})
			continue
		}
		if plan.Kind == "container" && spec != nil {
			if autoFix && d.Which("docker") != "" {
				if !gates.Shim {
					checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
						Status: WARN, Detail: plan.Detail + gates.ShimNote,
						Fix: "启用自动安装（[toolchain].auto_install=true）或手动装 " + key})
					continue
				}
				_ = d.PrepareContainerShim(spec, config)
				checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
					Status: OK, Detail: "已准备容器构建 shim：" + spec.Executable + " → " +
						spec.ContainerImage + "（挂载项目目录，产物回写）", Fixed: true})
				continue
			}
			checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
				Status: WARN, Detail: plan.Detail,
				Fix: "启用自动安装（[toolchain].auto_install=true）或手动装 " + key})
			continue
		}
		checks = append(checks, Check{Key: "toolchain_" + key, Title: label,
			Status: BLOCK, Detail: plan.Detail,
			Fix: "手动安装 " + plan.Title + "（sudo 需你自己执行），" +
				"或装好 Docker 以启用容器兜底",
			Manual: true})
	}
	checks = append(checks, CheckJava(d, root, config, autoFix, gates, say)...)
	return checks
}

func CheckJava(d Deps, root string, config map[string]any, autoFix bool,
	gates ToolGates, say func(string)) []Check {
	label := "工具链 JDK"
	plan, err := d.JavaPlan(root, config)
	if err != nil {
		return []Check{{Key: "toolchain_java", Title: label, Status: WARN,
			Detail: "JDK 检查失败：" + err.Error()}}
	}
	if plan == nil {
		return []Check{{Key: "toolchain_java", Title: label, Status: WARN,
			Detail: "JDK 检查失败：java_plan 没有结论"}}
	}
	action := objectStringOf(plan, "action")
	spec, _ := d.GetSpec("java")
	message := objectStringOf(plan, "message")

	if action == "host_ok" || action == "use_installed" {
		return []Check{{Key: "toolchain_java", Title: label, Status: OK, Detail: message}}
	}
	if action == "install" {
		version := objectStringOf(plan, "version")
		if autoFix && spec != nil {
			if toolchain.AutoInstallEnabled(config) {
				if !gates.Install {
					return []Check{{Key: "toolchain_java", Title: label, Status: WARN,
						Detail: message + gates.InstallNote,
						Fix: "deployfix tools install java --version " + version +
							"（或允许 [toolchain].auto_install 自动装）"}}
				}
				say("正在自动安装 JDK " + version + "（免 root，装到 ~/.deployfix/tools）…")
				dest, installErr := d.InstallTool(spec, config, version, say)
				if installErr == nil {
					return []Check{{Key: "toolchain_java", Title: label, Status: OK,
						Detail: "本机 " + pyStr(pyOr(objectValueOf(plan, "host"), "无 JDK")) +
							" 不满足项目要求 " + version + "，已自动安装 JDK " + version +
							" → " + dest, Fixed: true}}
				}
				return []Check{{Key: "toolchain_java", Title: label, Status: WARN,
					Detail: "自动安装 JDK " + version + " 失败：" + installErr.Error(),
					Fix: "手动装 JDK " + version + "，或配置 [toolchain].offline_dir " +
						"（Adoptium 直链走不了 mirror.binary_prefix）"}}
			}
		}
		return []Check{{Key: "toolchain_java", Title: label, Status: WARN, Detail: message,
			Fix: "deployfix tools install java --version " + version +
				"（或允许 [toolchain].auto_install 自动装）"}}
	}
	if action == "unsupported" {
		versions := "（无）"
		if spec != nil {
			versions = joinStrings(d.SupportedVersions(spec), "、")
		}
		return []Check{{Key: "toolchain_java", Title: label, Status: BLOCK, Detail: message,
			Fix: "内置可自动安装的 JDK 只有 " + versions + "：请手动安装所需版本，" +
				"或把项目版本调到其中之一 / 改用容器化部署",
			Manual: true}}
	}
	return []Check{{Key: "toolchain_java", Title: label, Status: WARN, Detail: message,
		Fix: "装一个 JDK（deployfix tools install java --version 17），" +
			"或在「设置 → 部署方式」改成容器化部署"}}
}

func DefaultToolInstaller(d Deps, spec *ToolSpec, config map[string]any,
	progress func(string)) (string, error) {
	return d.InstallTool(spec, config, "", progress)
}
