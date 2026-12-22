package verify

import (
	"strconv"
	"strings"

	"deployfix/src/internal/models"
)

// 服务单元部署型（systemd / Windows SCM）+ 它们的降级判据。

// SystemdRunning 复刻 `_systemd_running`：宿主是否真正运行 systemd
// （`/run/systemd/system` + PID1 双检）。
//
// 容器/WSL 常见"systemctl 存在但不是 PID1"的情况：单元状态不可信，
// 此时降级为纯端口探测，避免把环境限制误判为部署失败。
func SystemdRunning(deps Deps) (bool, error) {
	if deps.NativeWindows() {
		return false, nil // Windows 没有 systemd（走 SCM 分支）
	}
	if deps.IsDir("/run/systemd/system") {
		return true, nil
	}
	out, err := deps.Run([]string{"ps", "-p", "1", "-o", "comm="}, "", 5)
	if err != nil {
		if isGateClosed(err) {
			return false, err
		}
		return false, nil
	}
	return strings.TrimSpace(out.Stdout) == "systemd", nil
}

// WindowsServiceState 复刻 `_windows_service_state` → `(state, exists, note)`。
//
// v0.23.0（P3）：Windows 上没有 systemd，但服务形态（`sc create` / nssm 注册的服务）
// 照样要能验证。语义映射：`RUNNING` ≈ `active`；`NOT_INSTALLED` ≈ 单元未安装。
func WindowsServiceState(deps Deps, unit string) (string, bool, string, error) {
	if !deps.NativeWindows() {
		return "", false, "非 Windows 宿主", nil
	}
	state, exists := deps.ServiceState(unit)
	if state == "NOT_INSTALLED" {
		return "NOT_INSTALLED", false, "服务未安装（sc query 报 1060）", nil
	}
	if !exists {
		return "unknown", false, "无法查询服务状态（sc 不可用或权限不足）", nil
	}
	return state, true, "", nil
}

// VerifyServices 复刻 `verify_services`：服务单元部署 —— **systemd（POSIX）或 SCM（Windows）**
// + 端口探测。
//
//   - Windows：`sc query` 查服务状态；服务不存在 → 明确提示"未安装到本机"；
//   - POSIX 且宿主没跑 systemd（容器/WSL）→ 降级为纯端口探测（不把环境限制算失败）。
func VerifyServices(deps Deps, targets []models.HealthTarget) (bool, []string, error) {
	unitNames := unitNamesOf(targets)
	if deps.NativeWindows() {
		return verifyWindowsServices(deps, unitNames, targets)
	}
	return VerifySystemd(deps, targets)
}

func unitNamesOf(targets []models.HealthTarget) []string {
	out := []string{}
	for _, target := range targets {
		if target.ServiceUnit != nil && *target.ServiceUnit != "" {
			out = append(out, *target.ServiceUnit)
		}
	}
	return out
}

// verifyWindowsServices 复刻 `_verify_windows_services`。
func verifyWindowsServices(deps Deps, unitNames []string,
	targets []models.HealthTarget) (bool, []string, error) {
	lines := []string{"Windows 服务部署方式：SCM 服务状态 + 端口探测"}
	if len(unitNames) == 0 {
		lines = append(lines, "未发现服务健康目标，跳过状态检查")
	}
	ok := true
	elevatedValue, elevatedKnown := deps.IsElevated()
	_ = elevatedKnown
	for _, unit := range unitNames {
		state, exists, note, err := WindowsServiceState(deps, unit)
		if err != nil {
			return false, lines, err
		}
		switch {
		case state == "RUNNING":
			lines = append(lines, "服务 "+unit+": "+state+" ✓")
		case state == "NOT_INSTALLED":
			// v0.29.0：别只说"去建个服务"—— 直接把**能复制的命令/路径**给出来，并如实说要不要管理员
			// （本项目不代提权）；命令里的启动命令是占位符，真实计划用 `deployfix service plan`。
			placeholder := "<你项目的启动命令>"
			// **必须显式 platform="win32"**：这是 Windows 分支，计划要按 Windows 生成
			// （否则在 WSL/CI 上跑会按宿主平台给出 POSIX 方案）。
			plan, err := deps.PlanInstall(unit, placeholder, "win32", elevatedValue, "")
			if err != nil {
				return false, lines, err
			}
			scm, err := deps.PlanInstall(unit, placeholder, "win32", true, "scm")
			if err != nil {
				return false, lines, err
			}
			lines = append(lines, "服务 "+unit+": 未安装 ✗（"+note+"）")
			if elevatedValue {
				lines = append(lines, "  · 可执行（当前已提权）："+joinFirstStep(scm.ElevatedSteps))
			} else {
				for _, path := range plan.Files {
					lines = append(lines, "  · 免提权方案（"+plan.Mechanism+"）：写入 "+path)
				}
				for _, step := range plan.Steps {
					lines = append(lines, "  · 免提权方案："+strings.Join(step, " "))
				}
				lines = append(lines, "  · 系统级服务（需要管理员，**不会替你执行**）："+
					joinFirstStep(scm.ElevatedSteps))
			}
			lines = append(lines, "  · 生成完整计划：`deployfix service plan <名字> -c '<启动命令>'`")
			ok = false
		case !exists:
			lines = append(lines, "服务 "+unit+": "+state+" ✗（"+note+"）")
			ok = false
		default:
			lines = append(lines, "服务 "+unit+": "+state+" ✗（服务存在但未在运行）")
			ok = false
		}
	}
	for _, target := range targets {
		if target.Port != nil && *target.Port != 0 {
			reachable, err := PortReachable(deps, *target.Port, "127.0.0.1", 3.0)
			if err != nil {
				return false, lines, err
			}
			lines = append(lines, "端口 "+strconv.Itoa(*target.Port)+": "+openClosed(reachable))
			ok = ok && reachable
		}
	}
	return ok, lines, nil
}

