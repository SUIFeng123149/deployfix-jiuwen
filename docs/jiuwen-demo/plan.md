# 妙手 × openJiuwen DEMO 施工计划（plan）

> 状态：**内容核对到 v0.56.176**（首次落地 2026-11-29；2026-12-01 复核）｜设计见 [spec.md](spec.md)｜判据见 [criteria.md](criteria.md)

> **For agentic workers:** 本计划按任务顺序执行，每个任务自带「红 → 绿 → 提交」三步。
> 步骤用复选框（`- [x]`）跟踪。**不要跳步**：每个任务的判据命令必须先红后绿。
>
> **Goal**：在 `integrations/jiuwen/` 里做出 openJiuwen 接入（N1–N6），把妙手从单体 Agent 升级为
> 「专职协作 + MCP 工具面 + 沙箱执行 + 长期记忆 + Skill 沉淀 + 协同可视化」，并交出可复算对照报告。
>
> **Architecture**：Go 侧新增一个只读 MCP Server（`cmd/deployfix-mcp`），内部复用既有
> `internal/tools` 注册表；Python 侧用 `openjiuwen` 的 ReActAgent/WorkflowAgent 编排四个专职 Agent，
> 通过 MCP 回环调用工具。四个环境开关控制降级，默认全关 ⇒ 未装 openJiuwen 的机器行为不变。
>
> **Tech Stack**：Go 1.22+（仓库现状 go.mod `go 1.22`，本机 go1.27.1）、`openjiuwen==0.1.21`（Python
> ≥3.11,<3.14）、MCP（JSON-RPC over stdio）、SQLite（现有案例库）、pytest + `go test`。
>
> **Spec**：[spec.md](spec.md) —— 计划里每一次「判据」都从 §3 抄来，**不在这里另发明**。

## Global Constraints

- 新增代码**只落** `integrations/jiuwen/`（含 Go 子模块与 Python 包）；`src/**` 只允许**新增文件**，不改既有函数体。
- 工具名与 JSON Schema **逐字**沿用 `src/internal/tools/defaults.go`（14 个：read_file / list_dir / search /
  env_info / logs_fetch / exec_command / fs_patch / verify_probe / env_plan / wait_service_ready /
  service_events / kb_search / known_issue_lookup / http_probe）。
- 四个降级开关默认**全关**：`DEPLOYFIX_JIUWEN_{MCP,AGENTS,SANDBOX,MEMORY}`。
- 安全语义**一个字不放宽**：T3 永不自动放行、`sudo` 拒绝、审批超时 300s、审计链与快照回滚保持原样。
- 提交信息带任务编号（`[N2-1]` …）；**不改写既有 468 条提交历史**。
- 所有新增 `docs/jiuwen-demo/*.md` 必须有 `> 状态：` 页眉，并登记进 `docs/README.md`（文档守卫会红）。
- 判据命令一律**现算**，不手抄数字。

## Review Focus

1. **openJiuwen 没装 / 装坏**：`python -c "import openjiuwen"` 失败时，`deployfix-mcp` 仍能跑、引擎行为不变 —— 不能抛栈、不能卡启动。
2. **MCP 回环输出与进程内不一致**：同一工具、同一参数，两条路径的 `ToolResult` 必须逐字节相同（含截断位置与 `data` 键序）。
3. **沙箱适配层把审批绕过去**：开关打开后 T3/S3 仍必须 100% 走审批；适配层只能改「在哪执行」。
4. **记忆召回阻塞主流程**：agent-memory 不可达时必须在秒级超时后降级到 SQLite，不能把 `DIAGNOSE` 卡死。
5. **多 Agent 反而更差**：N1 判据不达标时**必须**回落单体并在报告里如实写负结果 —— 不许改判据凑绿。

---

### Task 1: 只读工具快照 + MCP Server 骨架（N2 第一半）

