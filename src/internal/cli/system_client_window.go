package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"deployfix/src/internal/clientshell"
	"deployfix/src/internal/nativewindow"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/shellenv"
	"deployfix/src/internal/tray"
	"deployfix/src/internal/winres"
)

// ── 客户端壳的**窗口档**（生产装配；第十五批 · 客户端轨）──────────────────────
//
// # 为什么需要这一块
//
// `internal/clientshell` 的第 ① 档是**原生窗**（Python 侧 = pywebview），而 Go 侧
// **没有 webview 绑定** ⇒ `systemWebview.Available()` 如实回 false（那是刻意的，
// 见 `clientshell/notmigrated.go`）。于是 `Shell.Run(window=True)` 会走
// `runWindowed` → `!Available()` → **退回 `run(window=False)` 那条老路**（只打印地址），
// 第 ②/③ 档**一次都不会被走到** —— 用户看到的是"命令跑完了、界面没开"。
//
// `DECISIONS` **D45** 拍的是：第 ① 档换成 **Edge 应用模式窗口**（`msedge.exe --app=<url>`，
// 无地址栏 / 无标签 / 独立任务栏项），后接系统默认浏览器、最后打印地址。
// 那份三档降级链**已经在 `internal/clientshell` 里落了地**（`HostTiers()`：
// `HostWindow` → `HostBrowser` → `HostNone`，含"每一档都响亮写日志"的判据）——
// 本块**只做装配**：把它的三个探针接上机器原语，再把它折进客户端壳的词表。
//
// # 三条口径（都不是新发明）
//
//   - **不造第二份降级链**（`DECISIONS` D29）：档位判定整份调 `clientshell.ChooseHost`，
//     Edge 的找法与 argv 形状用 `clientshell.FindEdge` / `EdgeAppArgv` / `EdgeCandidates`。
//   - **本层仍然一个机器原语都不持有**（`TestLayerOwnsNoPrimitive`）：起宿主进程走
//     `internal/proc`（全树唯一的子进程入口），找可执行文件走 `internal/shellenv`
//     （全树唯一的 `exec.LookPath`），读环境走 `ctx.Environ`。本文件里没有
//     `os` / `os/exec` / `net` 这些包 —— 连 import 都不许有。
//   - **第 ② 档复用 `clientshell` 那道**已挂闸门的浏览器原语（`Deps.Browser`）：
//     闸门关着时它如实回"未执行"，于是 `ChooseHost` 判第 ② 档"没起来" → 落 `HostNone`
//     → 本块回空串 → `OpenUI` 接着走它自己那条**逐字照抄参考实现**的第 ②/③ 档
//     （"打开浏览器失败（…）" + "请手动打开：<url>"）。**不绕过闸门、也不重复实现**。
//
// # 有意差异（见 docs_section 的"如实留档"）
//
// `Session.Window` 的词表是 `pywebview` / `browser` / `none`（冻结在
// `clientshell.Constants()` 与金标域里），第 ① 档回的是**档位语义**（"有一个独立窗口宿主"）
// —— 真实后端（`msedge --app`）由 `ChooseHost` 的日志如实说出来（"宿主第 1 档：
// Edge 应用模式窗口已发起（<exe> --app=<url>）"），**不进 `Session.Window`**
// （`clientshell.HostWindow` 的注释与 D45 同一条口径）。

// clientShellOptions 给命令体交上来的 `ShellOptions` 补上**生产窗口档**。
//
// 调用方（单测的假件 / 定制壳）自己给了 `WindowOpener` 就**一个字都不动** ——
// 契约与参考实现的 `window_opener=` 逐字同义（非空 = 窗口由调用方自己管）。
func clientShellOptions(shell clientshell.ShellOptions, ctx systemFacts,
	browser clientshell.BrowserOpener) clientshell.ShellOptions {
	if shell.WindowOpener == nil {
		shell.WindowOpener = clientWindowOpener(systemClientHostProbes(ctx, browser))
	}
	// **第 ⓪ 档：内嵌 WebView2 的原生窗口**（用户 2026-09-24 拍板换壳）。
	//
	// 只有"人走的那条真启动路"才装它：调用方自己给了窗口档（单测/定制壳）就一个字都不动。
	// 这一档失败（非 Windows / 缺 WebView2 Runtime）由 `clientshell` 落回上面那个 `WindowOpener`
	// —— **降级链在壳里，不在这里**（这里只负责"把哪一条原语接上"）。
	if shell.NativeWindow == nil && shell.WindowOpener != nil {
		shell.NativeWindow = clientNativeWindowOpener(ctx)
	}
	// 加载页宿主（第十九条轨道）：**只有窗口档是"独立宿主进程"时才装**（Edge 应用模式/系统
	// 浏览器都是；第 ③ 档"只打印地址"没有窗口可画加载页）。生产原语在 `internal/clientshell`
	// 自己的 `system.go` 里（本层一个机器原语都不许持有 —— `TestLayerOwnsNoPrimitive`），
	// 这里只是"把哪一条路接上"的决定。
	if shell.Splash == nil && shell.WindowOpener != nil {
		shell.Splash = clientshell.SystemSplashStarter(ctx.Environ)
	}
	// 托盘（用户 2026-09-27 第 3 条）：**只有"窗口归我们"那一档才装**（托盘菜单的「打开界面」
	// 要能把窗口叫回来 —— Edge/浏览器档叫不回来，挂一个点不动的菜单项比没有更坏）。
	//
	// 图标 id / 诊断日志落点在这里定死（与 `clientNativeWindowOpener` 同一份口径：
	// 图标取 exe 资源段的 `RT_GROUP_ICON`，日志落 `<数据目录>/webview2/tray.log`）。
	if shell.TrayIcon == nil && shell.NativeWindow != nil {
		shell.TrayIcon = clientTrayIcon(ctx)
	}
	return shell
}

