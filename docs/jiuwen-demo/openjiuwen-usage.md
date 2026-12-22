# deployfix 新改版里的 openJiuwen：用在哪、怎么自证

> 状态：**内容核对到 v0.56.176**（首次落地 2026-12-15，v0.56.176 分叉；本页每个数字都由 `verify/collect-metrics.sh` 或正文命令现算）

## 0. 一句话回答

不是「`pip install openjiuwen` 之后在旁边写了个 demo」，而是**四个接入点各自把一条执行链交给了上游的对象**：
装配交给 `ReActAgent` + `AbilityManager`（白名单不再是我们的 if 判断），工具面交给 stdio MCP 由上游独立发现，
命令执行交给 `SysOperationCard` + `PreDeployLauncherConfig` 真落到容器里，长期记忆交给 `LongTermMemory` + chroma。

每条都配一条**别人也能跑出来**的命令（§3）。三档证据强度，评委问哪一档都能答：

| 档 | 问的是什么 | 拿什么答 |
|---|---|---|
| 代码层 | 你真调了它的 API 吗，还是只 import 了一下 | §1 的导入清单（AST 数出来的，25 条语句 / 31 个名字 / 17 模块 / 25 符号） |
| 运行层 | 它真的在调度你的东西吗 | §3 的四条命令：白名单逐 Agent 对得上、命令真在容器里跑、记忆真写进 chroma |
| 判据层 | 你怎么证明不是自说自话 | 判据挂在**上游对象的状态**上（工具面读 `ability_manager`、沙箱证据读容器内 `hostname`），见 §2 |

## 1. 用到的上游模块（AST 统计，可复现）

`integrations/jiuwen` 下（不含 `.venv`）共 **25 条** `openjiuwen` 导入语句、**31 个**被导入的名字。
两者分开报，是因为按 `grep -c` 数语句和按 AST 数名字会得到两个数：语句是生产 **19** / `verify/` **3** / `tests/` **3**，
名字是生产 **25** / `verify/` **3** / `tests/` **3**（`memory_backend.py` 有一条 `from ...schema.config import (...)` 一次导三个名字）。
合计覆盖 **17 个模块**、**25 个不重复符号**（2026-12-15 用 AST 复核）。按接入点分组：

| 接入点 | 上游模块 | 符号 | 落在哪（生产代码） |
|---|---|---|---|
| **N1 装配** | `core.single_agent` | `AgentCard` `ReActAgent` `ReActAgentConfig` | `python/ojw/agents/assembly.py:215` `:259` |
| | `core.foundation.tool` | `McpServerConfig` | `python/ojw/agents/assembly.py:143` |
| **N2 互通** | `core.runner` | `Runner`（`resource_mgr.add_mcp_server` / `run_agent`） | `verify/agents-e2e.py:47` `:58` `:76`、`verify/run-eval-agents.py:80` `:131` `:165-172` |
| **N3 沙箱** | `extensions.sys_operation.sandbox` | （副作用导入：注册 provider） | `python/ojw/sandbox_bridge.py:244` |
| | `core.runner` | `Runner`（`resource_mgr.add_sys_operation`） | `python/ojw/sandbox_bridge.py:251` `:282` |
| | `core.sys_operation` | `OperationMode` `SandboxGatewayConfig` `SysOperationCard` | `python/ojw/sandbox_bridge.py:252` |
| | `core.sys_operation.config` | `SandboxIsolationConfig` `PreDeployLauncherConfig` `ContainerScope` | `python/ojw/sandbox_bridge.py:257` |
| **N4 记忆** | `core.memory` | `LongTermMemory` `MemoryEngineConfig` `MemoryScopeConfig` `AgentMemoryConfig` | `python/ojw/memory_backend.py:95` `:246` `:316` `:356` |
| | `core.foundation.store` | `create_vector_store` `DefaultDbStore` `InMemoryKVStore` `EmbeddingConfig` | `python/ojw/memory_backend.py:312`–`:329` |
| | `core.retrieval.embedding` | `APIEmbedding` | `python/ojw/memory_backend.py:317` |
| | `core.foundation.llm.schema` | `ModelClientConfig` `ModelRequestConfig` `UserMessage` | `python/ojw/memory_backend.py:247` `:312` |
| 自身可用性 | `openjiuwen` | （只探导入） | `python/ojw/__init__.py:21` |

