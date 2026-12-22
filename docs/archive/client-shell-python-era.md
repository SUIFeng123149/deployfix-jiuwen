# 归档：`client-shell.md` 的 Python 时代内容（截至 v0.56.43 前后）

> 归档时间：2026-09-29 ｜ 归档来源：`docs/client-shell.md` ｜ 现行文档：[docs/client-packaging.md](../client-packaging.md)、[docs/go-architecture.md](../go-architecture.md)
> 归档原因：客户端壳已换成 **Go**（`internal/clientshell` + `internal/nativewindow` + `internal/tray`），窗口档不再是 `pywebview`（`D45` 的宿主三档 + `D64` 的内嵌 WebView2 原生窗口）；Python 壳那套只需 `uv sync --extra client` 的依赖模型已退出发行链。
> 说明：本文件只作历史留档，**不再随代码更新**；Python 版按 `DECISIONS` `D52` 仍作为保留备份（`src/deployfix/client.py` 等一个字节都没动），只是不再进发行链。
> 整理口径：原 `docs/client-shell.md` 的**正文全在这里**（标题已降一级、指向同级活文档的相对链接已改成 `../`）：§1 §3 §4 §5 §6 §7 讲的是 Python 壳与 `pywebview`/`pystray`，那套实现已被 Go 侧取代；§2 的**降级链思想**（缺 GUI 依赖也必须能用）在 Go 侧仍然成立，只是档位与后端换了（见活文档）。

---

## 1. 壳是什么、不是什么

**是**：一个进程管家 + 界面容器。它做三件事：

1. 拉起引擎（复用 `deployfix engine start`，**幂等**，重复调用不会重启、不会换 token）；
2. 打开界面（界面本身由引擎提供，壳不渲染业务）；
3. 收尾（默认**保留**引擎，`--stop-on-exit` 才停）。

**不是**：不含业务逻辑、不解析协议、不决定"能不能装容器"。那些都在引擎里，
所以**换壳不碰引擎**：将来壳换成 Rust/Tauri 或纯浏览器访问，协议与后端一行都不用改。

```
用户双击 ──→ 壳（Python 单进程）
                ├─ engine start（没有就起，有就复用）
                ├─ 打开 http://127.0.0.1:8988/?token=…
                └─ 退出：引擎继续跑（下次打开秒开）
```

## 2. 降级链（ADR-8a）：装不上 GUI 依赖也必须能用

壳依赖的 GUI 库是**可选**的，且**永远兜底到"打印地址"**：

| 档 | 后端 | 何时用 | 表现 |
|---|---|---|---|
| 1 | `pywebview` 原生窗口 | 装了 pywebview（Windows 上即 WebView2，无需装浏览器） | 独立窗口，标题「妙手（DeployFix）」，1280×860 |
| 2 | 系统浏览器 `webbrowser` | 第 1 档缺依赖或开窗失败 | 默认浏览器新标签页 |
| 3 | 只打印地址 | 前两档都不行（无显示环境/无浏览器） | 提示 `请手动打开：http://…` |

托盘（`pystray`）是**可选附加**，没有它一切照常。为什么这么设计：本项目实测环境
装不上 `pywebview`/`pystray`（离线、缓存无包），而"**装完能跑起来**"不该依赖它们；
三档都实现后，缺依赖只会少一层壳体验，不会变成"打不开"。

### 2.1 第 1 档有个真机才暴露的坑：窗口可能"隐形"（v0.26.0）

安装器生成的 Windows 双击入口 `.vbs` 用隐藏窗口样式拉起产物（本意：别闪黑窗），而 Win32 会把
**进程第一次 `ShowWindow`** 的 nCmdShow 换成 `STARTUPINFO` 里的 `SW_HIDE` → pywebview 的窗口
建出来却是隐形的（**进程在跑、引擎在跑、WebView2 起来了，屏幕上什么都没有**）。

所以壳在 `webview.start()` **之前**起一个后台守护线程（`winhost.show_hidden_gui_window`），
发现"自家窗口存在但不可见"就把它显示出来。三条纪律：**本来就可见就什么都不做**（直接启动的
正路，不抢焦点）；**只认自家进程 + `WindowsForms10` 类**（IME/控制台/WebView2 内部窗口不碰）；
超时放弃、**绝不抛、绝不阻塞**。排查"双击没反应"先看这个函数，而不是先怀疑引擎。
详见 [windows.md](../windows.md) §11。

## 3. 安装与用法

```bash
# 想开原生窗口/托盘（可选；Windows 上 pywebview 走系统自带 WebView2，无需装浏览器）
uv sync --extra client         # 或 pip install 'deployfix[client]'
```

不装 `[client]` 也**完全可用**（退到浏览器或只打印地址，见 §2）——所以它刻意不是默认依赖：
安装包体积与首启体验优先（与 v0.13.1 把 chromadb 降级为 `[vector]` 同一取舍）。

### 命令

```bash
deployfix client                # 起引擎 + 开窗口（装了就开，没装退浏览器）
deployfix client --no-window    # 不起窗口/浏览器，只打印界面地址
deployfix client --url-only     # 只确保引擎在跑并打印地址（脚本/CI 用，等价于把引擎当服务）
deployfix client --tray         # 额外显示托盘（菜单：打开界面 / 导出诊断包 / 退出）
deployfix client --setup        # 先跑开箱向导（配 LLM / 看容器指引），再开界面
deployfix client --stop-on-exit # 关掉界面就停引擎（默认不停）
```

