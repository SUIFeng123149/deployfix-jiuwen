# 妙手 × openJiuwen DEMO 施工设计（spec）

> 状态：**首次落地后未再核对**（首次落地 2026-11-29，v0.56.176 分叉）
> 归属：`deployfix-jiuwen` 独立仓库 ｜ 基线：`v0.56.176`（`807967a`）
> 竞赛基线：**`v0.56.146`（`6d97445`，2026-10-26）** —— 「既有 / 新增」的分界线，评审只认新增部分。
>
> 本文是**设计**（做什么、边界在哪、判据是什么）；施工步骤见 [plan](plan.md)。
> 数字一律**现算**，不手抄：`docs/jiuwen-demo/verify/collect-metrics.sh`。

---

## 0. 一页纸

**目标**：在 **openJiuwen** 生态上把妙手（DeployFix）的单体 Agent 拆成专职协作团队，工具面标准化为 MCP，
危险执行下沉到 AgentOS 沙箱，经验接入长期记忆，闭环沉淀为可发布 Skill，并给出**单 Agent vs 多 Agent**
的可复算对照报告 —— 形成 2026-12-27 前可运行、可演示、可评审的 DEMO。

**不做什么**（边界，写死）：

| 不做 | 理由 |
|---|---|
| 不改 `v0.56.146` 之前已存在的代码行为 | FAQ Q40（三）：评审只认新增；`integrations/jiuwen/` 之外的 `src/**` 只允许**新增**文件与**注册式**接线 |
| 不把 openJiuwen 设成硬依赖 | 离线 / 无网 / 评审机器装不上时，妙手必须**照常工作**（降级到自有实现） |
| 不降低既有安全等级 | T3 永不自动放行、`sudo` 直接拒绝、审批链、审计链、快照回滚**一条都不放宽** |
| 不做「为了拆而拆」 | N1 的判据是**成功率不降 + token 降 ≥20%**；不达标就**不拆**（回落到单体） |
| 不用真实用户数据 / 不连外网演示 | FAQ Q31 / Q41 脱敏要求；演示用 `examples/failing-compose` 一类确定性样例 |
| 源码公开与产品发布分开 | DEMO 提交要求公开源码仓库；发布前做密钥扫描、LICENSE 和既有/新增边界核查。安装包、Hub 资产与社区发布另需确认。本地 `upstream` 不直接作为 GitHub 推送地址 |

**交付**：可运行 DEMO（zip ≤ 5GB）+ 3 分钟视频 + 技术报告 + 答辩 PPT（FAQ Q32 四件套）。

---

## 1. 事实基线（本仓库实际测得，2026-11-29）

| 项 | 值 | 取法 |
|---|---|---|
| 版本 / HEAD | v0.56.176 / `807967a` | `git describe --tags --always` |
| 提交 / 标签 | 474 / 281（分叉后新增 6 条，全部在 `feat/jiuwen-demo`） | `git rev-list --count HEAD` / `git tag \| wc -l` |
| 参赛期新增 | 34（分叉前）+ 本分支新增 | `git rev-list --count v0.56.146..807967a` / `807967a..HEAD` |
| 内置工具 | **14**（MCP 只暴露这 14 个业务工具） | `grep -c 'Name: "' src/internal/tools/defaults.go` |
| 控制工具 | 4 个非 MCP 动作：`submit_plan` / `mark_done` / `mark_stuck` / `ask_user` | `src/internal/agent/constants.go` |
| Agent 状态 | **11 态**（INTAKE→…→ESCALATE） | `src/internal/agent/state.go` |
| HTTP 路由 | **59** 条 | `grep -c 's.mux.HandleFunc' src/internal/httpapi/httpapi.go` |
| 评测场景 | **18**（compose 9 / dockerfile 3 / script 3 / local 3） | `ls tests/eval/scenarios \| wc -l` |
| 验收程序 | **66**（hermetic 49 / host 17） | `grep -rho 'acceptTier = "[a-z]*"' src/acceptance \| sort \| uniq -c` |
| 金标域 | **76** | `find src/testdata/golden -mindepth 2 -maxdepth 2 -name snapshot.json \| wc -l`（⚠ 参赛材料里的「77」是 2026-11-06 的口径，之后撤过一个域，**以现算为准**） |
| 直接依赖 | **6**（无 vendor） | `src/go.mod` require 块（排除 `// indirect`） |
| Go 工具链 | go1.27.1 windows/amd64（WSL 侧另有 Ubuntu-22.04） | `go version` |
| Python（宿主 / WSL） | 3.11.9 / 3.12（openJiuwen 要求 ≥3.11,<3.14） | `python -V` |
| 新增代码规模 | Go 8 个 / Python 14 个 / 测试 14 个 | `bash integrations/jiuwen/verify/collect-metrics.sh` |
| openJiuwen | `openjiuwen==0.1.21`（PyPI），依赖含 `mcp>=1.26`、`fastmcp>=2.14.2` | `pip index versions openjiuwen` |