一句话概括这四行：**我们在上游的对象上挂自己的业务，而不是在上游旁边再写一套**。
唯一的例外是 `openjiuwen.extensions.sys_operation.sandbox` —— 那行导入只能写，不能少（原因见 §2.3）。

## 2. 四个接入点：各把什么交给了上游

### 2.1 N1 装配：白名单挂在每个 Agent 自己的 `AbilityManager` 上

`assembly.build()` 逐个名字走四步（`assembly.py:264-267`）：

```python
card  = AgentCard(name=name, description=_description_for(name))
agent = ReActAgent(card)
agent.configure(model_config(getenv))          # ReActAgentConfig(max_iterations=6, on_max_iterations="final_answer")
attach_allowlist(agent, server, name)          # ability_manager.add(server) → set_mcp_tool_allowlist(server, allowed)
```

关键在最后一行（`assembly.py:241-242`）：白名单**不是我们的 if 判断**，是 `AbilityManager` 的状态。
所以判据可以问上游一句话就得到答案 —— 四张表是不是真的生效，读 `agent.ability_manager.list_tool_info()` 即可，
不需要相信我们的日志。2026-12-15 真机实测（`.venv-ojw`，`DEPLOYFIX_API_KEY` 随便给个非空值即可，见 §4 第 4 条）：

```
agent=IntakeScout        n=5 exact=True tools=env_info,env_plan,list_dir,read_file,search
agent=DependencyPlanner  n=4 exact=True tools=env_plan,logs_fetch,service_events,wait_service_ready
agent=Diagnoser          n=6 exact=True tools=exec_command,fs_patch,http_probe,kb_search,known_issue_lookup,logs_fetch
agent=Verifier           n=4 exact=True tools=http_probe,service_events,verify_probe,wait_service_ready
```

`exact=True` 的含义是：上游报的工具面 **恰好等于** `allowlist.ALLOWLISTS[name]`，不多一个不少一个。
这条同时证明了两件事 —— 装配真的发生了（`n` 不为 0），且**隔离是真的**（Diagnoser 有 `exec_command`，IntakeScout 没有）。

### 2.2 N2 互通：工具面的权威在 `internal/tools`，不在 MCP 层

`deployfix-mcp` 的 handler 内部就是 `ToolRegistry.Execute`，不重写业务 —— 所以「进程内 / MCP 两条路径逐字节一致」
是**结构性成立**而不是测出来的巧合（N2-b：`parity=OK`）。上游那一侧看到的是 14 条工具：

```
$ cd integrations/jiuwen && go run ./cmd/deployfix-mcp --list-names | wc -l
14
```

判据也不是「我们能连上」，而是「**上游的 Agent 独立发现并调用**」：`verify/agents-e2e.py:58` 把 server 交给
`Runner.resource_mgr.add_mcp_server(...)`，`:76` 再 `Runner.run_agent(agent, {...})` 让模型自己挑工具。

### 2.3 N3 沙箱：真正跑命令的是 AIO 容器，不是本机进程

这是四个接入点里唯一**曾经判断错、后来被真机推翻**的一条，值得完整讲。

上游 0.1.21 的沙箱是 `SysOperationCard(mode=OperationMode.SANDBOX, gateway_config=...)` 这套对象模型：
`sandbox_bridge.py:266-286` 建卡 → `Runner.resource_mgr.add_sys_operation(card)` → `get_sys_operation(card.id)`，
执行走 `sysop.shell().execute_cmd(command=...)`（`:332`）。配置里 `PreDeployLauncherConfig(base_url=..., sandbox_type="aio")`
的含义是**连一个已经在跑的服务**，不是拉起一个进程。

两处必须如实交代的坑：

1. **provider 不在 `openjiuwen` 里，在 `openjiuwen.extensions` 里，而且要显式导入**（`sandbox_bridge.py:244`）。
   只 `import openjiuwen` 时 `SandboxRegistry._operations` 是空的，`execute_cmd()` 会报
   `[199007] ... reason: Sandbox type 'aio' does not support operation 'shell'` —— 看着像「aio 不支持 shell」，
   其实是 provider 根本没注册。这一行导入删掉不会报错，只会让整个接入点静默失效。
2. **「能构造出对象」不等于可用**。服务没起的时候 `SysOperationCard` 照样建得出来，第一次执行才失败。
   所以判据必须是**一次真往返**（`sandbox_bridge.py:348 probe()`），而不是 `is not None`。

