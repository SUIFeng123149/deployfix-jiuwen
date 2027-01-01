package verify

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"deployfix/src/internal/models"
)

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

func PidAlive(deps Deps, pid int) bool {
	if deps.NativeWindows() {
		return deps.PidAlive(pid)
	}
	return deps.Kill(pid) == nil
}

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
