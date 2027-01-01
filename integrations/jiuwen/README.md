# openJiuwen 集成说明

> 状态：**内容核对到 v1.0.3**（首次落地 v0.56.176）
>
> 本文说明 DeployFix openJiuwen 集成的组件、配置、运行和验证方式。

## 1. 概述

该集成将接入分析、依赖规划、故障诊断和结果验证拆分为四个专职
`ReActAgent`。Agent 通过 MCP 调用 DeployFix 工具，使用统一的审批、执行和
审计链路。

多 Agent 默认启用。openJiuwen 未安装或模型配置缺失时，调用方回退到
DeployFix 单体 Agent。回退原因可通过 `ojw.agents.unavailable_reason()` 获取。

## 2. 系统结构

```text
IntakeScout → DependencyPlanner → Diagnoser → Verifier
                                      ▲           │
                                      └── 失败重试 ┘
                                                   │ MCP / stdio
                                                   ▼
                                            deployfix-mcp
                                                   │
                                                   ▼
                                          ToolRegistry.Execute
```

| 组件 | 职责 |
|---|---|
| `python/ojw/agents` | Agent 装配、工具白名单和固定顺序编排 |
| `python/ojw/mcp_client.py` | 连接 `deployfix-mcp` |
| `python/ojw/memory_*` | 长期记忆及 SQLite 降级 |
| `python/ojw/sandbox_bridge.py` | AIO 沙箱执行和往返检测 |
| `cmd/deployfix-mcp` | MCP stdio 服务入口 |
| `internal/mcp` | JSON-RPC 帧、`tools/list` 和 `tools/call` |
| `internal/export` | 工具快照和环境开关 |
| `internal/sandboxadapter` | T2/T3 执行分流 |
| `internal/panel` | 只读协同事件和 SSE 端点 |
| `skills/deployfix-check` | 预检、部署、验证、排障和回归闭环 |

MCP 层不复制工具实现。工具调用进入 `ToolRegistry.Execute`，与进程内调用
使用同一执行路径。

## 3. 环境要求

| 依赖 | 要求 |
|---|---|
| Go | 1.22 或更高版本 |
| Python | 3.11 至 3.13 |
| openJiuwen | `openjiuwen==0.1.21` |
| Docker | 使用沙箱或 Compose 示例时需要 |

安装 Python 依赖：

```bash
cd integrations/jiuwen/python
python -m venv .venv
python -m pip install -e ".[test]"
```

Windows PowerShell 激活虚拟环境：

```powershell
.\.venv\Scripts\Activate.ps1
```

Linux 和 macOS 激活虚拟环境：

```bash
source .venv/bin/activate
```

## 4. 配置

### 4.1 模型

Agent 优先读取 `~/.deployfix/config.toml` 中优先级最高的非 Ollama
provider，并使用其中的 `base_url`、`model` 和 `api_key`。环境变量可逐项
覆盖：

| 环境变量 | 说明 |
|---|---|
| `DEPLOYFIX_JIUWEN_MODEL_PROVIDER` | 服务协议，默认 `OpenAI` |
| `DEPLOYFIX_JIUWEN_MODEL` | 模型名称 |
| `DEPLOYFIX_JIUWEN_API_BASE` | OpenAI 兼容 API 地址 |
| `DEPLOYFIX_API_KEY` | API 密钥，优先于配置文件 |

以下示例使用环境变量覆盖模型配置：

```bash
export DEPLOYFIX_JIUWEN_MODEL_PROVIDER="OpenAI"
export DEPLOYFIX_JIUWEN_MODEL="<model-name>"
export DEPLOYFIX_JIUWEN_API_BASE="https://example.invalid/v1"
export DEPLOYFIX_API_KEY="<api-key>"
```

长期记忆使用独立 embedding 服务。启用记忆时必须同时配置端点与模型：

```bash
export DEPLOYFIX_JIUWEN_EMBED_BASE="https://example.invalid/v1/embeddings"
export DEPLOYFIX_JIUWEN_EMBED_MODEL="<embedding-model>"
```

### 4.2 功能开关

| 环境变量 | 默认值 | 行为 |
|---|---|---|
| `DEPLOYFIX_JIUWEN_AGENTS` | 启用 | 设为 `0`、`false`、`no` 或 `off` 时关闭 |
| `DEPLOYFIX_JIUWEN_MCP` | 启用 | 启用 MCP Server；显式设为 `0/false/no/off` 可关闭 |
| `DEPLOYFIX_JIUWEN_MCP_WRITE` | 关闭（独立连接器）；桌面完整版由启动器启用 | 允许写文件和命令执行工具进入审批链，不等于自动批准 |
| `DEPLOYFIX_JIUWEN_SANDBOX` | 关闭 | 启用 AIO 沙箱 |
| `DEPLOYFIX_JIUWEN_MEMORY` | 关闭 | 启用长期记忆 |

各项开关相互独立。桌面完整版启动器默认启用四 Agent、MCP Server、AIO 沙箱与长期记忆；独立 MCP 连接器仍保持只读，写操作需显式设置 `DEPLOYFIX_JIUWEN_MCP_WRITE=1` 并逐次审批。