// clientTrayIcon 是托盘的**生产装配**：图标取自 exe 资源段，日志落数据目录。
//
// 本层仍然一个机器原语都不持有（`TestLayerOwnsNoPrimitive`）：`Shell_NotifyIconW` 那一层
// 全在 `internal/tray` 里，这里只把两个参数绑上去。
func clientTrayIcon(ctx systemFacts) func(tray.Options) (*tray.Icon, error) {
	dataPath := nativewindow.DataPathFor(ctx.Home)
	return func(opts tray.Options) (*tray.Icon, error) {
		opts.IconID = winres.GroupIconID
		opts.DataPath = dataPath
		return tray.Start(opts)
	}
}

// clientNativeWindowOpener 是第 ⓪ 档的生产装配：尺寸/图标/数据目录在这里定死。
//
// 三条口径：
//   - **尺寸**用 `clientshell.AppWindowWidth/Height`（1280×720，第二批定的 16:9）——
//     与 Edge 档那个 `--window-size` 同一份常量，不另写两个数；
//   - **图标 id** 用 `winres.GroupIconID`（exe 资源段里 `RT_GROUP_ICON` 的那个 id）——
//     写死一个字面量的话，"窗口图标变成白纸"不会报错（S1 真机实测：类图标与 exe 图标
//     8x8 指纹差异 0%）；
//   - **数据目录**用 `<数据目录>/webview2`：与用户自己的 Edge/Chrome **完全隔离**
//     （这正是换壳要解决的一条：不再进用户浏览器的历史与任务栏分组）。
func clientNativeWindowOpener(ctx systemFacts) clientshell.NativeWindowOpener {
	return func(request clientshell.WindowOpenRequest) (nativewindow.Window, error) {
		title := request.Title
		if title == "" {
			title = nativewindow.DefaultTitle
		}
		return nativewindow.Start(nativewindow.Options{
			Title:    title,
			Width:    clientshell.AppWindowWidth,
			Height:   clientshell.AppWindowHeight,
			Center:   true,
			IconID:   winres.GroupIconID,
			DataPath: nativewindow.DataPathFor(ctx.Home),
		})
	}
}

// clientWindowOpener 是第 ① 档的窗口打开器：判定整份交给 `clientshell.ChooseHost`。
func clientWindowOpener(probes clientshell.HostProbes) clientshell.WindowOpener {
	return func(request clientshell.WindowOpenRequest) (string, error) {
		return clientWindowBackend(clientshell.ChooseHost(probes, request.URL))
	}
}

// clientWindowBackend 把宿主链的档位折成客户端壳的词表。
//
// 回空串 = "这一档没开成" ⇒ `OpenUI` 会接着走它自己的第 ②/③ 档
// （**别**在这里回 `WindowNone`：那会让 `OpenUI` 以为"已经处理完了"，
// "请手动打开：<地址>"那句就永远打不出来）。
func clientWindowBackend(decision clientshell.HostDecision) (string, error) {
	switch decision.Tier {
	case clientshell.HostWindow:
		// 第 ① 档 = 独立窗口宿主（D45 = Edge 应用模式窗口）⇒ 参考实现词表里的原生窗那一格。
		return clientshell.WindowNative, nil
	case clientshell.HostBrowser:
		// 第 ② 档：`ChooseHost` **已经**把浏览器拉起来了 ⇒ 如实回 browser，
		// 让 `OpenUI` 直接收场（不回空串，否则会再开一次）。
		return clientshell.WindowBrowser, nil
	}
	// 第 ③ 档（`clientshell.HostNone`）：没有窗口宿主 ⇒ 交给 `OpenUI` 的第 ③ 档打地址。
	return "", nil
}

