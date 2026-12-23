package win

// 「安装前先把**这个安装根里正在跑的妙手**停掉」。
//
// # 为什么不这么做就不行（用户 2026-09-24 的真机现场）
//
// 客户端开着的时候再点一次安装 ⇒
//
//	remove D:\DeployFix\app\DeployFix\DeployFix.exe: Access is denied.
//
// 而且这个错**发生在删了一半之后**：`ClientInstall` 的「检测到既有安装，先清理」先把安装根
// 整个删掉（`os.RemoveAll` 是尽力而为的），最后卡在那个正在运行的 exe 上 ⇒ 用户的旧安装
// 被删成了半残（`install.json` / `engine.zip` / 卸载脚本全没了，只剩一个删不掉的 exe），
// 不但没装上，连卸载/更新链的入口都断了。
//
// 参考实现是**同一个形状**（`client_installer.install()` 里那句 `shutil.rmtree(target)`
// 没有 `ignore_errors`）—— 所以这是**有意差异**：Go 侧在动任何文件之前，先把**属于这个安装根**
// 的进程停掉；停不掉就**一个文件都不删**地失败（见 `PerformInstallOptions.StopRunning`）。
//
// # 三条纪律
//
//   - **只认路径在安装根之下的进程**：`<root>\app\DeployFix\DeployFix.exe` 是客户端与引擎
//     **同一个**落点（引擎就是同一个 exe 的 `engine serve`）。别的安装、别人的同名进程
//     一个都不许动 —— 判据是 `ExecutablePath` 前缀，不是进程名。
//   - **说不清就回错**（探不动 / 拿不到 PowerShell / 命令失败）⇒ 调用方据此"什么都不删地失败"。
//     绝不"当没有在跑"往下走：那正是这次要修的那个坑。
//   - **停完再列一次**：`taskkill` 回 0 只说明"命令跑过了"，确认得靠第二次枚举。
//
// # 2026-10-21：两条"看不见"的缺陷（另一台电脑上的真机现场）
//
// 用户双击 `Setup.exe`，第一步就失败：
//
//	检测到妙手正在运行，但没能停掉它（win: 找不到 PowerShell（`powershell.exe` / `pwsh`），
//	没法确认安装根里有没有正在运行的妙手）——本次安装一个文件都没删
//
// 两件事一起修：
//
//  1. **枚举不能只有 PowerShell 一条路**。`Which` 只看 PATH；那台机器的 PATH 里没有
//     PowerShell（安装器被别的宿主拉起时经常如此），于是"先确认有没有在跑"这一步直接
//     把整个安装挡死。现在三档：PATH（`powershell.exe` → `pwsh`）→ Windows 固定落点
//     （`%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe` 等，见
//     `shellenv.PowerShellWellKnown`）→ **原生枚举**（`CreateToolhelp32Snapshot` +
//     `QueryFullProcessImageName`，一个外部命令都不起）。
//  2. **安装根的分隔符形态要对上**。安装根一路是**契约形态**（posix，例
//     `C:/Users/ASUS/AppData/Local/DeployFix` —— 用户日志里就是那样），而
//     `Win32_Process.ExecutablePath` / `QueryFullProcessImageName` 回的全是反斜杠
//     ⇒ 拿 posix 形态做前缀比较**永远不匹配**，"停掉正在跑的妙手"这一步在真机上形同虚设
//     （旧安装照样会被删残）。`canonicalRoot` 现在统一成反斜杠形态。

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
	PID int
	// Path 可执行文件路径（**判据就是它**：必须在这个安装根之下）。
	Path string
}

// ProcessImageName 是客户端与引擎共用的那个镜像名（`<root>\app\DeployFix\DeployFix.exe`）。
//
// 与 `ClientExePath` / `arp.go` 的卸载串 / 延迟替换脚本里的 `IMAGENAME eq DeployFix.exe`
// **同一份口径**。
const ProcessImageName = "DeployFix.exe"

// ErrRootEmpty 是"没给安装根"那一档（没有根就没法判"哪些进程属于它"，响亮回错）。
var ErrRootEmpty = fmt.Errorf("win: 没给安装根，列不出属于它的进程")

// ErrCannotTell 是"**没法确认**这台机器上有没有在跑的妙手"那一档
// （找不到 PowerShell / 原生枚举也不可用 / 枚举命令失败）。
//
// 为什么单独一个哨兵：调用方（`PerformInstall`）对"停不掉"和"说不清"必须说**两种话** ——
// 前者是「检测到妙手正在运行」，后者**不能**这么说。用户 2026-10-21 看到的正是那句
// 「检测到妙手正在运行，但没能停掉它」，而真相是**连看都没看到**（找不到 PowerShell）。
// 把人引去"关掉妙手"只会白折腾。
var ErrCannotTell = errors.New("win: 没法确认妙手是否在运行")