**无参数启动**：`python -m deployfix`（以及将来 PyInstaller 打出的 `妙手.exe`）不带参数时
就是"双击体验"——直接进壳，不需要用户在命令行里选命令。

## 4. 退出语义

| 动作 | 引擎 | 理由 |
|---|---|---|
| 关窗口 / 点退出 | **继续后台运行** | 下次打开是秒开；引擎重启会换 token，界面里已开的会话会断 |
| `--stop-on-exit` | 停 | 演示/排障时想"用完不留进程" |
| 托盘"退出" | 继续运行（会明确告知用 `deployfix engine stop` 停） | 避免用户以为关了界面就停了服务 |

## 5. 实测证据（本仓库环境）

```
$ uv run deployfix client --url-only
引擎已就绪：http://127.0.0.1:8988
✓ 界面地址 http://127.0.0.1:8988（窗口后端：none）
```

引擎侧同时被验证（同一次运行）：

```
GET /api/v1/health              → 200          （无 token，健康检查不设门）
GET /                           → 200 <!DOCTYPE html> … <title>妙手 · DeployFix 部署 Agent</title>
GET /api/v1/protocol            → 401          （无 token）
GET /api/v1/protocol + token    → 200 {"protocol":1,"transport":["http+sse","stdio"],…}
engine.json                     → {"port":8988,"pid":249695,"version":"0.15.0","home":"/home/…"}
```

即：**壳拉起的确实是真引擎，真的在提供界面，token 门真的生效**。

装上 `[client]` 后的**真依赖**核验（WSL 无 GUI 栈/GNOME，正是「依赖装了但环境不具备」的最坏情况）：

```
pywebview 6.2.1 / pystray 0.19.5 / Pillow 均 installed: True
_open_window(...)      → WebViewException（缺 GTK/QT 绑定）→ 壳捕获 → 退浏览器 → 只打印地址（后端 none）
_run_tray(block=False) → 修复前：pystray.Icon(title="妙手（DeployFix）") 抛 UnicodeEncodeError
                          （X11 后端把 icon title 按 latin-1 编码）→ 壳捕获，界面不受影响
                         修复后：TRAY_ICON_NAME="DeployFix"（纯 ASCII）→ 正常起托盘
```

**这两条正是降级链的价值**：GUI 依赖装上≠环境具备（无显示栈、无托盘宿主），
壳必须「缺什么降什么」，绝不让「装完打不开」。

## 6. 已知限制（诚实清单）

- **签名与 SmartScreen（ADR-8b，用户决定推迟）**：未签名的 `妙手.exe` 首次运行会被
  Windows SmartScreen 拦一次（"更多信息 → 仍要运行"）。开发阶段可接受，正式分发前需补签名。
- **托盘**需 `pystray` + Pillow；缺则 `--tray` 静默降级为无托盘（不报错、不影响界面）。
  另注：托盘在 Linux/X11 与 macOS 上还需要系统的托盘宿主（GNOME 默认没有）；`block=False`
  时用 `run_detached()` 后台跑，不阻塞窗口/CLI。
- **托盘"退出"**不阻断引擎（见 §4），只停图标。
- **`pywebview` 未装**时不是"装完就能开窗"，而是退到浏览器 —— 想统一体验需在分发版里带上它。
- 壳不注册开机自启、不改 PATH、不写服务（与安装器同一纪律）；因此重启系统后需再点一次壳。

## 7. 测试

`tests/test_client.py` **19 项**全部**无 GUI 依赖**：窗口/浏览器/托盘/引擎启动器都是注入替身，
覆盖三档降级、窗口后端抛异常、托盘缺失（`sys.modules["pystray"] = None` 模拟未装）、
托盘图标名必须纯 ASCII（上表那个真 bug 的回归）、`--url-only` 不开窗、
`--stop-on-exit` 才停引擎、提示生成（缺 LLM / 缺容器 / 读不到能力表）等分支。

## 8. 打包成可执行文件

要让用户机器上**不需要装 Python**，见 [client-packaging.md](../client-packaging.md)
（PyInstaller onedir + 数据文件自动收集 + 产物冒烟）。要点：

- **只能在目标平台本机构建**（Windows 的 `妙手.exe` 只能在 Windows 上打）；
- 打包后 `sys.executable` **不再指向 Python**，所以引擎子进程改走子命令
  `[<产物>, engine, serve, host, port]`（`engine.self_command()`，有回归测试）；
- 构建完必须跑产物冒烟，其中 `--live` 会用临时 `DEPLOYFIX_HOME` 真起一次引擎验证 HTTP 200；
- **`tkinter` 必须打进客户端产物**（v0.56.43 真机踩点）：界面上「部署地址 → 浏览…」靠
  `<产物> pick-folder <目录>` 起一个**短命子进程**弹系统目录选择器；而客户端 spec 原来把 `tkinter`
  写在 `excludes` 里 → 冻结产物直接 `ModuleNotFoundError: No module named 'tkinter'`，按钮点了必然
  失败（单测注入 runner，抓不到这种「打包缺件」）。现在客户端收 tkinter、**引擎包继续排除**
  （别白白变大），守卫见 `tests/test_client_packaging_tkinter.py`。