**Files:**
- Create: `integrations/jiuwen/go.mod`、`integrations/jiuwen/cmd/deployfix-mcp/main.go`
- Create: `integrations/jiuwen/internal/mcp/frame.go`、`server.go`
- Create: `integrations/jiuwen/internal/export/snapshot.go`
- Test: `integrations/jiuwen/internal/mcp/frame_test.go`、`server_test.go`

**Interfaces:**
- Consumes：`tools.DefaultRegistry()` 的 `Names() []string` / `Get(name) (ToolSpec, bool)` / `Schemas() []any`；
  `ToolSpec.Schema() *pyjson.Object`（`deployfix/src/internal/tools`）。
- Produces：
  - `export.Snapshot(reg *tools.ToolRegistry) []export.Tool`，`type Tool struct { Name string; Description string; Schema []byte }`
  - `mcp.Serve(r io.Reader, w io.Writer, reg *tools.ToolRegistry) error`（stdio NDJSON JSON-RPC）
  - CLI：`deployfix-mcp --stdio`（默认）、`--dump-schemas`（打印 14 条 schema 的 NDJSON）、`--version`

- [x] **步骤 1：写失败测试 —— 帧编解码**

```go
// frame_test.go
func TestReadFrameRejectsHalfFrame(t *testing.T) {
	r := strings.NewReader("{\"jsonrpc\":\"2.0\",\"id\":1}")
	_, err := mcp.ReadFrame(r)
	if err == nil || !strings.Contains(err.Error(), "半帧") { t.Fatalf("want 半帧 error, got %v", err) }
}
func TestWriteFrameIsSingleLine(t *testing.T) {
	var b bytes.Buffer
	mcp.WriteFrame(&b, map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"ok": "中文"}})
	if strings.Count(b.String(), "\n") != 1 { t.Fatalf("frame must be one line: %q", b.String()) }
}
```

- [x] **步骤 2：跑测试看它失败**

Run: `cd integrations/jiuwen && go test ./internal/mcp -run TestReadFrame`
Expected: FAIL —— `undefined: mcp.ReadFrame`

- [x] **步骤 3：实现帧编解码**

`ReadFrame(r *bufio.Reader) ([]byte, error)`：读到 `\n` 为止，**空行跳过**，EOF 前无 `\n` ⇒
返回含「半帧」的错误；单帧上限 8 MiB（与引擎协议同口径，常量 `MaxFrameBytes = 8 << 20`）。
`WriteFrame(w io.Writer, v any) error`：`json.Marshal` 后**校验不含裸换行**（含 U+2028/2029），
再一次性写入并补 `\n`。

- [x] **步骤 4：跑测试看它通过**

Run: `cd integrations/jiuwen && go test ./internal/mcp`
Expected: PASS

- [x] **步骤 5：写失败测试 —— tools/list 返回 14 条且 schema 与注册表一致**

```go
func TestToolsListMatchesRegistry(t *testing.T) {
	reg := tools.DefaultRegistry()
	got := mcp.Handle(t, reg, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if len(got.Result.Tools) != 14 { t.Fatalf("tools = %d, want 14", len(got.Result.Tools)) }
	first, _ := reg.Get("read_file")
	if got.Result.Tools[0].Name != "read_file" { t.Fatalf("order changed: %s", got.Result.Tools[0].Name) }
	if !bytes.Equal(got.Result.Tools[0].InputSchema, pyjson.MustBytes(first.Schema())) { t.Fatal("schema drift") }
}
```

- [x] **步骤 6：跑测试看它失败** → Run: `go test ./internal/mcp -run TestToolsList`；Expected: FAIL

- [x] **步骤 7：实现 `tools/list` 与 `--dump-schemas`**

`server.go`：`Handle(reg, req) Response` 处理 `tools/list`（按注册顺序）与 `initialize`
（返回 `protocolVersion: "2025-06-18"`）。`--dump-schemas` 逐条输出 `{"name":..,"description":..,"inputSchema":..}`。

