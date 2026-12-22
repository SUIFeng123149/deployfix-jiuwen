# 客户端壳

> 状态：**内容核对到 v0.56.85**（首次落地 v0.15.0）｜文档地图：[README.md](../README.md)
> **一句话：客户端外壳怎么起、怎么托住界面与引擎（窗口、托盘、单实例、退出行为）。**
>
> **维护（改动时看这段）**：
> - 壳的实现落点 `src/internal/clientshell/`（另有 `src/internal/winhost/` 的隐藏窗口与 `src/internal/engine/platform_windows.go` 的引擎托管）；
> - ⚠ 壳只管**开与关**：界面里的能力一律走 [web-api.md](../dev/web-api.md) 的路由，别在壳里加旁路；
> - ⚠ 装机脚本想让向导走 tier-3 必须按 [client-install.md](client-install.md) 那两条来做（清 `ProgramFiles*` + PATH 去掉 System32）——否则一次性交换码会被 Edge 消费掉；
> - 产物怎么编见 [client-packaging.md](client-packaging.md)。

> **可交互配图（架构图工作台）**：[图：客户端开窗降级链与关窗语义（工作流图）](../.archify/workflow-client-window-ladder-20261014-150000/client-window-ladder.html)
> —— 四档开窗链 ⓪ 内嵌窗口 → ① Edge 应用模式 → ② 系统浏览器 → ③ 打印地址，以及关窗的托盘/退出语义，画成 standalone HTML。

## 1. 壳是什么、不是什么

**是**：一个进程管家 + 界面容器。它做三件事：

1. 拉起引擎（幂等，重复调用不会重启、不会换 token）；
2. 打开界面（界面由**引擎**提供，壳不渲染业务）；
3. 收尾 —— 默认**把窗口收进托盘、引擎继续跑**（`--close-action exit` / `--stop-on-exit` 才停，见 §4）。

**不是**：不含业务逻辑、不解析协议、不决定"能不能装容器"。那些都在引擎里，
所以**换壳不碰引擎**（这也是 `D45` → `D64` 能整体换掉窗口档的原因）。

## 2. 开窗降级链：四档，永远兜底到"打印地址"

壳按**优先级**试，任何一档失败都**如实记一行日志**再往下落，绝不因此打不开界面
（装配见 `src/internal/cli/system_client_window.go` 的 `clientShellOptions`，
第 ⓪/① 两档的降级在 `Shell.openWindowRequest`，①/②/③ 的档位判定整份复用
`src/internal/clientshell/host.go` 的 `ChooseHost`）：

| 优先 | 档 | 实现 | 何时用 | 真机表现 |
|---|---|---|---|---|
| ⓪ | **内嵌 WebView2 原生窗口** | `src/internal/nativewindow`（`D64`） | Windows 且有 WebView2 Runtime；**窗口归我们**（尺寸/图标/任务栏都算我们的） | 独立窗口，**1280×720**（16:9） |
| ① | **Edge 应用模式** | `clientshell` 的 `HostWindow` 档（`msedge.exe --app=<url> --window-size=1280,720`） | 第 ⓪ 档不可用、但找到了 Edge | 无地址栏的应用窗 |
| ② | **系统默认浏览器** | `clientshell.Deps.Browser`（挂了闸门的原语） | 前两档都不行 | 默认浏览器新标签页 |
| ③ | **只打印地址** | — | 无显示环境 / 无浏览器 / 闸门关着 | 提示 `请手动打开：http://…` |

> **两个 1280×720 是同一个常量**：`clientshell.AppWindowWidth/AppWindowHeight`
> （`src/internal/clientshell/splash.go:86-87`，判据在 `splash_test.go`——
> 它同时断言"是 16:9"与 `--window-size=1280,720`）。
> 它**不是** `MainWidth/MainHeight`（那一对是 **1280×860**，只喂给 pywebview 那条路
> `runWindowed` 的 `webview.CreateWindow`）。
> ⚠ 对 Edge 档**别指望 `--window-size=`**：Edge 已经在跑的机器上这个开关会被"转交给已有实例"
> 那条路吞掉（实测量到 `1010x1084`）；真正保证 16:9 的是加载页里那句
> `window.resizeTo(1280,720)`（同文件 L102 的 `splashResizeScript`）。

**回给 `--json` 的词表是冻结的**（`clientshell.Constants()`：`WindowNative = "pywebview"`、
`WindowBrowser = "browser"`、`WindowNone = "none"`）——那是一份**档位语义**，不是"真的用了 pywebview"：
第 ⓪/① 档都回 `pywebview`（"有一个独立窗口宿主"），**真实后端名只进日志**
（例：`宿主第 1 档：Edge 应用模式窗口已发起（<exe> --app=<url>）`；第 ⓪ 档那句是
`内嵌窗口已打开（后端 webview2，hwnd=0x…）`）。改它会改金标与真机判据，
**别顺手改**。