// systemClientHostProbes 是宿主三档的**生产探针**（外部世界那一侧）。
//
// `browser` 是 `clientshell` 那道已挂闸门的浏览器原语（`Deps.Browser`）——
// 传它而不是自己起进程，是为了"闸门只有一道、口径只有一份"。
func systemClientHostProbes(ctx systemFacts,
	browser clientshell.BrowserOpener) clientshell.HostProbes {
	return clientshell.HostProbes{
		WindowPath: func() (string, bool) {
			return clientshell.FindEdge(clientshell.EdgeProbe{
				Environ:  ctx.Environ,
				Exists:   hostPathIsExecutable,
				LookPath: hostLookPath,
			})
		},
		WindowCandidates: func() []string { return clientshell.EdgeCandidates(ctx.Environ) },
		StartWindow:      hostStartAppWindow,
		OpenBrowser:      browser,
		Logf:             clientWindowLogf(ctx.Stderr),
	}
}

// hostPathIsExecutable 是 `os.path.isfile` 的对位：**带分隔符的路径**
// `LookPath` 会直接看文件本身（`exec.LookPath` 的既有语义），所以
// "这个绝对路径上有没有那个可执行文件"用它问是对的 —— 而且它是全树唯一那份。
func hostPathIsExecutable(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	return shellenv.LookPath(path) != ""
}

// hostLookPath 是 `where msedge` 那一档（`LookPath` 兜底）。
func hostLookPath(name string) (string, bool) {
	found := shellenv.LookPath(name)
	return found, found != ""
}

// clientAppWindowArgv 是客户端第 ① 档窗口的完整 argv：
//
//	<exe> --app=<加载页/界面地址> --window-size=1280,720
//
// `--app=` 那一段仍由 `clientshell.EdgeAppArgv` 给（**不重造第二份形状**：金标域
// `clientshell/host_test.go` 钉的就是它）；尺寸那一个开关从 `clientshell.AppWindowSizeFlag()` 来
// （**单一事实来源**：数字只在 `clientshell` 写一次，加载页那句 `window.resizeTo` 与它同源）。
//
// ⚠ **实测**：Edge 已经在跑的机器上，这个开关会被"转交给已有浏览器进程"那条路**忽略**
// （量到的窗口是 `1010x1084`）；真正保证 16:9 的是加载页里的 `window.resizeTo`（`splash.go`，
// 实测有效）。发这个开关只是为了"Edge 没在跑"时省掉一次可见的调整。
func clientAppWindowArgv(exe string, url string) []string {
	return append(clientshell.EdgeAppArgv(exe, url), clientshell.AppWindowSizeFlag())
}

// hostStartAppWindow 起第 ① 档：`<exe> --app=<url> --window-size=…`。
//
// **非阻塞**（与 `internal/clientshell` 那句话同一条口径）：`msedge --app=` 在
// "Edge 已经在跑"的机器上是**把命令转交给已有实例后自己退出**，等它退出既不等于
// "等用户关窗口"、又会让后台启动的路径看起来卡住。`ShowWindow: true` 是故意的
// （那是"别给这个子进程套隐藏窗口标志"：Edge 是 GUI 程序，套上在个别版本上开不出应用窗）。
func hostStartAppWindow(exe string, url string) error {
	if strings.TrimSpace(exe) == "" {
		return errNoAppWindowHost
	}
	_, err := proc.Start(clientAppWindowArgv(exe, url), proc.Options{ShowWindow: true}, io.Discard)
	return err
}

// errNoAppWindowHost 是"没有宿主 exe"那一档（`ChooseHost` 只在探到 exe 之后才调启动器，
// 真被调到就是装配错了 —— 响亮，不静默当成"起不来"）。
var errNoAppWindowHost = errors.New("客户端壳：没有 Edge 应用窗口的宿主程序（`msedge.exe`）")

// clientWindowLogf 是宿主链的日志出口（"降级档位切换必须有日志"是 `GUI-PLAN` §7 的判据）。
//
// 落 `ctx.Stderr`（CLI 那条路在终端上看得见；GUI 子系统那个 exe 没有控制台 ⇒
// 那里看不见，这一条**如实登记**在 docs_section）。
func clientWindowLogf(out io.Writer) func(string, ...any) {
	if out == nil {
		out = discard{}
	}
	return func(format string, args ...any) {
		_, _ = fmt.Fprintf(out, "clientshell: "+format+"\n", args...)
	}
}
