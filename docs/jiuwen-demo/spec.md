# openJiuwen 集成设计规范

> 状态：**内容核对到 v0.56.176**（首次落地 v0.56.176）
>
> 本文定义系统边界、组件职责、接口和安全约束。运行方式见
> [集成说明](../../integrations/jiuwen/README.md)，验证方式见[验证规范](criteria.md)。

## 1. 目标与范围

该集成的目标如下：

1. 使用 openJiuwen `ReActAgent`，将接入、规划、诊断和验证拆分为四个职责
   明确的 Agent；
2. 通过 MCP 将 DeployFix 工具提供给 Agent，并复用既有工具实现；
3. 提供可选的沙箱、长期记忆和只读协同事件；
4. 在 openJiuwen 或外部服务不可用时保持 DeployFix 单体 Agent 可用。

集成不重写 DeployFix 的工具实现、审批流程、主状态机或部署验证逻辑。

## 2. 设计约束

| 约束 | 实现要求 |
|---|---|
| 单一工具入口 | MCP `tools/call` 必须进入 `ToolRegistry.Execute` |
| 最小权限 | 每个 Agent 只挂载自身白名单中的工具 |
| 可降级 | openJiuwen 或模型配置不可用时返回未装配状态 |
| 审批不降级 | 写操作和命令执行继续使用 DeployFix 既有安全控制 |
| 可验证 | 每项功能提供自动化测试或可执行检测命令 |
| 外部依赖可选 | 沙箱、长期记忆和真实模型不得阻塞基础启动 |

## 3. 系统架构

```text
┌─────────────────────────────────────────────┐
│ openJiuwen Agent 编排                       │
│ IntakeScout → DependencyPlanner →           │
│ Diagnoser → Verifier                        │
└───────────────────┬─────────────────────────┘
                    │ MCP / stdio
┌───────────────────▼─────────────────────────┐
│ deployfix-mcp                               │
│ JSON-RPC · tools/list · tools/call          │
└───────────────────┬─────────────────────────┘
                    │
┌───────────────────▼─────────────────────────┐
│ DeployFix ToolRegistry                      │
│ approval · execution · audit · verification │
└─────────────────────────────────────────────┘
```

| 组件 | 职责 |
|---|---|
| Agent 装配层 | Agent 创建、模型配置和工具白名单 |
| Agent 编排层 | 上下文隔离、状态传递和固定顺序执行 |
| MCP 服务 | 工具发现、协议帧和调用转发 |
| DeployFix 工具层 | 工具实现、审批、执行和结果生成 |
| 沙箱适配层 | 连接外部 AIO，并限制 T2/T3 命令 |
| 记忆适配层 | 召回和写入长期记忆，失败时回退 SQLite |
| 协同事件层 | 输出只读事件和 SSE 流 |

## 4. Agent 规范

### 4.1 职责与工具白名单

| Agent | 输入 | 输出 | 工具 |
|---|---|---|---|
| `IntakeScout` | 项目位置和任务目标 | 项目形态、组件和环境需求 | `read_file`、`list_dir`、`search`、`env_info`、`env_plan` |
| `DependencyPlanner` | 接入结果 | 启动顺序和依赖服务 | `env_plan`、`wait_service_ready`、`service_events`、`logs_fetch` |
| `Diagnoser` | 失败证据 | 根因和修复动作 | `logs_fetch`、`exec_command`、`fs_patch`、`kb_search`、`known_issue_lookup`、`http_probe` |
| `Verifier` | 修复结果 | 验证状态和证据 | `verify_probe`、`wait_service_ready`、`service_events`、`http_probe` |

白名单的唯一来源为 `ojw.agents.allowlist.ALLOWLISTS`。未知 Agent 名称必须
报错，不得回退为全量工具权限。

### 4.2 编排

```text
INTAKE → PLAN → DIAGNOSE → VERIFY
                         │
                         └── 验证失败：返回 DIAGNOSE，最多一次
```

`ojw.agents.assembly` 创建 openJiuwen `WorkflowAgent`，按
`INTAKE → PLAN → DIAGNOSE → VERIFY` 建立工作流节点和连接，并在验证失败时
返回诊断阶段一次。`ojw.agents.orchestrator` 保存无需 openJiuwen 即可运行的
阶段状态和交棒记录。

### 4.3 启用与回退

| 条件 | 行为 |
|---|---|
| `DEPLOYFIX_JIUWEN_AGENTS` 未设置或为空 | 启用多 Agent |
| 变量为 `0`、`false`、`no` 或 `off` | 关闭多 Agent |
| openJiuwen 无法导入 | 返回 `None`，记录不可用原因 |
| 模型地址或模型名缺失 | 返回 `None`，记录配置缺失原因 |
| 装配成功 | 返回四个 Agent、MCP Server 和白名单快照 |

