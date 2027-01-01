package win

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"deployfix/src/internal/shellenv"
)

// RunningProcess 是"从某个安装根里跑起来的妙手进程"。
type RunningProcess struct {
	// PID 进程号。
	PID  int
	Path string
}

const ProcessImageName = "DeployFix.exe"

// ErrRootEmpty 是"没给安装根"那一档（没有根就没法判"哪些进程属于它"，响亮回错）。
var ErrRootEmpty = fmt.Errorf("win: 没给安装根，列不出属于它的进程")

var ErrCannotTell = errors.New("win: 没法确认妙手是否在运行")

func RunningUnder(deps Deps, root string) ([]RunningProcess, error) {
	prefix := canonicalRoot(root)
	if prefix == "" {
		return nil, ErrRootEmpty
	}
	if shell := enumerationShell(deps); shell != "" {
		return runListScript(deps, shell, prefix)
	}
	if procs, ok := nativeRunningUnder(deps, prefix); ok {
		return procs, nil
	}
	return nil, fmt.Errorf("%w：找不到 PowerShell（`powershell.exe` / `pwsh`），"+
		"原生枚举也不可用，没法确认安装根里有没有正在运行的妙手", ErrCannotTell)
}

// runListScript 跑那条 PowerShell 并解析结果。
//
// 每一种失败都包 `ErrCannotTell`：调用方据此说"没法确认"，而不是"检测到在运行"。
func runListScript(deps Deps, shell string, prefix string) ([]RunningProcess, error) {
	result, err := deps.Run([]string{shell, "-NoProfile", "-NonInteractive",
		"-Command", listRunningScript(prefix)}, RunOptions{TimeoutSeconds: 30, HiddenConsole: true})
	if err != nil {
		return nil, fmt.Errorf("%w（列进程失败：%v）", ErrCannotTell, err)
	}
	if result == nil {
		return nil, fmt.Errorf("%w（列进程没有得到结果：%s）", ErrCannotTell, prefix)
	}
	if result.Code != 0 {
		return nil, fmt.Errorf("%w（列进程失败，退出码 %d：%s）", ErrCannotTell,
			result.Code, strings.TrimSpace(result.Stderr))
	}
	return parseRunningRows(result.Stdout), nil
}

func enumerationShell(deps Deps) string {
	if deps.Which != nil {
		if found := deps.Which("powershell.exe"); found != "" {
			return found
		}
		if found := deps.Which("pwsh"); found != "" {
			return found
		}
	}
	if deps.FS == nil {
		return ""
	}
	getenv := deps.Environ
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	for _, candidate := range shellenv.PowerShellWellKnown(getenv) {
		if deps.FS.IsFile(candidate) {
			return candidate
		}
	}
	return ""
}

func nativeRunningUnder(deps Deps, prefix string) ([]RunningProcess, bool) {
	if deps.OSName == nil || deps.OSName() != "nt" {
		return nil, false
	}
	return listRunningNative(ProcessImageName, prefix)
}

func killCommand(deps Deps) string {
	if deps.Which != nil {
		if found := deps.Which("taskkill.exe"); found != "" {
			return found
		}
	}
	systemRoot := ""
	if deps.Environ != nil {
		systemRoot = deps.Environ("SystemRoot")
		if systemRoot == "" {
			systemRoot = deps.Environ("windir")
		}
	}
	if systemRoot == "" {
		systemRoot = `C:\Windows`
	}
	return filepath.Join(systemRoot, "System32", "taskkill.exe")
}

func StopRunningClient(deps Deps, root string) ([]string, error) {
	running, err := RunningUnder(deps, root)
	if err != nil {
		return nil, err
	}
	if len(running) == 0 {
		return nil, nil
	}
	kill := killCommand(deps)
	stopped := make([]string, 0, len(running))
	for _, item := range running {
		result, err := deps.Run([]string{kill, "/PID", strconv.Itoa(item.PID), "/T", "/F"},
			RunOptions{TimeoutSeconds: 20, HiddenConsole: true})
		if err != nil {
			return stopped, err
		}
		if result != nil && result.Code != 0 {
			continue
		}
		stopped = append(stopped, describeProcess(item))
	}
	left, err := RunningUnder(deps, root)
	if err != nil {
		return stopped, err
	}
	if len(left) > 0 {
		return stopped, fmt.Errorf("win: 还有 %d 个妙手进程在跑（%s）：先关掉妙手再装",
			len(left), joinProcesses(left))
	}
	return stopped, nil
}

// describeProcess 是进日志/进度那一行的形状（pid + 路径）。
func describeProcess(item RunningProcess) string {
	return "pid=" + strconv.Itoa(item.PID) + " " + item.Path
}

func joinProcesses(items []RunningProcess) string {
	parts := make([]string, 0, len(items))
	for _, item := range items {
		parts = append(parts, describeProcess(item))
	}
	return strings.Join(parts, "、")
}

func canonicalRoot(root string) string {
	trimmed := strings.TrimSpace(root)
	trimmed = strings.ReplaceAll(trimmed, "/", `\`)
	return strings.TrimRight(trimmed, `\`)
}

func listRunningScript(prefix string) string {
	quoted := "'" + strings.ReplaceAll(prefix, "'", "''") + "'"
	return "$ErrorActionPreference='Stop'; $root=" + quoted + "; " +
		"Get-CimInstance Win32_Process -Filter \"Name='" + ProcessImageName + "'\" | " +
		"Where-Object { $_.ExecutablePath -and " +
		"$_.ExecutablePath.ToLowerInvariant().StartsWith($root.ToLowerInvariant()) } | " +
		"ForEach-Object { \"$($_.ProcessId)`t$($_.ExecutablePath)\" }"
}

func parseRunningRows(stdout string) []RunningProcess {
	out := []RunningProcess{}
	for _, line := range strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n") {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		var pidText, pathText string
		if cut := strings.IndexByte(text, '\t'); cut >= 0 {
			pidText, pathText = text[:cut], text[cut+1:]
		} else {
			if cut := strings.IndexAny(text, " \t"); cut > 0 {
				pidText, pathText = text[:cut], strings.TrimSpace(text[cut+1:])
			} else {
				continue
			}
		}
		pid, err := strconv.Atoi(strings.TrimSpace(pidText))
		if err != nil || pid <= 0 {
			continue
		}
		pathText = strings.TrimSpace(pathText)
		if pathText == "" {
			continue
		}
		out = append(out, RunningProcess{PID: pid, Path: pathText})
	}
	return out
}