// RunningUnder 列出**可执行文件路径在 root 之下**的妙手进程（客户端与引擎都是它）。
//
// 实现次序（见文件头的 2026-10-21 那两条）：
//
//	PATH 里的 PowerShell → 固定落点的 PowerShell → 原生枚举（Windows）
//
// **不猜**：路径大小写不敏感地比，前缀比较前先把 root 尾部的分隔符去掉、并统一成反斜杠
// （否则 `D:\DeployFix\` 会把 `D:\DeployFixX` 也算进来，而 posix 形态的根**一个都匹配不上**）。
func RunningUnder(deps Deps, root string) ([]RunningProcess, error) {
	prefix := canonicalRoot(root)
	if prefix == "" {
		return nil, ErrRootEmpty
	}
	if shell := enumerationShell(deps); shell != "" {
		return runListScript(deps, shell, prefix)
	}
	// 两条 PowerShell 都找不到 ⇒ 换**原生枚举**（不依赖任何外部命令）。
	if procs, ok := nativeRunningUnder(deps, prefix); ok {
		return procs, nil
	}
	// 拿不到 PowerShell、原生这一档也不可用 ⇒ **说不清**（绝不当成"没有在跑"）。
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

// enumerationShell 找那条 PowerShell。三档（顺序是判据，别调换）：
//
//	① `powershell.exe`（Windows 自带）→ ② `pwsh`（PowerShell 7）—— 与
//	   `ClientMakeShortcut` 的短路次序同一份口径；
//	③ Windows 的**固定落点**（`shellenv.PowerShellWellKnown`）：PATH 被裁剪过的安装器
//	   也能找到它（用户 2026-10-21 现场：PATH 里一个都没有 ⇒ 安装直接失败）。
//
// 三档都没有 ⇒ 回空串，由调用方换原生枚举 / 响亮回错。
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

// nativeRunningUnder 是"没有 PowerShell 也要看得见进程"的第三档（Windows 原生枚举）。
//
// 判据与 PowerShell 那条**同一份**：镜像名 == `DeployFix.exe` 且可执行文件路径前缀 ==
// 安装根。真实现只在 Windows 上编译（`stoprunning_windows.go`），其余平台恒"这一档
// 不可用" —— 于是"说不清就回错"在任何平台上都是**可断言**的行为（不是编译期消失）。
//
// 为什么要再问一次 `OSName`：单测在 Linux 沙盒里跑，`deps` 全是假件；这一格让"这台机器
// 按 Windows 行事吗"变成**输入**，而不是"跑测试那台机器的 GOOS"（§10.4 第 208 条）。
func nativeRunningUnder(deps Deps, prefix string) ([]RunningProcess, bool) {
	if deps.OSName == nil || deps.OSName() != "nt" {
		return nil, false
	}
	return listRunningNative(ProcessImageName, prefix)
}

// killCommand 找 `taskkill.exe`：先查 PATH，查不到就按 `%SystemRoot%\System32\` 拼
// （装机场景的 PATH 可能是**被裁剪过的**——用户 2026-09-24 的现场就是 PATH 里只有
// `C:\Windows;C:\Windows\System32;…\WindowsPowerShell\v1.0`；那时 `taskkill` 仍要能找到）。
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

// StopRunningClient 停掉 `RunningUnder` 列出来的那些进程，返回"停了哪些"的可读描述。
//
// 一个都没在跑 ⇒ 回空表（**正常情形，不是错误**）。
// 停完**再列一次**：还剩 ⇒ 回错（调用方据此不删任何文件）。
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
			// `taskkill` 对"进程刚好自己退了"也回非 0 ⇒ 不当场判死，留给下面那次复核。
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

// canonicalRoot 归一化安装根：去空白、**统一成 Windows 形态**（`/` → `\`）、
// 去**尾部**分隔符（`D:\DeployFix\` 与 `D:\DeployFix` 是同一个根）。
//
// 两条都不能省：
//   - 不去尾部：前缀比较会把 `D:\DeployFixX` 这种兄弟目录也算进来；
//   - 不统一分隔符：安装根是**契约形态**（posix，例 `C:/Users/ASUS/AppData/Local/DeployFix`，
//     用户 2026-10-21 的日志里就是那样），而进程的可执行文件路径永远是反斜杠形态 ⇒
//     前缀比较**永远不匹配**，"先停掉正在跑的妙手"那一步等于没做（旧安装照样被删残）。
func canonicalRoot(root string) string {
	trimmed := strings.TrimSpace(root)
	trimmed = strings.ReplaceAll(trimmed, "/", `\`)
	return strings.TrimRight(trimmed, `\`)
}

// listRunningScript 是那条 PowerShell：**按镜像名筛、按可执行文件路径前缀定归属**。
//
// 只读（`Get-CimInstance`），一行一个 `pid<TAB>路径`；没有匹配 ⇒ 空输出。
func listRunningScript(prefix string) string {
	quoted := "'" + strings.ReplaceAll(prefix, "'", "''") + "'"
	return "$ErrorActionPreference='Stop'; $root=" + quoted + "; " +
		"Get-CimInstance Win32_Process -Filter \"Name='" + ProcessImageName + "'\" | " +
		"Where-Object { $_.ExecutablePath -and " +
		"$_.ExecutablePath.ToLowerInvariant().StartsWith($root.ToLowerInvariant()) } | " +
		"ForEach-Object { \"$($_.ProcessId)`t$($_.ExecutablePath)\" }"
}

// parseRunningRows 解析上面那条命令的输出（**容错**：认不出的行跳过，不当成 0 个）。
//
// 认不出就意味着"我看不明白这台机器上有没有在跑"⇒ 由调用方按"列不出来"处理 ——
// 但这里**不静默**：调用方拿到的是"能认出来的那些"，`StopRunningClient` 的第二次枚举
// 会把没停掉的暴露出来。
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
			// 有些宿主会把制表符折成空白：按**第一个空白**切，路径里的空格不动。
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
