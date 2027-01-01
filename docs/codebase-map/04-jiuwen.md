# openJiuwen 集成地图

## 组件和依赖方向

```text
skills/deployfix-check
  -> python/ojw 四 Agent
  -> deployfix-mcp（Go stdio）
  -> internal/mcp + approval + export
  -> src/internal/tools.ToolRegistry.Execute
  -> src/internal/agent + sandbox + verify

panel frontend -> internal/panel -> JSONL / execution Steps -> SSE
```

`integrations/jiuwen/go.mod` 的 module 名是
`deployfix/src/integrations/jiuwen`，通过 `replace` 使用 `src` 的主引擎。

## 顶层文件

| 文件 | 具体职责 |
|---|---|
| `go.mod` | Go module 与指向主引擎的 `replace`。 |
| `go.sum` | Go 依赖校验信息。 |
| `Makefile` | POSIX 便捷任务：build、test、criteria、parity、t3、memory、skill、report、dist。 |
| `run.sh` | Windows 也可使用的动作入口；缺前置条件时 `SKIP`，不能输出伪造 `PASS`。 |
| `README.md` | 集成架构、开关、构建、沙箱、记忆和 Agent 权限说明。 |
| `.gitignore` | 排除虚拟环境、缓存和本地产物。 |
| `deployfix-mcp.exe` | 根层可执行构建产物（不是源码）。 |
| `bin/deployfix-mcp.exe`、`bin/deployfix-mcp-new.exe` | 构建出的 MCP 服务，前者常被 Python 配置搜索，后者是构建版本；不要按业务文件维护。 |
| `logs/logs/**` | 第三方 SDK/运行时的日志输出，不是健康判据。 |
| `competition/**` | 比赛提交的 connector 及运行时二进制，与生产 MCP 代码要区分。 |

## cmd/deployfix-mcp

| 文件 | 具体职责 |
|---|---|
| `main.go` | stdio MCP 主循环。装配主引擎工具注册表、上下文、沙箱桥、审批确认；把请求送入 `mcp` 帧/处理函数。 |
| `dump_test.go` | 验证 `--dump-schemas` 与工具 schema 输出。 |
| `context_test.go` | 验证 MCP 上下文和项目根绑定。 |
| `approval_live_test.go` | 真实审批模式下工具调用的边界测试。 |
| `sandbox_n3_test.go` | MCP 的沙箱路径测试。 |
| `concurrent_serve_test.go` | 并发 `tools/call` / 共享 base context 的回归测试。 |

这里没有第二套工具实现：调用最终仍进入主引擎的 `ToolRegistry.Execute`。

## cmd/deployfix-panel

`main.go` 只负责解析参数和调用 `internal/panel` 的 `Serve`；
默认绑定临时端口，启动成功才打印 URL；没有真实事件输入时显示未配置。

## internal/approval

### approval

`approval` 是**一次性、窄范围**的部署批准能力，不是 shell 或任意 Docker 权限。

| 文件 | 具体职责 |
|---|---|
| `approval.go` | `Receipt`（动作、项目、argv、命令哈希、nonce、有效期、凭据证明）；创建、绑定、解码、匹配与消费；一次性 ledger；一致时间校验。 |
| `approval_helpers.go` | 只为显式 Compose 文件生成固定 `docker compose` argv、列出主/覆盖文件、令批准与消费两端完全一致地检查。 |
| `acl_windows.go` | 将 token 文件 ACL 收紧到当前用户并移除继承权限。 |
| `acl_other.go` | 非 Windows 的 token 权限处理。 |
| `acl_errors.go` | ACL 相关稳定错误。 |
| `ledger_windows.go` | 用 Windows 硬链接原子地标记 receipt 已消费，防并发重放。 |
| `ledger_other.go` | POSIX 对应的原子消费实现。 |
| `approval_test.go` | 测试过期、篡改、目标绑定、重复消费和错误格式等。 |

易误读点：凭据里不存 HMAC 密钥；暂存文件是待签署动作规格；
`Bind`/proof session 把用户实际确认的精确 argv 绑定在一起。改了 Compose
文件或 argv 后，旧批准必须失效。

## internal/export

| 文件 | 具体职责 |
|---|---|
| `gate.go` | 读取 `DEPLOYFIX_JIUWEN_MCP`、`AGENTS`、`SANDBOX`、`MEMORY` 四个开关并生成 `Gates`；MCP/Agents 默认开，显式假值关闭。是纯函数，方便测试和传给 Python。 |
| `gate_test.go` | 测试真值词、默认值和非法值。 |