真机证据（2026-12-15，容器 `deployfix-aio` = `ghcr.io/agent-infra/sandbox:1.0.0.121`，`Up (healthy)`）：

```
$ python -m ojw.sandbox_bridge --exec hostname      # 应返回容器 id，而非宿主主机名
sandbox_exec=OK exit=0 sandboxed=True
cca16e0ddc8a                                        # = 容器 id 前缀
$ python -m ojw.sandbox_bridge --exec pwd
/home/gem                                            # 不是 D:\deployfix-jiuwen
```

`sandboxed=True` 只在**真的进了沙箱**之后才置位（Go 侧 `adapter.go:57` 甚至用注释钉死了「进程内执行**不许**标 true」），
所以这一个布尔值就是「没有偷偷退回进程内」的直接证据。反向的那一半（沙箱不可用 ⇒ 拒绝）也有取证：
服务没起时探针打 `sandbox_probe=FAIL detail=... [WinError 10061] 由于目标计算机积极拒绝，无法连接。`，
**失败而不是降级**。

### 2.4 N4 记忆：`LongTermMemory` + chroma，而不是自己写个 JSON 文件

`memory_backend._configure()`（`memory_backend.py:304-360`）把四样东西注册进上游记忆引擎：

```python
vector    = create_vector_store("chroma", persist_directory=str(home / "chroma"))
engine    = create_async_engine("sqlite+aiosqlite:///" + ... / "memory.db")
embedding = APIEmbedding(config=EmbeddingConfig(model_name=..., base_url=..., api_key=...))
memory.register_store(kv_store=InMemoryKVStore(), vector_store=vector,
                      db_store=DefaultDbStore(engine), embedding_model=embedding)
memory.set_config(MemoryEngineConfig(default_model_cfg=..., default_model_client_cfg=...))
memory.set_scope_config(DEFAULT_SCOPE, MemoryScopeConfig(model_cfg=..., model_client_cfg=..., embedding_cfg=...))
```

召回是 `memory.search_user_mem(query, k, user_id=..., scope_id=...)`（`:129`），沉淀是 `memory.add_messages(...)`（`:162`）。
这一层踩出来的教训最能说明「真接了而不是假装接了」：两个入口都是 coroutine，同步调用拿到的是 coroutine 对象 ——
`list(coroutine or [])` 抛 `TypeError` 被吞掉 ⇒ 召回永远为空；`remember` 不检查返回值 ⇒ **假绿**。
所以 `memory_backend` 里有一个常驻事件循环（`:181 _loop()`）专门跑这些 coroutine，理由写在 `:184-193`：
openJiuwen 的 HTTP 客户端、chroma 客户端、sqlalchemy 引擎都绑在创建它们的那个 loop 上。

判据分两档，都在 [criteria.md](criteria.md) 里：离线夹具口径 `sqlite=1/3` → `memory=2/3`（量的是「记忆层有没有多召回」）；
真模型口径（Mistral `mistral-small-latest` + `mistral-embed`）`written=3/3`、`hit_rate_real=2/3`。

## 3. 四条命令，自己跑一遍

前置：`openjiuwen==0.1.21`（`integrations/jiuwen/python/pyproject.toml:10`）+ 一个 AIO 沙箱容器（§2.3）。
容器只服务 N3，其余三条不需要它。

| 想看什么 | 命令 | 期望 |
|---|---|---|
| 装配真的发生且隔离真的成立 | `python verify/agents-e2e.py --project examples/failing-compose` | 四行 `agent_tools=OK` + 四行 `agent_run=OK` + `agents_e2e=PASS`（无 Key 打 SKIP，**不算通过**） |
| 沙箱真在容器里跑 | `python -m ojw.sandbox_bridge --exec hostname` | `sandbox_exec=OK exit=0 sandboxed=True` + 容器 id 前缀 |
| 沙箱不可用就拒绝 | 停掉容器再跑 `--probe` | `sandbox_probe=FAIL`，**不退回进程内** |
| 降级不静默 | `pytest tests/test_no_jiuwen.py` | 3 passed：把 `openjiuwen` 置 None 后编排仍能跑、`jiuwen_available()` 如实返回 False |

