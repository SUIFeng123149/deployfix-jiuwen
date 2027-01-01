# DeployFix

妙手 DeployFix 是一个面向开源项目的部署诊断与修复工具。它能够识别项目采用的
部署方式，执行环境检查和部署流程，在失败后收集日志、配置和运行状态，提出修复方案，
并在获得授权后执行修复与验证。

本仓库是一个可运行的 DEMO，包含 DeployFix 本体、openJiuwen 多 Agent 接入、
故障示例和技术文档。

## 功能

- 项目接入：识别 Compose、Dockerfile、Shell、本地进程和 Kubernetes 等部署形态。
- 部署排障：复现失败，读取配置与日志，定位根因并生成修复动作。
- 修复验证：在修改文件或执行命令前请求审批，完成后通过服务探针验证结果。
- 风险控制：命令按风险分级，支持会话快照和回滚；高风险操作不会自动执行。
- openJiuwen 多 Agent：接入、依赖规划、诊断和验证分别由专职 Agent 执行，默认启用。
- MCP 工具服务：Agent 通过 stdio MCP 调用 DeployFix 工具，共享原有审批和审计链路。

## 目录

| 路径 | 内容 |
|---|---|
| [`src/`](src/) | DeployFix 本体、CLI、客户端、工具注册表与内置 Demo 样例 |
| [`integrations/jiuwen/`](integrations/jiuwen/README.md) | openJiuwen Agent、MCP 服务、沙箱、记忆和事件服务 |
| [`examples/`](examples/) | Compose、Dockerfile 和 Shell 故障示例 |
| [`docs/jiuwen-demo/`](docs/jiuwen-demo/README.md) | openJiuwen 集成设计、配置和验证文档 |

## 快速开始

需要 Go 1.22 或更高版本。从仓库根目录构建命令行程序：

```bash
go build -C src -o ../bin/deployfix ./cmd/deployfix
./bin/deployfix --help
```

Windows PowerShell：

```powershell
go build -C src -o ../bin/deployfix.exe ./cmd/deployfix
.\bin\deployfix.exe --help
```

首次使用可生成默认配置：

```bash
./bin/deployfix init
```

实际排障需要可用的 LLM 服务。模型、接口地址和凭据可在
`~/.deployfix/config.toml` 或 `deployfix setup` 中配置。

## 运行内置 Demo

`up demo` 会创建内置的故障服务 `mini-api`，然后执行部署、失败诊断、审批修复和
服务验证：

```bash
./bin/deployfix up demo
```

样例保存在 DeployFix 数据目录的 `demo/mini-api` 下，不修改当前工作目录。修改后
的文件在再次运行时不会被覆盖。

`examples/` 提供三个更具体的故障场景：

| 示例 | 初始故障 | 外部依赖 |
|---|---|---|
| [`failing-script`](examples/failing-script/README.md) | 缺少 `config/app.env` | 无 Docker 依赖 |
| [`failing-compose`](examples/failing-compose/README.md) | Dockerfile COPY 的构建输入缺失 | Docker、Compose |
| [`failing-dockerfile`](examples/failing-dockerfile/README.md) | Dockerfile 构建所需的文件缺失 | Docker |

以脚本示例为例：

```bash
./bin/deployfix diagnose examples/failing-script
```

其他示例的运行方式见各自目录中的 README。

## openJiuwen 集成

openJiuwen 集成使用 Python 3.11 至 3.13 和 `openjiuwen==0.1.21`。Go 工具服务
与本仓库中的 DeployFix 本体一起构建：

```bash
go build -C integrations/jiuwen -o bin/deployfix-mcp ./cmd/deployfix-mcp
```

安装并测试 Agent 组件：

```bash
cd integrations/jiuwen/python
python -m venv .venv
python -m pip install -e ".[test]"
python -m pytest -q
```

Windows 上虚拟环境激活命令为 `.\.venv\Scripts\Activate.ps1`，Linux 和 macOS
使用 `source .venv/bin/activate`。

多 Agent 默认启用。设置 `DEPLOYFIX_JIUWEN_AGENTS=0` 可显式关闭。模型配置从
DeployFix 配置中的高优先级非 Ollama provider 读取；也可通过环境变量覆盖：

