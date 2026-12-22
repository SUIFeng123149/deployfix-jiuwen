# 妙手（DeployFix）运行流程

> 状态：**内容核对到 v0.56.174**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **这份是主流程一图流**（Mermaid，GitHub 直接渲染）：上半张 = 核心 Agent 闭环，
> 下半张 = 客户端 / 远程 / 部署后管理的现行概述。**改流程先改这里，再改各主题文档。**
> 标签一律加引号（兼容 Mermaid 8.8.x）；图里的 `prepare_project` / `env_plan` 是**概念名**
> （Go 落点见下）。
>
> **维护（改动时看这段）**：图里的数字都是**可复算的**，别凭记忆改 ——
> - 「14 个内置工具」（v0.56.108 起，含 `list_dir`）→ `internal/tools` 的 schema 在 `defaults.go`；
>   逐条契约见 [ops/tool-contract.md](../ops/tool-contract.md)；
> - 「6 探针」→ `internal/checker` 的 6 个类型：`compose_ps` / `http` / `port` / `service` /
>   `k8s_pods` / `helm_releases`（`checker.go` 里的 `F("type", …)`）。
>   ⚠ **别与 `internal/verify` 的策略混为一谈** —— 那是另一族，共 **8 个**：
>   `verify_compose` / `verify_dockerfile` / `verify_script` / `verify_local` /
>   `verify_services` / `verify_systemd` / `verify_k8s` / `verify_helm`
>   （权威清单在 `internal/verify/verify.go` 的包注释里）；
> - 「16 类依赖模板」→ `internal/deps/deps.go` 的 `deriveDepKinds`（`services` 里满足
>   `Dep && Image && Ports` 的那些，实测正好 16 个；`services` 表共 23 个组件，其余 7 个是脚手架）；
> - 概念名 → Go 包：`prepare_project` = `internal/intake`；`env_plan` = `internal/tools` 的 `env_plan`。
> - 下半张的旧快照已归档：[archive/flowchart-legacy.md](../archive/flowchart-legacy.md)。
>
> **可交互配图（架构图工作台）**：[图：运行主流程（工作流图）](../.archify/workflow-runtime-flow-20261014-133419/runtime-flow.html)
> —— 同一份主流程的 standalone HTML 版本，支持暗色主题、路径高亮与导出。

```mermaid
flowchart TD
    Start(["启动: deployfix up / diagnose / web"]) --> Pre(["步骤1 接入 prepare_project"])
    Start --> Doctor(["doctor: LLM 连通性 + Ollama 就绪度 + embedding 体检"])

    Pre --> Detect{"识别部署方式"}
    Detect -->|"compose / dockerfile / script / systemd"| Plan1(["环境指纹 + 健康目标"])
    Detect -->|"helm / k8s"| Plan1
    Detect -->|"local / windows脚本"| Plan1
    Plan1 --> EnvPlan(["步骤2 预检 env_plan: 工具链/运行时/集群缺口提示 + 建议命令序列"])

    EnvPlan --> Agent(["步骤3 Agent 循环: LLM 决策 与 工具执行"])
    EnvPlan -->|"up 失败自动转排障"| Agent

    Agent --> Tools(["工具: read/list_dir/search(offset)/logs(四源) / exec(后台+超时) / fs_patch(删除+唯一匹配) / env_plan / wait_service_ready / service_events / verify / kb / http_probe"])
    Tools --> Approve{"审批四层 + verify T1 通道"}
    Approve -->|"T0 自动"| Exec(["执行: 流式输出 + 审计 + 快照"])
    Approve -->|"T1 首次 / T2 每次"| Ask(["用户确认"]) --> Exec
    Approve -->|"T3 危险: sudo / rm -rf / find 全盘"| Deny(["拒绝(无快照自动预建基线); --yes 不越过 danger 词"]) --> Agent
    Exec --> Guard{"四道护栏 + 预算闸门"}
    Guard -->|"预算闸门: max_iterations 30/托底90 · warn 60% 只发事件 · ask 85% 才询问"| Escalate
    Guard -->|"探索 6/10 · 停滞 3/6"| Escalate
    Guard -->|"写偏航提示 6轮(不终止)"| Verify(["步骤4 验证 verify_probe: 端口(双栈)/HTTP(https回退)/进程/Pod/稳定窗口/EXPOSE深检"])
    Guard -->|"修复尝试硬护栏: 修改后验证失败 3次收口, 超限转人工"| Escalate

    Verify -->|"通过"| Done(["mark_done: 已成功部署并运行, 然后案例沉淀(写级命令+diff+write-through索引), 到达 HARVEST"])
    Verify -->|"失败"| Fix(["排障: 复现到根因到修复, 硬护栏≤3次"]) --> Verify
    Fix -->|"仍失败"| Escalate(["终局判定四标签, 然后 ESCALATE, 然后 resume 续诊"])

    Done --> Support(["步骤5 支撑系统"])
    Escalate --> Support
    Support --> LLM(["网关: DeepSeek 到 Ollama 链(sticky) + 代理/直连回退(trust_env+直连记忆)"])
    Support --> KB(["知识库: kb sync, 然后 签名+向量(doc/query分离)+BM25(trigram)+项目 Issue 检索"])
    Support --> Deps(["依赖编排: deps up 16类模板(mysql/mariadb/pgvector/mssql/oracle/clickhouse/opensearch/qdrant...)"])
    Support --> Check(["回归保护: deployfix check(6探针与验证引擎同源) + CI 模板"])
    Support --> Ops(["运维: status / report / replay / gc(孤儿+防误杀) / rollback(-f+全形态)"])

    Support --> Exit(["步骤6 退出: bg_pids 落盘(pid命名日志可反推) + 会话 GC(ERROR终态可回收)"])
```