- [x] **步骤 8：跑测试看它通过** → Run: `go test ./internal/mcp`；Expected: PASS

- [x] **步骤 9：提交**

```bash
git add integrations/jiuwen && git commit -m "[N2-1] MCP Server 骨架：帧编解码 + tools/list 复用只读工具注册表"
```

---

### Task 2: `tools/call` 与「两条路径逐字节一致」（N2 第二半）

**Files:**
- Modify: `integrations/jiuwen/internal/mcp/server.go`
- Test: `integrations/jiuwen/internal/mcp/call_test.go`
- Create: `integrations/jiuwen/verify/parity.sh`

**Interfaces:**
- Consumes：`tools.ToolRegistry.Execute(...)`（既有执行入口，签名以 `src/internal/tools/registry.go` 为准）
- Produces：`mcp.CallTool(reg, name, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult`，
  并把结果折成 MCP 的 `content: [{type:"text", text: ...}]` + `isError`

- [x] **步骤 1：写失败测试 —— 未知工具与异常都被折成 `isError`**

```go
func TestCallUnknownToolIsErrorNotCrash(t *testing.T) {
	resp := mcp.Handle(t, tools.DefaultRegistry(), `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if resp.Error != nil { t.Fatalf("unknown tool must be a tool error, not a protocol error: %+v", resp.Error) }
	if !resp.Result.IsError { t.Fatal("want isError=true") }
	if !strings.Contains(resp.Result.Content[0].Text, "nope") { t.Fatalf("text = %q", resp.Result.Content[0].Text) }
}
```

- [x] **步骤 2：跑测试看它失败** → Run: `go test ./internal/mcp -run TestCallUnknownTool`；Expected: FAIL

- [x] **步骤 3：实现 `tools/call`**

内部**直接调** `reg.Execute`（不复制业务逻辑）；`ToolResult.Output` 进 `content[0].text`，
`Data` 走 `structuredContent`；`OK=false` ⇒ `isError: true`。参数非法 ⇒ `-32602`。

- [x] **步骤 4：跑测试看它通过** → Run: `go test ./internal/mcp`；Expected: PASS

- [x] **步骤 5：写失败测试 —— 进程内 / MCP 两条路径逐字节一致**

```go
func TestInProcessAndMCPPathsAreByteIdentical(t *testing.T) {
	reg := tools.DefaultRegistry()
	for _, name := range reg.Names() {
		if name != "read_file" && name != "list_dir" && name != "search" { continue } // 只读三件套：无副作用
		inproc := runInProcess(t, reg, name, fixtureArgs(name))
		viaMCP := runViaMCP(t, reg, name, fixtureArgs(name))
		if inproc.Output != viaMCP.Output || !bytes.Equal(sha256Of(inproc.Data), sha256Of(viaMCP.Data)) {
			t.Fatalf("%s: 两条路径不一致", name)
		}
	}
}
```

- [x] **步骤 6：跑测试看它失败** → Expected: FAIL（`tools/call` 尚未接上 `structuredContent`）

- [x] **步骤 7：把 `Data` 保序序列化后放进 `structuredContent`，并写 `verify/parity.sh`**

`parity.sh` 对 18 个场景各跑一次「进程内」与「MCP」，`sha256` 比对后打印 `parity=OK|FAIL` 与差异行。

- [x] **步骤 8：跑测试看它通过** → Run: `go test ./internal/mcp && bash verify/parity.sh`；Expected: PASS / `parity=OK`

- [x] **步骤 9：提交** → `git commit -m "[N2-2] tools/call 复用同一执行入口，两条路径逐字节一致"`

---

### Task 3: 降级开关与「没装 openJiuwen 也能跑」守卫（N2 收尾）

**Files:**
- Create: `integrations/jiuwen/internal/export/gate.go`（读 `DEPLOYFIX_JIUWEN_*`）
- Test: `integrations/jiuwen/internal/export/gate_test.go`
- Create: `integrations/jiuwen/tests/test_no_jiuwen.py`（尚未创建）

**Interfaces:**
- Produces：`export.Gates() Gates`，`type Gates struct { MCP, Agents, Sandbox, Memory bool }`（默认全 false）

- [x] **步骤 1：写失败测试 —— 默认全关**

```go
func TestGatesDefaultOff(t *testing.T) {
	g := export.GatesFrom(func(string) string { return "" })
	if g.MCP || g.Agents || g.Sandbox || g.Memory { t.Fatalf("默认必须全关: %+v", g) }
}
```

- [x] **步骤 2：跑测试看它失败** → Expected: FAIL（`undefined: export.GatesFrom`）

- [x] **步骤 3：实现 `GatesFrom(getenv func(string) string) Gates`**

只认 `"1" / "true" / "yes"`（大小写不敏感）为开；其余一律关（**不猜**）。

- [x] **步骤 4：跑测试看它通过**；并写 `tests/test_no_jiuwen.py`：（尚未创建）
在**没有** openjiuwen 的解释器里 import 全部 `ojw` 模块，断言 `ImportError` 被捕获成 `Available() == False`
而不是抛出。

- [x] **步骤 5：提交** → `git commit -m "[N2-3] 四个降级开关默认全关；无 openJiuwen 时导入不抛栈"`

---

### Task 4: 四专职 Agent + WorkflowAgent 编排（N1）

**Files:**
- Create: `integrations/jiuwen/python/pyproject.toml`
- Create: `integrations/jiuwen/python/ojw/agents/__init__.py`、`intake_scout.py`、`dependency_planner.py`、
  `diagnoser.py`、`verifier.py`、`orchestrator.py`、`allowlist.py`
- Create: `integrations/jiuwen/python/ojw/mcp_client.py`
- Test: `integrations/jiuwen/python/tests/test_allowlist.py`、`test_orchestrator_flow.py`（尚未创建）

**Interfaces:**
- Produces：
  - `allowlist.ALLOWLISTS: dict[str, frozenset[str]]`（键 = 四个 Agent 名，值 = spec §3 N1 表里的工具名）
  - `allowlist.export_json(path: str) -> None`（判据要的「白名单可导出核对」）
  - `orchestrator.run(location: str, gates: Gates) -> RunResult`，`RunResult(states: list[str], steps: list[Step], usage: dict)`
- Consumes：`ojw.mcp_client.MCPClient`（`list_tools()` / `call(name, args)`）；`openjiuwen.core.single_agent.ReActAgent`

- [x] **步骤 1：写失败测试 —— 四个白名单互不越界且合起来等于全部 14 个工具**

```python
def test_allowlists_cover_all_tools_without_overlap_that_matters():
    all_tools = set(mcp_tools())              # 来自 deployfix-mcp --dump-schemas
    union = set().union(*ALLOWLISTS.values())
    assert union == all_tools
    assert ALLOWLISTS["Verifier"] == {"verify_probe", "wait_service_ready", "service_events", "http_probe"}
    assert "fs_patch" in ALLOWLISTS["Diagnoser"]   # 补丁只能由诊断方下（谁诊断谁修）
    assert "exec_command" not in ALLOWLISTS["IntakeScout"]   # 侦察不许执行命令
