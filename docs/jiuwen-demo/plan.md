# openJiuwen 集成开发记录

> 状态：**内容核对到 v0.56.176**
>
> 本文记录 openJiuwen 集成各功能的开发目标、接口、验证方法和已完成的实施项。
> 当前设计以[设计规范](spec.md)为准，验收方法见[验证规范](criteria.md)。

## 1. 集成目标

集成把 DeployFix 的部署排障能力组织为多 Agent 工作流，覆盖 Agent 装配、
MCP 工具服务、隔离执行、长期记忆、部署检查 Skill 和运行事件流。

涉及的 openJiuwen 组件包括 `ReActAgent`、工具能力管理、MCP stdio 通道、
长期记忆和沙箱启动器。MCP Server 复用 DeployFix 已注册的工具，不在
适配层复制工具逻辑。

## 2. 技术栈

| 组件 | 版本或用途 |
|---|---|
| Go | 1.22 或更高版本 |
| Python | 3.11 至 3.13 |
| openJiuwen | `openjiuwen==0.1.21` |
| MCP | JSON-RPC over stdio |
| SQLite | 长期记忆不可用时的本地配置与降级数据 |
| pytest / `go test` | Python 与 Go 自动化验证 |

## 3. 全局约束

- 集成代码位于 `integrations/jiuwen/`；
- 工具名和 JSON Schema 使用 DeployFix 工具注册表提供的定义；
- 多 Agent 默认启用；
- MCP 写操作、沙箱和长期记忆使用独立开关，默认关闭；
- 工具审批、T3 拒绝、审计和快照回滚逻辑保持原实现；
- 文档命令和数据应可由代码或检查结果复核。

## 4. 设计审查重点

1. openJiuwen 未安装或导入失败时，MCP Server 仍能启动，调用方获得明确的
   不可用原因。
2. 进程内调用与 MCP 调用使用同一工具注册表，结果内容和状态保持一致。
3. 沙箱适配层不改变审批决策；T3 命令始终进入人工审批流程。
4. 长期记忆服务不可达时，在有限超时内降级到本地后端，不阻塞主流程。
5. 多 Agent 的对比结论必须包含原始样本、耗时和 token，不以单轮结果推断
   长期稳定性。

---

## 5. MCP Server 与工具快照

**涉及文件：**
- Create: `integrations/jiuwen/go.mod`、`integrations/jiuwen/cmd/deployfix-mcp/main.go`
- Create: `integrations/jiuwen/internal/mcp/frame.go`、`server.go`
- Create: `integrations/jiuwen/internal/export/snapshot.go`
- Test: `integrations/jiuwen/internal/mcp/frame_test.go`、`server_test.go`

**接口：**
- Consumes：`tools.DefaultRegistry()` 的 `Names() []string` / `Get(name) (ToolSpec, bool)` / `Schemas() []any`；
  `ToolSpec.Schema() *pyjson.Object`（DeployFix 工具层）。
- Produces：
  - `export.Snapshot(reg *tools.ToolRegistry) []export.Tool`，`type Tool struct { Name string; Description string; Schema []byte }`
  - `mcp.Serve(r io.Reader, w io.Writer, reg *tools.ToolRegistry) error`（stdio NDJSON JSON-RPC）
  - CLI：`deployfix-mcp --stdio`（默认）、`--dump-schemas`（打印 14 条 schema 的 NDJSON）、`--version`

- [x] **步骤 1：编写帧编解码测试**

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

- [x] **步骤 2：实现帧编解码**

`ReadFrame(r *bufio.Reader) ([]byte, error)`：读到 `\n` 为止，**空行跳过**，EOF 前无 `\n` ⇒
返回含「半帧」的错误；单帧上限 8 MiB（与引擎协议同口径，常量 `MaxFrameBytes = 8 << 20`）。
`WriteFrame(w io.Writer, v any) error`：`json.Marshal` 后**校验不含裸换行**（含 U+2028/2029），
再一次性写入并补 `\n`。

- [x] **步骤 3：执行测试**

Run: `cd integrations/jiuwen && go test ./internal/mcp`
- [x] **步骤 4：验证 `tools/list` 与工具注册表**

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

- [x] **步骤 5：实现 `tools/list` 与 `--dump-schemas`**