**加载页**（`src/internal/clientshell/splash.go`）只在"窗口是独立宿主进程"时挂：
它起一个**只绑 `127.0.0.1:0`** 的小 HTTP 服务（`GET /` 加载页、`GET /state` 状态、
`GET /go` 就绪后 302 到带令牌的界面地址 —— 令牌**只经 302**、不进页面也不进 JSON），
窗口直接开这个地址。**等引擎就绪默认 45s**（`SplashTimeoutS`），超时就把原因画进页面；
**加载页至少展示 0.9s**（`SplashMinShowS`）走的是"窗口优先"那条路（`runSplashWindowed`）。
> ⚠ **520×320 / 480×300 那两个数不是加载页的尺寸**：`SplashWidth/SplashHeight` 只在
> `Deps.OpenWindow`（pywebview 那条）里用一次（`clientshell.go:831`），
> Go 生产的 ⓪/① 档窗口**一创建就是 1280×720**（`nativewindow.Options.Width/Height`
> 取 `AppWindowWidth/Height`），加载页只是那个窗口里的一个网页。
> `nativewindow.Options.SplashHTML`（窗口一出来就内联画一页）在**生产装配里没有被设置** ——
> 生产走的是上面那个 Host 服务（理由写在 `splash.go` 的文件头）。
> `@media` 之外还有一个老口径要留意：**闸门关着时一个监听都不起**（回 `ErrNetworkGateClosed`，
> 落回"先起引擎再开窗"的老路，`splash.go:193` 的 `SystemSplashStarter`）。

## 3. 命令与开关

```bash
deployfix client                  # 起引擎 + 开窗口（窗口档见 §2；装不上 GUI 也照样能用）
deployfix client --url-only       # 只确保引擎在跑并打印地址（脚本/CI；天然不开窗）
deployfix client --no-window      # 不起窗口/浏览器，只打印界面地址
deployfix client --tray           # 额外显示托盘（见 §5）
deployfix client --setup-first    # 先跑开箱向导（配 LLM / 看容器指引），再开界面
deployfix client --close-action tray|exit   # 关窗动作的**初始值**（见 §4）
deployfix client --stop-on-exit   # 关掉界面就停引擎
deployfix client --check-update   # 启动时查一次更新（见 release.md）
```

## 4. 关窗 / 退出语义

关窗动作的优先级：`--close-action`（命令行，一次性）> `[client] close_action`（设置页写的）
> 默认 `tray`。**真正的裁决在关窗那一刻**（现场重读配置 —— 用户改完设置不必重启客户端）。

| 动作 | 窗口 | 引擎 | 理由 |
|---|---|---|---|
| `tray`（**默认**，docker 同款） | 藏起来，托盘留一个图标 | **继续跑** | 下次打开是秒开；引擎重启会换 token，界面里已开的会话会断 |
| `exit` | 关闭动画 → 退客户端 | **停**（关闭动画 → 停引擎 → 等它真死 → 退进程，`EngineStopWaitS = 15.0`） | 用户明确说"彻底退出" |
| `--stop-on-exit` | 同上 | 停 | 演示/排障时想"用完不留进程" |

## 5. 托盘

`src/internal/tray` 是 **Go 原生**实现：Windows 走 `golang.org/x/sys/windows` 的
`Shell_NotifyIconW` + `CreatePopupMenu`/`TrackPopupMenu`（`src/go.mod` 里现有的依赖，零新增）；
非 Windows 是 `tray_other.go` stub（回 `ErrUnsupported`）。菜单**三项**
（`src/internal/tray/tray.go::Menu()`，回归 `tray_test.go` 断言的正是"3 项"与这个顺序）：

- **打开界面** —— 把窗口叫回来；**导出诊断包** —— 打一个诊断 zip 到**进程 cwd**
  （`ShellOptions.DiagExport`，生产闭包 = `src/internal/cli/run_client.go::clientDiagExport`，
  复用 `systemDiag` 已装配好的 `DiagCollect` / `DiagWrite`）；
  **退出妙手（同时关闭引擎）** —— 走 §4 的 `exit` 那条路。
  ⚠ 与参考实现的一处**有意差异**：Python 那边 `on_diag` 用 `contextlib.suppress(Exception)` **把异常吞掉**，
  Go 侧**不吞** —— 失败会 `say("导出诊断包失败：…")` 并提示退到 `deployfix diag`（判据
  `src/internal/clientshell/closing_test.go::TestTrayDiagStaysLoudOnFailure`）。

