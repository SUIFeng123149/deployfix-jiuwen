# 妙手 DeployFix x openJiuwen

本目录是 DeployFix 的 openJiuwen DEMO 实现，包含四 Agent、MCP、沙箱、记忆、
Skill 和只读事件面板。它与主 Go 模块共用工具注册表，不另造一套部署实现。

> **公开源码**：<https://github.com/SUIFeng123149/deployfix-jiuwen>
>
> 当前结论：N2、N3 和 N6-a 通过；N1、N4 有有限样本；N5 仍为 **BLOCKED**。
> 详细数字、命令和限制见 [`docs/jiuwen-demo/`](../../docs/jiuwen-demo/README.md)。

## 架构

```text
deployfix-mcp (Go, stdio JSON-RPC)  ──┐
                                      ├──▶  internal/tools.ToolRegistry.Execute(...)   ← 唯一执行入口
python/ojw (openjiuwen ReActAgent) ───┘
```

MCP Server **不重写**工具实现：它只是把 `ToolRegistry` 里的 14 个 `ToolSpec` 导出成 MCP 的
`tools/list`，`tools/call` 直接转给同一个 `Execute`。因此「进程内 / MCP 两条路径输出逐字节一致」
是**结构性成立**的，判据（`verify/parity.sh`）只是把它钉死。

这是 **14 个业务 MCP 工具 + 4 个非 MCP Agent 控制动作**
（`submit_plan` / `mark_done` / `mark_stuck` / `ask_user`）。控制动作会在
`internal/agent` 状态机里被拦截并连接审批或用户交互；它们不属于
`ToolRegistry`，也**不会**通过 MCP 暴露或执行。

四个实现开关默认关闭；关闭时沿用 DeployFix 原有行为：

| 环境变量 | 关（默认） | 开 |
|---|---|---|
| `DEPLOYFIX_JIUWEN_MCP` | 不启 MCP Server | 起 stdio MCP Server |
| `DEPLOYFIX_JIUWEN_AGENTS` | 单体 11 态 Agent（现状） | 四专职 Agent + WorkflowAgent |
| `DEPLOYFIX_JIUWEN_SANDBOX` | T2 仍走原有宿主执行路径 | T2 命令只经 AIO 沙箱执行；不可用即拒绝，T3 一律拒绝 |
| `DEPLOYFIX_JIUWEN_MEMORY` | 本机 SQLite 案例库（现状） | agent-memory + SQLite 兜底 |

## N1-N6 当前结果

| 编号 | 实测结论 |
|---|---|
| N1 | 18 个场景、同一模型下两档均 15/18；token 108,038 → 81,065（-25.0%）；耗时 77.0 → 208.6 秒。四 Agent 另一次为 14/18，尚缺多轮样本 |
| N2 | stdio 发现 14 个业务工具；进程内和 MCP 对同一工具的输出一致 |
| N3 | AIO `1.0.0.121` 真容器往返 `sandbox_probe=PASS`；不可用即拒绝；`t3_executed=0` |
| N4 | 真实后端写入 3/3、召回 2/3；SQLite 离线降级 `PASS` |
| N5 | **BLOCKED**：50 份记录中 27 deploy FAIL、22 preflight FAIL、1 无结果、0 PASS；第三方复现缺失 |
| N6 | 桌面和移动面板检查通过；8 条真实事件中 7 条 `ok=false`，不能据此宣称成功部署 |

N1–N6 的完整命令和历史记录见
[`docs/jiuwen-demo/criteria.md`](../../docs/jiuwen-demo/criteria.md)。

## 构建与测试

需要 Go 1.22+；Python Agent 需要 Python 3.11-3.13。命令均从顶层仓库的
`integrations/jiuwen` 开始：

```bash
cd integrations/jiuwen
go build -o bin/deployfix-mcp ./cmd/deployfix-mcp
./bin/deployfix-mcp --dump-schemas
go test ./... -count=1
```

Windows PowerShell 的二进制路径为 `.\bin\deployfix-mcp.exe`。工具面正常时应有
14 个业务工具。

Python 侧：

