package shellenv

// 「PowerShell 在哪」的**第二档**：PATH 里找不到时，按 Windows 的固定落点再找一次。
//
// # 为什么需要这一档（用户 2026-10-21 真机现场）
//
// 用户在另一台电脑上双击 `DeployFix-Setup.exe`，安装第一步就失败：
//
//	检测到妙手正在运行，但没能停掉它（win: 找不到 PowerShell（`powershell.exe` / `pwsh`），
//	没法确认安装根里有没有正在运行的妙手）——本次安装一个文件都没删（先把妙手关掉再装）
//
// `Which` 只看进程的 `PATH`。安装器完全可能跑在一个 PATH 被裁剪过的环境里（脚本拉起 /
// 提权链 / 精简过的系统 / 从别的宿主继承来的环境），而 Windows 自带的那份 PowerShell
// **固定住在** `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` ——
// 按绝对路径试一次就不必依赖 PATH 了（`taskkill` 那条早就是这么兜的，见 `win.killCommand`）。
//
// 这一档只**报出候选**、不碰文件系统：存不存在由调用方的 `IsFile` 判（那一层可注入，
// 单测才判得动 —— 在这里直接 `os.Stat` 会把判据钉死在"跑测试那台机器"上）。
//
// 次序：系统自带的 Windows PowerShell（任何 Windows 都有）→ `Sysnative`（32 位进程看
// 64 位系统的那条别名）→ PowerShell 7 / 7-preview（装在 `%ProgramFiles%` 下）。

import (
	"os"
	"strings"
)

// PowerShellWellKnown 返回 Windows 上 PowerShell 的**固定落点**（按优先次序，已去重）。
//
// `getenv` 为 nil 时读进程环境；`SystemRoot` / `windir` 都缺时按 `C:\Windows` 兜底
// （与 `win.killCommand` 给 `taskkill` 的兜底同一份口径）。
func PowerShellWellKnown(getenv func(string) string) []string {
	if getenv == nil {
		getenv = os.Getenv
	}
	systemRoot := firstNonEmpty(getenv("SystemRoot"), getenv("windir"), `C:\Windows`)
	paths := []string{
		winPathJoin(systemRoot, "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		winPathJoin(systemRoot, "Sysnative", "WindowsPowerShell", "v1.0", "powershell.exe"),
	}
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		base := strings.TrimSpace(getenv(key))
		if base == "" {
			continue
		}
		paths = append(paths,
			winPathJoin(base, "PowerShell", "7", "pwsh.exe"),
			winPathJoin(base, "PowerShell", "7-preview", "pwsh.exe"))
	}
	// 去重：两个 Program Files 变量可能指同一个目录（32 位进程看 64 位系统时就是）。
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	return out
}

// winPathJoin 按 **Windows 形态**拼（反斜杠），**不经过 `filepath`**。
//
// 为什么不用 `filepath.Join`：这一份的值会与 Windows 上的真实路径逐字比较（还要进
// PowerShell 的字符串字面量），用宿主分隔符拼会在非 Windows 上漂成 `C:/…` —— 单测与
// 契约形态（posix）就此对不上（同一族坑见 `hostpath` 的注释与 §10.4 第 109 条）。
func winPathJoin(base string, names ...string) string {
	out := strings.TrimRight(strings.TrimSpace(base), `\/`)
	for _, name := range names {
		out += `\` + name
	}
	return out
}

// firstNonEmpty 取第一个非空白值（去首尾空白）。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