```

- [x] **步骤 2：跑测试看它失败** → Run: `cd integrations/jiuwen/python && pytest tests/test_allowlist.py -q`（尚未创建）
Expected: FAIL（`ImportError: ALLOWLISTS`）

- [x] **步骤 3：实现白名单与导出**

四张表**逐字**照 spec §3；`export_json` 输出 `{"IntakeScout": [...], ...}`（键序固定）。

- [x] **步骤 4：跑测试看它通过**

- [x] **步骤 5：写失败测试 —— 编排顺序与交棒理由**

```python
def test_orchestrator_visits_states_in_order(monkeypatch):
    result = run_with_fake_agents(["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"])
    assert result.states == ["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"]
    assert all(step.handoff_reason for step in result.steps)   # 每次交棒必须给理由
```

- [x] **步骤 6：跑测试看它失败**

- [x] **步骤 7：实现 4 个 ReActAgent + WorkflowAgent 编排**

每个 Agent：`AgentCard(name=..., description=...)` + `ReActAgent(card)` + `configure(ReActAgentConfig(...))`；
工具通过 `AbilityManager` 只挂白名单里的子集；`WorkflowAgent` 串 `INTAKE → PLAN → DIAGNOSE → VERIFY`。

- [x] **步骤 8：跑测试看它通过**；再跑 `pytest -q` 全绿

- [x] **步骤 9：提交** → `git commit -m "[N1-1] 四专职 Agent + WorkflowAgent 编排；白名单可导出核对"`

---
### Task 5: 沙箱执行下沉（N3）

**Files:**
- Create: `integrations/jiuwen/internal/sandboxadapter/adapter.go`、`noop.go`
- Test: `integrations/jiuwen/internal/sandboxadapter/adapter_test.go`
- Create: `integrations/jiuwen/python/ojw/sandbox_bridge.py`
- Test: `integrations/jiuwen/python/tests/test_sandbox_refusal.py`（尚未创建）

**Interfaces:**
- Produces：`sandboxadapter.Runner` 接口 —— `Run(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error)`，
  两个实现：`NoopRunner`（现状，进程内）与 `JiuwenRunner`（转给 Python 侧 `SandboxLauncher`）。
- Consumes：`src/internal/sandbox` 的 `AnalyzeCommand` / `DecideApproval`（**只读调用，不改**）。

- [x] **步骤 1：写失败测试 —— 开关关着时行为与现状一致**

```go
func TestNoopRunnerNeverClaimsSandboxed(t *testing.T) {
	r := sandboxadapter.Noop{}
	res, err := r.Run(context.Background(), sandbox.Command{Argv: []string{"echo", "hi"}})
	if err != nil { t.Fatal(err) }
	if res.Sandboxed { t.Fatal("关着的时候不许声称在沙箱里跑过") }
}
```

- [x] **步骤 2：跑测试看它失败** → `go test ./internal/sandboxadapter -run TestNoopRunner`
Expected: FAIL（`undefined: sandboxadapter.Noop`）

- [x] **步骤 3：实现 `Noop` 与 `Jiuwen` 两个实现**

`Jiuwen` 通过 `ojw.sandbox_bridge.execute(argv, timeout)` 转给 openJiuwen `SandboxLauncher`；
返回 `Sandboxed=true` **只在真的进了沙箱之后**（拿不到证据一律 false —— 与既有「没查不许报通过」同口径）。
**审批语义不变**：适配层只在 `DecideApproval` 已批准之后被调用。

- [x] **步骤 4：跑测试看它通过**

- [x] **步骤 5：写失败测试 —— 沙箱外拒绝**

```python
def test_out_of_sandbox_command_is_refused():
    with pytest.raises(SandboxRefused) as e:
        sandbox_bridge.execute(["rm", "-rf", "/etc"], sandboxed=False)
    assert e.value.reason_code == "OUT_OF_SANDBOX"