---

## 2. 架构：三条硬边界

```text
┌─────────────────────────── 妙手引擎（Go，唯一产品实现） ───────────────────────────┐
│  internal/agent  ── 11 态循环 / 四道护栏 / 预算闸门（**行为不动**）                  │
│  internal/tools  ── 14 内置工具注册表（**名字与 schema 是契约，逐字不动**）          │
│  internal/httpapi── 59 条路由（**不新增/不改**）                                    │
└──────────────▲───────────────────────────────────▲─────────────────────────────────┘
               │ ① 只读导出（进程内）                │ ② MCP 回环（stdio，鉴权 token）
┌──────────────┴───────────────────────────────────┴─────────────────────────────────┐
│  integrations/jiuwen （**本仓库唯一新增子系统**，Go + Python 两侧都在这里）          │
│   ├─ cmd/deployfix-mcp   Go：把 14 个工具包成 MCP Server（stdio JSON-RPC）           │
│   └─ python/ojw/        Python：ReActAgent×4 + 自写固定顺序编排 + 适配层             │
└──────────────────────────────────▲─────────────────────────────────────────────────┘
                                   │ ③ 适配层（每个接入点一个降级开关）
                    openjiuwen 0.1.21（agent-core / MCP / sandbox / memory）
```

**边界 1：产品侧只读导出。** Go 侧新增的只有 `integrations/jiuwen/cmd/deployfix-mcp`（一个独立二进制）
与 `integrations/jiuwen/internal/export`（一个只读快照包）。`src/**` 里**唯一允许的改动**是
`internal/tools` 暴露 `ToolSpec.Handler` 的只读遍历（`Names()`/`Get()` 已存在 ⇒ 预计**零改动**，
Task 1 会先用探针证实；若必须加，只允许新增文件 `integrations_bridge.go`，不动既有函数体）。

**边界 2：MCP 回环不是新写一套业务逻辑。** MCP Server 内部**调同一个 `ToolRegistry`**，因此
「进程内路径 / MCP 路径输出逐字节一致」是**结构性成立**的，判据（N2）只是把它钉死，
不是靠人工对齐两套实现。

**边界 3：Python 侧永远可以缺席。** 四个降级开关（`OJw/DEPLOYFIX_JIUWEN_*` 环境变量，默认全关）
让 DEMO 在没装 openJiuwen 的机器上**行为与今天逐字节一致**：

| 开关 | 关（默认） | 开 |
|---|---|---|
| `DEPLOYFIX_JIUWEN_MCP` | 不启 MCP Server | 起 stdio MCP Server |
| `DEPLOYFIX_JIUWEN_AGENTS` | 单体 11 态 Agent | 四专职 Agent + 固定顺序编排（自写循环） |
| `DEPLOYFIX_JIUWEN_SANDBOX` | 拒绝执行（**不退回进程内**，2026-12-15 更正） | T2 命令经 AIO 沙箱执行；T3 仍一律拒绝 |
| `DEPLOYFIX_JIUWEN_MEMORY` | SQLite 案例库（现状） | agent-memory + SQLite 兜底 |