```bash
cd integrations/jiuwen/python
python -m venv .venv-ojw
# Linux / macOS: source .venv-ojw/bin/activate
# Windows PowerShell: .venv-ojw\Scripts\Activate.ps1
pip install -e ".[test]"
python -m pytest -q
```

如果要测试真实 Agent 装配，显式指向已安装 openJiuwen 的解释器及其 `python/` 路径。
下面以本机 venv 为示例，不要照抄成仓库内固定路径：

```powershell
$env:DEPLOYFIX_JIUWEN_SANDBOX_PYTHON = 'D:\ojw-test-venv\Scripts\python.exe'
$env:DEPLOYFIX_JIUWEN_SANDBOX_PYTHONPATH = (Resolve-Path '.\python').Path
go test ./... -count=1
```

它只把沙箱子进程固定到指定解释器。缺少 openJiuwen、AIO 或 LLM 时，对应测试
应跳过或拒绝，**跳过不算通过**。

## N3 沙箱复现

openJiuwen 提供连接已运行沙箱的适配层，不在仓库内替你启动服务。DEMO 使用 AIO
镜像 `ghcr.io/agent-infra/sandbox:1.0.0.121`：

```bash
docker run -d --name deployfix-aio --security-opt seccomp=unconfined \
  -p 8080:8080 ghcr.io/agent-infra/sandbox:1.0.0.121

cd integrations/jiuwen
DEPLOYFIX_JIUWEN_SANDBOX=1 \
PYTHON=python/.venv-ojw/bin/python \
bash verify/sandbox-probe.sh
```

Windows 使用 venv 中的 `Scripts\python.exe`。容器固定到该 tag，是因为本机实测
`latest` 的大文件层落盘失败，不是应用接口存在差异。

## 长期记忆

真实后端的两个入口都是异步：同步调用会拿到 coroutine，而不是结果。
`memory_backend` 会实际 resolve，超时或不可用则明确降级。没有 LLM 配置时
写入返回 `False` 是预期结果；离线夹具的命中率增加不等于真实后端通用能力。

## N5 Skill 与已知失败

Skill 位于 [`skills/deployfix-check/`](skills/deployfix-check/)，五阶段目标为：
预检、部署、验证、排障、回归；只有最后打印 `SKILL_RESULT=PASS` 才能记成功。
当前 50 份历史记录没有一次达到这个条件，因此 N5 仍是 `BLOCKED`。

本 DEMO 还把以下上游缺陷列为限制，不通过修改历史结果来掩盖：

- `fs_patch` 对未识别的参数名可能返回“已修改”但内容未变。
- 目标路径实际是目录时，`fs_patch` 可能报告成功但没有写入。
- MCP 工具层不会替调用者检查多余的参数名；Agent 提示词明确要求
  `old`/`new` 参数名。

## 事件面板

面板只读，使用 `GET /api/v1/jiuwen/events` 的 SSE 推送事件。没有真实来源时显示
“来源未配置”，不生成演示假帧：

```bash
cd integrations/jiuwen
go run ./cmd/deployfix-panel \
  --events ../../docs/jiuwen-demo/evidence/mcp-events-final.jsonl
```

截图的公布口径见 [`evidence/README.md`](../../docs/jiuwen-demo/evidence/README.md)。
事件中的 7/8 条 `ok=false` 是真实失败留痕，不代表成功部署。

## 目录

| 路径 | 是什么 |
|---|---|
| `cmd/deployfix-mcp/` | stdio MCP Server |
| `cmd/deployfix-panel/` | 只读 N6 面板 |
| `internal/mcp/` | JSON-RPC 帧、工具发现与调用 |
| `internal/export/` | 工具注册表只读桥接 |
| `internal/sandboxadapter/` | N3 沙箱与安全进程边界 |
| `internal/panel/` | 事件源、快照与 SSE |
| `python/ojw/` | Agent 装配、控制动作与记忆桥 |
| `skills/deployfix-check/` | N5 Skill 包 |
| `verify/` | 判据、事件记录与报告生成脚本 |

公开 DEMO 快照不包含 `tests/`、`python-reference/`、`src/acceptance/` 或
`src/testdata/golden/`。不得把这些历史测试或核心金标重放当作本 DEMO 的通过线；
以 N1-N6 判据和当前接入层测试为准。