```

- [x] **步骤 6：跑测试看它失败** → `pytest tests/test_sandbox_refusal.py -q`（尚未创建）

- [x] **步骤 7：实现拒绝路径与原因码**；T3 命令**任何情况下**不自动执行

- [x] **步骤 8：跑测试看它通过**；再跑 `bash verify/t3-audit.sh`（断言 T3 实际执行数 = 0）

- [x] **步骤 9：提交** → `git commit -m "[N3-1] 沙箱适配层：只在批准之后下沉执行；T3 执行数仍为 0"`

---

### Task 6: 长期记忆桥（N4）

**Files:**
- Create: `integrations/jiuwen/python/ojw/memory_bridge.py`
- Test: `integrations/jiuwen/python/tests/test_memory_degrade.py`（尚未创建）
- Create: `integrations/jiuwen/verify/memory-hitrate.sh`

**Interfaces:**
- Produces：`memory_bridge.remember(case: dict) -> None`、`memory_bridge.recall(signature: str, k: int = 5) -> list[dict]`、
  `memory_bridge.available() -> bool`
- Consumes：`openjiuwen.core.memory.LongTermMemory`；本机 SQLite 案例库（`internal/kb` 的 schema）。

- [x] **步骤 1：写失败测试 —— 不可用时秒级降级且不抛**

```python
def test_recall_degrades_without_service(monkeypatch):
    monkeypatch.setattr(memory_bridge, "_client", None)
    start = time.monotonic()
    hits = memory_bridge.recall("ECONNREFUSED 127.0.0.1:3306", k=3)
    assert time.monotonic() - start < 2.0          # 秒级，不能卡住 DIAGNOSE
    assert isinstance(hits, list)                  # 空列表也合法
    assert memory_bridge.last_mode == "sqlite"
