# 客户端化推进方案（Windows 优先 → 三平台 → 远程异构目标）

> 状态：**内容核对到 v0.56.85**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：客户端与平台侧「未做之事与阶段标准」（做到哪、还差什么）；已完成的功能清单在 [roadmap.md](roadmap.md)。**
>
> **维护（改动时看这段）**：
> - 这是**计划账**：动某一片前先把该片的「阶段标准」读全，别把"计划"写成"现状"；
> - 平台账单在 §5；远程那片的验收口径见 [remote-accept.md](../remote/remote-accept.md)；
> - ⚠ 正文里的行号/路径会随重构漂移（布局换算同 [go-architecture.md](go-architecture.md)）⇒ **按符号名搜**；
> - 已完成项的记录不要往本文追加（那是账本，见 [roadmap.md](roadmap.md)）。

**当前基线（2026-11-03 现算，别抄旧数）**：产品版本 **v0.56.174**；Go 模块根 `src/`，
`go list ./... | wc -l` = **152 个包**（`internal/` 76 + `cmd/` 9 + `acceptance/` 66 + 顶层 1）；
金标域 **76**；验收程序 **66 个包 / 65 个目录**（hermetic 49 进闸门，host 19 单独跑）。
P0–P3 全部完成、P4 除「winget 正式渠道 / Flatpak / macOS 产物实测」外完成 —— 逐片状态见 §9。

---

## 目录