## 5. 操作

### 5.1 构建 MCP 服务

```bash
cd integrations/jiuwen
go build -o bin/deployfix-mcp ./cmd/deployfix-mcp
./bin/deployfix-mcp --list-names
```

Windows 下可执行文件为 `bin\deployfix-mcp.exe`。检查工具 schema：

```bash
./bin/deployfix-mcp --dump-schemas
```

### 5.2 验证 Agent 装配

```bash
cd integrations/jiuwen/python
python -c "from ojw.agents import assembly; result = assembly.build('../bin/deployfix-mcp'); print(result or assembly.unavailable_reason())"
```

成功时返回 `Assembled` 对象。返回 `None` 时，同一表达式会输出具体原因。

### 5.3 启用沙箱

openJiuwen `pre_deploy` launcher 只连接已有沙箱服务，不启动容器。以下命令
启动 AIO 服务：

```bash
docker run -d --name deployfix-aio \
  --security-opt seccomp=unconfined \
  -p 8080:8080 \
  ghcr.io/agent-infra/sandbox:1.0.0.121
```

启用并检测沙箱：

```bash
export DEPLOYFIX_JIUWEN_SANDBOX=1
cd integrations/jiuwen/python
python -m ojw.sandbox_bridge --probe
```

通过时输出：

```text
sandbox_probe=PASS detail=ok
```

沙箱不可用时拒绝执行，不退回宿主机进程。

### 5.4 启用长期记忆

```bash
export DEPLOYFIX_JIUWEN_MEMORY=1
export DEPLOYFIX_JIUWEN_EMBED_BASE="<complete-embeddings-endpoint>"
export DEPLOYFIX_JIUWEN_EMBED_MODEL="<embedding-model>"
```

数据默认保存在 `~/.deployfix/jiuwen-memory/`。后端超时或不可用时，调用方
回退到 SQLite 案例库。

## 6. 只读事件服务

`internal/panel.Handler` 提供只读 SSE 接口，由宿主服务挂载：

```text
GET /api/v1/jiuwen/events
Content-Type: text/event-stream
```

接口只接受 GET。每个事件包含 Agent、阶段、交接原因和时间。未配置事件来源时
返回明确的空来源状态，不生成模拟事件。

## 7. Agent 权限

| Agent | 职责 | 工具 |
|---|---|---|
| `IntakeScout` | 识别项目、入口和运行环境 | `read_file`、`list_dir`、`search`、`env_info`、`env_plan` |
| `DependencyPlanner` | 规划依赖和启动顺序 | `env_plan`、`wait_service_ready`、`service_events`、`logs_fetch` |
| `Diagnoser` | 收集证据、定位根因并执行修复 | `logs_fetch`、`exec_command`、`fs_patch`、`kb_search`、`known_issue_lookup`、`http_probe` |
| `Verifier` | 使用探针验证服务状态 | `verify_probe`、`wait_service_ready`、`service_events`、`http_probe` |

执行顺序为 `INTAKE → PLAN → DIAGNOSE → VERIFY`。验证失败时最多返回诊断
阶段一次。每个 Agent 使用独立的 MCP 工具白名单。

## 8. 安全边界

- MCP 默认只开放只读工具；
- 写操作和命令执行需要 `DEPLOYFIX_JIUWEN_MCP_WRITE=1`；
- T3 命令不会自动执行；
- 沙箱不可用时拒绝执行；
- Agent 只能访问自身白名单中的工具；
- API 密钥和服务凭据不得提交至仓库。

## 9. 验证

构建和单元测试：

```bash
cd integrations/jiuwen
bash run.sh build
bash run.sh test
```

检查进程内调用与 MCP 调用的一致性：

```bash
bash run.sh parity
```

运行基础验收：

```bash
bash run.sh criteria
```

运行基础组件：

```bash
bash run.sh build
bash run.sh test
bash run.sh parity
bash run.sh t3
bash run.sh criteria
```

依赖模型、AIO 服务或外部网络的检查可能返回 `SKIP`。`SKIP` 表示前置条件
不满足，不表示验证通过。测试层级与通过条件见[验证规范](../../docs/jiuwen-demo/criteria.md)。

## 10. 已知限制

- 当前使用固定顺序编排，不调用 openJiuwen `WorkflowAgent`；
- AIO 沙箱是外部服务，不由 DeployFix 自动管理；
- `skill.yaml` 是 DeployFix 自定义清单，不是 openJiuwen 内置 Skill 格式；
- 长期记忆的 embedding 服务必须显式配置；
- DeployFix 现有 `fs_patch` 存在写入结果不准确的问题，可能在多 Agent 场景中
  影响修复验证。

## 11. 相关文档

- [设计规范](../../docs/jiuwen-demo/spec.md)
- [验证规范](../../docs/jiuwen-demo/criteria.md)
- [技术报告](../../docs/jiuwen-demo/技术报告.md)
- [对照结果](../../docs/jiuwen-demo/compare.md)
- [文档索引](../../docs/jiuwen-demo/README.md)