`server.go`：`Handle(reg, req) Response` 处理 `tools/list`（按注册顺序）与 `initialize`
（返回 `protocolVersion: "2025-06-18"`）。`--dump-schemas` 逐条输出 `{"name":..,"description":..,"inputSchema":..}`。

- [x] **步骤 6：执行测试**：`go test ./internal/mcp`

---

## 6. 工具调用一致性

**涉及文件：**
- Modify: `integrations/jiuwen/internal/mcp/server.go`
- Test: `integrations/jiuwen/internal/mcp/call_test.go`
- Create: `integrations/jiuwen/verify/parity.sh`

**接口：**
- Consumes：`tools.ToolRegistry.Execute(...)`（DeployFix 的统一工具执行入口）
- Produces：`mcp.CallTool(reg, name, args *pyjson.Object, ctx *tools.ToolContext) tools.ToolResult`，
  并把结果折成 MCP 的 `content: [{type:"text", text: ...}]` + `isError`

- [x] **步骤 1：覆盖未知工具与执行异常**

```go
func TestCallUnknownToolIsErrorNotCrash(t *testing.T) {
	resp := mcp.Handle(t, tools.DefaultRegistry(), `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"nope","arguments":{}}}`)
	if resp.Error != nil { t.Fatalf("unknown tool must be a tool error, not a protocol error: %+v", resp.Error) }
	if !resp.Result.IsError { t.Fatal("want isError=true") }
	if !strings.Contains(resp.Result.Content[0].Text, "nope") { t.Fatalf("text = %q", resp.Result.Content[0].Text) }
}
```

- [x] **步骤 2：实现 `tools/call`**

内部**直接调** `reg.Execute`（不复制业务逻辑）；`ToolResult.Output` 进 `content[0].text`，
`Data` 走 `structuredContent`；`OK=false` ⇒ `isError: true`。参数非法 ⇒ `-32602`。

- [x] **步骤 3：执行测试**：`go test ./internal/mcp`

- [x] **步骤 4：验证进程内与 MCP 调用结果一致**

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

- [x] **步骤 5：将 `Data` 保序序列化后放入 `structuredContent`**

`parity.sh` 对 18 个场景各跑一次「进程内」与「MCP」，`sha256` 比对后打印 `parity=OK|FAIL` 与差异行。

- [x] **步骤 6：运行 `go test ./internal/mcp` 和 `bash verify/parity.sh`**

---

## 7. 功能开关与导入降级

**涉及文件：**
- Create: `integrations/jiuwen/internal/export/gate.go`（读 `DEPLOYFIX_JIUWEN_*`）
- Test: `integrations/jiuwen/internal/export/gate_test.go`
- Test: `integrations/jiuwen/python/tests/test_no_jiuwen.py`

**接口：**
- Produces：`export.Gates() Gates`，`type Gates struct { MCP, Agents, Sandbox, Memory bool }`

- [x] **步骤 1：验证功能开关默认值**

```go
func TestAgentsEnabledByDefault(t *testing.T) {
	g := export.GatesFrom(func(string) string { return "" })
	if !g.Agents { t.Fatalf("多 Agent 应默认启用: %+v", g) }
}
```

- [x] **步骤 2：实现 `GatesFrom(getenv func(string) string) Gates`**

各开关只接受显式的 `"1" / "true" / "yes"`。多 Agent 在 `assembly.enabled`
中按未设置即启用的规则处理，显式关闭值为 `"0" / "false" / "no" / "off"`。

- [x] **步骤 3：执行 Go 测试**

- [x] **步骤 4：验证 openJiuwen 不可用时导入 `ojw` 模块不抛异常**

---

## 8. 多 Agent 编排

**涉及文件：**
- Create: `integrations/jiuwen/python/pyproject.toml`
- Create: `integrations/jiuwen/python/ojw/agents/__init__.py`、`intake_scout.py`、`dependency_planner.py`、
  `diagnoser.py`、`verifier.py`、`orchestrator.py`、`allowlist.py`
- Create: `integrations/jiuwen/python/ojw/mcp_client.py`
- Test: `integrations/jiuwen/python/tests/test_allowlist.py`、
  `test_orchestrator_flow.py`

**接口：**
- Produces：
  - `allowlist.ALLOWLISTS: dict[str, frozenset[str]]`（四个 Agent 的独立工具白名单）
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

- [x] **步骤 2：实现白名单与导出**

四张表**逐字**照 spec §3；`export_json` 输出 `{"IntakeScout": [...], ...}`（键序固定）。