## N6 面板：启动真实事件流

面板服务只读，只有 `GET` 路由。页面使用浏览器原生 `EventSource` 消费
`GET /api/v1/jiuwen/events`；不接受 `?events=`、`window.__OJ_W_EVENTS__` 或浏览器注入。
启动时必须显式给出已落盘的真实事件文件；没有来源时页面显示「来源未配置」。

最快的实机取证路径（先编译真实 MCP 二进制）：

```bash
cd integrations/jiuwen
go build -o bin/deployfix-mcp.exe ./cmd/deployfix-mcp
python verify/record-panel-run.py \
  --project ../../examples/failing-compose \
  --binary bin/deployfix-mcp.exe \
  --out _artifacts/mcp-events.jsonl
go run ./cmd/deployfix-panel --events _artifacts/mcp-events.jsonl --open
```

`record-panel-run.py` 的每一帧来自 `orchestrator.Step` 与真实 `tools/call` 返回值；
它不调用 LLM，因此不能拿来宣称 N6-b 的真模型成功率或 token。四 Agent 评测结果中的
`steps` 同样带原始 `started_ms`。它随同一次 `Assembled.run` 的结果直接落到
`agents.json`，再用下列命令提取；面板不会为了取证再调用一次 Agent：

```bash
python verify/panel-events.py .ojw-eval-home/agents.json \
  --out _artifacts/agents-events.jsonl
go run ./cmd/deployfix-panel --listen 127.0.0.1:4173 \
  --events _artifacts/agents-events.jsonl
```

服务启动后会在 stdout 打印 `panel=READY url=... events=<n>`；来源不可用时打印
`panel=LISTENING ... source=<error|not_configured>`，不会把空来源说成 READY。
`GET /api/v1/jiuwen/status` 同时公开来源路径与 SHA-256，便于复核页面消费的是哪份账。

定向判据：

```bash
go test ./internal/panel ./cmd/deployfix-panel
PYTHONPATH=python python -m pytest -q python/tests/test_panel_events.py
```

## 纪律

1. **每个提交带任务编号**（`[N2-1]` …），便于评审按编号追溯新增贡献。
2. **判据不达标就降级并如实登记** —— 不达标的接入点回落到开关关着的那一档。
3. **区分源码公开与产品发布**：DEMO 提交要求给出公开源码仓库 URL；仓库公开前须确认
   LICENSE、密钥扫描和既有/新增边界。产品安装包、社区模型与 Skill 的对外发布仍须
   单独确认，本地 `upstream` 也不得直接作为 GitHub 推送地址。

## 2026-11-29 复核补记

本机装上 `openjiuwen==0.1.21` 后重跑，得到三条**与设计稿不同**的事实（都按「实测优先」处理）：

1. **`SandboxLauncher` 不在 `core.sys_operation.sandbox` 的顶层导出里** —— 它在
   `sandbox.launchers.base`。
   > **2026-12-14 更正**：这里原先接着写「且 `_launchers` 是空的（未随包提供启动器）」——
   > **不准确**。`_launchers` 空只是**观测时机**问题：`pre_deploy` 在 `SandboxGateway()`
   > 实例化时才注册，而 `SandboxGatewayClient.__init__` 第一行就 `get_instance()`。
   > 真正缺的是**沙箱服务本体**（AIO / JiuwenBox / Yuanrong）；上游 `launchers/` 只有
   > `PreDeploymentLauncher`，它只 `return LaunchedSandbox(base_url=config.base_url)`，
   > **不启动任何进程**。详见 `docs/jiuwen-demo/技术报告.md` 的 N3 一节。
   > **2026-12-15 结案**：按上面的 4b 起 AIO 容器后本机已跑通，`sandbox_probe=PASS detail=ok`，
   > `--exec hostname` 回容器 id `cca16e0ddc8a`（不是宿主名）。「缺 launcher」的旧判断作废。
2. **`LongTermMemory` 的两个入口都是 async** —— 同步调用会拿到 coroutine 对象：
   召回永远为空、`remember` 未 await 也返回 True（假绿）。现在 `memory_backend._resolve()`
   真的把 coroutine 跑完，跑不完就如实失败。