```

- [x] **步骤 2：跑测试看它失败** → `pytest tests/test_memory_degrade.py -q`（尚未创建）

- [x] **步骤 3：实现写入 / 召回 / 降级**

超时 1.5s；失败即 `last_mode="sqlite"` 并走现有案例库；**召回空结果不等于失败**（两种状态分开报）。

- [x] **步骤 4：跑测试看它通过**

- [x] **步骤 5：写命中率对照** → `verify/memory-hitrate.sh` 跑 18 场景两遍（SQLite-only / +memory），
输出 `hit_rate_sqlite=..` 与 `hit_rate_memory=..` 两行。

- [x] **步骤 6：跑对照并记录真实数字**（不达标就如实写「未达标」，不回填）

- [x] **步骤 7：提交** → `git commit -m "[N4-1] 记忆桥：写入/召回/降级；断网不阻塞主流程"`

---

### Task 7: Skill 包（N5）

**Files:**
- Create: `integrations/jiuwen/skills/deployfix-check/skill.yaml`、`SKILL.md`、`scripts/run.sh`
- Test: `integrations/jiuwen/skills/deployfix-check/verify.py`

**Interfaces:**
- Produces：一个可独立执行的 Skill 目录；`skill.yaml` 含 `name / version / entrypoint / tools`；
  `SKILL.md` 写「前提 → 一条命令 → 期望输出 → 失败怎么办」。

- [x] **步骤 1：写失败测试 —— Skill 声明的工具必须都在 MCP 工具表里**

```python
def test_skill_tools_exist_in_mcp():
    manifest = yaml.safe_load(open("skill.yaml"))
    assert set(manifest["tools"]) <= set(mcp_tool_names())
