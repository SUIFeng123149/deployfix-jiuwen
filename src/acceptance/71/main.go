// Command 71 —— 「PATH 里没有 PowerShell，快捷方式还能不能建出来」的真机验收（v0.56.115）。
//
// 现场（用户 2026-10-21，另一台电脑）：双击 `DeployFix-Setup.exe`，第一步就回
// 「检测到妙手正在运行，但没能停掉它（win: 找不到 PowerShell…）」—— 那台机器的 PATH 里
// 一个 PowerShell 都没有，而 `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe`
// 明明就在。v0.56.111 修了**安装器**那一半（三档找法）。
//
// 这一版修的是**同一根因的另一半**：客户端建快捷方式（`ClientMakeShortcut`）只用
// `deps.Which`，于是同一台机器上桌面/开始菜单图标**静默**少两条，用户只看到一句
// 「找不到 PowerShell：跳过快捷方式（可手动把入口拖到桌面）」。
//
// 判据（Windows 原生；POSIX 上没有 `.lnk`、也没有 Windows 固定落点 ⇒ 响亮 SKIP）：
//
//	①.1 基线：正常 PATH 下 `Which("powershell")` 找得到
//	①.2 **本轮修的那一条**：PATH 只剩一个空目录时，`Which("powershell")` 仍找得到（第三档）
//	①.3 **非假绿锚点**：同样环境里 `Which("winget")` / 随便一个工具名必须为空
//	     （第三档只认 PowerShell，不能变成"什么都兜"——那会把"没装"说成"装了"）
//	①.4 **端到端**：PATH 被裁剪时 `ClientMakeShortcut` 仍建出桌面 + 开始菜单两条 `.lnk`
//	     （注入的临时桌面/开始菜单，**不动用户的真桌面**），且输出里没有「找不到 PowerShell」
//	①.5 还原：恢复 PATH 后仍找得到（没把进程环境改坏）
//
// 纪律：零出网、零 docker、零监听端口；子进程全部由 `internal/install` 自己起
// （它那道 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 闸门在本程序里显式打开，因为要真建 `.lnk`）。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"deployfix/src/internal/install"
)

var failures []string
var checks int

func check(name string, ok bool, detail string) {
	checks++
	if ok {
		fmt.Printf("PASS  %s\n", name)
		return
	}
	failures = append(failures, name)
	fmt.Printf("FAIL  %s —— %s\n", name, detail)
}

func warn(name string, detail string) {
	fmt.Printf("NOTE  %s —— %s\n", name, detail)
}