设计取舍（与 Python 版不同，**如实记**）：① **只有在第 ⓪ 档（窗口归我们）时才挂托盘** ——
`clientShellOptions` 里那句 `if shell.TrayIcon == nil && shell.NativeWindow != nil`
（`src/internal/cli/system_client_window.go:84`）；Edge/浏览器档叫不回窗口，挂一个点不动的
菜单项比没有更坏；
② 参考实现那三项（打开界面 / 导出诊断包 / 退出）**现在齐了** —— 「导出诊断包」2026-10-08
第十七批 T4 轨落地（`Actions.Diag` + `Shell.exportDiag`），原先"暂时没有入口"的登记已销；
③ 托盘日志落 `<数据目录>/webview2/tray.log`（`tray.DataPath` = `nativewindow.DataPathFor(home)`；
`tray_windows.go` 的 `trayLogName = "tray.log"`），
图标 id 取 exe 资源段的 `RT_GROUP_ICON`（`winres.GroupIconID`，两处各写一个字面量会让窗口图标变白纸）。

## 6. 已知限制（诚实清单）

- **签名与 SmartScreen（ADR-8b，用户决定推迟，至今未做）**：未签名的产物首次运行会被 Windows
  SmartScreen 拦一次（"更多信息 → 仍要运行"）。正式分发前必须补。
- **`src/internal/clientshell` 还有两条"故意没做"**（响亮回 `*NotMigratedError`，**绝不静默返回成功值**）：
  真 `pywebview` 绑定（Go 没有这个包）、`pystray` 托盘 —— 逐条在 `src/internal/clientshell/notmigrated.go`
  的 `NotMigratedModules`（**2 条**，`NotMigratedIsEmpty()` 回 false）。
  **注意**：这两条讲的是"Python 参考实现里的那个具体做法"，不是"Go 客户端不能开窗/没有托盘" ——
  开窗有第 ⓪/① 档，托盘有 `src/internal/tray`；它们讲的是**参考实现那套依赖**没对位。
  2026-10-08 销掉两条：原"托盘菜单里的「导出诊断包」"（第十七批 T4 轨 →
  `internal/tray` 三项菜单 + `Shell.exportDiag`）与原"`cmd/deployfix` 无参数默认动作"
  （第十七批 T5 轨 —— 它**不是缺口**：参考实现的 `cli/main.py` 是 `no_args_is_help=True`
  且没有 `@app.callback`，"裸跑起壳"在 `__main__.py` 那一层；Go 侧拆成
  `src/cmd/deployfix` 打帮助 + `src/cmd/deployfix-client` 无参数补 `client` 两条路）。
- **托盘宿主**：GNOME 等默认没有系统托盘，Linux 上这一档可能只是不显示（不影响界面）。
- **壳不注册开机自启、不改 PATH、不写服务**（与安装器同一纪律）；重启系统后需再点一次壳。
- **`%ProgramFiles%` 探针只影响第 ① 档**：会话内取不到 `%ProgramFiles%` 时，
  **Edge 探测**（`clientshell.EdgeCandidates` 的第 1 档，用绝对路径）会落空 ⇒ 若此时第 ⓪ 档
  （WebView2）也不可用，就会一直落到第 ②/③ 档。那是**会话环境被裁剪**（见工作区 `AGENTS.md` §2），
  不是产品缺陷；第 ⓪ 档**不看** `%ProgramFiles%`（它探的是 WebView2 Runtime）。
- **`cmd/deployfix` 裸跑（无子命令）打帮助、不起壳**（**不是缺口**，2026-10-08 第十七批 T5 轨销账）：
  参考实现的 `cli/main.py:51` 就是 `typer.Typer(help=…, no_args_is_help=True)`、**没有** `@app.callback`
  —— "裸跑起壳"从来不在命令树里，而在 `__main__.py:36 if len(sys.argv) == 1:` 那一层。
  Go 侧把这两个动作**有意拆成两个二进制**：`src/cmd/deployfix`（控制台 CLI，无参数按冻结树
  `no_args_is_help=true` 打帮助，与参考树 `help_top` 金标逐字节对平）与
  `src/cmd/deployfix-client`（`-H=windowsgui` **产品入口**，`clientArgv` 无参数补 `client`、
  首 token 以 `-` 开头也补 —— **这就是参考 `__main__.py:36` 那条起壳路径**）。
  ⇒ 双击走的是 `cmd/deployfix-client`（见 [client-install.md](client-install.md) §2），
  敲 `deployfix` 拿到帮助，两者都对。

## 7. 测试与判据

窗口/浏览器/托盘/引擎启动器都是注入替身，覆盖四档降级、开窗失败、托盘缺失、
冻结词表（`clientshell.Constants()`）、`--url-only` 不开窗、关窗动作（`tray` / `exit` /
认不出的值回 `tray` —— `src/internal/clientshell/closing.go:54` 的 `return CloseActionTray, false`）、
提示生成（缺 LLM / 缺容器 / 读不到能力表）等分支。
金标域在 `src/testdata/golden/clientshell/`（三档宿主链的判据在 `clientshell/host_test.go`）；
真机判据在 `src/acceptance/66`（客户端产物名 / 包内布局 / PE 子系统 / 真装 / 入口 / 安装器肚子）
与 `src/acceptance/38`（真起引擎 + `GET /` 返回的字节 == 界面源）。