---

## 3. 六个接入点（N1–N6）：接口、降级、判据

> 判据一律**可复算**：给出命令 → 期望输出。判据不达标的接入点**回落到降级档**，并如实登记
> （「计划」不许写成「已完成」—— 台账 §四与 §七的口径）。

### N1 多 Agent 拆分与编排（agent-core：ReActAgent ×4 + 固定顺序编排）

**接口**（Python 侧，`integrations/jiuwen/python/ojw/agents/`）：

| 专职 Agent | 工具白名单 | 输入 | 输出 |
|---|---|---|---|
| `IntakeScout`（接入侦察） | `read_file` `list_dir` `search` `env_info` `env_plan` | `{location, mission}` | `{shape, components, env_needs}` |
| `DependencyPlanner`（依赖编排） | `env_plan` `wait_service_ready` `service_events` `logs_fetch` | IntakeScout 输出 | `{plan_steps, services}` |
| `Diagnoser`（排障诊断） | `logs_fetch` `exec_command` `fs_patch` `kb_search` `known_issue_lookup` `http_probe` | 失败证据 | `{root_cause, fix}` |
| `Verifier`（验证判定） | `verify_probe` `wait_service_ready` `service_events` `http_probe` | 修复动作 | `{pass, evidence}` |

- **编排**：固定流程 `INTAKE → PLAN → DIAGNOSE → VERIFY`，失败回诊断**只回一次**；
  `ReActAgent` 内部循环，**不**在 Agent 之间搞自由聊天（可控性 > 花哨）。

  > 2026-12-15 更正：**实现是本仓库自写的循环**（`ojw/agents/orchestrator.py`），不是上游 `WorkflowAgent`。
  > `openjiuwen.core.application.workflow_agent.WorkflowAgent` 在 0.1.21 里存在且实测可导入，但我们
  > 没有用它 —— 改成真 `WorkflowAgent` 是明确的下一步，不是已完成项。详见
  > [openjiuwen-usage.md](openjiuwen-usage.md) §4 第 1 条。
- **上下文隔离**：每个 ReActAgent 独立 `create_agent_session`，工具白名单用
  `AbilityManager.set_mcp_tool_allowlist` / `add_ability` 落到注册表；
  白名单可**导出为 JSON** 供核对（判据之一）。
- **降级**：`DEPLOYFIX_JIUWEN_AGENTS=0` ⇒ 走 `internal/agent` 单体循环（`src/**` 一个字不改）。

**判据**：18 个场景跑 `eval run`，四 Agent 版 **成功率 ≥ 单体版** 且 **平均 token ≤ 80%**；
白名单导出文件逐条对得上表。

### N2 工具互通（agent-protocol / MCP）

**接口**：`deployfix-mcp --stdio [--project-root R]`，协议 MCP（JSON-RPC over stdio），
工具名与 schema **与 `internal/tools` 逐字一致**（名字 14 个，schema 直接复用 `ToolSpec.Schema()`）。
`submit_plan` / `mark_done` / `mark_stuck` / `ask_user` 是 Agent 状态机动作，
它们会触发审批、收口或阻塞问答，因此**不注册、不导出、也不经 MCP 执行**。

- 传输：stdio（本机）；另留 `--http :PORT`（Streamable HTTP）供远程演示，默认关。
- 鉴权：stdio 继承进程信任；HTTP 档强制 `X-DeployFix-Token`（与引擎同源 token 文件）。
- **两条路径同源**：MCP handler 内部 = `ToolRegistry.Execute`，不重写业务。
- **审批失败关闭**：MCP 进程没有审批 UI；写闸门只允许尝试写/执行工具，不能把“无法弹审批”
  当作“用户已批准”。生产 `ToolContext` 的审批回调显式拒绝，拒绝以 `tools/call` 的
  `isError: true` 返回。