该包用于工具快照与环境开关，**不提供**非只读工具实现。

## internal/mcp

此处是 MCP 的协议与安全接入边界，不是工具的重复实现。

| 文件 | 具体职责 |
|---|---|
| `frame.go` | 单行 NDJSON 帧读写；8 MiB 限制；半帧/裸换行/NUL/U+2028/U+2029 检查；空行跳过。 |
| `server.go` | `Request`/`Response`、初始化、ping、工具列表、通知静默处理、`tools/call` 分发、每调用独立上下文/快照。 |
| `surface.go` | 过滤 Agent 控制工具，保持业务工具注册顺序，避免控制 schema 通过 MCP 执行。 |
| `call.go` | 默认只读白名单、写开关、判未知工具、转交统一 `ToolRegistry.Execute`；将沙箱环境、项目根和 probe-only 上下文安全接入。 |
| `confirm.go` | 对一次具体动作计算规范化摘要，要求项目上下文和 HMAC 才能放行；定义有边界的无交互确认。 |
| `frame_test.go` | 帧边界、超长、半帧和换行测试。 |
| `server_test.go` | 初始化、工具列表顺序、tools/call 和 response 形状。 |
| `call_test.go` | 默认拒绝、写闸门、控制工具过滤、环境注入与确认。 |
| `parity_test.go` | 进程内工具调用和 MCP 调用的逐字节/结构化一致性。 |
| `notify_test.go` | `notifications/initialized` 不得收到错误的响应。 |
| `internal_test.go` | 包内协议/状态测试。 |
| `helper_test.go` | MCP 测试工具与注册表夹具。 |
| `approval_test.go` | 精确动作/上下文与 Approve 环境变量测试。 |
| `approval_entry_test.go` | 审批记录与 ToolRegistry 执行入口测试。 |
| `tools_meta_test.go` | `_meta.experimental.tools` 兼容层不得改变名字或 schema。 |
| `origin_binding_test.go` | 防止批准覆盖到另一个 origin/项目。 |
| `concurrent_call_test.go` | 并发工具调用不共享会话可变的批准/回滚状态。 |

### MCP 的调用顺序

```text
ReadFrame
 -> ParseRequest
 -> (通知) 静默结束 / (请求) HandleWithCallMaybe
 -> tools/call name/arguments
 -> 控制工具拒绝 / 未知工具拒绝 / 默认只读检查 / 写开关检查
 -> 精确动作确认 (如果需要写/执行)
 -> ToolRegistry.Execute
 -> content + structuredContent + isError
 -> Encode + WriteFrame
```

`DEPLOYFIX_JIUWEN_MCP_WRITE=1` 只是允许进入写/执行类工具的**前置开关**，不是批准。
真正的执行还需 `Confirm` 成功；沙箱和 T3 约束仍然生效。

`DEPLOYFIX_JIUWEN_MCP_UNATTENDED=1` 仅启用有边界的自动确认：T0 非危险命令、
项目内 T1、满足严格路径/interpreter/解析约束的本地 `deploy.sh`。
`DEPLOYFIX_JIUWEN_MCP_TIER2_UNSAFE_OFF=1` 是显式的比赛无审批通道，
不应视作普通部署安全默认值。

## internal/sandboxadapter

| 文件 | 具体职责 |
|---|---|
| `adapter.go` | `Command`/`Result`/`Runner` 与 `Select`；T0/T1 进程内执行，T2+ 沙箱，T3 一律拒绝；沙箱不可用不得回退宿主进程。 |
| `bridge.go` | Go 到 `ojw.sandbox_bridge` 的子进程桥；输入严格 JSON、单结果帧；超时；验证 `Sandboxed=true`；Windows 上限制启动、进程清理。 |
| `process_tracker.go` | 进程清理接口、报告和默认 tracker；区分 verified/not-confirmed。 |
| `process_tracker_windows.go` | Windows Job、suspended process、进程身份（PID+创建时间）、树清理和超时监测。 |
| `process_tracker_other.go` | 非 Windows 的空跟踪实现，使桥接代码仍能跨平台编译。 |
| `adapter_test.go` | 级别分流、不可用拒绝、T3 永不执行。 |
| `bridge_test.go` | JSON 帧、桥接启动失败、timeout、退出码和证据。 |
| `process_tracker_windows_test.go` | Windows 进程身份、termination、清理边界。 |
| `process_tracker_scope_windows_test.go` | 只处理允许的操作员/会话范围内的子进程。 |
| `process_tracker_round4_test.go` | 超时/崩溃后的清理不可证明时必须失败。 |

