# src 入口、打包与交付

## src/cmd：每个可执行入口

| 目录 | 可执行程序 | 体量 | 主要协作层 |
|---|---|---:|---:|
| `deployfix` | 主 CLI / engine 入口 | 小 | `cli`、`agentstdio`、`config`、`gates` |
| `deployfix-client` | Windows/Linux/macOS 桌面客户端 | 中 | `clientshell`、`engine`、`cli`、`install` |
| `deployfix-client-installer` | 客户端安装、校验和卸载 | 小 | `install`、`ui` |
| `deployfix-setup` | Inno Setup 内层静默安装器 | 中 | `install`、`install/win`、`setupinstall` |
| `deployfix-installer` | 引擎免管理员安装器 | 小 | `install`、`ui` |
| `deployfix-win-installer` | Windows 一键安装和 winget 清单 | 小 | `install/win`、`ui` |
| `deployfix-linux-package` | Linux `.deb` / AppImage 打包 | 小 | `install/linux`、`ui` |
| `deployfix-release` | 发行包构建/发布 | 中 | `release`、`config`、`pyjson`、`ui` |
| `deployfix-release-repo` | apt 仓库工具 | 小 | `release`、`ui` |
| `deployfix-panel` | 只读协同面板服务 | 小 | `integrations/jiuwen/internal/panel` |

`cmd` 下的 `main.go` 通常**只读环境、解析入口参数、组装依赖**，实际业务属于对应的 `internal` 包。`cmd/deployfix-panel` 不是 openJiuwen module 内的 Go 程序，而是主 module 的薄入口，复用集成 module 的面板包。

### deployfix

| 文件 | 具体职责 |
|---|---|
| `main.go` | 解析 `os.Environ`、`stdin/stdout/stderr`、终端宽度与程序名，调用 `cli`。决定是否运行 stdio Agent，并在人类终端部署类命令上补齐开关默认值。 |
| `main_internal_test.go` | 验证管道输入不得自动放闸，非部署命令不得意外开闸，终端判定按字符设备。 |

### deployfix-client

| 文件 | 具体职责 |
|---|---|
| `main.go` | 控制台版入口，`!clientgui` build tag；开发时保留控制台可诊断能力。 |
| `main_gui.go` | `clientgui` 版入口；需要控制台输出的调用重新挂接或重启动到正确的子系统。 |
| `client_main.go` | 真正的客户端主流程：入口参数形状、交互判定、引擎/URL选择和产品开关默认。 |
| `attach_windows.go` | Windows 控制台重新附加逻辑，必须 relaunch 当前可执行文件而非把命令词当成 `argv[0]`。 |
| `attach_other.go` | POSIX 直接运行控制台模式的对应分支。 |
| `console_windows.go` | Windows GUI 检查当前控制台连接状态。 |
| `main_internal_test.go` | 测试启动型 `--version`、`engine` 的位置，以及入口开关缺省，不打开真实窗口。 |
| `attach_windows_test.go` | 验证 console relaunch 参数、控制台附加和输出转接。 |
| `rsrc_windows_amd64.syso` | 链接到 Windows 可执行文件的图标/资源，是二进制构建输入。 |

### deployfix-setup

| 文件 | 具体职责 |
|---|---|
| `main.go` | 解析 Inno 投递的 `--root`、`--no-shortcut` 以及 Docker 参数，执行内层安装。新版不使用旧 GUI 向导。 |
| `payload.go` | `go:embed` 打包安装载荷；提供嵌入文件枚举和路径。 |
| `selftest.go` | `--selftest` 只校验装配、载荷与参数，不执行真实安装。适用于构建期和生产前自检。 |
| `staging_test.go` | 验证载荷临时目录优先相邻磁盘、DeployFix home，最后才系统临时目录。 |
| `payload/README.md` | 说明被嵌入的设置载荷目录。 |
| `rsrc_windows_amd64.syso` | 安装器图标/资源，是构建输入。 |

其余入口文件更薄：

| 目录/文件 | 具体职责 |
|---|---|
| `deployfix-client-installer/main.go` | 将客户端的安装/校验/卸载参数接到 `install` 与统一 UI。 |
| `deployfix-installer/main.go` | 接到引擎安装流程，不自行补开关默认。 |
| `deployfix-win-installer/main.go` | 接到 Windows 安装、清单生成、快捷方式相关流程。 |
| `deployfix-linux-package/main.go` | 接到 Linux `.deb`/AppImage 打包流程。 |
| `deployfix-release/main.go` | 读取配置并转为 `release` 模块所需保序对象，再交发布流程。 |
| `deployfix-release/main_internal_test.go` | 验证配置嵌套表和缺失配置的行为。 |
| `deployfix-release-repo/main.go` | 接 apt 仓库索引/签名/发布入口。 |
| `deployfix-panel/main.go` | 只读面板的命令行入口；空事件来源必须显示未配置，不能造演示事件。 |
当前目录中实际可见的 `cmd/*/main.go` 入口就是上表列出的来源；没有额外的
`tmpclidump` 正式入口。临时/测试目录不应被描述为产品命令。