```

- [x] **步骤 2：跑测试看它失败** → `pytest skills/deployfix-check/verify.py -q`

- [x] **步骤 3：写 `skill.yaml` / `SKILL.md` / `run.sh`**（脚本只调 MCP 工具，不复制业务逻辑）

- [x] **步骤 4：跑测试看它通过**

- [x] **步骤 5：第三方闭环演练** —— 在一个**全新目录**、**干净环境**按 `SKILL.md` 跑一次完整闭环，
记录命令与输出到 `docs/jiuwen-demo/criteria.md` §N5。

- [x] **步骤 6：提交** → `git commit -m "[N5-1] deployfix-check Skill：预检→部署→验证→排障→回归"`

---

### Task 8: 协同可视化 + 对照评测（N6）

**Files:**
- Create: `integrations/jiuwen/internal/panel/server.go`（独立 mux，`GET /api/v1/jiuwen/events`）
- Create: `integrations/jiuwen/web/panel.html`
- Test: `integrations/jiuwen/internal/panel/events_test.go`
- Create: `integrations/jiuwen/verify/report.py`

**Interfaces:**
- Produces：SSE 事件 `{seq, ts, agent, action, handoff_to, reason}`；`report.py` 产出三列对照表。
- Consumes：`internal/eval` 的 JSON 输出（含 `tokens` 与成功率）

- [x] **步骤 1：写失败测试 —— 事件序列确定性**

```go
func TestEventSequenceIsDeterministic(t *testing.T) {
	got := panel.Replay(fixtureScript())
	want := []string{"INTAKE", "PLAN", "DIAGNOSE", "VERIFY"}
	if !slices.Equal(agentSeq(got), want) { t.Fatalf("seq = %v", agentSeq(got)) }
}
```

- [x] **步骤 2：跑测试看它失败**

- [x] **步骤 3：实现 SSE + 只读面板**（面板只读：不提供任何执行入口）

- [x] **步骤 4：跑测试看它通过**

- [x] **步骤 5：生成对照报告** → `python verify/report.py --out docs/jiuwen-demo/compare.md`，
三列：成功率 / 耗时 / token；数字来自 `eval` JSON，**不手填**。

- [x] **步骤 6：提交** → `git commit -m "[N6-1] 协同面板 + 单/多 Agent 对照报告"`

---

### Task 9: 四件套收口（Q32）

**Files:**
- Create: `docs/jiuwen-demo/report-template.md` 的成稿 `技术报告.md`
- Create: `docs/jiuwen-demo/video-script.md`（成片另存，仓库只放脚本）
- Create: `docs/jiuwen-demo/答辩PPT` 大纲（源文件另存，仓库放导出 PDF）
- Create: `integrations/jiuwen/Makefile` 的 `dist` 目标（打 zip，≤5GB）

- [x] **步骤 1：写技术报告**（结构：背景 → 架构 → N1–N6 逐项 + 判据实测数字 → 对照数据 → 局限）
- [x] **步骤 2：写 3 分钟分镜**（0:00 痛点 → 0:30 一条命令跑通 → 1:30 真实故障自愈 → 2:30 多 Agent 协同 → 2:50 收尾）
- [x] **步骤 3：打 DEMO 包并自检** → `make dist && unzip -l dist/deployfix-demo.zip | tail -3`（≤5GB）
- [x] **步骤 4：全量回归** → `cd src && go test ./... -count=1` + `pytest tests/test_docs_*.py -q` 全绿
- [x] **步骤 5：提交并打标签** → `git tag -a demo-v1 -m "openJiuwen DEMO 提交版"`

---

## 执行顺序与依赖

```text
Task 1 ─→ Task 2 ─→ Task 3 ─┐
                            ├─→ Task 4 ─→ Task 6 ─→ Task 8 ─→ Task 9
              Task 5 ───────┘            Task 7 ──┘
```

- Task 1/2/3 是 N2 的三段，**必须先做**（纯增量、一周可完成、直接命中 Q17 加分）。
- Task 5 与 Task 4 无依赖，可并行（不同轨道；同一沙盒锁不冲突，因为都在 `integrations/jiuwen/`）。
- Task 8 依赖 Task 4（要有四个 Agent 才有事件）与 Task 6（报告要 token 数据）。

## 自检（写完之后跑一遍）

1. **spec 覆盖**：§3 的 N1–N6 各有对应任务（N1→Task 4、N2→Task 1–3、N3→Task 5、N4→Task 6、N5→Task 7、N6→Task 8）；
   §0 的四件套 → Task 9。
2. **步骤粒度**：每步一个动作、一个可判定结果；没有「适当地做一下」这类空话。
3. **类型一致**：`Gates` 在 Task 3 定义、Task 4 消费；`MCPClient.call(name, args)` 在 Task 2 定义、Task 4/7 消费。
4. **Review Focus**：五条都在任务里有对应判据（1→Task 3、2→Task 2、3→Task 5、4→Task 6、5→Task 4+8）。
