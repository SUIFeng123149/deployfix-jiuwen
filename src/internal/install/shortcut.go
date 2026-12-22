package install

import (
	"errors"
	"strings"

	"deployfix/src/internal/pytext"
)

// 这一份是**建快捷方式那条原语**（第十二批 V 轨）—— 本层**唯一一处"写到安装根之外"**的动作。
//
// 参考实现 `src/deployfix/client_installer.py`（**只读参考，D52 冻结**）：
//
//	desktop_dir()      :542-567  桌面目录（Windows 已知文件夹 API + 兜底拼路径）
//	_shortcut_paths()  :570-575  [("桌面", …), ("开始菜单", …)] —— 顺序即优先级
//	_make_shortcut()   :578-638  逐个建，**并回读 `.lnk` 的目标路径**校验
//
// **为什么原语是"起一次 powershell"而不是手搓 COM**（本轨的选择与理由）：
//
//	① 参考实现走的就是 PowerShell COM（`New-Object -ComObject WScript.Shell`）；
//	   手搓 `IShellLinkW` + `IPersistFile` 要自己 `CoInitializeEx`、自己管 vtable 与
//	   `unsafe`，那是**另写一份实现**（判据分叉），而不是"把参考实现迁过来"；
//	② 本层已经有一道子进程原语（`Run`，挂 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`）——
//	   powershell 正好落在它上面，**不必新造一条只读/写盘的旁路**；
//	③ 于是"越界写"这件事只需要**一道新闸门**（`DEPLOYFIX_INSTALL_ALLOW_SHORTCUT`），
//	   而不是一整层新的 COM 生命周期管理。
//
// **两道闸门**（顺序即判定顺序，两道都要开）：
//
//	① 捷径闸门：桌面/开始菜单不是安装根（用户的机器 ≠ 我们的目录）；
//	② 子进程闸门：写动作发生在 powershell 子进程里面 —— 跨层，另一道也得开
//	   （§10.4 第 176 条："只开本层"必须点名另一道 + 零落点）。

// ShortcutScript 复刻参考实现拼出来的那段 PowerShell（**逐字**，含回读那半句）。
//
// 把它导出的理由：这段文本就是"我们到底让系统做了什么"的**全部**——真机验收可以直接
// 断言它含 `WScript.Shell` + `CreateShortcut` + `TargetPath` 回读，而不是只看"文件在不在"。
func ShortcutScript(request ShortcutRequest) string {
	return "$ws = New-Object -ComObject WScript.Shell; " +
		"$sc = $ws.CreateShortcut('" + request.Link + "'); " +
		"$sc.TargetPath = '" + request.Exe + "'; " +
		"$sc.WorkingDirectory = '" + request.Target + "'; " +
		"$sc.Description = '妙手（DeployFix）'; " +
		"$sc.IconLocation = '" + request.Exe + ",0'; $sc.Save(); " +
		// 回读校验：把最终写进 .lnk 的目标打出来（"存在"不等于"对"）
		"(New-Object -ComObject WScript.Shell).CreateShortcut('" + request.Link + "').TargetPath"
}

// ShortcutArgv 那一次子进程的 argv（参考实现传的是
// `[powershell, "-NoProfile", "-NonInteractive", "-Command", script]`）。
func ShortcutArgv(request ShortcutRequest) []string {
	return []string{request.PowerShell, "-NoProfile", "-NonInteractive",
		"-Command", ShortcutScript(request)}
}

// systemShortcutWrite 生产实现：**两道闸门都在它身上**（关着时一个进程都不起、
// 一条捷径都不建，哨兵恒 0）。
func systemShortcutWrite(getenv func(string) string) ShortcutWriteFunc {
	run := systemRun(getenv)
	return func(request ShortcutRequest) (ShortcutResult, error) {
		if GateClosedShortcut(getenv) {
			return ShortcutResult{}, ErrShortcutGateClosed
		}
		if GateClosedSubprocess(getenv) {
			return ShortcutResult{}, ErrSubprocessGateClosed
		}
		if strings.TrimSpace(request.PowerShell) == "" {
			return ShortcutResult{}, errors.New("install: 空的 powershell（快捷方式那一步没得跑）")
		}
		// 哨兵在**真起进程之前** +1：关着闸门时它恒 0（真机判据与单测都断言这一点）。
		shortcutCalls.Add(1)
		result, err := run(ShortcutArgv(request),
			RunOptions{TimeoutSeconds: 60, HiddenConsole: true})
		if err != nil {
			return ShortcutResult{}, err
		}
		code, stdout := 0, ""
		if result != nil {
			code, stdout = result.Code, result.Stdout
		}
		return ShortcutResult{Code: code, Resolved: lastStrippedLine(stdout)}, nil
	}
}

// lastStrippedLine 复刻 `(stdout or "").strip().splitlines()[-1].strip()`；空输出 → 空串。
//
// **一处保守取值**（记录在案）：参考实现在 `stdout` 是"只有空白"时会 `IndexError`
// （`.strip()` 之后 `splitlines()` 是空表，却仍然取 `[-1]`）—— 那是它自己的崩溃口径。
// Go 侧回空串，调用方的判定（`resolved != ""` 才比目标）与参考实现一样走到
// "回读为空 ⇒ 不回退、继续看退出码与文件在不在"，只是**不崩**。
func lastStrippedLine(text string) string {
	lines := pytext.SplitLines(strings.TrimSpace(text))
	if len(lines) == 0 {
		return ""
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

// systemDesktopDir 生产实现：先问 Windows 已知文件夹 API，再回落到 `%USERPROFILE%\Desktop`。
//
// **`USERPROFILE` 为空时回落到 home**（记录在案的保守取值）：参考实现写的是
// `os.environ.get("USERPROFILE", str(Path.home()))` —— 而 `dict.get` 只在**键不存在**时
// 用默认值，键存在但为空串时它得到 `Path("")` ⇒ `Path("") / "Desktop"` 是一个
// **相对路径** `Desktop`（会往当前工作目录里写）。Go 侧把"缺失"与"空"同等看待、
// 回落到 home，绝不往用户碰巧所在的目录里写东西。
func systemDesktopDir(environ func(string) string, home func() string) func() string {
	return func() string {
		if path, ok := desktopDirOS(); ok && strings.TrimSpace(path) != "" {
			return posix(path)
		}
		base := strings.TrimSpace(environ("USERPROFILE"))
		if base == "" {
			base = strings.TrimSpace(home())
		}
		if base == "" {
			return ""
		}
		return joinPath(base, "Desktop")
	}
}