## src/packaging

| 文件 | 具体职责 |
|---|---|
| `inno/deployfix-jiuwen.iss` | 带 openJiuwen 的 Inno 安装脚本：安装页、文件/快捷方式、内层安装和卸载。 |
| `inno/deployfix.iss` | 标准 DeployFix 的 Inno 安装脚本。 |
| `inno/ChineseSimplified.isl` | Inno 简体中文界面字符串。 |
| `inno/variant/DeployFix-Jiuwen.cmd` | 启动 Jiuwen 版本客户端的命令包装。 |
| `inno/variant/DeployFix-Jiuwen-Setup.cmd` | 安装/设置阶段的命令包装。 |
| `inno/variant/DeployFix-Jiuwen.vbs` | 隐藏控制台启动 GUI，处理 Windows 启动窗口问题。 |

安装包脚本是用户设备上的最后一道交付边界，不能只用 `exe 退出码 0` 证明安装成功；`cmd/deployfix-setup` 的自检、安装登记和卸载仍要成立。

## src/scripts

### 构建入口

| 脚本 | 具体职责 |
|---|---|
| `build-engine.sh` | 构建引擎分发 ZIP；平台二进制、清单和入口进入同一包。 |
| `build-client.sh` | 构建客户端 ZIP，统一平台/架构/版本命名。 |
| `build-setup.sh` | 构建内层 Setup 负载。 |
| `build-inno.sh` | 构建 Inno `.exe`，由 Inno 外壳调用内层 Setup。 |
| `build-jiuwen-runtime.sh` | 构建自包含 openJiuwen Python 运行时并打包。 |
| `build-jiuwen-runtime.ps1` | 在 Windows 同卷 staging 的原生 PowerShell 版本；Shell 版仍是规范入口。 |

### 校验和验收

| 脚本 | 具体职责 |
|---|---|
| `verify.sh` | 本地提交前检查：格式、构建和测试等；不声称执行了缺失的外部环境测试。 |
| `accept-local-windows.ps1` | Windows 本机安装/客户端端到端验收。 |
| `accept-remote.sh` | SSH 远端部署全链路验收。 |
| `_web_smoke.sh` | Web API 临时冒烟检查。 |

### 辅助构建

| 文件 | 具体职责 |
|---|---|
| `make_icon.py` | 生成应用图标资源。 |
| `make_snapshots.py` | 生成黄金样本快照。 |
| `mkwinres/main.go` | 将图标资源打包进 Go 链接用 `.syso`。 |
| `runtime-zip/runtime-zip.csproj` | .NET 运行时压缩辅助工具的工程配置。 |
| `runtime-zip/Program.cs` | 打包 openJiuwen Python 运行时的 C# 逻辑。 |
| `runtime-zip/bin/`、`obj/` | 本机构建缓存和二进制，不属于需手工维护的源码。 |

## src/assets

| 文件 | 具体职责 |
|---|---|
| `deployfix.png` | 客户端/文档使用的 PNG 图标。 |
| `deployfix-512.png` | 高分辨率图标。 |
| `deployfix.ico` | Windows 可执行文件与安装器图标；参与 `winres`/`.syso` 生成。 |

## src/internal/webstatic/static

| 文件 | 具体职责 |
|---|---|
| `index.html` | 被 `webstatic` `go:embed` 的真实引擎前端，而非旧的开发服务器入口。 |
| `favicon.ico` | 内嵌浏览器标签图标。 |

前端运行时没有独立滚动源码目录；HTML 是构建资产。修改界面时需同步 `webstatic` 的处理测试与黄金样本。

## 各包归口的内嵌资源

| 路径 | 使用方 |
|---|---|
| `internal/llm/prompts/*.txt` | LLM 系统提示词 |
| `internal/intake/templates/*` | 部署工程模板 |
| `internal/services/*.toml` | 服务版本、工具链和容器后端资源 |
| `internal/settings/catalog.json` | 设置项的参考目录 |
| `internal/install/**` | 安装载荷、Docker 参数和脚本资源 |

这些资源归对应 Go 包管理；并非全部可以直接手改，尤其 `settings/catalog.json` 来自参考导出并由哈希守卫。

## 构建与验收的区别

| 说法 | 含义 |
|---|---|
| build = OK | 只说明产物成功生成 |
| test = OK | 说明当前运行的单元测试通过 |
| SKIP | 缺少依赖/环境，不能当 PASS |
| READY / LISTENING | 服务可用或正在等待真实输入，不等于部署健康 |
| not_verified | 没有真实验证证据 |