工作目录：第 1 行在**仓库根**（`--project` 走 `os.path.abspath`，相对当前目录解析）；
第 2–4 行在 `integrations/jiuwen/python/`（`ojw` 是那里的包）。第 1 行还需要先有
`integrations/jiuwen/bin/deployfix-mcp`（`cd integrations/jiuwen && bash run.sh build`，即 `go build -o bin/deployfix-mcp ./cmd/deployfix-mcp`；
本机实际产物是 `bin/deployfix-mcp.exe`，`assembly.resolve_binary` 会补 `.exe` 并转绝对路径 —— `assembly.py:104-124`）。

历史回归（2026-12-15 16:38，本机）：`pytest -q` → **71 passed**；`go test ./internal/sandboxadapter` → **ok**；
`python verify/doc-guard.py` → **doc_guard_errors=0**。

2026-12-22 在干净候选上用仓库外解释器重跑：Python **145 passed / 3 skipped**
（`bin/deployfix-mcp.exe` 未构建时三个 live 用例跳过）；Go `./...` 通过，文档守卫
**doc_guard_errors=0**。测试解释器和依赖目录均不进源码仓库。

## 4. 诚实边界：没用到什么、上游没给什么

这一节是**主动交代**，不是免责声明 —— 它同时解释了「为什么能说用了 openJiuwen」的边界在哪。

1. **`WorkflowAgent` 已真实接入**（2026-12-22 更正上面的历史记录）：`assembly.build()` 创建
   四个 `ReActAgent`，并用 openJiuwen `WorkflowAgent`、`WorkflowCard` 和分支路由固定连接
   `INTAKE → PLAN → DIAGNOSE → VERIFY`。`orchestrator.py` 仍是独立的轻量编排骨架，
   用于没有框架时验证顺序契约；生产装配走真实的 WorkflowAgent。
2. **`skills/deployfix-check/skill.yaml` 不是 openJiuwen Skill**。0.1.21 的 `openjiuwen/core/` 下没有 skill 模块，
   这份清单是我们自定的（`requires.mcp_server` / `min_tools: 14` / 5 个 stage），N5 判据跑的是它自己的 `run.sh`。
   50 份运行记录中 0 PASS，SkillHub 发布和第三方成功闭环均未完成。
3. **上游不提供沙箱服务本体**。`launchers/` 只有一个 `PreDeploymentLauncher`，它的 `launch()` 全部有效代码是一行
   `return LaunchedSandbox(base_url=config.base_url)` —— 不启动任何进程，只连已经在跑的服务。
   所以复现者必须先 `docker run` 一个 AIO 镜像；这**不是**我们少写了一层。
4. **`assembly.py` 的 docstring 曾写「不需要 LLM 凭据」，与实现不符**（2026-12-15 实测，当天已就地改正）。
   `build()` 前半段（建 Agent、挂白名单）确实不需要，但 `configure_model_client` 在 `api_key` 为空时当场抛
   `ValidationError: [181002] model service config error, reason: api_key is required for provider OpenAI.`。
   即**装配判据在无 Key 机器上跑不起来**，给一个非空假 Key 即可（`tests/test_assembly.py:155` 的注释早已记这件事）。
   现在的 `assembly.py:35-41` 把口径改成「建对象不需要、装配判据需要一个非空 Key」，并说明两条判据为什么分开。
   这条留在这里是因为它是**踩出来的**：docstring 说得比代码宽，是这类 DEMO 最容易出的假绿。

## 5. 数字现算（`bash integrations/jiuwen/verify/collect-metrics.sh`，2026-12-15）

```
describe=demo-v1-24-gc5f593d
commits=530                  tags=291
commits_since_baseline_v0.56.146=96
== openJiuwen 接入规模（新增） ==
jiuwen_go_files=9           jiuwen_py_files=31
jiuwen_tests=21             mcp_tools=14
```

（`describe` / `commits` 会随每次提交变化，这里只是**取数时点**；接入规模那四行才是本文引用的量。）

`jiuwen_py_files=31` 已排除 `.venv`（脚本 `collect-metrics.sh:34-36` 的注释记着为什么：不排除会把 1505 个第三方 `.py`
算成新增）。**本文不抄上一版的数字** —— 重跑脚本以本机输出为准。

## 6. 与其它几份文档的关系

- 判据与实测状态：[criteria.md](criteria.md)（本文只讲「用了什么」，达标与否看它）
- 逐项展开与局限：[技术报告.md](技术报告.md)
- 单 / 多 Agent 对照数字：[compare.md](compare.md)
- 目录索引与三条规矩：[README.md](README.md)
