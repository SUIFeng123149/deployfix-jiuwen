# DeployFix 代码地图

本文是 `D:\deployfix-jiuwen\integrations` 与 `D:\deployfix-jiuwen\src` 的代码阅读索引，说明源码、测试、打包、判断样本和运行产物的职责与相互关系。

阅读基线为当前工作区源码树，并纳入了尚未提交的新增文件。版本号来自
`integrations/jiuwen/README.md` 的内容核对状态；未提交修改可能让具体行为与
git 历史版本不同，本说明按当前工作区解释。

## 阅读顺序

| 顺序 | 文档 | 回答的问题 |
|---|---|---|
| 1 | [源码总览](01-总览.md) | 整个系统怎样组装，两条 Go module 怎样衔接 |
| 2 | [src 决策层](02-src-internal.md) | 70+ 个内部分别管什么，文件之间怎样分工 |
| 3 | [src 入口与交付](03-src-cmd-packaging.md) | 各可执行文件、打包资源、构建和验收脚本做什么 |
| 4 | [openJiuwen 集成](04-jiuwen.md) | 四个 Agent、MCP、审批、沙箱、面板、Python 和 Skill 怎样连起来 |
| 5 | [openJiuwen 验收](05-jiuwen-verify.md) | 每个验收脚本测什么，什么仅表示“未运行”而不是“通过” |
| 6 | [黄金夹具](06-testdata.md) | `testdata/golden/*` 的输入、期望值和生成器怎样使用 |
| 7 | [产物与非源码](07-产物与非源码.md) | 哪些是生成物、第三方依赖、虚拟环境或日志，不应按自研源码维护 |

完整的目录文件职责可在[文件职责索引](08-文件职责索引.md)中按源码目录查阅。

## 一句话架构

```text
src/cmd/deployfix-client
        |
        v
src/internal/clientshell + engine
        |
        v
src/internal/cli + agent + web
   批准/上下文压缩/会话执行
        |
        v
src/internal/tools + sandbox + verify
   统一工具、审批风险分级、部署后验证
        |
        +------> src/internal/httpapi <------ webstatic 前端
        |
        +------> integrations/jiuwen/cmd/deployfix-mcp
                       |
                internal/mcp + approval + sandboxadapter
                       |
                       v
             python/ojw 四专职 Agent 与 MCP 客户端
```

## 路径事实

| 路径 | 定位 | 当前主要语言 |
|---|---|---|
| `src/cmd/` | 应用和安装、发布工具的可执行入口 | Go |
| `src/internal/` | 主引擎、Agent、工具、安装、Web、验证和平台适配 | Go |
| `src/packaging/` | Inno Setup 安装脚本和 Windows 启动包装 | Inno Pascal、CMD、VBS |
| `src/scripts/` | 构建、检查、验收和运行时打包脚本 | Shell、PowerShell、Python、Go、C# |
| `src/testdata/` | 跨语言黄金样本、互操作测试项目 | JSON、Python fixtures |
| `integrations/jiuwen/` | DeployFix 与 openJiuwen 的 MCP 服务、面板、Python Agent 和 Skill | Go、Python、JavaScript |
| `integrations/deployfix-mcp.exe` | 集成目录根下的可执行产物 | 构建产物 |

`src` 和 `integrations/jiuwen` 是两个 Go module。后者的 `go.mod` 以
`replace deployfix/src => ../../src` 引用主引擎，因此两者不是两份独立业务实现。
一个容易读错的点是：集成 module 的 import 路径写作
`deployfix/src/integrations/jiuwen/internal/...`，实际目录仍是
`integrations/jiuwen/internal/...`。

`src` 本身包含 CLI、Agent、引擎、Web 和安装器，**不只是**一个图形客户端。
客户端入口只是其中一条产品路径；图标、窗口或启动画面变化应与 `clientshell`、
`engine` 和 `web` 的装配一起阅读。

## 三条必须分清的文件类

| 类型 | 判断方式 | 维护含义 |
|---|---|---|
| 业务源码 | `*.go`、`ojw/*.py`、`*.sh`、`*.ps1`、`*.iss` 等 | 修改行为时可能需要同步测试或判据 |
| 测试与夹具 | `*_test.go`、`test_*.py`、`testdata/golden/**`、`verify/**` | 解释期望行为，本身通常不参与生产装配 |
| 生成物或第三方内容 | `.venv/`、`bin/`、`dist/`、`*.exe`、`*.dll`、`runtime-zip/bin`、`runtime-zip/obj`、`logs/logs/` | 不应手工改源码逻辑，重建或清理即可 |

目录的逐文件说明见后续页面。大型 `expected.json` 不在此做逐行翻译，因为它是几百到几 MB 的**程序化期望值**；对应的 `cases.json`、`regen.py` 和 Go 金标测试才是理解它的入口。

## 使用建议

需要定位功能时，先查对应包页的**文件表**；需要修改安全边界时，同时阅读
[`src/internal/sandbox` 的安全分级](02-src-internal.md#sandbox)、
[MCP 的写闸门与确认](04-jiuwen.md#mcp)和
[审批凭据](04-jiuwen.md#approval)。运行产物不会替代真实判据。`SKIP` 或
`not_verified` 不能被当成 `PASS`。