```bash
export DEPLOYFIX_JIUWEN_API_BASE="https://example.invalid/v1"
export DEPLOYFIX_JIUWEN_MODEL="<model-name>"
export DEPLOYFIX_API_KEY="<api-key>"
```

MCP Server 与四 Agent 默认启用；MCP 写操作、AIO 沙箱和长期记忆使用独立开关，默认关闭。完整配置、运行方式和安全
边界见 [openJiuwen 集成说明](integrations/jiuwen/README.md)。

## 打包

仓库提供标准构建脚本（位于 `src/scripts/`，在 Git Bash / WSL 中执行）：

```bash
# 1. 客户端载荷（仅 Windows 目标示例；省略参数会编全部 5 个平台）
DEPLOYFIX_VERSION=1.0.5 bash src/scripts/build-client.sh windows-x86_64
# 2. 引擎载荷（真实启动 version 自检并回填 bundle.json verified）
bash src/scripts/build-engine.sh 1.0.5
# 3. 内层安装器（DeployFix-Setup.exe，含 payload.embedded 自检）
DEPLOYFIX_VERSION=1.0.5 bash src/scripts/build-setup.sh
# 4. 标准版 Inno 安装包
bash src/scripts/build-inno.sh --variant normal 1.0.5
```

完整版（内置 openJiuwen 运行时）还需先准备运行时归档，再打 `jiuwen` 变体：

```bash
# 从 integrations/jiuwen/python/.venv 暂存 Python 3.11 + openJiuwen 0.1.21 + ojw
powershell -NoProfile -ExecutionPolicy Bypass -File src/scripts/build-jiuwen-runtime.ps1
bash src/scripts/build-inno.sh --variant jiuwen 1.0.5
```

产物输出到 `dist/gobuild/`，该目录被 `.gitignore` 忽略。需要 Inno Setup 6（`ISCC.exe`）。

## 构建与验证

构建 DeployFix 命令行和桌面前端入口：

```bash
go build -C src -o ../bin/deployfix ./cmd/deployfix
go build -C src -o ../bin/deployfix-client ./cmd/deployfix-client
```

构建 MCP 服务并列出 14 个业务工具：

```bash
go build -C integrations/jiuwen -o bin/deployfix-mcp ./cmd/deployfix-mcp
cd integrations/jiuwen
./bin/deployfix-mcp --list-names
```

运行集成测试：

```bash
cd integrations/jiuwen
go test ./... -count=1
cd python
python -m pytest -q
```

验证所需的模型、沙箱或网络不可用时，相关检查会明确报告 `SKIP`，不会记为通过。
详细判据见 [openJiuwen 验证规范](docs/jiuwen-demo/criteria.md)。

## 安全边界

- LLM 凭据和运行数据不得提交到仓库。
- 文件和命令修改须经过审批，写工具、沙箱及长期记忆分别受独立开关控制。
- T3 危险操作不会自动执行。
- AIO 沙箱是外部服务，本仓库只连接已有服务。
- 修复结果以实际服务验证为准，不将部署命令成功作为服务健康的唯一依据。
- 健康核验接受真实的 HTTP 响应，也接受非 HTTP 服务（如 Redis 的 RESP）对探测的真实协议应答；对端无应答仍判为不健康。

## 发布版本

当前版本 **v1.0.5**，安装包和发行说明见
[GitHub Releases](https://github.com/SUIFeng123149/deployfix-jiuwen/releases/tag/v1.0.5)。

| 资产 | 说明 |
|---|---|
| `deployfix-jiuwen-windows-x86_64-1.0.5.exe` | 完整版 Windows 安装包，内置 openJiuwen 运行时（Python 3.11 + openJiuwen 0.1.21）与 `deployfix-mcp` |
| `deployfix-inno-windows-x86_64-1.0.5.exe` | 标准版 Windows 安装包 |
| `deployfix-engine-1.0.5.zip` | 引擎载荷（`DeployFix.exe` + `DeployFix` + `bundle.json`） |
| `deployfix-client-windows-x86_64-1.0.5.zip` | 桌面客户端载荷（`DeployFix/DeployFix.exe`） |

安装包为 Windows x64 构建。Linux/macOS 可从源码按[构建与验证](#构建与验证)自行编译。

## 许可

本项目使用 Apache-2.0 许可。

仓库地址：[SUIFeng123149/deployfix-jiuwen](https://github.com/SUIFeng123149/deployfix-jiuwen)