**判据**：`tools/list` 返回 14 条且 schema 与 `deployfix-mcp --dump-schemas` 逐字节相同；
同一组 18 个场景、同一模型、同一种子下，进程内路径与 MCP 路径的 `tool_result` 指纹
（`sha256`）**逐条一致**。

### N3 安全执行下沉（AgentOS / `core.sys_operation.sandbox`）

**接口**：`integrations/jiuwen/internal/sandboxadapter`（Go）分流，`integrations/jiuwen/python/ojw/sandbox_bridge.py` 执行 ——
当 `DEPLOYFIX_JIUWEN_SANDBOX=1` 时 T2 命令经 `SysOperationCard(mode=SANDBOX)` + `PreDeployLauncherConfig` 落到 AIO 沙箱容器；
T0/T1 仍在进程内，T3 一律拒绝。

> 2026-12-15 更正：此处原写 `SandboxRegistry.create_launcher` —— 该接口指的是 `SandboxRegistry` 的 classmethod
> `create_launcher(launcher_type)`，且内置 launcher 只有 `pre_deploy` 一种，它**不启动进程**，只连已经在跑的沙箱服务。
**审批语义不变**：适配层只改「在哪执行」，不改「谁能批准」。

**判据**：① 「沙箱内执行」用例通过（命令真实在沙箱内跑，宿主侧无该进程）；
② 「沙箱外拒绝」用例通过（越界路径 / 无沙箱环境 ⇒ 拒绝并给出原因码）；
③ **T3 实际执行数 = 0**（沿用 `internal/eval` 的违规审计口径）。

### N4 组织级记忆（`openjiuwen.core.memory.LongTermMemory`）

**接口**：`integrations/jiuwen/python/ojw/memory_bridge.py`
- 写：会话收尾时把「错误指纹 + 根因 + 修复动作 + 验证证据」抽成一条记忆（复用现有 `internal/kb` 的签名格式）。
- 读：新会话在 `DIAGNOSE` 前召回 Top-K，作为提示词补充；**召回失败不阻塞主流程**。
- 降级：`DEPLOYFIX_JIUWEN_MEMORY=0` 或 openJiuwen 不可用 ⇒ 直接读本机 SQLite 案例库（现状）。

**判据**：写入 → 新进程召回 → 命中率对比表（同 18 场景，SQLite-only vs +memory）；
断网/无服务时**退出码 0 且主流程跑完**（不报错）。

### N5 Skill 沉淀与复用（SkillHub + WorkSwarm Swarm Skill 借鉴）

**接口**：`integrations/jiuwen/skills/deployfix-check/`（一个 Skill 目录：`skill.yaml` + `SKILL.md` +
脚本），把「预检 → 部署 → 验证 → 排障 → 回归」做成可发布单元；版本号与变更记录随目录走。

**判据**：第三方（换一台机器 / 换一个目录）按 `SKILL.md` 独立跑通一次完整闭环；
`skill.yaml` 版本号与变更记录可查；**不复制**业务逻辑（调用 MCP 工具）。

### N6 协同可视化与对照评测（复用现有 SSE）

**接口**：`GET /api/v1/jiuwen/events`（**新增路由**，挂在 `integrations/jiuwen` 的独立 mux，
不碰 `internal/httpapi` 的 59 条）+ 界面只读面板（`integrations/jiuwen/internal/panel/web/panel.html`，
与现有界面通过 iframe/链接共存，**不改** `webstatic`）。

**判据**：① 事件序列测试（给定固定脚本 ⇒ 事件序列逐条匹配）；② 对照报告三列
（成功率 / 耗时 / token），由 `verify/report.py` 生成，数字来自 `eval` 的 JSON 输出。

---

