package verify

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
)

// script（M4 基础版）与 local（构建并启动型，M6 新增）两个策略。

// VerifyScript 复刻 `verify_script`：部署脚本类 —— 执行阶段已确认脚本 exit 0；
// 这里做端口/进程探测（有目标才检查）。
//
// ⚠ v0.56.99 **判定收紧**（在册缺陷①，真机事故 `se10b382021`）：无任何观测目标时
// **返回 false**，不再"如实声明"却仍然报成功。
//
// 原实现（= 参考实现 `verify/engine.py::verify_script`）在 `probed == false` 时只往
// `lines` 里补一句「⚠ 无端口观测目标」，**返回值 `port_ok` 仍是 True** —— 于是
// `verify_probe` 回 `OK:true`、`onMarkDone` 只认 `probe.OK` 就放行终态 HARVEST。
// 真机现场（RuoYi-Vue3 前端，`deploy_method` 在**验证那一刻**还是 `unknown` ⇒
// `verifytools.go` 的 `default:` 落 `Script`；`health_targets` 为空）就是这样拿到
// "成功"的：**一行端口都没探过**，后端 8080 全程不可用（vite 三轮
// `http proxy error: /captchaImage` + `AggregateError [ECONNREFUSED]`），
// 报告却写"已成功部署并运行"。
//
// 同一条纪律的先例：`VerifyLocal`（"空转成功漏洞 v0.8.10"）与
// `checker.go`「全部是"无端口占位"探针 → 实际没有任何可判定目标 → **不得空转通过**」。
// 文案**逐字不变**（金标 `vs_no_targets` / `vs_no_targets_field` 冻着），只是 `ok` 从
// true 翻成 false。
func VerifyScript(deps Deps, targets []models.HealthTarget) (bool, []string, error) {
	lines := []string{"script 部署方式：无 compose 服务模型；M4 提供端口/进程探测"}
	portOK := true
	probed := false
	for _, target := range targets {
		if target.Port == nil || *target.Port == 0 {
			continue
		}
		probed = true
		reachable, err := PortReachable(deps, *target.Port, "127.0.0.1", 3.0)
		if err != nil {
			return false, lines, err
		}
		lines = append(lines, "端口 "+strconv.Itoa(*target.Port)+": "+openClosed(reachable))
		if target.HTTPPath != nil {
			if !reachable {
				lines = append(lines, fmt.Sprintf(
					"HTTP http://127.0.0.1:%d%s: 未执行（端口未开放）",
					*target.Port, *target.HTTPPath))
			} else {
				status, requestErr := HTTPStatus(
					deps, *target.Port, *target.HTTPPath, 5.0)
				if requestErr != nil {
					return false, lines, requestErr
				}
				lines = append(lines, fmt.Sprintf(
					"HTTP http://127.0.0.1:%d%s: %s",
					*target.Port, *target.HTTPPath, status))
				if !strings.HasPrefix(status, "HTTP 2") &&
					!strings.HasPrefix(status, "HTTP 3") {
					reachable = false
				}
			}
		}
		portOK = portOK && reachable
	}
	if !probed {
		lines = append(lines, "⚠ 无端口观测目标：本验证仅确认脚本执行路径，未检测任何服务可访问——"+
			"若项目应提供服务端口，请在健康目标中补充端口后再验收")
		// ⚠ 撤回"空转成功"（见函数注释）：没有任何可判定目标 ⇒ 不许报通过。
		// 调用方（`tools.VerifyProbe` → `agent.onMarkDone`）拿这个 false 就**不会**
		// 放行 HARVEST —— 现场会停在"验证未通过"并要求补端口/先起服务。
		return false, lines, nil
	}
	return portOK, lines, nil
}

