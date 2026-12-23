package verify

import (
	"errors"
	"os"
	"strings"

	"deployfix/src/internal/winservice"
)

// `winservice.plan_install` 的接缝 —— **薄转发** `internal/winservice`（P4 第六块）。
//
// 历史：P2 第二十一块在这份文件里迁了 `plan_install` **只用到的那两个机制**
// （`scm` + 启动文件夹），其余机制**响亮回 `ErrWinserviceNotMigrated`**。
// P4 第六块把 `winservice.py`（544 行）的**全部机制**迁进了 `internal/winservice`
// ⇒ 这里改成**薄转发 + 结构守卫**（判据只有那一份，别在这里再长出一份）：
//
//	PlanInstall            → `winservice.PlanInstall` + 一次 `ServicePlan → WindowsPlan` 映射
//	StartupDir / StartupEntryPath / StartupEntryScript → 逐条转发同名函数
//
// **两笔登记已销账**（本轮）：
//
//  1. 其余机制（`nssm` / `scheduled-task` / `xdg-autostart` / `systemd-user`）不再"未迁移"
//     —— `ErrWinserviceNotMigrated` **已删**（留着一个叫"未迁移"的类型就是一条假账）；
//     取而代之的是 `ErrWinserviceUnknownMechanism`（**拼错的机制名**，与"没迁"是两件事）。
//  2. `is_elevated()` 的 token 检查**已迁**（`winservice.systemTokenElevation`，Windows 上走
//     `x/sys/windows` 的进程 token）⇒ `internal/verify/system.go` 的 `IsElevated` 不再
//     "一律按未提权处置"，那条登记（原先指向 `§12.20`）**订正为已迁**。
//
// 结构守卫 `winservice_forward_test.go` 用 `go/parser` 钉住"这里没有第二份实现"：
// 本文件不许再出现 `Microsoft` / `Startup` / `binPath=` / `schtasks` / `nssm` /
// `systemctl` / `deployfix-` 这些**只属于 `internal/winservice` 的字面量**。

// 机制名（**转发** `internal/winservice` 的常量 —— 字面量只有那一份）。
const (
	MechanismStartup       = winservice.MechanismStartup
	MechanismScheduledTask = winservice.MechanismScheduledTask
	MechanismSCM           = winservice.MechanismSCM
	MechanismNSSM          = winservice.MechanismNSSM
	MechanismXDGAutostart  = winservice.MechanismXDGAutostart
	MechanismSystemdUser   = winservice.MechanismSystemdUser
)

// StartupEvidence / ScOptionNote 是 `winservice.py` 的常量（**转发**）。
const (
	StartupEvidence = winservice.StartupEvidence
	ScOptionNote    = winservice.ScOptionNote
)

// ErrWinserviceNoName / ErrWinserviceNoCommand 复刻 `plan_install` 的空名/空命令两条前置分支。
var (
	ErrWinserviceNoName    = errors.New("winservice.plan_install: 服务名不能为空")
	ErrWinserviceNoCommand = errors.New("winservice.plan_install: 常驻命令不能为空")
)

// ErrWinserviceUnknownMechanism 是"机制名拼错了"的响亮错误。
//
// **与"未迁移"是两件事**：六种机制全都迁完了，`prefer` 只认
// `startup-folder` / `scheduled-task` / `scm` / `nssm` / `xdg-autostart` / `systemd-user`。
type ErrWinserviceUnknownMechanism struct {
	Mechanism string
}

func (e ErrWinserviceUnknownMechanism) Error() string {
	// 机制名的**字面量只有 `internal/winservice` 那一份** —— 这里从转发来的常量拼，
	// 免得第二份清单在错误文案里长出来（结构守卫盯着这件事）。
	known := strings.Join([]string{MechanismStartup, MechanismScheduledTask, MechanismSCM,
		MechanismNSSM, MechanismXDGAutostart, MechanismSystemdUser}, " / ")
	return "winservice.plan_install 不认识的机制：" + e.Mechanism + "（只认 " + known + "）"
}

// winserviceDeps 是本层构造 `internal/winservice` 依赖的**唯一入口**。
//
// 读环境那一格沿用本层既有口径（`PlanInstall(getenv)` 当年就是这么接的）；
// 其余原语走生产装配（`winservice.System` —— 逐项非 nil，缺一个它会自己 panic）。
func winserviceDeps(getenv func(string) string) winservice.Deps {
	if getenv == nil {
		getenv = os.Getenv
	}
	return winservice.System(winservice.SystemOptions{Environ: getenv, GateEnv: getenv})
}

// PlanInstall 是 `Deps.PlanInstall` 的生产实现（`getenv` 读 APPDATA）。
//
// 判据全在 `internal/winservice`：这里只把富计划折成 `WindowsPlan`（本层只关心三个字段），
// 并把"计划不完整 / 机制名不认识"折成本层那两个 error（**绝不返回空壳计划**）。
func PlanInstall(getenv func(string) string) PlanInstallFunc {
	deps := winserviceDeps(getenv)
	return func(name string, command string, platform string, elevated bool,
		prefer string) (WindowsPlan, error) {
		plan := winservice.PlanInstall(deps, name, command, winservice.PlanInstallOptions{
			PlatformName: platform,
			Elevated:     &elevated,
			Prefer:       prefer,
		})
		if plan.Mechanism == "" {
			switch plan.Reason {
			case "服务名不能为空":
				return WindowsPlan{}, ErrWinserviceNoName
			case "常驻命令不能为空":
				return WindowsPlan{}, ErrWinserviceNoCommand
			}
			return WindowsPlan{}, ErrWinserviceUnknownMechanism{Mechanism: prefer}
		}
		return WindowsPlan{
			Mechanism:     plan.Mechanism,
			Files:         planFiles(plan),
			Steps:         plan.Steps,
			ElevatedSteps: plan.ElevatedSteps,
		}, nil
	}
}

// planFiles 取计划里"要落盘的文件"（`ServicePlan.Files` 是**保序**对象 → 转成切片保序）。
func planFiles(plan winservice.ServicePlan) []string {
	if plan.Files == nil {
		return nil
	}
	out := make([]string, 0, plan.Files.Len())
	for _, field := range plan.Files.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// StartupDir 复刻 `startup_dir()`（**转发**）：
// `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup`（拿不到 APPDATA 就退回 `<home>/AppData/Roaming`）。
func StartupDir(getenv func(string) string) string {
	return winservice.StartupDir(winserviceDeps(getenv), "")
}

// StartupEntryPath 复刻 `startup_entry_path(name)`（**转发**）。
func StartupEntryPath(getenv func(string) string, name string) string {
	return winservice.StartupEntryPath(winserviceDeps(getenv), name, "")
}

// StartupEntryScript 复刻 `startup_entry_script(...)`（**转发**；CRLF 结尾 —— 是 Windows 批处理）。
func StartupEntryScript(name string, command string, workdir string) string {
	return winservice.StartupEntryScript(name, command, workdir)
}