| 段 | 内容 | 跳到 |
|---|---|---|
| §0 | 总验收标准（北极星）与可测指标 | [`#0-总验收标准北极星`](#0-总验收标准北极星) |
| §1 | 架构总纲（一码三角色 + 硬约束） | [`#1-架构总纲`](#1-架构总纲) |
| §2 | **P0** — 引擎协议化 + 能力上报 + 生命周期 | [`#2-p0--引擎协议化--能力上报--生命周期当前施工阶段`](#2-p0--引擎协议化--能力上报--生命周期当前施工阶段) |
| §3 | **P1** — Windows 一键安装包 | [`#3-p1--windows-一键安装包内嵌运行时--免管理员--向导--更新--签名`](#3-p1--windows-一键安装包内嵌运行时--免管理员--向导--更新--签名) |
| §4 | **P2** — 远程一键（SSH bootstrap agent + 连接管理） | [`#4-p2--远程一键ssh-bootstrap-agent--连接管理--多连接会话`](#4-p2--远程一键ssh-bootstrap-agent--连接管理--多连接会话) |
| §5 | **P3** — 原生 Windows 引擎（去掉 WSL 依赖） | [`#5-p3--原生-windows-引擎去掉-wsl-依赖`](#5-p3--原生-windows-引擎去掉-wsl-依赖) |
| §6 | **P4** — macOS/Linux 客户端 + 目标 OS 矩阵 | [`#6-p4--macoslinux-客户端--目标-os-矩阵`](#6-p4--macoslinux-客户端--目标-os-矩阵)<br>各片进度：[`#交付情况按版本升序`](#交付情况按版本升序) |
| §7 | 风险登记与对策 | [`#7-风险登记与对策`](#7-风险登记与对策) |
| §8 | 决策记录（ADR 摘要） | [`#8-决策记录adr-摘要`](#8-决策记录adr-摘要) |
| §9 | 进度（逐片的落地状态与版本） | [`#9-进度`](#9-进度) |

**各阶段的四格在本文的位置**（找不到「仍未做」时看这里）：

| 阶段 | 阶段目标 | 交付物 | 验收标准 | 仍未做 |
|---|---|---|---|---|
| P0 | §2 开头 | §2.1 | §2.2 达成标志（可测） | §2.6 P0 明确不做 |
| P1 | `（未写）` | §3.1 | §3.2 达成标志 | `（未写）`；已登记待办见 §9 进度表的「待办」格 |
| P2 | `（未写）` | §4.1 | §4.2 达成标志 | `（未写）`；历史口径见 §4 顶部「进度」注 |
| P3 | `（未写）` | §5 平台账清单 | §5 达成标志 | `（未写）` |
| P4 | `（未写）` | §6 交付物 | `（未写）` | 各片「进度」注末尾的「**仍未做**」（按版本升序，见 §6） |

---

## 0. 总验收标准（北极星）

> 用户下载一个 `.exe` → 双击 → **不出现管理员提示** → **5 分钟内看到 UI** → 向导 **3 步内**配好 LLM → 点一下"部署示例项目"成功。

拆解成可测指标：

| 指标 | 目标值 | 测量方式 | 2026-10-08 二轮核实 |
|---|---|---|---|
| 安装全程提权次数 | **0**（安装器阶段） | 安装脚本断言 + 手测 | ✅ **已达**：ARP 只写 `HKCU`（`install/win/arp.go:10/87`），提权步骤**永不代跑**（`install/win/setup.go` 的 `RelaunchAsAdmin` 响亮回未迁移） |
| 下载体积 | ≤ 120MB（P1），≤ 60MB（P1.1 减重后） | 产物大小 | ✅ **已达**：`dist/artifacts/deployfix-setup-windows-x86_64-0.56.173.exe` = **59.3 MB**（现算：`Get-ChildItem dist/artifacts/*setup*.exe`；⚠ 正文里"130.5 MB"是 Python 时代旧产物的数，别当现状） |
| 首启到可交互 | ≤ 15s（不含依赖下载） | 打点日志 | ⏳ **未测** —— 要真机打点（本机是 WSL）。可查的就绪参数：`engine/engine.go:81-87`（`ReadyIntervalS=0.3` / `ReadyTimeoutS=1.0` / `DefaultWaitS=30.0`） |
| 向导步数 | 3（LLM / 容器后端 / 自检） | UI 流程 | ✅ **正好 3**：`RunSetup` 依次调 `LLMStep`（`setupwizard.go:784`）/ `ContainerStep`（`:786`）/ `SelfcheckStep`（`:794`） |
| 首次成功部署示例项目 | ≤ 5 分钟（含后端引导） | 验收脚本 | ⏳ **未测** —— 要真机跑（示例项目在 `examples/failing-{compose,dockerfile,script}`） |
| 失败可诊断 | 一键导出诊断包（日志+能力矩阵+审计） | 功能存在性 | ✅ **已达**：`deployfix diag`（`cli/run_diag.go::commandDiag`，配置坏了也出包） |

**"一键"的准确含义**（避免自欺）：一键安装客户端 + **一次确认**引导容器后端；不是"零外部依赖"。
容器形态物理上必须有容器后端（namespace/cgroups）；零依赖的唯一出路是远程执行或只支持无容器形态。

---

## 1. 架构总纲

```yaml
┌─ 客户端（Windows 先做；P4 扩 macOS/Linux）──────────────────┐
│  UI(WebView2/Tauri) + 引擎管家 + 内嵌运行时 + 向导 + 更新器   │
│  只讲协议；只按 capabilities 分支，永不按"客户端所在 OS"分支   │
└──────┬──────────────────────────────┬────────────────────────┘
       │ 内置引擎（本机）               │ 推送到目标（P2）
       ▼                              ▼
  本机执行后端（自动选）           agent bootstrap（SSH stdio 优先）
  ① 原生 Windows 引擎（P3）
  ② WSL2 引擎（P1 先用这个）
  ③ 容器引擎（只依赖容器后端）
```

**一码三角色**（同一 Python 代码库，禁止分叉）：

| 角色 | 命令 | 说明 |
|---|---|---|
| 引擎服务 | `deployfix engine start\|stop\|status\|serve` | 被客户端壳拉起/守护；HTTP+SSE 协议 |
| 远程 agent | `deployfix agent --stdio`（P2 加 `--listen`） | 目标机执行体；同一套协议，stdio 帧 |
| CLI 客户端 | `deployfix ...` | 现有 CLI，逐步改成协议客户端 |

**硬约束（贯穿所有阶段）**
1. UI 禁止按客户端 OS 分支，只按 agent 上报的 capabilities 分支。
2. agent 能力 ⊆ 引擎能力；不写两套执行逻辑。
3. 协议先定后写 UI；版本号 + 能力协商必须进 v1。
4. 平台适配只做在**目标侧**；支持哪个 OS 当目标，才付哪个 OS 的账。
5. 打包两条流水线：客户端安装包（UI）+ agent/引擎包（headless）。
6. 会话/审计数据默认放**客户端**，agent 只做执行 + 事件流。

---

## 2. P0 — 引擎协议化 + 能力上报 + 生命周期（当前施工阶段）

**目标**：让"客户端壳"能拉起/守护引擎、只用协议对话；让 UI 有 capabilities 可依。

### 2.1 交付物

> ⚠ **下表「文件」那一列已于 2026-10-08 改成现行的 Go 落点**（原来指的是 Python 时代那份，
> 现在归档在 `python-reference/`）。「交付物」那一列是**当时的范围描述**，保留原文。

| # | 交付物 | 文件（现行 Go 落点） |
|---|---|---|
| 1 | 协议模块（消息模型 / 版本 / 帧编解码 / seq） | `src/internal/protocol/`（+ `internal/agentstdio/agent.go` 的 stdio 端） |
| 2 | **能力上报**（本机能跑哪些形态、有哪些后端/工具链） | `src/internal/capabilities/` |
| 3 | 容器后端数据表（检测/安装配方/兼容级别，**只读使用**） | `src/internal/services/container_backends.toml` |
| 4 | HTTP v1 API：`/api/v1/health`、`/api/v1/capabilities`、token 鉴权 | `src/internal/httpapi/httpapi.go`（路由表） |
| 5 | stdio agent（JSON-RPC over stdin/stdout，SSH 传输就绪） | `src/internal/agentstdio/` |
| 6 | 引擎生命周期（pidfile/端口/token/日志/健康检查） | `src/internal/engine/` |
| 7 | CLI：`deployfix engine start\|stop\|status`、`deployfix agent --stdio`、`deployfix setup`（只读能力矩阵） | `src/internal/cli/` |
| 8 | 协议规格 + 引擎运维文档 | `docs/dev/protocol.md`、`docs/dev/engine.md` |
| 9 | 回归测试 | `src/internal/protocol/golden_test.go`、`src/internal/agentstdio/agentstdio_test.go`、`src/internal/capabilities/*_test.go`、`src/internal/engine/assembly_test.go` + 金标域 `src/testdata/golden/{protocol,agentstdio,capabilities}`（`cd src && go test ./... -count=1`） |

### 验收标准

### 2.2 达成标志（可测）

- 客户端壳（或脚本）能：`engine start` → `GET /api/v1/health` 200 → `engine stop`，全程无残留进程；
- `engine start` 打印/写入**连接信息**（host:port + token 文件路径），第二次 `start` 幂等（返回既有实例）；
- `GET /api/v1/capabilities` 返回完整能力表，且**形态可用性判定正确**（有 docker → compose=true；无 docker → compose=false 且给出引导）；
- `deployfix agent --stdio` 能被父进程用管道驱动：发 `hello` → 收 capabilities；发 `session.start` → 收 `event` 流（含 `seq`）；发 `approval.resolve` → 会话继续；
- `deployfix setup` 输出能力矩阵 + 下一步建议（**只读，不装任何东西**）；
- 全量测试绿 + ruff 全绿。

### 2.3 协议规格（v1，冻结）

**帧**：换行分隔 JSON（NDJSON），UTF-8。HTTP 侧复用同一批消息体。

**握手**
```json
→ {"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":"deployfix-cli/0.13.0"}}
← {"jsonrpc":"2.0","id":1,"result":{"protocol":1,"agent":{"name":"engine","version":"0.13.0","pid":123},
                                    "capabilities":{...}}}
```
版本不兼容（`protocol` 大于本机支持）→ 返回 `error.code = -32000`，客户端提示"请升级/降级"。

**方法（v1 冻结集）**

| method | params | result |
|---|---|---|
| `hello` | `{protocol, client}` | `{protocol, agent, capabilities}` |
| `capabilities` | `{}` | `capabilities` |
| `session.start` | `{location?, text?, mission?, template?, params?, auto_deploy?}` | `{session_id, intent?, location, mission}` |
| `session.stop` | `{session_id}` | `{stopped: true}` |
| `session.list` | `{limit?}` | `{sessions:[...]}` |
| `session.replay` | `{session_id, since_seq?}` | `{events:[...]}` |
| `approval.resolve` | `{session_id, request_id, allow}` | `{resolved: true}` |
| `selfcheck` | `{location?, fix?}` | 自检报告（同 `/api/selfcheck`） |
| `ping` | `{}` | `{pong: true, ts}` |

**通知（无 id，服务端主动推）**
```json
{"jsonrpc":"2.0","method":"event","params":{"session_id":"s1","seq":7,"type":"tool_call","payload":{...}}}
{"jsonrpc":"2.0","method":"approval.request","params":{"session_id":"s1","request_id":"a1","tier":1,"kind":"command","detail":"..."}}
```
- `seq` 会话内单调递增，从 1 开始；断线重连用 `session.replay(since_seq)` 补齐（SSE 已具备的语义，搬到这里统一）。
- `approval.request` 与 `event(type=approval_request)` 二选一：**stdio 用前者**（请求/响应语义），HTTP/SSE 保留后者（兼容现状）。

**错误**：`{"error":{"code":-32601,"message":"method not found","data":{...}}}`；执行类错误用 `-32000..-32099`，附 `data.kind`
（实际取值集合：`auth` / `not_found` / `state` / `internal`（执行类）+ `protocol`（标准码 `-32700..-32600` 与版本不兼容）
+ `invalid_params`（参数缺失/非法，`-32602` 的显式细化））——**客户端建议只看 `kind` 分支，不硬编码数字**。

### 2.4 capabilities 契约（v1 冻结）

```json
{
  "protocol": 1,
  "engine": {"version": "0.13.0", "pid": 123, "started_at": "2026-09-09T22:00:00Z",
             "home": "/home/u/.deployfix", "api": "v1"},
  "host": {"os": "linux|darwin|windows", "distro": "Ubuntu 22.04", "arch": "x86_64",
           "is_wsl": true, "kernel": "6.18", "shell": "bash", "python": "3.10.12",
           "elevation": "denied|available|unknown"},
  "container": {"backend": "docker|podman|nerdctl|none", "version": "29.7.2",
                "compose": "5.4.0", "daemon": true, "remote": false,
                "candidates": [{"backend":"podman","present":false,
                                "install":{"windows":"winget install RedHat.Podman-Desktop",
                                           "macos":"brew install podman",
                                           "linux":"sudo apt install podman"},
                                "note":"免费、无 Docker Desktop 企业许可限制"}]},
  "forms": {"compose": true, "dockerfile": true, "local": true, "script": true,
            "systemd": false, "helm": false, "k8s": false},
  "services": {"systemd": false, "launchd": false, "windows_scm": false},
  "toolchains": {"maven": {"kind": "install|host|user|container|wrapper|none",
                           "detail": "...", "installable": true}},
  "llm": {"providers": [{"name":"api","model":"deepseek-chat","configured":true}],
          "local_ollama": false, "key_env": true},
  "kb": {"mode": "bm25", "vector": false, "vector_requested": false, "vector_deps": true,
         "vector_index_present": true, "cases": 12,
         "vector_error": "（仅当 requested=true 但未生效时出现，含可复制的安装指引）"},
  "capabilities_missing": [{"key":"container","severity":"warn",
                            "message":"容器化形态不可用：未检测到容器后端",
                            "actions":["install:podman","use:remote-docker","continue:local-only"]}]
}
```
**`forms` 是 UI 的主要分支依据**：哪些部署形态此刻真能跑。判定来源：容器后端 + 平台服务管理器 + 工具链解析结果（`toolchain.resolve`）。

### 2.4.1 v1 契约的 P1 扩展（已记录，P1 实施；不改 v1 已有字段）

P0 落地后由实现者提出、**P1 向导与多连接视图必需**的补强（加字段不破坏 v1 消费者）：

| # | 扩展 | 为什么需要 |
|---|---|---|
| 1 | `container.candidates[].state`（`ok\|down\|absent`）+ `start_hint` | 现在"装了但没起"只能从 `note` 文本读，UI 做不出"启动 Docker"按钮 |
| 2 | `container.compose_style`（`v2\|podman\|nerdctl`） | P1 生成命令、P2 兼容层要按它分派 |
| 3 | `forms.<x>.reason` | UI 要解释"为什么 compose 不可用"，现在得反推 `capabilities_missing` |
| 4 | ~~`generated_at` + 建议 TTL~~ ✅ v0.14.1 已落地（30s TTL + `from_cache` + `?refresh=true`） | 探测每条上限 8s × 候选后端，且含 `mvn -v`；客户端壳必须能缓存 |
| 5 | `host.hostname` + 连接名/agent 标识 | P2 多连接视图要回答"我是谁" |
| 6 | `llm.providers[].key_source`（`config\|env\|placeholder\|ollama`） | 向导要精准提示 key 从哪来 |
| 7 | `kb.cases` 拆 `confirmed` / `candidates` | 真实数据 292 总数 vs 1 条 confirmed，不拆会夸大知识库质量 |
| 8 | 新增 `resources`（`cpu_count`/`free_mem_mb`/`disk_free_gb`/`ports_in_use`） | §0 的"一键诊断包"要这些；指纹里已有，能力表没暴露 |
| 9 | `install` 配方补 `kind`（`winget\|brew\|apt`）与 `needs_elevation` | "免管理员一键"的前置判断要靠它（ADR #3/#4 落地依赖） |
| 10 | ~~`kb` 三个说明字段~~ ✅ **已在 v0.13.1 落地**：`vector_requested` / `vector_deps` / `vector_index_present`（+ 未生效时的 `vector_error` 安装指引） | 客户端要能解释"为什么现在是 BM25"并给出恢复路径（老用户已有向量索引时提示"设 [kb].vector = true"） |

### 2.5 引擎文件布局（冻结）

```yaml
$DEPLOYFIX_HOME/engine/
├── engine.json      # {"host":"127.0.0.1","port":8988,"pid":123,"started_at":"...","version":"0.13.0"}
├── token            # 0600，随机 32 hex；HTTP 请求头 X-DeployFix-Token
├── engine.log       # 引擎 stdout/stderr（append）
└── engine.pid       # 冗余 pid（engine.json 为准）
```
规则：
- **默认只绑 127.0.0.1**；非本地绑定必须显式 `--host` 且强制要求 token；
- token 每次 `start` 重新生成（旧 token 立即失效）；
- `start` 幂等：engine.json 存在且 pid 存活且 `/health` 200 → 直接返回既有连接信息；
- `stop`：先优雅（信号）→ 等待 → 强制；清理 engine.json/pid（保留 token/log 供排查）；
- 端口选择：默认 8988，占用则顺延（记录在 engine.json），避免"装了却起不来"。

### 仍未做

### 2.6 P0 明确不做

- 不做安装器/UI 壳（P1）；不做 SSH 推送（P2）；不做 Windows 原生引擎（P3）；
- 不做容器后端的**安装动作**（P1 在向导里做；P0 只做检测 + 安装配方数据 + 引导文案）；
- 不改现有 CLI/Web 的产品行为（`/api/*` 全部保留，v1 是并行命名空间）。

### 2.7 P0 施工中发现、留给后续阶段的待办

> ✅ **2026-10-08 二轮**：逐条对着 Go 代码核过（`grep` 判据写在每条后面）。
> 结论：**6 条里 3 条已落地、1 条部分落地、2 条仍未做** —— 下表已按实况标注。

| 待办 | 阶段 | 现状（2026-10-08 核实） |
|---|---|---|
| **事件跨重启回放** | P1 | ❌ **仍未做**：`grep -rn 'events\.jsonl' src/internal` **零命中** ⇒ 仍是**进程内缓冲**（`session.replay` 已实现：`internal/agentstdio/agent.go:347` 派发、`:618` `methodSessionReplay` 按 `seq > since_seq` 过滤 —— 但重放源没落盘） |
| ~~**能力表缓存**~~ | — | ✅ **v0.14.1 已完成**（本轮复核成立）：`internal/capabilities/build.go` 有 `generated_at` / `cache_ttl_s` / `from_cache`（`:22` 键序、`:252` 命中置 true、`:303` 未命中置 false） |
| **测试并行化** | v0.14.x（需网络） | ⛔ **不再是 Go 侧的事**：那说的是归档侧的 Python 套件（要 `pytest-xdist`）；Go 侧并行是 `go test` 自带的。归档套件 2026-10-08 起不再跑 |
| **stdio 通道对端证明** | P2 | ❌ **仍未做**：`grep -rn '"auth"' src/internal/agentstdio` **零命中** ⇒ `hello` 里没有 `auth` 字段（与文档一致：它本来就是"新增字段、不破坏 v1"的待办，不是缺陷） |
| **stdio 转发 LLM 增量** | v1.1 | ✅ **已落地**（比计划早）：`internal/agent/agent.go:609` 发 `llm_delta`（`:598` 注释写明"流式开启时逐段发，Web 打字机效果"） |
| **同步 location 校验** | v1.1 | ❌ **仍未做**：`grep -rn 'verify_location' src/internal` **零命中**（与文档一致，仍是待办） |
| **引擎"start 后即可用"加固** | P0 收尾 | ✅ **已落地**：`internal/engine/engine.go:70` 定义 `ProtocolPath = "/api/v1/protocol"`、`:369` `tokenOK` 就是"当前 token 是否被引擎接受（`/api/v1/protocol` 需 `X-DeployFix-Token`）"—— 正是这条待办要的那道校验 |

---

## 3. P1 — Windows 一键安装包（内嵌运行时 + 免管理员 + 向导 + 更新 + 签名）

### 阶段目标

（未写）

### 3.1 交付物

1. **引擎运行时打包**：内嵌 CPython（uv 自举 / python-build-standalone）+ 依赖，装到 `%LOCALAPPDATA%\DeployFix`
   —— ✅ **引擎分发包已落地，且 2026-10-07 起是 Go 单文件**（`D54`）：
   `bash _scratch/round_batch16/blockD/build_engine_release.sh` → `dist/gobuild/deployfix-engine-<版本>.zip`
   （包里是 linux/windows 两份二进制 + `bundle.json{runtime:"go"}`，**不再内嵌 CPython**）。
   见 [packaging.md](../release/packaging.md)；
2. **UI 壳**：加载引擎提供的 UI（`web/static/index.html`，原生 JS 单文件、无构建步骤，任何壳都能直接装）
   + 引擎管家（用 P0 的 `engine start/stop/status`）。**选型见 ADR-8：暂不锁定**，候选按
   "体积×工具链成本"排序为 A. Python 壳（`pywebview`=WebView2 + `pystray` + PyInstaller）→
   B. Tauri → C. WebView2+WinAppSDK → D. Electron；
3. **首次启动向导**（3 步）：LLM（key/Ollama/直达申请链接）→ 容器后端（检测 + `一键安装推荐后端`/`用远程 Docker`/`稍后`）→ 一键自检（能力矩阵）
   —— ✅ **CLI 版已在 v0.14.0 落地**：`deployfix setup`（交互 / `--yes` 只读 / `--json` 给壳），文档见 [setup.md](../use/setup.md)；
4. **容器后端引导**：`services/container_backends.toml` 驱动，调用 `winget`/`brew`/`apt` **弹系统安装器**（不静默、不代接受许可）
   —— ✅ **引导动作已在 v0.14.0 落地**：`setup_wizard.provisioning_plan`（平台×提权判定）+ `run_provision`；含 `sudo` 的一律**不代跑**；
5. **JIT 引导卡**：用户点容器化功能时才在该处引导（不在启动时反复弹）；
6. **自动更新**：更新通道 + 增量/全量策略 + 回滚；
7. **诊断包导出**：日志 + 能力矩阵 + 审计 + 版本信息（一键 zip）
   —— ✅ **已在 v0.14.2 落地**：`deployfix diag`（+ `/api/v1/diagnostics`），**两道防线脱敏**（键名 + 值形态）、
   实测用真配置反查整包无密钥泄漏；失败降级为 `missing[{item,reason}]`，永远产得出包；文档见 [diagnostics.md](../use/diagnostics.md)；
8. **代码签名**：Windows EV 证书 + SmartScreen 通过；为 P4 预留 Apple 公证流程。

### 3.2 达成标志

第 0 节那条北极星验收标准成立（本地后端先用 WSL2 或容器引擎）。

### 3.3 减重（P1.1，✅ 已在 v0.13.1 完成）

- KB 默认退**纯 BM25**（`rag/bm25.py` 已在），向量检索改为可选 extras →
  安装包从 ~150MB 级降到 ~60MB 级，首启不再等模型；
- 顺带让 headless agent 有做成单文件二进制的可能（P2 受益）。

**实测结果（v0.13.1）**：`chromadb + fastembed` 及其传递依赖（onnxruntime 49MB / numpy 33MB /
tokenizers 10MB / chromadb 3.8MB …）**合计约 97MB** 的已安装体积不再默认安装；
默认路径下这四者**一个都不导入**（有回归测试钉住）；`uv tree --no-dev` 只剩 8 个直接依赖。
配置 `[kb] vector = false`（默认）；需要语义召回时 `pip install 'deployfix[vector]'` + `[kb] vector = true`；
依赖缺失或未建索引时**自动降级为 BM25 且不抛异常**，能力表给出可复制的安装指引
（老用户已有向量索引时会提示"设 `[kb].vector = true` 恢复语义召回"）。

---

### 仍未做

（未写）已登记的待办照原样留在 §9 进度表的「待办」格，此处不重复、不补写。

## 4. P2 — 远程一键（SSH bootstrap agent + 连接管理 + 多连接会话）

> **进度**：③④⑤ + **远程一键部署** + **接进 UI** 已落地（v0.19.0–v0.21.0）——[connections.md](../remote/connections.md) / [remote-deploy.md](../remote/remote-deploy.md)；Web 侧入口为「远程目标」。
>
> **进度**：③**连接管理已落地（v0.19.0）**——`remotes.json` 注册表（凭据只存引用）+ 体检 + 能力矩阵 + 断线重连/事件补发 + 跨连接审批桥，见 [connections.md](../remote/connections.md)；④⑤的**逻辑层已具备**（`collect_capabilities` / `make_approval_policy`），尚欠把它们接进 UI。
>
> **进度**：①**传输层已落地（v0.14.5）**——`agent --stdio` 经 SSH 驱动、分发包推送与远端自检、协议通道与能力表同构，见 [remote.md](../remote/remote.md)；②bootstrap 的"目标机无引擎时自动引导"**已包含在同一实现里**（推分发包 + 解压 + 自检，远端零预装）；余下 ③连接管理 ④能力合并视图 ⑤跨连接审批桥 待做。

### 4.1 交付物

1. **传输层**：`agent --stdio` 已经就绪（P0）→ 客户端用 SSH 拉起：`ssh host 'deployfix agent --stdio'`（支持 ProxyJump/堡垒机）；
2. **bootstrap**：目标机无引擎时自动引导（uv 自举 CPython → `~/.deployfix`，可留可清）；
3. **连接管理**：多目标（本机 + N 台服务器）并行会话、凭据管理（OS keychain ✅ **v0.27.0 已接线**）、连接健康检查、断线重连 + `session.replay` 补齐；
4. **capabilities 合并视图**：UI 顶部按连接展示各目标的能力矩阵（Linux 目标显示 systemd，Windows 目标不显示）；
5. **审批桥跨连接**：客户端审批 → agent 执行，超时策略与本地一致（T3 永不自动放行）。

### 4.2 达成标志

从 Windows 客户端把项目部署到公司 Linux 服务器，全程审批可见、报告可导出、断线可续。

### 仍未做

（未写）

---

## 5. P3 — 原生 Windows 引擎（去掉 WSL 依赖）

### 交付物

需逐个还的平台账（清单来自现有代码，全部要有适配实现 + 测试）：

| 能力 | 现状 | Windows 原生实现 |
|---|---|---|
| 进程存活 | ✅ **已还**（v0.22.0：`winhost.process_command` → CIM） | ~~Win32 API / psutil~~ 已用 `tasklist` + `Get-CimInstance`（零新依赖） |
| 端口枚举 | ✅ **已还**（v0.22.0：`winhost.listen_ports` → `netstat -ano`，含归属 PID） | ~~`netstat -ano` 解析~~ 已接线 |
| 服务管理 | ✅ **读 + 写已还**（v0.23.0 `sc query` 读；v0.29.0 `sc create` 写但**要管理员→只给命令**；免提权形态走启动文件夹） | ~~SCM + nssm 引导~~ 已接线（真机实测：`onlogon` 计划任务也要管理员） |
| 清理残留 | ✅ **已还**（v0.22.0 `gc` → `taskkill /T /F`；v0.23.0 `eval_runner` → `taskkill /IM` + netstat 归属 PID） | `taskkill` |
| 内存/发行版 | ✅ **已还**（v0.22.0：`winhost.memory_mb` / `os_caption` → CIM） | CIM |
| Shell 语义 | ✅ **已还**（v0.28.0：`shellenv.py` 分流 + 退出码透传 + 脚本按平台跑） | ~~PowerShell/cmd 分流 + CRLF 处理~~ 已接线（`proc.decode_output` 的 GBK 早就有） |
| 工具链 shim | ✅ **已还**（v0.23.0：`.cmd` shim + 无 `-u` 容器命令 + `exit /b` 传码） | ~~`mvn.cmd` 形式~~ 已接线 |
| 提权边界 | ✅ **已还**（v0.29.0：`winservice` 真判定 `is_elevated()` + 提权步骤**永不代跑**） | ~~UAC / 明确"需你手动"边界~~ 已接线（ADR-7：给可复制命令，不弹 UAC） |

### 验收标准

**达成标志**：一台**没有 WSL** 的 Windows 上跑通 local 与脚本形态（容器形态仍建议走容器后端）。

> **进度（v0.30.0）**：进程存活 / 端口枚举 / 清理残留 / 内存与发行版 / **服务管理（读+写）** / 工具链 shim / **控制台编码（GBK）** / **平台检查按形态判定** / **compose 命令解析** / **Shell 语义分流** / **提权边界** / **前台命令执行通道（`select`→读线程）** **已还**；**已在真 Windows 上完成六项端到端验收**：①「构建产物 → 双击 → 原生窗口（WebView2）→ Windows 原生引擎」；②「local 工程通过部署前自检」；③「一键安装（装到用户目录 + 开始菜单 + 装后自检 + 卸载）→ 双击入口 → 窗口可见」；④「项目自带脚本（`.ps1`/`.cmd`）按平台跑，退出码真透传」；⑤「免提权登录自启（启动文件夹）真建真删 + `is_elevated()` 与系统一致 + 提权步骤被预检拦住」；⑥**「LLM 驱动的 `up`（local 形态）在原生 Windows 上真实部署成功，且由独立 HTTP/端口验证确认」** —— 第⑥项抓出并修掉了 **`exec_command` 在 Windows 上一条命令都跑不起来**（`select` 对管道 → WSAENOTSOCK，见 [windows.md](../ops/windows.md) §14）。见 [windows.md](../ops/windows.md)。

### 仍未做

（未写）

---

## 6. P4 — macOS/Linux 客户端 + 目标 OS 矩阵

### 阶段目标

（未写）

### 交付物

1. 同一份 UI 换壳（Tauri：macOS WKWebView 顺；Linux 注意 webkit2gtk 依赖）；
2. 客户端自更新通道分平台（winget/pkg/AppImage/deb）；
3. 目标矩阵扩张：macOS 目标（launchd/brew）、Windows Server 目标（SCM）；
4. 三平台客户端同一协议、同一 capabilities 契约（P0 已保证）。

### 验收标准

（未写）

### 交付情况（按版本升序）

> **进度（v0.32.0，第一片：Linux 客户端）**：**同一个 Python 壳（ADR-8）在 Linux 上真装真跑通了** ——
> `client_packaging` 构建 `linux-x86_64` 产物（472 文件 / 223.6 MB，三条冒烟全过：版本 / 模板进包 /
> 产物自起引擎 HTTP 200）→ `client_installer` 免 root 装到 `~/.local/share/deployfix`（POSIX 分支：
> `deployfix` 启动器 + `uninstall.sh`，清单记 `platform=linux-x86_64`）→ **装好的入口**跑
> `version` / `templates --json` / `client --url-only`（页面 HTTP 200）→ 卸载删目录保数据。
> 顺手修了一个脚本契约问题：`--url-only` 的输出以前是 `✓ 界面地址 http://…（窗口后端：none）`，
> 地址与中文括号连写 —— 脚本切词会把括号带上（本轮验收就撞了），现在**地址独占一行**。
> **仍未做**：macOS 产物实测（标识与归一规则已由测试钉住三平台矩阵，含"打包/安装器标识一致"）、
> Tauri 换壳、分平台安装包格式（AppImage/deb/pkg）、分平台更新通道、目标矩阵（macOS launchd /
> Windows Server SCM）。

---

> **进度（v0.33.0，第二片：系统级安装包）**：新增 `linux_package.py` —— 把 onedir 产物打成
> **发行版 `.deb`**（`/opt/deployfix` + `/usr/bin/deployfix` + 桌面入口 + 文档；`Depends` 留空、
> **容器后端绝不进依赖**（ADR-3）、GUI 的 GTK 栈只放 `Suggests`）。**真产物实测**：223.6 MB 载荷
> → **61.9 MB**（压到 28%）｜`Installed-Size: 228990`｜596 条目｜`dpkg-deb -x` 解出来直接跑
> → `妙手（DeployFix）v0.33.0` + 模板数据齐全。**两个真机坑**：①`control directory has bad
> permissions 777`（仓库在 Windows 挂载盘 `/mnt/d` 上，**chmod 是空操作、目录恒 0777**，
> 而 dpkg-deb 要求 0755..0775）→ staging 改走系统临时目录、成品拷回，并加护栏给人话错误；
> ②版本算成 `0.0.0`（onedir 根目录**没有** `client-bundle.json`）→ 改为**直接问产物**
> （`<exe> version` + 正则，版本号粘在中文尾部）。**仍未做**：AppImage/Flatpak（需联网取
> appimagetool）、macOS 产物实测、Tauri 换壳、分平台更新通道、目标矩阵。

## 7. 风险登记与对策

| 风险 | 影响 | 对策 |
|---|---|---|
| 企业禁 WSL/虚拟化 | 本地容器后端起不来 | Podman/Rancher 引导；远程 Docker；local-only 降级 |
| Docker Desktop 企业许可 | 法务风险 | 不捆绑不静默；优先推荐 Podman/Rancher；用户自决 |
| 首次运行隐性等待（镜像/依赖/模型） | "5 分钟"验收不达标 | 模型改可选；镜像预热可选；进度可中断（已有 SSE 进度流） |
| 代码签名成本与流程 | 装了打不开/SmartScreen 拦截 | P1 必须拿到 EV 证书；Apple 公证预留 |
| 协议版本漂移 | 行为不一致 | v1 冻结 + 能力协商 + 下限校验 + UI 提示升级 agent |
| 目标机权限受限 | 部署动作做不下去 | 复用 T0–T3 审批；"需要提权"一等公民；agent 用受限账号 |
| 无外网/内网 | 引导失败 | `[toolchain].offline_dir` 模式扩展到后端与引擎（离线包） |

---

> **进度（v0.35.0，第三片：单文件 AppImage）**：`linux_package appimage` 把 onedir 产物打成
> **一个文件**（`type2 runtime` + `mksquashfs -comp zstd` 载荷；**不用 appimagetool**，
> runtime 的 sha256 **钉死在代码里**）。**真产物实测**：223.7 MB 载荷 → **66.3 MB**｜476 文件｜
> FUSE 真挂载跑通 + `--appimage-extract-and-run` 兜底一致｜界面 **HTTP 200**（独立请求验证）。
> **最重的一个坑**：AppImage 是 FUSE 只读挂载，主进程一退就卸载 —— 而引擎是**脱离父进程的常驻
> 子进程**、跑在挂载点里，于是实测到最糟的失败形态「**pid 还在、HTTP 不通**」；修法是 `AppRun`
> **先把载荷解到 `~/.cache/deployfix/appimage-run/<指纹>/` 再 exec**（只留一份、文件可随意挪）。
> 另外两个：权限归一化**不能看"源文件有没有执行位"**（挂载盘上处处 0777，第一版把图标也打成
> 可执行）、`unsquashfs` 必须带 `-o <runtime 末尾>`。**仍未做**：Flatpak、macOS 产物实测、
> Tauri 换壳、分平台更新通道、目标矩阵（macOS launchd / Windows Server SCM）。

---

> **进度（v0.36.0，第四片：分平台更新通道）**：三种安装形态的"更新"**根本不是同一件事**，
> 现在按 `installation_form()` **按事实认形态**（`$APPIMAGE` / dpkg 数据库 / `install.json`）并自动分派：
> **AppImage → 换文件**（先验后换 + `os.replace` 原子换位 + 失败回滚 + 至多留一份 `.old`）、
> **deb → 下载校验后把 `sudo dpkg -i` 交给你**（ADR-7 提权永不代跑，退出码如实为 1）、
> **zip → 改名换位原地替换**（v0.34.0）。清单升到 **schema 2**：每平台可带 `formats`
> （zip/deb/appimage），**对老客户端是加法**（它只读顶层字段，照样拿到默认的 zip）；
> 发布侧 `publish --format` 也是加法（三种形态分三步发布，谁也不冲掉谁）。
> 真机验收用**三份真 9.9.9 产物**（zip 83.5 MB / deb 61.9 MB / AppImage 66.3 MB）跑：
> 发布三步 → 清单三种形态齐、默认仍是 zip → **AppImage 形态真换文件并跑起来自报 9.9.9**、
> 坏包被拒且当前文件一动不动 → zip 形态原地替换到 9.9.9 → deb 形态下载校验并给出 `sudo dpkg -i`
> （本机无免密 sudo，只验到"命令给对了"，如实记录）→ 清单缺本机形态时退到默认包。
> **仍未做**：winget / pkg / Flatpak 通道、macOS 产物实测、Tauri 换壳、目标矩阵。

---

> **进度（v0.37.0，第五片：Windows 一键安装）**：`win_installer` 把产物 zip 打成一个
> **130.5 MB 的 `DeployFix-Setup.exe`**（PyInstaller onefile 内嵌载荷 + 产品图标），
> 装完**登记 HKCU 的 ARP 条目**（「应用和功能」可见、`winget uninstall` 找得到，**免管理员**）；
> 另加 **winget 三件套清单**（`InstallerType: exe` + `Scope: user` + 静默开关 +
> `AppsAndFeaturesEntries`），用 `winget validate` 判对错（**真机通过**）。
> **真机验收**：静默装（583 文件/155.1 MB）→ ARP 条目（直接读注册表）→
> **`uninstall.cmd` 真卸载（退出码 0、目录真删、数据保留）** → `Setup.exe --uninstall` 连 ARP 一起清 →
> `winget validate` 通过。**这条卸载路上一共挖出四个真 bug**（冻结产物忽略 `-m` 导致"卸载是假的"且退出码 0、
> POSIX 自删触发 bootloader 非 0 退出、`%~dp0` 末尾反斜杠把引号转义掉、`.cmd` 里中文注释乱码当命令跑），
> 最终改成**确定性两步**：卸载进程只删不占用的部分，剩下的由脚本在 exe 退出后收（Windows 先把脚本复制到
> `%TEMP%`）。**未达成（如实记录）**：`winget install --manifest` 被 winget 自身拦住 ——
> 需管理员开 `LocalManifestFiles`、且正式渠道要 https 源。
> **仍未做**：Flatpak、macOS 产物实测、Tauri 换壳、目标矩阵。

---

> **进度（v0.38.0，第六片：apt 仓库）**：`.deb` 的"分平台更新通道"补齐了发行版那一半 ——
> `release_repo` 把包发布成静态 **apt 仓库**（`pool/` + `Packages(.gz)` + `Release`），
> 管理员配一次源，之后 `sudo apt update && sudo apt upgrade` 即可（**不需要 root 建仓库**）。
> **真 apt 验收**：`apt update` → `apt-cache policy` 认出来自我们的源 →
> `apt-get --download-only install` 拉到的包 sha256 与产物逐字节一致；
> 反面（篡改索引不更新 Release）被 apt 当场拒绝。**未签名如实标注**（`[trusted=yes]`，ADR-8b），
> 但**索引哈希照样校验**。**两个真机坑**：`dpkg-scanpackages` 的 warning 写在 stdout（混进索引
> apt 直接拒绝整个源）；`Release` 里哈希段前**多一个空行**会让 apt 读不到哈希、
> 从而**完全不校验索引**（改坏索引也照样 update 成功 —— 第一版就是这么假通过的）。
> **仍未做**：winget 正式渠道（需 https + 管理员开 LocalManifestFiles）、Flatpak、
> macOS 产物实测、Tauri 换壳、目标矩阵。

---

## 8. 决策记录（ADR 摘要）

| # | 决策 | 理由 |
|---|---|---|
| 1 | 客户端只做 UI + 连接；引擎跟着目标走 | 让"先做 Windows 客户端"不必先还 Windows 平台账 |
| 2 | 远程优先 SSH stdio，而非常驻 agent 端口 | 过企业安全审查成本最低（复用现有 SSH 通道） |
| 3 | 容器后端**不在安装器里装/问** | 提权+重启会毁掉"免管理员一键"；许可风险 |
| 4 | 容器后端引导走"首启向导 + JIT 卡片"，调用系统包管理器 | 用户确认、不静默、可跳过 |
| 5 | KB 默认 BM25，向量检索可选下载 | 安装包体积与首启体验；agent 单文件化 |
| 6 | 数据（会话/审计）默认放客户端 | 合规友好、离线可用、多连接共用 |
| 7 | 不提供提权 helper | 安全/合规成本高于收益；超边界一律"给命令中止" |
| 8 | **UI 壳选型：✅ A 已落地（v0.15.0 是 Python 壳；**v0.56.x 起换成 Go 壳** —— `internal/clientshell` + `internal/nativewindow` 的 WebView2 原生窗口，见 `DECISIONS` D64）**；签名**暂缓**（开发阶段只要求"能正确安装 + 正常运行"）。不可逆约束不变：① 壳只加载 `/api/v1`，不碰引擎内部；② UI 只按 `capabilities` 分支；③ 壳是可替换件（**这条已被验证两次**：Python 壳 → Go 壳） | 选 A：引擎就是 Python，`pywebview`（Windows 上即 WebView2）+ `pystray` + PyInstaller **不引入 Rust/MSVC 工具链**，技能栈零迁移；B（Tauri）体积更优但需新工具链，留作后续优化项 |
| 8a | 壳的**降级链**：原生窗口 → **系统浏览器** → 只打印 URL；托盘可选（**现行四档**：⓪ `internal/nativewindow` 的 WebView2 → ① Edge `--app=` → ② 系统默认浏览器 → ③ 只打印地址，见 [client-shell.md](../release/client-shell.md) §2） | 实测本机（离线）装不上 `pywebview`/`pystray`，但**"装完能跑起来"不该依赖它们**：降级链保证任何环境都能用，补上依赖后自动升级体验 |
| 8b | **签名暂不做**（v0.15.0 复核：用户明确「开发阶段只需要能正确安装 + 正常运行」） | 影响记录：未签名的 Windows 安装包会触发 SmartScreen（"更多信息 → 仍要运行"），发同事试用时需口头说明；正式分发前必须补 EV 证书（P1 第 8 项） |

---

## 9. 进度

> ✅ **2026-10-08 二轮**：下表 **26 条交付物逐个核过"实现路径是否存在"—— 全部命中**；
> 两条标「未做」的（Flatpak / macOS 产物）**实测确实没有**对应实现，与表一致。
> ⚠ 但仍要看清**这张表的性质**：它是**计划书口径**（写的是"当时那一步做到哪"），
> 里面残留的 `client.py` / `linux_package.py` / `keychain.py` / `win_installer` 等
> **是当年那一版的落地记录**（现行 Go 落点见 §2.1 与各主题文档），**不逐条改写**。
> 真正"哪版发了什么"以 [roadmap.md](roadmap.md) 的版本账本为准。

| 阶段 | 状态 | 版本 | 备注 |
|---|---|---|---|
| P0 | ✅ 完成 | v0.13.0 | 协议/能力/生命周期/stdio agent/setup；验收 11/11（真实进程） |
| **P1.1 减重** | ✅ 完成 | v0.13.1 | KB 默认纯 BM25，向量改可选 extras（省 ~97MB 安装体积） |
| **P1 向导 + 后端引导** | ✅ 完成 | v0.14.0 | `deployfix setup` 三步向导（交互/只读/JSON）+ 平台×提权判定的后端安装引导 |
| **P1 引擎分发包** | ✅ 完成 | v0.14.3 | 代码+依赖+启动器+清单，干净环境自检；安装器与 P2 远程 agent 的直接输入 |
| **P1 安装器逻辑层** | ✅ 完成 | v0.14.4 | 免管理员装/验/卸（五条纪律有测试）；文档 [installer.md](../release/installer.md) |
| **P1 客户端壳** | ✅ 完成 | v0.15.0 | `client.py` + `deployfix client`：pywebview→浏览器→打印 URL 三档降级；托盘可选；17 项无 GUI 测试；文档 [client-shell.md](../release/client-shell.md) |
| **P1 可执行产物** | ✅ 完成 | v0.16.0 | PyInstaller onedir（数据文件自动收集 + 产物冒烟 + 平台如实标注）；文档 [client-packaging.md](../release/client-packaging.md)。**待办**：Windows 上真机构建、自动更新、签名（暂缓） |
| **P1 发布与更新通道** | ✅ 完成 | v0.17.0 → **v0.34.0** | `release.py`：清单 + 发布 + sha256 校验 + 壳后台检查（24h 节流、失败静默）**+ 自动替换（改名换位/先验后换/失败回滚，v0.34.0）**；文档 [release.md](../release/release.md)。**待办**：签名（暂缓）、CI 矩阵 |
| **P1 客户端安装器** | ✅ 完成 | v0.18.0 | `client_installer.py`：免费管理员装到用户目录 + 双击入口+ 装后自检 + 可回滚卸载（五条纪律有测试）；文档 [client-install.md](../release/client-install.md) |
| **P1 最后一公里真机验收** | ✅ 完成 | v0.26.0 | 真 Windows 上跑完整条：装（`--shortcut`）→ 状态 → 装好的入口能跑 → 卸载（保留数据）。**抓到并修掉两个真问题**：双击入口 `.vbs` 打开的窗口**隐形**（Win32 第一次 `ShowWindow` 被 `STARTUPINFO` 的 SW_HIDE 改写；应用侧自显 + 不抢焦点 + 真机 A/B 复验）、装到一半被打断后**无法续装**（认自家半成品，不识别的目录仍拒装） |
| **P1 整体** | ✅ 完成 | v0.13.1–v0.34.0 | 减重 + 向导 + 诊断包 + 引擎分发包 + 免管理员安装器 + 远程目标 + 客户端壳 + 可执行产物 + 更新通道 + 客户端安装器 + **真机验收（构建/安装/双击/卸载）** + **自动替换（v0.34.0，运行中也能换）**。**待办**：签名（用户暂缓）、CI 构建矩阵 |
| **P2 连接管理** | ✅ 完成 | v0.19.0 | 注册表（凭据只存引用）+ 体检 + 能力矩阵 + 重连/补发 + 跨连接审批桥；文档 [connections.md](../remote/connections.md) |
| **P2 远程一键部署** | ✅ 完成 | v0.20.0 | `remote_deploy.py` 编排线（开通道→引导→会话→事件流→本地审批→断线补发）；文档 [remote-deploy.md](../remote/remote-deploy.md) |
| **P2 接进 UI** | ✅ 完成 | v0.21.0 | v1 面 `connections*` / `remote/sessions*` + Web「远程目标」入口（矩阵/远程部署/审批桥）；接口不含凭据；SSE 带游标与心跳 |
| **P2 凭据真值接线** | ✅ 完成 | v0.27.0 | `keychain.py`：Windows 凭据管理器（ctypes 直调 `CredWriteW/CredReadW/CredDeleteW`）/ macOS `security -i` / Linux `secret-tool`；**明文不进 argv/日志/注册表**；`remote secret set|status|clear`；交付走 **askpass 助手**（`SSH_ASKPASS_REQUIRE=force`，秘密只活一次调用，助手按提示认题，非密码提示一律答 `no`）。真 Windows 实测写入→读回→删除全通过 |
| **P2 真机验收前置** | ✅ 完成 | v0.27.0 | `remote doctor`（ssh / **`SSH_ASKPASS_REQUIRE` 支持**（扫二进制，不靠版本号：真机实测 Windows 的 `ssh -V` 不往管道写）/ 凭据后端 / askpass 助手 / 分发包 / 每台目标凭据）+ `scripts/accept-remote.sh`（六步全链路，证据进报告）+ [remote-accept.md](../remote/remote-accept.md) |
| P2 剩余 | 🚧 待真机 | — | **对真 SSH 目标的端到端验收**（用户后续提供目标；本机侧已全部就绪，一条命令即跑）；多目标并行会话 |
| **P3 原生 Windows 引擎** | ✅ 完成 | v0.22.0–v0.31.1 | 进程/端口/清理/内存/服务读写/工具链 shim/GBK 控制台/平台检查按形态/compose 解析/**Shell 语义分流**/提权边界/**命令执行通道** **已还**；**六项真机验收**：窗口、local 自检、一键安装、脚本形态与退出码透传、免提权自启、**LLM 驱动的 `up` 真实部署成功**。途中修掉的真机 bug：`os.kill(pid,0)`、`select` 对管道（命令通道全废）、`-File` 吞退出码、`STARTUPINFO` 隐藏窗口、`schtasks onlogon` 需管理员、`signal.SIGKILL`、导入期路径常量 |
| **P1 补：界面填 LLM key** | ✅ 完成 | v0.31.0 | v1 三接口（`GET /llm` 只回掩码 / `POST /llm/key` 写入 + 校验 / `POST /llm/verify` 真发请求并脱敏）+ 「模型配置」面板 + 首屏提示；真机复验含"错 key 报 401、真 key 连通" |
| **P4 第一片：Linux 客户端** | ✅ 完成 | v0.32.0 | 同一 Python 壳在 Linux 上**真装真跑**：构建 `linux-x86_64` 产物（472 文件 / 223.6 MB，三条冒烟全过）→ 免 root 装到 `~/.local/share/deployfix`（`deployfix` 启动器 + `uninstall.sh`）→ 装好的入口跑 `version`/`templates`/`client --url-only`（HTTP 200）→ 卸载删目录保数据。修 `--url-only` 输出契约（地址独占一行）；加三平台标识矩阵 + **打包/安装器标识一致性**守卫 |
| **P4 第二片：系统级安装包（.deb）** | ✅ 完成 | v0.33.0 | `linux_package.py`：产物 → `.deb`（`/opt/deployfix` + `/usr/bin/deployfix` + 桌面入口 + 文档）；`Depends` 留空、容器后端**不进依赖**（ADR-3）、GTK 栈只 `Suggests`；真产物 223.6 MB → **61.9 MB**，解出来直接跑 v0.33.0。修两个真机坑：Windows 挂载盘 0777 让 dpkg-deb 拒包（staging 走临时目录 + 人话护栏）、onedir 无清单导致版本 0.0.0（改为问产物自己） |
| **P4 第三片：单文件 AppImage** | ✅ 完成 | v0.35.0 | `mksquashfs` + 钉死 sha256 的 type2 runtime（**不用 appimagetool**）→ **66.3 MB 单文件**（223.7 MB 载荷）；FUSE 真挂载 + `--appimage-extract-and-run` 双路跑通，界面 HTTP 200。最重的坑：**FUSE 挂载随主进程卸载 → 引擎"pid 还在、HTTP 不通"** → `AppRun` 先解包到缓存再 exec。另修权限归一化（挂载盘恒 777 把图标打成可执行）与 `unsquashfs -o` 偏移 |
| **P4 第四片：分平台更新通道（三形态三动作）** | ✅ 完成 | v0.36.0 | `installation_form()` 按事实认形态（`$APPIMAGE` / dpkg / `install.json` / 自己所在位置）→ **appimage 换文件**（先验后换 + 原子换位 + 回滚 + 至多留一份 `.old`）、**deb 只给 `sudo dpkg -i`**（ADR-7）、**zip 改名换位**；清单升 **schema 2**（每平台多形态，**对老客户端是加法**）。真机：三份真 9.9.9 产物（zip/deb/AppImage）+ 真 HTTP 源全链路通过 |
| **P4 第五片：Windows 一键安装（Setup.exe + winget 清单）** | ✅ 完成（winget 渠道受环境限制） | v0.37.0 | `win_installer`：产物 zip → **130.5 MB `DeployFix-Setup.exe`**（onefile 内嵌 + 图标），装完登记 **HKCU 的 ARP**（「应用和功能」可见、免管理员）；winget 三件套清单 + **`winget validate` 通过**。真机：静默装（583 文件）→ ARP → **`uninstall.cmd` 真卸载（退出码 0）** → `Setup.exe --uninstall` 连 ARP 一起清。卸载路上四个真 bug 全修。**未达成**：`winget install --manifest` 需管理员开 `LocalManifestFiles` + 正式渠道要 https 源 |
| **P4 第六片：apt 仓库（deb 的更新通道）** | ✅ 完成 | v0.38.0 | `release_repo`：`.deb` → 静态 apt 源（`pool/` + `Packages(.gz)` + `Release`），**不需要 root**；管理员配一次源后 `apt update && apt upgrade` 即可。**真 apt 验收**：认源、拉到包且 sha256 一致、篡改索引被拒。两个坑：`dpkg-scanpackages` 的 warning 写在 stdout；**`Release` 哈希段前多一个空行 → apt 完全不校验索引**（假通过） |
| P4 剩余 | ⏳ | 后续 | **winget 正式渠道**（https 托管 + 管理员开 `LocalManifestFiles`）、**Flatpak**（需 flathub runtime）、**macOS 产物实测**（标识已钉住，**本机无 mac**；构建命令与命名已写在 [client-packaging.md](../release/client-packaging.md) §12）、**pkg 安装包**（需 mac）、**Tauri 换壳**（ADR-8 已选 Python 壳）、**目标矩阵**（macOS launchd/brew、Windows Server SCM —— 分别需要 mac 与管理员） |