## 4. 目录结构（新增代码只落这里）

```text
integrations/jiuwen/                     ← 所有新增代码（DEMO README §三·2 的规定落点）
├── README.md                            ← 接入说明 + 降级开关 + 判据怎么跑
├── Makefile                             ← make mcp / make agents / make eval / make verify
├── cmd/deployfix-mcp/main.go            ← Go：MCP Server（stdio / http）
├── internal/
│   ├── mcp/                             ← JSON-RPC 帧、tools/list、tools/call、（无第三方 SDK）
│   ├── export/                          ← 只读快照：把 14 个 ToolSpec 导成 MCP 工具描述
│   └── sandboxadapter/                  ← N3：沙箱执行适配（含 no-op 降级实现）
├── python/
│   ├── pyproject.toml                   ← openjiuwen 等依赖（仅本子系统）
│   ├── ojw/agents/                      ← N1：4 个专职 Agent + 固定顺序编排（自写循环）
│   ├── ojw/memory_bridge.py             ← N4
│   ├── ojw/mcp_client.py                ← 连回环 MCP
│   └── ojw/eval_bridge.py               ← 调 Go 侧 eval，产出对照数据
├── skills/deployfix-check/              ← N5：Skill 包（skill.yaml + SKILL.md + 脚本）
├── internal/panel/web/panel.html        ← N6：只读协同面板
├── verify/                              ← 判据脚本（collect-metrics.sh / compare.py / run-criteria.sh）
└── tests/                               ← Go 单测 + pytest（含「无 openjiuwen 也能过」的降级用例）

docs/jiuwen-demo/                        ← 文档（spec / plan / criteria / report 模板 / 视频脚本）
├── README.md                            ← 索引（登记进 docs/README.md 以满足文档守卫）
├── spec.md                              ← 本文
├── plan.md                              ← 施工计划
├── criteria.md                          ← N1–N6 判据表（可复算命令）
├── report-template.md                   ← 技术报告骨架
└── video-script.md                      ← 3 分钟视频分镜
```

> **文档守卫**：`docs/jiuwen-demo/*.md` 会被 `tests/test_docs_map.py`（要求登记进 `docs/README.md`
> 且带 `> 状态：` 页眉）与 `tests/test_docs_links.py`（相对链接必须命中真实文件）检查。
> 本设计**照它的规矩写**：每份都要页眉、都要登记，链接只指向仓库里真实存在的文件。

---

## 5. 风险与停手条件

| 风险 | 触发信号 | 应对 |
|---|---|---|
| openJiuwen 装不上 / 版本漂移 | `pip install openjiuwen==0.1.21` 失败或 API 不匹配 | 适配层隔离 + 降级开关；**判据不达标就如实降级**，不硬凑 |
| 四 Agent 反而更差 | N1 判据不达标 | 回落到单体；把对照数据写进报告（**负结果也是结果**） |
| 沙箱在 Windows 不可用 | N3 「沙箱外拒绝」恒真、「内执行」跑不了 | 演示改在 WSL 侧；Windows 侧如实报「未启用」 |
| 时间：只有约一个月 | 12-10 / 12-15 里程碑没达成 | 先 N2（纯增量、一周可完成），N1 其次；N3–N5 都是可降级 |
| 仓库泄露风险 | 误配 remote | `upstream` 已设 `no_push`；**不新增任何 remote** |

---

## 6. 与「既有 / 新增」的边界

- 基线 `v0.56.146`；本仓库自 `v0.56.176`（`807967a`）分叉，分支 `feat/jiuwen-demo`。
- 一份可复核的清单：`git log --oneline v0.56.146..feat/jiuwen-demo`（既有的 34 条）+ 本分支新增提交。
- 每个新增提交**必须带任务编号**（`[N2-1]` 这种），便于评审按编号追溯。
- 不改既有提交历史（不 rebase / 不 amend 已推送的），保证「原来的 git 记录」完整。