3. **无 LLM 配置时 `remember` 返回 False** —— 这是**期望行为**（降级而不是假写成功），
   已写进测试与 `criteria.md` 的 N4-a 那一行。


## 2026-11-29 复核补记（真模型联调）

接上真模型（Mistral，OpenAI 兼容端点）后，又踩到**三处静默失效**。它们的共同点是
「不报错，只是什么都不做」—— 比抛栈难查得多，所以逐条记在这里：

1. **只 `set_mcp_tool_allowlist` 不给工具** —— 白名单只是**策略**；
   服务端必须先 `agent.ability_manager.add(server)` 登记，`_mcp_servers` 才非空。
   少了这一步，Agent 拿到 **0 个工具**却一声不响，模型只能自己编「我没有这个工具」。
2. **`McpServerConfig.params` 缺 `command` 或 `args` 都连不上** —— stdio 客户端逐键取
   （`command=self._params.get('command'), args=self._params.get('args')`），
   缺一个就 pydantic 校验失败。`args` 给空列表 ≠ 不给。
3. **只赋 `api_key`/`model_name` 属性不够** —— 必须调
   `config.configure_model_client(...)`，否则首次推理直接
   `ValueError: model_client_config is required`。

另有一条**协议**问题（在 Go 侧）：MCP 客户端会先发 `notifications/initialized`（通知，没有 id），
我们回了一帧空 id 的错误 —— 对端 pydantic 当场 9 条校验错误、连接判死。
现在通知一律静默丢弃（`Request.HasID` 是「请求 / 通知」的唯一分界，见 `internal/mcp/notify_test.go`）。

真机结果：四个 Agent 的工具面**各自恰好等于白名单**（5/5、4/4、6/6、4/4），
四个 `invoke` 全通，真调到 `list_dir` / `read_file` / `logs_fetch`。


## 已知问题：参数名写错时 fs_patch 会「改成功」

2026-11-30 实测（`--project-root` 指向一个临时目录，走 MCP 真调用）：

| 传入 | 返回 | 文件实际变化 |
|---|---|---|
| `{"path":"deploy.sh","old":"echo hi","new":"echo hi\\nfi"}` | `已修改: deploy.sh` | **变了** |
| `{"path":"deploy.sh","old_text":"zzz","new_text":"yyy"}` | `已修改: deploy.sh` | **没变** |

第二行是假绿：`FsPatch`（`src/internal/tools/exec.go`）用 `argString(args, "old")`
读参数，缺键时得到空串；空 `old` 会走「创建/整体替换」分支，把**原内容**写回，
于是输出「已修改」而字节不变。MCP 层不校验 `additionalProperties`，所以错键被静默吞掉。

**为什么不在这里修**：`src/**` 是既有实现，本次参赛只允许新增文件 ——
改它会污染「既有 / 新增」边界，且影响面远超本 DEMO（所有走 `fs_patch` 的会话）。
已记入 `docs/jiuwen-demo/技术报告.md` 的局限一节，作为**上报给上游**的缺陷。

**本演示侧的对策**：给模型的提示词里明确写「参数名就是 old / new，不是 old_text / new_text」
（见 `verify/run-eval-agents.py` 的 `PROMPTS["DIAGNOSE"]`）。

**同源缺陷 2：目标路径是目录时也回「已修改」**

```
fs_patch {"path":"flag.txt","old":"","new":"flag\n"}  # flag.txt 是目录
  → ok=True action=create text="已修改: flag.txt"
  → 实际：仍是目录，零字节写入
```

`exec.go:478-479` 把 `MkdirAll` / `WriteText` 的返回错误用 `_ =` 丢掉，再无条件
`AddPatch(..., true, diff)`，于是「写失败」与「写成功」在返回值上没区别。

**评测实踩**：`compose-unhealthy` 的挂载源缺失时 Docker 会**自动建一个同名目录**（已单机复现），
Agent 用 `fs_patch` 写该路径拿到「已修改」却没写进去，健康检查永远不过 ——
这一条场景的失败**不能算 Agent 的账**。