- [x] **步骤 3：执行白名单测试**

- [x] **步骤 4：覆盖编排顺序与交棒理由**

```python
def test_orchestrator_visits_states_in_order(monkeypatch):
    result = run_with_fake_agents(["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"])
    assert result.states == ["INTAKE", "PLAN", "DIAGNOSE", "VERIFY"]
    assert all(step.handoff_reason for step in result.steps)   # 每次交棒必须给理由
```

- [x] **步骤 5：实现四阶段 Agent 与工作流编排**

每个 Agent：`AgentCard(name=..., description=...)` + `ReActAgent(card)` + `configure(ReActAgentConfig(...))`；
工具通过 `AbilityManager` 只挂白名单里的子集；`WorkflowAgent` 串 `INTAKE → PLAN → DIAGNOSE → VERIFY`。

- [x] **步骤 6：运行 Python 测试**

---
## 9. 沙箱执行

**涉及文件：**
- Create: `integrations/jiuwen/internal/sandboxadapter/adapter.go`、`noop.go`
- Test: `integrations/jiuwen/internal/sandboxadapter/adapter_test.go`
- Create: `integrations/jiuwen/python/ojw/sandbox_bridge.py`
- Test: `integrations/jiuwen/python/tests/test_sandbox_refusal.py`

**接口：**
- Produces：`sandboxadapter.Runner` 接口 —— `Run(ctx context.Context, cmd sandbox.Command) (sandbox.Result, error)`，
  两个实现：`NoopRunner`（现状，进程内）与 `JiuwenRunner`（转给 Python 侧 `SandboxLauncher`）。
- Consumes：DeployFix 的 `AnalyzeCommand` / `DecideApproval`（**只读调用，不改**）。

- [x] **步骤 1：写失败测试 —— 开关关着时行为与现状一致**

```go
func TestNoopRunnerNeverClaimsSandboxed(t *testing.T) {
	r := sandboxadapter.Noop{}
	res, err := r.Run(context.Background(), sandbox.Command{Argv: []string{"echo", "hi"}})
	if err != nil { t.Fatal(err) }
	if res.Sandboxed { t.Fatal("关着的时候不许声称在沙箱里跑过") }
}
```

- [x] **步骤 2：实现 `Noop` 与 `Jiuwen` 执行适配器**

`Jiuwen` 通过 `ojw.sandbox_bridge.execute(argv, timeout)` 转给 openJiuwen `SandboxLauncher`；
返回 `Sandboxed=true` **只在真的进了沙箱之后**（拿不到证据一律 false —— 与既有「没查不许报通过」同口径）。
**审批语义不变**：适配层只在 `DecideApproval` 已批准之后被调用。

- [x] **步骤 3：执行适配器测试**

- [x] **步骤 4：验证沙箱外拒绝路径**

```python
def test_out_of_sandbox_command_is_refused():
    with pytest.raises(SandboxRefused) as e:
        sandbox_bridge.execute(["rm", "-rf", "/etc"], sandboxed=False)
    assert e.value.reason_code == "OUT_OF_SANDBOX"
```

- [x] **步骤 5：实现拒绝路径与原因码**；T3 命令始终进入人工审批

- [x] **步骤 6：执行沙箱测试和 T3 审批审计**

---

## 10. 长期记忆

**涉及文件：**
- Create: `integrations/jiuwen/python/ojw/memory_bridge.py`
- Test: `integrations/jiuwen/python/tests/test_memory_degrade.py`
- Create: `integrations/jiuwen/verify/memory-hitrate.sh`

**接口：**
- Produces：`memory_bridge.remember(case: dict) -> None`、`memory_bridge.recall(signature: str, k: int = 5) -> list[dict]`、
  `memory_bridge.available() -> bool`
- Consumes：`openjiuwen.core.memory.LongTermMemory`；本机 SQLite 案例库（`internal/kb` 的 schema）。

- [x] **步骤 1：验证服务不可用时快速降级**

```python
def test_recall_degrades_without_service(monkeypatch):
    monkeypatch.setattr(memory_bridge, "_client", None)
    start = time.monotonic()
    hits = memory_bridge.recall("ECONNREFUSED 127.0.0.1:3306", k=3)
    assert time.monotonic() - start < 2.0          # 秒级，不能卡住 DIAGNOSE
    assert isinstance(hits, list)                  # 空列表也合法
    assert memory_bridge.last_mode == "sqlite"
```