func main() {
	fmt.Printf("本程序：%s\n平台：%s/%s\n\n", selfPath(), runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS != "windows" {
		fmt.Println("POSIX 上没有 `.lnk`、也没有 Windows 的 PowerShell 固定落点 —— 这条只有 Windows 原生能验。")
		fmt.Println("ACCEPT_RESULT=SKIP")
		return
	}

	dir, err := os.MkdirTemp("", "df-acc71-")
	if err != nil {
		fmt.Println("FAIL  建临时目录:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	desktop := filepath.Join(dir, "desktop")
	appData := filepath.Join(dir, "appdata")
	for _, path := range []string{desktop, appData, filepath.Join(dir, "empty-path")} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			fmt.Println("FAIL  建注入目录:", err)
			fmt.Println("ACCEPT_RESULT=FAIL")
			os.Exit(1)
		}
	}

	// 闸门：写盘 + 捷径 + 子进程（真建 `.lnk` 要走 PowerShell 那一步）。
	gates := map[string]string{
		install.EnvAllowWrite:      "1",
		install.EnvAllowShortcut:   "1",
		install.EnvAllowSubprocess: "1",
	}
	deps := install.System(install.SystemOptions{GateEnv: func(name string) string {
		if value, ok := gates[name]; ok {
			return value
		}
		if name == "APPDATA" {
			return appData // 开始菜单落在注入目录里，用户真开始菜单一个字节都不碰
		}
		return os.Getenv(name)
	}})
	deps.DesktopDir = func() string { return desktop } // 桌面同理

	// ①.1 基线
	fmt.Println("①.1 基线：正常 PATH 下找得到 PowerShell")
	baseline := deps.Which("powershell")
	check("①.1.1 正常 PATH 下有 PowerShell", baseline != "" && fileExists(baseline),
		fmt.Sprintf("which(powershell)=%q", baseline))

	// ①.2 本轮修的那一条：PATH 只剩空目录
	fmt.Println("\n①.2 PATH 被裁剪（只剩一个空目录）⇒ 仍要按 Windows 固定落点找到它")
	savedPath := os.Getenv("PATH")
	if err := os.Setenv("PATH", filepath.Join(dir, "empty-path")); err != nil {
		fmt.Println("FAIL  改 PATH:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	trimmed := deps.Which("powershell")
	check("①.2.1 PATH 里没有也要找得到（第三档：Windows 固定落点）", trimmed != "" && fileExists(trimmed),
		fmt.Sprintf("which(powershell)=%q（PATH=%q）", trimmed, filepath.Join(dir, "empty-path")))
	check("①.2.2 回的是**绝对路径**且文件真的在", filepath.IsAbs(trimmed) && fileExists(trimmed),
		fmt.Sprintf("got=%q", trimmed))
	if trimmed != "" {
		fmt.Printf("      └ 第三档找到的是：%s\n", trimmed)
	}

	// ①.3 非假绿锚点
	fmt.Println("\n①.3 非假绿锚点：第三档只认 PowerShell，别的工具必须照旧「找不到」")
	check("①.3.1 同样 PATH 下 winget 仍为空", deps.Which("winget") == "", fmt.Sprintf("which(winget)=%q", deps.Which("winget")))
	gone := deps.Which("definitely-not-a-real-tool-71")
	check("①.3.2 随便一个工具名仍为空", gone == "", fmt.Sprintf("got=%q", gone))

	// ①.4 端到端：PATH 被裁剪时仍建出两条 .lnk
	fmt.Println("\n①.4 端到端：PATH 被裁剪时 ClientMakeShortcut 仍建出两条 .lnk（注入目录，不动真桌面）")
	root := filepath.Join(dir, "inst")
	exe := filepath.Join(root, install.AppDir, "DeployFix", "DeployFix.exe")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		fmt.Println("FAIL  建占位 exe 目录:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	if err := os.WriteFile(exe, []byte("MZ 占位（回读判据只比路径字符串）\n"), 0o755); err != nil {
		fmt.Println("FAIL  写占位 exe:", err)
		fmt.Println("ACCEPT_RESULT=FAIL")
		os.Exit(1)
	}
	said := []string{}
	made, makeErr := install.ClientMakeShortcut(deps, root, exe, install.ClientShortcutOptions{
		Desktop: true, StartMenu: true,
		Say: func(line string) { said = append(said, line); fmt.Printf("      say: %s\n", line) },
	})
	check("①.4.1 没有报错", makeErr == nil, fmt.Sprintf("err=%v", makeErr))
	check("①.4.2 建出了桌面 + 开始菜单两条入口", len(made) == 2, fmt.Sprintf("made=%v", made))
	for _, link := range made {
		check("①.4.3 落点真的在（回读校验已在库内做过）："+filepath.Base(filepath.Dir(link)), fileExists(link), link)
	}
	joined := strings.Join(said, "\n")
	check("①.4.4 输出里没有「找不到 PowerShell」", !strings.Contains(joined, "找不到 PowerShell"), joined)
	check("①.4.5 桌面那条在注入的桌面目录里", fileExists(filepath.Join(desktop, shortcutLinkName())),
		filepath.Join(desktop, shortcutLinkName()))

	// ①.5 还原
	fmt.Println("\n①.5 收尾：恢复 PATH 后仍找得到（没把进程环境改坏）")
	_ = os.Setenv("PATH", savedPath)
	check("①.5.1 恢复后 which(powershell) 仍非空", deps.Which("powershell") != "",
		fmt.Sprintf("got=%q", deps.Which("powershell")))

	fmt.Println()
	if len(failures) == 0 {
		fmt.Printf("ACCEPT_RESULT=PASS（%d 条判据全绿）\n", checks)
		return
	}
	fmt.Printf("ACCEPT_RESULT=FAIL（%d/%d 条红：%s）\n", len(failures), checks, strings.Join(failures, "、"))
	os.Exit(1)
}

func selfPath() string {
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return os.Args[0]
}

func fileExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// shortcutLinkName 是产品写死的那个名字（含中文全角括号）。这里抄一份字面量而不是引用
// 产品常量：它就是参考实现里那个字符串，抄错一个字符这条用例就该红。
func shortcutLinkName() string {
	return "妙手（DeployFix）.lnk"
}