// joinFirstStep 复刻 `' '.join(steps[0])`（**没有步骤时参考实现会 IndexError**：
// 那是"计划生成不出来"的响亮信号，Go 侧如实回空串并在 `winservice.go` 里挡住未知机制）。
func joinFirstStep(steps [][]string) string {
	if len(steps) == 0 {
		return ""
	}
	return strings.Join(steps[0], " ")
}

// VerifySystemd 复刻 `verify_systemd`：核查服务单元 active 状态 + 端口探测（有目标才检查）。
//
// 宿主未运行 systemd（容器/WSL）→ 降级：跳过单元状态，以端口探测为准并提示；
// 单元 inactive 且 `systemctl cat` 找不到 → 明确提示"单元未安装到宿主机"。
func VerifySystemd(deps Deps, targets []models.HealthTarget) (bool, []string, error) {
	unitNames := unitNamesOf(targets)
	lines := []string{"systemd 部署方式：服务单元状态 + 端口探测"}

	running, err := SystemdRunning(deps)
	if err != nil {
		return false, lines, err
	}
	if !running {
		lines = append(lines, "当前宿主未运行 systemd（容器/WSL 等）：单元状态不可信，跳过状态检查")
		lines = append(lines, "提示：请以目标机器上的 `systemctl status <unit>` 为准")
		ok := true
		for _, target := range targets {
			if target.Port != nil && *target.Port != 0 {
				reachable, err := PortReachable(deps, *target.Port, "127.0.0.1", 3.0)
				if err != nil {
					return false, lines, err
				}
				lines = append(lines, "端口 "+strconv.Itoa(*target.Port)+": "+openClosed(reachable))
				ok = ok && reachable
			}
		}
		return ok, lines, nil
	}

	if len(unitNames) == 0 {
		lines = append(lines, "未发现服务单元健康目标，跳过状态检查")
		return true, lines, nil
	}

	ok := true
	for _, unit := range unitNames {
		result, err := deps.Run([]string{"systemctl", "is-active", unit}, "", 15)
		if err != nil {
			if isGateClosed(err) {
				return false, lines, err
			}
			lines = append(lines, "服务 "+unit+": 无法查询（systemctl 不可用/超时）")
			ok = false
			continue
		}
		state := orEmpty(strings.TrimSpace(result.Stdout), "unknown")
		active := result.Code == 0 && state == "active"
		if active {
			lines = append(lines, "服务 "+unit+": "+state+" ✓")
		} else {
			installed := true
			cat, catErr := deps.Run([]string{"systemctl", "cat", unit}, "", 15)
			if catErr == nil {
				installed = cat.Code == 0
			}
			suffix := ""
			if !installed {
				suffix = "（单元未安装到宿主机——请检查部署是否完成 install/enable）"
			}
			lines = append(lines, "服务 "+unit+": "+state+" ✗"+suffix)
		}
		ok = ok && active
	}
	for _, target := range targets {
		if target.Port != nil && *target.Port != 0 {
			reachable, err := PortReachable(deps, *target.Port, "127.0.0.1", 3.0)
			if err != nil {
				return false, lines, err
			}
			lines = append(lines, "端口 "+strconv.Itoa(*target.Port)+": "+openClosed(reachable))
			ok = ok && reachable
		}
	}
	return ok, lines, nil
}