### 沙箱桥的安全顺序

```text
已批准的命令
 -> Go adapter 检查 tier
 -> T2+ 启动 Python 桥
 -> bridge 调用 openJiuwen 沙箱服务
 -> 只接受一条 DEPLOYFIX_SANDBOX_RESULT= JSON 结果
 -> Sandboxed=true 才返回成功
 -> Windows 的 stdout / stderr / 子进程清理都要可证明
```

沙箱桥不是“审批器”。审批在 `src/internal/sandbox`/
`src/internal/tools`/MCP 确认层完成；桥只负责在哪里执行及失败要响亮。

## internal/panel

面板只读，不提供“重跑”“取消”“批准”。

| 文件 | 具体职责 |
|---|---|
| `panel.go` | 事件结构 `Event` 和稳定文本重放/Agent 顺序/理由检查。 |
| `server.go` | `/api/v1/jiuwen/status`、`/api/v1/jiuwen/events`；固定 GET；SSE、`retry:`、真实空来源、无查询参数。 |
| `source.go` | 读取 JSONL/JSON/评测结果；文件指纹和大小；追加监视 fan-out；每个浏览器独立订阅。 |
| `assets.go` | `go:embed` 面板 HTML/CSS/JS 并只按固定文件服务。 |
| `cmd.go` | 参数、监听地址、事件文件、可选浏览器；先确认 socket ready 才打印 URL。 |
| `util.go` | 面板的小型字符串辅助函数。 |
| `web/panel.html` | 页面结构和只读布局。 |
| `web/panel.js` | 读取状态、SSE 事件、时间线、Agent 流程、场景与理由统计。 |
| `web/panel.css` | 只读面板视觉布局。 |
| `events_test.go` | Event 重放和理由/顺序。 |
| `source_test.go` | JSONL/JSON/评测结果解析、追加和错误数据。 |
| `server_test.go` | HTTP 方法、SSE、状态、查询参数拒绝。 |
| `cmd_test.go` | 启动参数与端口就绪行为。 |
| `web_test.go` | 静态页面资源和内容检查。 |

事件中的空理由必须如实显示缺失，不能在面板组件里编造原因。

## python/ojw 包

### `__init__.py`

负责 openJiuwen 可用性检测及第三方依赖兼容，避免每个模块各自
`try/except` 造成“一处认为装了、另一处认为没装”。它不实现业务工具。

### runtime.py

| 区块 | 作用 |
|---|---|
| 协议 stdout | 第三方输出转到 stderr，stdout 仅保留每行一 JSON 的运行时协议。 |
| 生命周期 | Agent watchdog、强制有界退出和 `workflow_completed` 失败事件，防止 SDK 卡死界面。 |
| `probe()` | 检测 openJiuwen、模型配置、MCP 二进制、沙箱、记忆；配置存在不等于模型 Key 已被服务端验证。 |
| `RuntimeOptions` / prompts | 项目、使命、部署方式和四角色职责。 |
| `run()` | 创建四 Agent、运行固定编排、按 JSON 行推送 `agent_started`、步骤、完成和最终 Verdict。 |

它是桌面进程的子进程协议桥，不是审批实现。

### mcp_client.py

轻量 stdio MCP 客户端：子进程生命周期、JSON-RPC `initialize/tools/list/tools/call/ping`、
错误处理和 `close()`；适合 openJiuwen Agent 独立发现 MCP 工具。

### memory_bridge.py

长期记忆的**策略桥**：限制召回超时、降级到 SQLite、如实报告
`mode=jiuwen` 还是 `mode=sqlite`。空命中不是错误；失败/超时必须能看出。

### memory_backend.py

**真实长期记忆后端**：懒加载 openJiuwen LongTermMemory，配置 embedding，
执行召回/写入，维持一个进程级事件循环；不可用抛
`MemoryBackendUnavailable`，不能把“没接上”伪装成“查询但没命中”。
写入兜底超时 120s（多轮 LLM 抽取 + embedding 冷启动约 40s，短于调用方 90s 写预算）；
召回命中在事件循环线程内折叠，不跨线程读取 SDK 返回对象。

### sandbox_bridge.py

Go adapter 调用的 Python 沙箱执行器：校验 gate、拒绝 T3、使用 openJiuwen
sandbox provider、禁止 `fallback_on_failure`，输出单条可机器读取的结果帧。
不可用就拒绝，不退宿主机。