// VerifyExecutedScript accepts a script project only after its reviewed
// project-local deploy.sh completed with exit 0.
func VerifyExecutedScript(deps Deps, targets []models.HealthTarget,
	scriptPath string, stdout string) (bool, []string, error) {
	for _, target := range targets {
		if target.Port != nil && *target.Port != 0 {
			return VerifyScript(deps, targets)
		}
	}
	path := filepath.Clean(strings.TrimSpace(scriptPath))
	if !strings.EqualFold(filepath.Base(path), "deploy.sh") {
		return VerifyScript(deps, targets)
	}
	lines := []string{
		"script 部署方式：已审查的项目脚本实际执行并成功退出（exit=0）",
		"脚本路径：" + path,
	}
	if output := strings.TrimSpace(stdout); output != "" {
		lines = append(lines, "脚本输出："+output)
	}
	lines = append(lines,
		"本项目按执行型脚本验证：无服务端口目标，未声称服务可访问")
	return true, lines, nil
}

// PidAlive 复刻 `_pid_alive`："这个后台进程还在吗"（local 形态的进程侧验证）。
//
// **Windows 走 `winhost`**：`os.kill(pid, 0)` 在 Windows 上抛 WinError 87（不是存活探测）
// —— 原先这里会把"进程还活着"误判成"不活着"，local 形态验证直接失真。
func PidAlive(deps Deps, pid int) bool {
	if deps.NativeWindows() {
		return deps.PidAlive(pid)
	}
	return deps.Kill(pid) == nil
}

// VerifyLocal 复刻 `verify_local`：本地构建启动型 —— 无容器模型；
// 按推断端口探测 + 后台进程存活。
//
// 判定语义（实测教训，json-server + Windows node interop）：
//   - **有端口目标 → 端口是权威**（服务可访问 = 成功）；pid 仅作提示，
//     WSL interop 的 Windows 进程（/init 包装）kill 包装 pid 后真进程仍存活，用 pid 判定会误报"已退出"；
//   - 无端口目标 → 进程存活负责判定。
func VerifyLocal(deps Deps, targets []models.HealthTarget, hint string,
	bgPids []int) (bool, []string, error) {
	lines := []string{"local 部署（" + orEmpty(hint, "构建并启动") + "）：进程/端口探测"}
	okHint := true
	portTargets := []models.HealthTarget{}
	for _, target := range targets {
		if target.Port != nil && *target.Port != 0 {
			portTargets = append(portTargets, target)
		}
	}
	if len(portTargets) == 0 && len(bgPids) == 0 {
		// 空转成功漏洞（v0.8.10）：无端口目标且无后台进程 = 没有任何可观测物 →
		// "什么都没启动"不能算部署成功（原实现在此直接返回 True）
		return false, append(lines,
			"local 部署无任何可观测目标（无端口目标/无后台进程）——无法确认服务运行。"+
				"请先用 exec_command background=true 启动服务，或在健康目标中补充端口后重试"), nil
	}
	if len(bgPids) > 0 {
		alive := []int{}
		for _, pid := range bgPids {
			if PidAlive(deps, pid) {
				alive = append(alive, pid)
			}
		}
		if len(portTargets) > 0 {
			lines = append(lines, "后台进程 "+strconv.Itoa(len(alive))+"/"+
				strconv.Itoa(len(bgPids))+" 存活"+
				"（服务型以端口为准；跨系统 interop 进程的 pid 可能不可靠）")
			if len(alive) > 0 && len(alive) < len(bgPids) {
				lines = append(lines, "提示: 若服务由 Windows 侧进程提供（node.exe 等），"+
					"清理残留请用 Windows 侧命令（tasklist | findstr node → taskkill /F /PID）")
			}
		} else {
			for _, pid := range bgPids {
				state := "已退出"
				if slices.Contains(alive, pid) {
					state = "存活"
				}
				lines = append(lines, "进程 pid="+strconv.Itoa(pid)+": "+state)
			}
			okHint = okHint && len(alive) > 0 // 无端口目标：进程存活负责判定
		}
	}
	for _, target := range portTargets {
		port := *target.Port
		reachable, err := PortReachable(deps, port, "127.0.0.1", 3.0)
		if err != nil {
			return false, lines, err
		}
		suffix := "（服务未监听——请确认已启动）"
		if reachable {
			suffix = "（服务已监听）"
		}
		lines = append(lines, "端口 "+strconv.Itoa(port)+": "+openClosed(reachable)+suffix)
		okHint = okHint && reachable
	}
	return okHint, lines, nil
}