- [x] **步骤 2：实现写入、召回和降级**

超时 1.5s；失败即 `last_mode="sqlite"` 并走现有案例库；**召回空结果不等于失败**（两种状态分开报）。

- [x] **步骤 3：执行记忆测试**

- [x] **步骤 4：使用 `verify/memory-hitrate.sh` 对照 SQLite 和长期记忆召回结果**

---

## 11. 部署检查 Skill

**涉及文件：**
- Create: `integrations/jiuwen/skills/deployfix-check/skill.yaml`、`SKILL.md`、`scripts/run.sh`
- Test: `integrations/jiuwen/skills/deployfix-check/verify.py`

**接口：**
- Produces：一个可独立执行的 Skill 目录；`skill.yaml` 含 `name / version / entrypoint / tools`；
  `SKILL.md` 写「前提 → 一条命令 → 期望输出 → 失败怎么办」。

- [x] **步骤 1：验证 Skill 声明的工具均在 MCP 工具清单中**

```python
def test_skill_tools_exist_in_mcp():
    manifest = yaml.safe_load(open("skill.yaml"))
    assert set(manifest["tools"]) <= set(mcp_tool_names())
```

- [x] **步骤 2：编写 `skill.yaml`、`SKILL.md` 和 `run.sh`**

- [x] **步骤 3：执行 Skill 验证**

- [ ] **步骤 4：在独立环境中执行完整闭环**

现有运行记录尚未在全新环境完成成功闭环。后续命令与输出应记录到
[`criteria.md`](criteria.md)。

---

## 12. 运行事件与对照评估

**涉及文件：**
- Create: `integrations/jiuwen/internal/panel/server.go`（独立 mux，`GET /api/v1/jiuwen/events`）
- Create: `integrations/jiuwen/internal/panel/web/panel.html`
- Test: `integrations/jiuwen/internal/panel/events_test.go`
- Create: `integrations/jiuwen/verify/report.py`

**接口：**
- Produces：SSE 事件 `{seq, ts, agent, action, handoff_to, reason}`；`report.py` 产出三列对照表。
- Consumes：`internal/eval` 的 JSON 输出（含 `tokens` 与成功率）

- [x] **步骤 1：验证事件序列的确定性**

```go
func TestEventSequenceIsDeterministic(t *testing.T) {
	got := panel.Replay(fixtureScript())
	want := []string{"INTAKE", "PLAN", "DIAGNOSE", "VERIFY"}
	if !slices.Equal(agentSeq(got), want) { t.Fatalf("seq = %v", agentSeq(got)) }
}
```

- [x] **步骤 2：实现 SSE 与只读面板**

- [x] **步骤 3：执行面板测试**

- [x] **步骤 4：使用评估数据生成成功率、耗时和 token 对照报告**

---

## 13. 交付材料

**涉及文件：**
- Create: `docs/jiuwen-demo/report-template.md` 的成稿 `技术报告.md`
- Create: `docs/jiuwen-demo/video-script.md`（成片另存，仓库只放脚本）
- Create: `docs/jiuwen-demo/答辩PPT大纲.md`
- Create: `integrations/jiuwen/Makefile` 的 `dist` 目标

- [x] **步骤 1：编写技术报告**
- [x] **步骤 2：编写演示脚本和技术汇报提纲**
- [x] **步骤 3：生成 DEMO 分发包并核对产物**
- [x] **步骤 4：执行文档和组件回归检查**

---

## 14. 实施顺序

```text
MCP 服务 ─→ 工具调用一致性 ─→ 功能开关 ─┐
                                      ├─→ 多 Agent ─→ 记忆 ─→ 事件与评估 ─→ 交付
              沙箱执行 ───────────────┘            Skill ──┘
```

MCP 服务和工具调用是所有上层能力的基础。沙箱执行与多 Agent 装配相互独立。
事件与对照报告需要 Agent 编排和 token 统计均已可用。

## 15. 文档复核

1. 设计、行为和验证条目应能追溯到[设计规范](spec.md)和[验证规范](criteria.md)；
2. 功能开关默认值应与 `ojw.agents` 和 Go 导出层代码一致；
3. 接口名称应同时核对 Go 与 Python 源码；
4. 尚未完成的外部服务闭环应标记待执行，不得以单元测试代替。