## 一句话语义
- `up`（部署托底）与 `diagnose`（排障）是同一 Agent 引擎的两种使命：up 的失败自动进入诊断修复循环；
- 所有写操作受分层审批 + 快照回滚约束；危险操作（sudo / rm -rf / 全盘 find）直接拒绝；`--yes` 不越过 T3；
- **四道护栏 + 一道预算闸门**分管"没动静/原地打转/只改不验/改了验证不过"与"钱花超了"这几种空转，
  全部转人工前给出具体原因。⚠ **口径订正（2026-10-08 按 Go 代码数）**：现行实现里**只有 4 道是护栏**
  （探索 / 写偏航 / 停滞 / 修复尝试，各有 `*Streak` 计数与 warn·stop 两档），
  `budgetGate` **是预算闸门、不是护栏** —— 代码自己的注释把写偏航那道德称为 "护栏 #4"
  （`src/internal/agent/agent.go:462`）。阈值在 `src/internal/config/default_config.toml` 的 `[agent]` 段：
  `max_iterations=30`、`explore_warn_rounds=6`/`explore_stop_rounds=10`、
  `stall_warn_rounds=3`/`stall_stop_rounds=6`、`write_warn_rounds=6`、`fix_attempts_limit=3`、
  `budget_warn_pct=60`（**只发事件绝不阻塞**）/`budget_ask_pct=85`；
  由 `src/internal/agent` 的 `agent.go`（护栏）与 `budget.go`（闸门）执行。
- 知识库、依赖编排、回归保护、运维命令在两端共用。
- ⚠ 图里的"16 类模板""6 探针"是**当时的条数**，本轮**只核了承载它们的包**
  （`internal/deps` / `internal/checker`），没重数条数。

## 第二张：客户端 / 远程 / 部署后管理（现行概述）

上面那张是"引擎怎么把一个项目部署起来"；这一节是"用户怎么用它、以及部署完还能干什么"。
（原来的第二张 Mermaid 图是 v0.56.45 的快照，其中的客户端壳与界面源已被代码推翻，
整段在 [archive/flowchart-legacy.md](../archive/flowchart-legacy.md)。）

| 环节 | 现行事实 | 逐项看哪份 |
|---|---|---|
| 用户拿到的东西 | Setup.exe / .deb / AppImage / zip | [client-packaging.md](../release/client-packaging.md) §2.1（命名标准） |
| 客户端壳 | 起引擎 → 内嵌 WebView2 原生窗口，另有降级档 | [client-shell.md](../release/client-shell.md) |
| 界面 | 单文件 `index.html`；`VIEWS` + `showView` 是唯一可见性入口 | 界面源在 Go 侧（见 [client-shell.md](../release/client-shell.md) §1 的界面源说明） |
| 部署形态 | 能力表 `/api/v1/capabilities` 是 UI 分支的唯一依据（不按 OS 分支）；不可用且本机形态可用则降级 local | [deploy-mode.md](../use/deploy-mode.md)、[container-env.md](../use/container-env.md) |
| 自然语言入口 | `/api/ask`：先问清楚（路径 + 端口）再动手 | [nl-entry.md](../use/nl-entry.md) |
| 会话与审批 | 会话 + SSE 事件流（`/api/sessions/{id}/events`）；审批 / 预算检查点走 `/pending` | [web-api.md](web-api.md) |
| 部署后管理 | 「我的项目」`/api/v1/deployed`：日志 / 启动 / 停止 / 删除（`?purge=1` 才动目录） | [web-api.md](web-api.md) §2.4 |
| 远程目标 | connections（登记 + 体检 + 凭据）→ remote deploy（编排线）→ 远端 agent | [connections.md](../remote/connections.md)、[remote.md](../remote/remote.md) |
| 设置 / 存储 / 更新 | `/api/v1/settings`、`/api/v1/storage`、versions.json 更新通道 | [settings.md](../use/settings.md)、[release.md](../release/release.md) |