### approval_verifier.py

从 launcher 交给子进程的公开证据核对目标、精确 argv、项目范围；
不获取长效签署密钥，不替 Skill 授权。

### approval_launcher.py

测试/审批闭环的 launcher：只接受固定 Compose 动作的公钥证据、
launcher capability 和 proof session，校验后替换为固定启动命令。
路径、符号链接/项目边界、argv、过期和 proof 都要匹配。脚本注释说明
它是 test-only 的精确批准启动器，不拥有长期签名密钥。

## python/ojw/agents

| 文件 | 具体职责 |
|---|---|
| `orchestrator.py` | 固定 `INTAKE -> PLAN -> DIAGNOSE -> VERIFY`；记录 `Step`；VERIFY 失败回诊断一次；不直接依赖 MCP 传输，工具通过注入。 |
| `assembly.py` | 创建四 ReActAgent 和 WorkflowAgent、注册 MCP 服务、传入各角色 allowlist、模型/开关配置、运行会话与隔离。 |
| `allowlist.py` | 每个 Agent 的模型可见工具白名单与运行时名称映射；防止角色拿到其他角色工具。 |
| `cleanup.py` | 结束场景时清理 workflow/会话资源，形成独立可测的生命周期操作。 |
| `__init__.py` | agents 子包导出。 |

### 四角色权限（以 `allowlist.py` 为实际约束）

| Agent | 主要用途 |
|---|---|
| IntakeScout | 查看项目根、文件、环境和入口，做形态侦察 |
| DependencyPlanner | 规划依赖、服务等待和证据获取 |
| Diagnoser | 在真实证据基础上修复文件/执行必要命令 |
| Verifier | 以探针和事件证据判断健康，不自己虚构通过 |

工具数量、名字、顺序要与 `src/internal/tools` 注册表对账。
`verify/mcp-surface-check` 专门检查 schema、描述和顺序漂移。

## python/tests

| 文件 | 关注点 |
|---|---|
| `test_assembly.py` | Agent/MCP 装配、环境变量与运行上下文 |
| `test_allowlist.py` | 角色工具白名单 |
| `test_orchestrator_flow.py` | 固定状态顺序、失败回诊断和记录步骤 |
| `test_runtime.py` | 运行时行协议、probe、超时/输出 |
| `test_mcp_live.py` | 真实 MCP 子进程发现/调用 |
| `test_no_jiuwen.py` | 未安装 SDK 时的明确降级 |
| `test_memory_backend.py` | LongTermMemory 实例、召回、写入、异步/异常 |
| `test_memory_degrade.py` | 超时或不可用降级 SQLite 和 mode 真实性 |
| `test_memory_production.py` | 生产记忆配置/证据 |
| `test_panel_events.py` | 编排 Step 到面板事件的形状 |
| `test_report.py` | 评测结果报告生成 |
| `test_sandbox_refusal.py` | T3/不可用沙箱拒绝、宿主回退禁止 |
| `test_approval_launcher.py` | launcher proof、一次性批准和路径/argv 绑定 |
| `test_approval_launcher_helpers.py` | launcher 的路径/签名/命令辅助测试 |
| `test_agents_tokens.py` | 从真实 Agent 运行记录抽取 token 使用 |

## skills/deployfix-check

| 文件 | 具体职责 |
|---|---|
| `SKILL.md` | 用户流程、前置条件、用户批准、结果显示和健康与闭环区分。 |
| `skill.yaml` | Skill 名称/版本、入口、最小工具数、工具与阶段清单。 |
| `verify.py` | 验证声明工具存在于 MCP、阶段覆盖、版本/changelog、入口和未批准拒绝。 |
| `scripts/run.sh` | 交互入口：冻结 Compose 规格，等用户确认后才生成临时批准/proof，调用 `skill_run.py`。 |
| `scripts/skill_run.py` | 实际闭环：preflight、deploy、verify、diagnose、regress；三态结果和健康/闭环结果分开。 |

Skill 不复制业务执行逻辑；部署真正经 MCP，验证证据必须来自真实探针。
输出 `SKILL_RESULT=PASS` 要求部署动作与真实健康证据都成立，不能只表示脚本跑完。

## competition

`competition/swarmskills/deployfix-mcp-connector/runtime/deployfix-mcp.exe`
及同层打包内容是比赛交付产物/connector，不是生产代码的另一份副本。
其版本/哈希证据由 `verify/swarmskills-evidence.py` 生成和校验。