开关比较不区分大小写。Go 侧通过 `export.GatesFrom` 读取该变量，Python 侧
通过 `assembly.enabled` 读取。

## 5. 模型与记忆配置

### 5.1 语言模型

模型设置从 `DEPLOYFIX_JIUWEN_MODEL_PROVIDER`、
`DEPLOYFIX_JIUWEN_MODEL`、`DEPLOYFIX_JIUWEN_API_BASE` 和
`DEPLOYFIX_API_KEY` 读取。provider 未设置时为 `OpenAI`；服务商、模型名称、
API 地址不可硬编码为某个外部服务。

模型地址、模型名称或 API 密钥缺失时，`build()` 抛出
`AssemblyUnavailable`，原因信息列出缺失的环境变量。占位值不作为有效配置。

### 5.2 Embedding

长期记忆使用独立 embedding 服务。
`DEPLOYFIX_JIUWEN_EMBED_BASE` 和 `DEPLOYFIX_JIUWEN_EMBED_MODEL` 必须同时
设置，否则不启用记忆后端。

## 6. MCP 接口

### 6.1 消息帧

`deployfix-mcp` 默认使用 stdio JSON-RPC。每帧一行，帧内禁止裸换行、
U+2028、U+2029 和 NUL。单帧上限为 8 MiB。

通知消息没有请求 ID，服务端不得为其发送响应。请求和响应 ID 必须对应。

### 6.2 工具发现

`tools/list` 从 DeployFix 工具注册表生成 14 个业务工具定义。工具名称和
参数 schema 与注册表保持一致。

### 6.3 工具调用

`tools/call` 接收工具名称和参数，并调用 `ToolRegistry.Execute`。进程内
调用和 MCP 调用必须使用相同执行入口。

### 6.4 写操作

写入文件、启动命令和启动服务类工具需要
`DEPLOYFIX_JIUWEN_MCP_WRITE=1`。该开关只开放 MCP 层调用，不绕过审批、
沙箱或审计。

## 7. 沙箱规范

沙箱适配层只决定执行位置，不负责审批。

| 级别 | 行为 |
|---|---|
| T0/T1 | 按 DeployFix 既有策略执行 |
| T2 | 沙箱启用时进入 AIO；沙箱不可用时拒绝 |
| T3 | 永不自动执行 |

检查顺序为 T3、沙箱可用性、执行。命令使用 argv 传递，不经过 shell 拼接。

集成使用 `SysOperationCard`、`PreDeployLauncherConfig`、
`Runner.resource_mgr.add_sys_operation` 和 `SysOperation.shell().execute_cmd`。
AIO provider 由 `openjiuwen.extensions.sys_operation.sandbox` 注册，必须
显式导入。

`PreDeployLauncherConfig` 只连接已有服务。部署方负责启动 AIO。构造对象
不代表服务可用，可用性以真实执行往返为准。

## 8. 长期记忆规范

| 层 | 职责 |
|---|---|
| `memory_bridge` | 超时、模式和降级 |
| `memory_backend` | `LongTermMemory`、向量库、SQLite 和 embedding |
| 调用方 | 安装后端并写入或召回案例 |

后端不可用时抛出 `MemoryBackendUnavailable`，桥接层切换至 SQLite。后端
可用但没有匹配项时返回空列表。两种状态必须分别记录。

`LongTermMemory` 的召回和写入接口为异步接口，适配层必须等待调用完成，
不得将 coroutine 对象作为成功结果。

默认存储目录为 `~/.deployfix/jiuwen-memory/`，包含 Chroma 数据和 SQLite
会话数据。

## 9. 协同事件接口

只读事件端点：

```text
GET /api/v1/jiuwen/events
```

接口只接受 GET。每个事件包含 Agent、阶段、交棒原因和时间。相同固定输入
必须产生相同的交接序列。

面板只展示执行状态，不提供重跑、取消或审批操作。

## 10. 目录布局

```text
integrations/jiuwen/
├── cmd/deployfix-mcp/
├── internal/
│   ├── export/
│   ├── mcp/
│   ├── panel/
│   └── sandboxadapter/
├── python/ojw/
│   ├── agents/
│   ├── mcp_client.py
│   ├── memory_backend.py
│   ├── memory_bridge.py
│   └── sandbox_bridge.py
├── skills/deployfix-check/
└── verify/
```

## 11. 已知限制

- 工作流使用固定阶段和一次诊断回环，阶段扩展需同时修改 Agent 白名单与测试；
- AIO 是外部服务，部署和容量不随 DeployFix 自动管理；
- 单/多 Agent 评估当前只有单轮样本，不能作为稳定性结论；
- DeployFix 现有 `fs_patch` 存在写入结果不准确的问题，详见
  [技术报告](技术报告.md)。
