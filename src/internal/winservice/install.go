package winservice

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

type PlanInstallOptions struct {
	// Workdir `workdir=""`。
	Workdir string
	// PlatformName `platform_name=None`（空串 = 走 `sys.platform`）。
	PlatformName string
	Elevated     *bool
	// Prefer `prefer=""`（显式指定机制）。
	Prefer string
	// Description `description=""`（SCM 的 description / unit 的 Description）。
	Description string
}

func PlanInstall(deps Deps, name string, command string, opts PlanInstallOptions) ServicePlan {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return ServicePlan{Name: "", Command: command, Reason: "服务名不能为空"}
	}
	if strings.TrimSpace(command) == "" {
		return ServicePlan{Name: clean, Command: command, Reason: "常驻命令不能为空"}
	}
	mechanism, reason := ChooseMechanism(deps, opts.PlatformName, opts.Elevated, opts.Prefer)
	plan := ServicePlan{Name: clean, Command: command, Mechanism: mechanism,
		Reason: reason, Workdir: opts.Workdir}
	if mechanism == "" {
		return plan
	}

	switch mechanism {
	case MechanismStartup:
		plan.Files = pyjson.NewObject()
		plan.Files.Set(StartupEntryPath(deps, clean, ""),
			StartupEntryScript(clean, plan.Command, plan.Workdir))
		plan.Reason += "（登录时运行；会带一个控制台窗口，正好当运行日志）"

	case MechanismXDGAutostart:
		plan.Files = pyjson.NewObject()
		plan.Files.Set(AutostartEntryPath(deps, clean, "", ""),
			DesktopEntry(clean, plan.Command, plan.Workdir, opts.Description))
		plan.Reason += "（桌面环境登录时启动；服务器/无桌面环境用 systemd-user 更合适）"

	case MechanismScheduledTask:
		task := TaskName(clean)
		plan.ElevatedSteps = [][]string{
			{"schtasks", "/create", "/tn", task, "/tr", plan.Command, "/sc", "onlogon", "/f"},
			{"schtasks", "/query", "/tn", task},
		}
		plan.Manual = Join(plan.ElevatedSteps[0])
		plan.Reason += "；**真机实测：`/sc onlogon` 未提权会被拒（Access is denied）**，" +
			"所以要管理员。免提权请用启动文件夹（默认）"

	case MechanismSCM:
		plan.ElevatedSteps = [][]string{
			{"sc", "create", clean, "binPath=", plan.Command, "start=", "auto"},
			{"sc", "description", clean, orDefault(opts.Description, "DeployFix: "+clean)},
			{"sc", "start", clean},
		}
		plan.Manual = Join([]string{"sc", "create", clean, "binPath=", `"` + plan.Command + `"`,
			"start=", "auto"})
		plan.Reason += "；" + ScOptionNote

	case MechanismNSSM:
		plan.ElevatedSteps = [][]string{
			append([]string{"nssm", "install", clean}, SplitFirst(plan.Command)...),
			{"nssm", "set", clean, "AppDirectory", orDefault(plan.Workdir, deps.Getcwd())},
			{"nssm", "start", clean},
		}
		plan.Manual = Join([]string{"nssm", "install", clean, plan.Command})
		plan.Reason += "；nssm 需要自己下载安装（本项目不代下）"

	case MechanismSystemdUser:
		unit := UnitName(clean)
		plan.Files = pyjson.NewObject()
		plan.Files.Set(UserUnitPath(deps, clean, ""),
			SystemdUserUnit(clean, plan.Command, plan.Workdir, opts.Description))
		plan.Steps = [][]string{
			{"systemctl", "--user", "daemon-reload"},
			{"systemctl", "--user", "enable", "--now", unit},
		}
		plan.Manual = "写入 " + UserUnitPath(deps, clean, "") +
			" 后：systemctl --user enable --now " + unit
		plan.Reason += "（免 root；只在当前用户会话内自启）"
	}
	return plan
}

// PlanUninstallOptions 是 `plan_uninstall` 的关键字参数。
type PlanUninstallOptions struct {
	// PlatformName `platform_name=None`。
	PlatformName string
	Mechanism    string
}

func PlanUninstall(deps Deps, name string, opts PlanUninstallOptions) ServicePlan {
	clean := strings.TrimSpace(name)
	mechanism := opts.Mechanism
	if mechanism == "" {
		mechanism = MechanismStartup
	}
	plan := ServicePlan{Name: clean, Command: "", Mechanism: mechanism,
		Reason: "卸载：先清用户级（免提权），系统级只给命令（要管理员）"}
	if IsWindows(deps, opts.PlatformName) {
		plan.Removals = []string{StartupEntryPath(deps, clean, "")}
		plan.ElevatedSteps = [][]string{
			{"schtasks", "/delete", "/tn", TaskName(clean), "/f"},
			{"sc", "stop", clean},
			{"sc", "delete", clean},
		}
		plan.Manual = Join([]string{"sc", "delete", clean})
		return plan
	}
	plan.Removals = []string{
		AutostartEntryPath(deps, clean, "", ""),
		UserUnitPath(deps, clean, ""),
	}
	plan.Steps = [][]string{{"systemctl", "--user", "disable", "--now", UnitName(clean)}}
	plan.Manual = "删除 " + UserUnitPath(deps, clean, "") +
		"（然后 systemctl --user daemon-reload）"
	return plan
}
