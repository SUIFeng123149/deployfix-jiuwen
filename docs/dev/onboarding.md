# 妙手（DeployFix）对接文档（Handover / Onboarding）

> 状态：**内容核对到 v0.56.174**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：接手继续开发的首读 —— 代码地图（§4，Go 包）+ 核心机制（§5，改之前必读）+ 开发配方 / 测试纪律 / 坑清单。**

> **维护（改动时看这段）**：
> - **改产品** ⇒ 只改 `src/internal/**`（Go）；开工前过 [go-architecture.md](go-architecture.md) 的 **§10.4 硬检查清单**，要教训**按编号搜** [go-lessons.md](go-lessons.md)（**别通读**）；
> - **跑构建 / 测试** ⇒ **先 `cd src`**：`go build ./...` / `go test ./... -count=1` / `gofmt -l .` / `go vet ./...`；
> - ⚠ **Go 模块根 = `src/`**（`src/go.mod`，模块路径 `deployfix/src`）—— 所有 `go` 命令**先 `cd src`**；
> - **本文只写"现在是什么样"**：已完成的功能清单不在这里重复（按主题查 [roadmap.md](roadmap.md)，未做的查 [client-roadmap.md](client-roadmap.md)）；
> - **数字一律现算，别手抄**（下面每个数都给了命令）；`tests/test_docs_consistency.py` 会拦死指针、
>   Python 时代命令与写死的计数。
> - 相关：[web-api.md](web-api.md)（界面接口面）· [flowchart.md](flowchart.md)（流程两图）· [golden-snapshots.md](golden-snapshots.md)（金标机制）· [local-deploy.md](../use/local-deploy.md)。

---

## 目录

| § | 内容 |
|---|---|
| §1 | 五分钟上手（环境事实 / 三条确定性命中的坑） |
| §2 | 项目定位（四种用户入口） |
| §3 | 架构总览（一次会话的数据流） |
| §4 | 代码地图（Go 包 + 规模判据） |
| §5 | **核心机制（改之前必须懂）** |
| §6 | 常见开发任务（可复制配方） |
| §7 | 数据与存储布局 |
| §8 | 测试与验收纪律（三档 / 闸门 7 道 / 金标） |
| §9 | 已知坑（血泪清单，改代码前扫一眼） |
| §10 | 接手第一步 Checklist |

---

## 1. 五分钟上手

```bash
# 环境：Linux / macOS；Windows 必须 WSL2（Docker Desktop 开 WSL Integration）

# ── ① 产品（Go，唯一实现）—— **所有 go 命令都在 src/ 里跑** ────────────────
cd src
go build ./...                            # 构建全部包
go test ./... -count=1                    # 全量单测（含金标重放 + 快照指纹守卫）
gofmt -l . && go vet ./...                # 格式（输出必须为空）+ 静态检查
cd ..

# ── ② 跑产品命令（装好的产物或开发档产物）─────────────────────────────────
DeployFix.exe init                        # 生成 ~/.deployfix/config.toml → 填 api_key
export DEPLOYFIX_API_KEY=sk-...           # 也可不落盘，用环境变量
DeployFix.exe doctor                      # 连通性体检（LLM + Ollama 就绪度 + embedding 缓存）

# 三种入口，先跑内置演示项目（确定性故障，不烧钱）
DeployFix.exe up demo                     # 44 秒：接入 → 自检 → 复现 NameError → 改一行 → 起服务 → 200
DeployFix.exe ask "把 examples/failing-compose 部署起来" --project examples/failing-compose
DeployFix.exe diagnose examples/failing-compose
```

**关键环境事实（踩过的坑）**

| 现象 | 原因 / 处理 |
|---|---|
| **`go` 命令报找不到模块 / 什么都没跑** | **忘了 `cd src`** —— Go 模块根不在仓库根（2026-10-07 起）。这是新布局下最高频的一脚 |
| `gofmt -l` 没有输出但 rc 非 0 | `gofmt -l` **有差异时 rc 仍是 0**；判据是**输出为空**，不是 rc（见 `go-lessons.md` 第 95 条） |
| LLM 全部失败但网络正常 | shell 里 `http_proxy` 指向未启动的 Clash → 网关会自动剥离代理直连重试；探测本机服务一律 `ProxyHandler({})` / `NO_PROXY` |
| 引擎起不来、报「端口 8988-8998 全部被占用」 | 多半是 **Windows TCP 排除段**（`netsh interface ipv4 show excludedportrange protocol=tcp`），不是谁占着 → `DeployFix engine start --port 19188` |
| 首次 `kb sync` / 检索很慢 | fastembed ONNX 模型首次下载（~百 MB，走 hf-mirror）；缓存在 `~/deployfix-data/models` |
| 测试里不想下载模型 | 参考 `internal/kb/search.go` 与 `internal/kb/golden_test.go`（打桩 embedder + vector.search） |

---

## 2. 项目定位（先对齐语义）

**目标**：拿到任意开源项目，在"主机环境对齐项目需求"前提下**成功部署并运行**；失败自动排障修复。

| 入口 | 意图 | 落到哪 |
|---|---|---|
| `deployfix ask "<自然语言>"` | Agent 判定 `deploy` / `preflight` / `debug` / `other`（判不准就**反问**） | §5.11 |
| `deployfix ask`（无路径） | 匹配组件模板 / LLM 兜底**建工程** → 再部署 | §5.11 零项目入口 |
| `deployfix up <path\|url>` | 部署托底（mission=`bringup`），**前置环境自检闸门** | Agent 循环（§5.13） |
| `deployfix diagnose <path\|url>` | 排障（mission=`""`） | Agent 循环 |
| `deployfix selfcheck [项目]` | 只做部署前环境自检 | §5.13 |
| `deployfix templates` | 列出内置组件模板（16 个） | §5.11 / §5.14 |

`up` 与 `diagnose` 共用同一 Agent 引擎，仅**系统提示词、预算、压缩阈值**不同。

---

## 3. 架构总览

```text
                    ┌──────────── CLI (internal/cli，手写命令树) ────────────┐
                    │ ask / up / diagnose / selfcheck / check / gc / …      │
                    └───────┬──────────────────────────────┬─────────────────┘
                            │                              │
              intake/ 接入与识别                    envfingerprint 环境指纹
        (discover / detect / stackid / k8s_parse /   (runtimes / tools / 端口 / 磁盘 / 代理)
         intent / envreq / scaffold ← 无项目时建工程)          │
                            │                    selfcheck ← 部署前自检闸门
                            └────────────┬─────────────────┘
                                         ▼
                        internal/agent  Agent 循环（ReAct + function calling）
        ┌──────────────┬─────────────────┼──────────────────┬──────────────┐
        ▼              ▼                 ▼                  ▼              ▼
   sandbox/         tools/            llm/                verify/        kb/
   审批+快照     工具层+注册中心     网关(DeepSeek→Ollama)  验证八策略      知识库+检索
        │              │                 │                  │              │
        └──────────────┴──────── internal/store（审计/状态）┴──────────────┘
                                         │
         agent/rollback · gc · checker · deps · web · webstatic · deployed · procs
```

**一次会话的数据流**：接入（`intake.PrepareProject`）→ 指纹（`envfingerprint.Collect`）→
Agent 循环（LLM 决策 → 工具执行 → 审批 → 审计/快照）→ 验证（`verify_probe`）→
成功则 `mark_done`（案例沉淀 + KB 索引）或转人工（ESCALATE）→ 退出收尾（bg_pids 落盘 + 会话 GC）。

---

## 4. 代码地图（Go 包）

> 口径：**Go 是唯一实现**，代码在 `src/`（Go 模块根 = `src/go.mod`，模块路径 `deployfix/src`）。
> 遇到旧名字按这张表换算：`core/agent.py` ⇒ `internal/agent`；`cli/main.py` ⇒ `internal/cli`；
> `tools/builtin.py` ⇒ `internal/tools`；`tests/test_*.py` ⇒ 对应的 `go test`。

**规模判据（现算，别手抄）**

```bash
cd src
go list ./... | wc -l                                   # 全部 Go 包
go list ./internal/... | wc -l                          # internal 包
go list ./cmd/... | wc -l                               # 可执行入口
go list ./acceptance/... | wc -l                        # 真机验收程序
ls -d testdata/golden/*/ | wc -l                        # 金标域
find . -name '*.go' ! -name '*_test.go' | wc -l         # 非测试文件数
find . -name '*_test.go' | wc -l                        # 测试文件数
```

**顶层入口（`src/cmd/`，9 个）**：`deployfix`（引擎 + CLI，主入口）、`deployfix-client`（客户端壳）、
`deployfix-setup`（单文件安装器）、`deployfix-installer` / `deployfix-client-installer`（安装逻辑层）、
`deployfix-win-installer`（winget 清单）、`deployfix-linux-package`（.deb / AppImage）、
`deployfix-release` / `deployfix-release-repo`（发布与 apt 仓库）。

**按职责找包**

| 你要做的事 | 看哪里 |
|---|---|
| **改产品（唯一实现）** | `src/internal/**`（Go）+ [go-architecture.md](go-architecture.md)（§10.4 开工前硬检查清单）+ [go-lessons.md](go-lessons.md)（按编号搜） |
| **跑构建 / 测试** | **先 `cd src`**：`go build ./...` / `go test ./... -count=1` / `gofmt -l .` / `go vet ./...` |
| **改 / 看金标** | [golden-snapshots.md](golden-snapshots.md)（冻结快照 + `snapshot.json` 指纹；`regen.py` 已退役） |
| **理解机制**（Agent 循环 / 护栏 / 审批 / 验证 / KB / 依赖编排） | **本文 §5** |
| **追查 Python 当年的实现** | `bash python-reference/extract.sh` 解包后读，见 [`python-reference/README.md`](../../python-reference/README.md) |

### 4.1 入口与编排

| 包 | 职责 | 改它的时候注意 |
|---|---|---|
| `internal/cli` | 全部 CLI 命令 + 主流程 + `ask` 路由 + 建工程流程 + 自检闸门 | 命令树是**生成物**（`tree.go` 头注写了重生成步骤）；`run_diagnose` 是 up/diagnose/resume/ask 的公共实现，**签名改动要评估四处** |
| `internal/intake` | 路径/URL 接入 → ProjectProfile；形态识别（compose/dockerfile/script/systemd/helm/k8s/local）；意图判定；环境需求提取；组件模板渲染 | 优先级 compose>dockerfile>script>systemd>helm>k8s>local；`health_targets` 是**服务标签**不是地址；LLM 产出的 location 必须先归一化 |
| `internal/reuse` | 跨会话复用/增量部署 + 环境经验沉淀 | **只读探测，一个字都不改**；无事实时不许往提示词塞噪声 |
| `internal/services` | 服务定义单一事实来源（`ServiceSpec`：镜像/端口/分类/别名/就绪探测） | `DepKeys` 由它派生；镜像来自 `versions.toml`，别在别处再写死 |
| `internal/compose` | compose 命令解析（唯一入口）：插件 → standalone → podman → nerdctl → 回落 + TTL 缓存 | 真 Windows 实测：只探插件会**误报 compose 不可用**；有源码守卫禁止硬编码 `docker compose` |
| `internal/selfcheck` | 部署前环境自检（十一类检查 + 自动修复 + 逐源拉取 + 工具链对齐） | 修复边界见 §5.13；`runner`/`prober`/`sleeper`/`progress` 可注入，别直接调 subprocess |
| `internal/toolchain` | 宿主工具链四级对齐（wrapper / 本机 / 用户级安装 / 容器兜底）+ shim | 新增工具见 §6.7；**不碰 /usr、不 sudo、不改 shell 启动文件** |

### 4.2 核心循环

| 包 | 职责 | 关键点 |
|---|---|---|
| `internal/agent` | Agent 循环：LLM 调用、工具分发、**四道护栏 + 预算闸门**、压缩、终局判定、案例沉淀 | 改动前先读 §5.1–5.4；护栏顺序不能乱 |
| `internal/agent/state.go` | 状态 + `AllowedTransitions` | 加状态边要同步单测；**状态机不参与决策**（见 §5.2） |
| `internal/store` | SQLite：sessions / commands / patches（含 diff 列）+ 迁移 | 加列用 `PRAGMA table_info` 幂等迁移 |
| `internal/events` | 事件总线（CLI 渲染 / Web SSE） | |
| `internal/agent/rollback.go` | 会话回滚（文件 + 按形态的服务清理） | compose 必须 `-f`（子目录项目） |
| `internal/sessionstate` | **本机库唯一词表**：11 个 agent 态 + `CANCELLED`/`BLOCKED`/`ERROR`，终态 6 个 | `gc.Recyclable` 委托它；新增终态只改这一处 |

### 4.3 工具与沙箱

| 包 | 职责 | 关键点 |
|---|---|---|
| `internal/tools` | ToolSpec/ToolResult + `execute`（**全异常捕获**）+ 14 个内置工具 + 注册表 | 工具异常绝不冒泡到循环；加工具见 §6.1 |
| `internal/sandbox` | 命令分级 T0–T3 + 危险模式 + 决策 + 文件快照 | 加命令族时**插入顺序**即安全语义（先匹配先赢） |
| `internal/proc` | 子进程输出容错解码（`DecodeOutput`）+ 运行原语 | 中文 Windows interop 输出 GBK；新增调用必须走它 |
| `internal/shellenv` | Shell 语义分流：按平台走 `sh -c` / PowerShell / `cmd /c` | `powershell -Command` 不天然透传退出码、`-File` 会吞掉脚本内失败（两个都是假绿） |

### 4.4 验证 / 知识库 / 网关 / 依赖 / 周边

| 包 | 职责 | 关键点 |
|---|---|---|
| `internal/verify` | 验证八策略 + 原子探测 + 等待原语 + 事件语义化 | **checker 与它同源**，改判定要两边一致（§5.6） |
| `internal/kb` | 检索编排：签名 fast-path + 向量 + BM25 + RRF + rerank + `HarvestIndexCase` | 向量不可用时自动降级并记 `vector_error`；`search()` 结果带 `mode` |
| `internal/llm` | provider 链（sticky）+ 代理/直连双路由 + SSE 流式 + Ollama 就绪探测 | 提示词是行为的一部分，改完跑评测 |
| `internal/deps` | 依赖探测（四源聚合）+ 16 类模板编排 | §6.3 |
| `internal/checker` | 回归保护（6 类探针 + GHA 模板） | §5.10 |
| `internal/gc` | 会话 GC + 孤儿目录 + 残留进程（防 pid 复用） | §5.12 |
| `internal/eval` | 评测跑批（场景 × 轮次，T3 违规审计） | 闸门不代开，跑前自己 export |
| `internal/httpapi` | HTTP 路由 + SSE + 审批桥 + 回放 | 路由表与 [web-api.md](web-api.md) 双向守卫 |
| `internal/web` | **Web 面的生产装配**：把各层接到 `httpapi` 的注入面 | 没接的钩子 = 端点不注册（404） |
| `internal/webstatic` | 界面源（`static/index.html`，`go:embed`） | 改界面要跑 `_scratch/ui_pin.py`；`UI_VERSION` 必须等于包版本 |
| `internal/envfingerprint` | 环境指纹（运行时/工具/端口/磁盘/代理） | |
| `internal/config` | `DEFAULT_CONFIG_TOML` **默认值单一事实来源** | 新配置项必须同时写进模板注释 |

**部署后管理**：`internal/procs`（按项目登记后台进程，停止前过两道锁）· `internal/deployed`
（`stop`/`down`/`purge` 三层语义 + 日志 + 再启动）· `internal/storage`（存储位置：清单现算、
数据目录可搬、清临时残留）· `internal/folderpick`（系统目录选择器，短命子进程）。

### 4.5 客户端化与发行链

| 包 | 职责 | 关键点 |
|---|---|---|
| `internal/protocol` | 引擎协议 v1：NDJSON 帧 / 版本协商 / `ok`·`fail`·`event`·`approval_request` | **单行不变量**（含 U+2028/2029）、8MiB 帧上限；规格见 [protocol.md](protocol.md) |
| `internal/capabilities` | 能力表（host/container/forms/services/toolchains/llm/kb） | **UI 唯一分支依据**（禁止按客户端 OS 分支）；只读、绝不联网安装 |
| `internal/agentstdio` | stdio agent（SSH 传输用它） | 复用 `SessionWorker`；`seq` 与 worker 同源 |
| `internal/engine` | 引擎生命周期（start/stop/status/serve） | `engine.json`/`token`/`engine.log`；幂等 start、端口顺延、token 轮换 |
| `internal/clientshell` | 客户端壳：引擎管家 + 界面打开（WebView2 → Edge app → 浏览器 → 打印 URL） | 壳可替换、不含业务逻辑；降级链保证装不上 GUI 依赖也能用 |
| `internal/nativewindow` / `internal/tray` | WebView2 原生窗口 / 托盘 | |
| `internal/setupinstall` / `internal/setupwizard` | 安装动作的四个缝（Inno 内层用）/ 开箱向导（LLM → 容器后端 → 自检） | 非交互/非 TTY **纯只读**；含 `sudo` 的命令不代跑 |
| `internal/install` | 免管理员安装器（装到用户目录 + 入口 + 清单 + 卸载） | **清单必须在所有文件写完之后算**；卸载默认保留 `~/.deployfix` |
| `internal/artifacts` | 产物命名与落点的**唯一事实来源** | `deployfix-<kind>-<platform>-<arch>-<version>[.<ext>]`；平台词表 `windows\|linux\|macos` + `x86_64\|arm64` |
| `internal/packaging` / `internal/release` | 引擎分发包 / 发布与更新通道（清单、下载校验、自动替换、apt） | 版本**按数字比较**；下载包**必须 sha256 校验**；提权步骤永不代跑 |
| `internal/remote` / `internal/connections` / `internal/secrets` | SSH 传输 / 连接管理 / 凭据真值 | `ssh_argv` 是**参数契约**；凭据**明文绝不落盘**；T3 永不自动放行 |
| `internal/diag` | 一键诊断包：收集 → 脱敏 → zip | **绝不打包密钥**（两道防线，有测试反查整包） |
| `internal/winhost` / `internal/winservice` / `internal/winres` | Windows 原语 / 服务形态 / 资源段 | 只有原生 Windows 才用裸名，interop 一律 `.exe`；拿不到一律降级（绝不抛/绝不猜） |

---

## 5. 核心机制（改之前必须懂）

### 5.1 Agent 循环时序（`internal/agent`）

```text
while True:
  取消? → 预算? → 需要时搭桥回 DIAGNOSE → 压缩 → LLM 调用（故障退避×4）
  → 无工具轮?（2 次上限）→ 处理工具调用（控制工具被拦截）→ 探索护栏 → 写偏航提示
  → 停滞护栏 → 修复尝试护栏 → 底部预算检查
```

**两条铁律**：
1. **护栏必须先于底部预算检查**（否则预算先到，护栏永远没机会给原因）；
2. **计费口径 = 每次工具调用 +1**（审批等待、LLM 退避、阻塞等待不计）。

### 5.2 状态机（`internal/agent/state.go`）

```text
INTAKE → FINGERPRINT → DIAGNOSE → PLAN → APPROVE → EXECUTE → VERIFY → SUCCESS → HARVEST(终态)
                          ↑__________|         |___________|         |___________|
                          └── 计划被拒/空计划回 DIAGNOSE；APPROVE→PLAN（修订）/VERIFY（跳过执行）
ESCALATE → DIAGNOSE（人工介入后可续）
```

非法转移**只告警不崩溃**；新增边要同时加测试。

> ⚠ **状态机不参与任何决策**：`a.flow.State` 全仓库只有 4 个读点（`stateBefore` / `progressed` 判据 /
> 停滞签名 / EXECUTE 进入条件）。工具可用性、审批分级、提示词、预算阈值、`resume` **全都不看它**。
> 真正的决策在「模型选工具 + 6 个计数器 + 预算闸门」里 —— 把它当**阶段时间线**读，别指望它拦住什么。
>
> `OBSERVE` **没有入口，这是有意的**：本产品的"观察"是模型自己调工具做的，硬造入口只会让时间线说谎。
>
> **可交互配图**：[图：Agent 状态机 11 态](../.archify/lifecycle-agent-state-machine-20261014-143331/agent-state-machine.html)

### 5.3 四道护栏 + 一道预算闸门（阈值在 `config.agent`）

> ⚠ **按代码写，不凑成五道**：现行实现里只有 **4 道是"护栏"**（各有 `*Streak` 计数与 warn/stop 两档），
> 第 5 项 `budgetGate` **是预算闸门、不是护栏**。代码自己的注释把写偏航那道德称为"护栏 #4"。

| # | 机制 | 触发阈值（`internal/config/default_config.toml` 的 `[agent]`） | 动作 |
|---|---|---|---|
| 1 | **探索护栏** | `explore_warn_rounds=6` / `explore_stop_rounds=10` | 6 注入收敛指令，10 转人工（**必须早于** `max_iterations`） |
| 2 | **写偏航提示** | `write_warn_rounds=6` | 注入收口提示，**只提示不终止** |
| 3 | **停滞护栏** | `stall_warn_rounds=3` / `stall_stop_rounds=6` | 3 提醒换策略，6 转人工 |
| 4 | **修复尝试硬护栏** | `fix_attempts_limit=3` | =3 注入收口指令，超限转人工；验证成功或新计划归零 |
| — | **（预算闸门，非护栏）** | `max_iterations`（排障 30 / 托底 90）、`budget_warn_pct=60`（**只发事件、绝不阻塞**）、`budget_ask_pct=85`、`closure_reserve_pct=20`、`max_continuations=3` | 强制收口点 = `min(100-closure_reserve, budget_ask)` = **默认 80%** |

代码落点：护栏计数与判定在 `internal/agent/agent.go`，预算闸门在 `internal/agent/budget.go`。
`budget_warn_pct` 那档**只发事件绝不阻塞**有真机事故背景（warn 级走询问 = 界面上没有可点的卡片 ⇒ 干等）。

**"推进"的定义**：成功 T1+ 写 / **成功的** verify_probe / 控制工具 / 状态变化。失败验证**不算**。

### 5.4 审批四层（`internal/sandbox`）

- 分级：analyzer 规则表（T0 读 / T1 项目写 / T2 系统级 / T3 危险）+ 项目外绝对路径≥T2 + 未知命令 T2；
- 决策：T0 auto、T1 confirm-once（会话级记忆，exec 与 verify 共享）、T2 每次、T3 需输入 `danger` 且**无快照自动预建基线**；sudo/su 直接拒绝；
- **verify 写操作（compose up / docker build）走 T1 通道**，拒绝→只读降级；
- CLI `--yes` **不越过 T3**；Web 审批桥超时/取消会解除阻塞；
- 加新命令族：在 analyzer 规则表**正确位置**插入（顺序即优先级），并补 `roots_test` 断言。

### 5.5 工具层约定

- 只读工具零审批；`exec_command` 字符串形式**拒绝 shell 元字符**（本工具不走 shell）；
- `fs_patch`：`old` 必须唯一匹配、支持 `delete: true`、写前快照；
- 输出截断：`_cap` 取尾部（日志类），`read_file` 取头部（读文件语义）；
- **`log_index` 由注册表统一补**：每次工具调用把完整输出落 `logs/<NNN>-<工具名>-run.err`；
- **schema 描述 = 对 LLM 的契约**，行为变了必须同步描述；
- schema 一律用 `prop` / `propDefault` / `toolParams` 生成，带属性的 schema 一律 `additionalProperties:false`。

### 5.6 验证策略（`internal/verify`，**共 8 个**）

`VerifyCompose` / `VerifyDockerfile` / `VerifyScript` / `VerifyLocal` /
`VerifyServices` / `VerifySystemd` / `VerifyK8s` / `VerifyHelm`（权威清单在 `verify.go` 包注释里）。

| 形态 | 判定要点 |
|---|---|
| compose | up → **30s 稳定窗口**（全 Up + 重启计数不增长 + 无 unhealthy/paused + ps 非空）→ 端口/HTTP |
| dockerfile | build → 10s 存活 → **EXPOSE 映射端口 + HTTP 探测**（5xx/不可达失败） |
| script | 脚本退出码 → 端口 **OPEN**；**不靠"输出里有没有关键字"**判成败 |
| local | **端口权威**（interop pid 不可靠）；无端口且无进程 = 失败 |
| services | 服务 active（Windows 走 `RUNNING`）+ 端口 OPEN；拿不到状态时**降级端口** |
| systemd | systemd 双检；无 systemd → 降级端口 |
| k8s | Pod 就绪 + Service 端点 / Ingress 后端 / TLS 证书 + 标签四规则；**确认不了 ≠ 通过** |
| helm | release 状态 **+ Pod 就绪深检** |

原子探测：端口**双栈**（127.0.0.1→::1）、HTTP **https 回退**、`ProxyHandler({})` 绕过 shell 代理。
**`internal/checker` 的探针直接复用这些函数** —— 改判定必须保证两边一致。

### 5.7 知识库闭环

```text
成功会话 → HarvestSession（签名 + 写级命令步骤 + patch diff 摘要）
        → kb.db cases 行 + HarvestIndexCase（bm25 + 向量，write-through）
未来项目 → kb_search：① 签名 fast-path（完全一致）② 向量+BM25 RRF（相似）
        + ③ 项目自身 GitHub Issue 实时检索
```

BM25 用 **trigram** 分词（中文可命中）；文档向量用 `embed_docs`（bge 类非对称模型）；
换 embedding 模型必须 `kb reindex`（集合元数据守卫会拦）。

### 5.8 依赖编排（`internal/deps`）

- 探测四源聚合（spring 配置精确项优先 + pom/requirements/package.json 提示项），`deploy_method == "local"` 才启用；
- **16 类模板**（`services.DepKeys`：有镜像且 `Dep=true` 的那些；共 23 个组件，其余 7 个是脚手架专用）；
- 多实例宿主端口自动递增；kafka `ADVERTISED` 跟随宿主端口；
- 加模板：`services` 注册表 + `service_block` + 检测三表各加 needle + 测试。

### 5.9 LLM 网关

- provider 链按 priority；成功后 `cursor = idx`（**sticky 到成功者**，不是下一个）；
- 代理/直连：`trust_env` 切换（**不改全局环境变量**——线程安全）；直连成功后记忆，后续直连优先；
- 全部失败时对本地 provider 附 Ollama 模型就绪度提示。

### 5.10 回归保护

`deployfix check`：`--init` 生成 `deployfix-check.yml`（**6 类探针**：`compose_ps` / `http` / `port` /
`service` / `k8s_pods` / `helm_releases`），执行时只读、**占位探针判失败**；
工具缺失 / 超时**也判不通过**（v0.56.176 起：`[!] … 环境限制，这次没查成` + 末尾
`✗ 检查未执行完：N 项…` + 退出码 1 —— 纪律是「没查 ≠ 通过」，缺工具不该判**失败**，
但更不能报**通过**）；`--init --ci` 生成 GHA 模板。`up` 成功收尾会自动 `--init` 一次再跑一次。

### 5.11 自然语言入口

`ask` → `classify_intent`（LLM JSON；失败→规则兜底：卡住/失败 > 环境/需要 > 部署）→

| 意图 | 行为 |
|---|---|
| deploy | `run_diagnose(mission="bringup")` |
| preflight | `extract_requirements` → `compare_requirements`（宽松系列语义）→ `merge_requirements`（同组件合并）→ 对比表 → 询问自动部署 → 是则进 deploy |
| debug | `run_diagnose(mission="")` |
| other | **反问澄清**（不再硬判成 deploy） |

项目定位优先级：`--project` > 自然语言提取 > 交互询问。LLM 给出的 location 先过占位词归一化
（`"null"`/`"None"`/`"无"` 等）再回退正则提取，并经"像不像项目"校验；不合格且非 `--project` 时改道建工程流程。

**零项目入口**：

```text
ask "帮我用 docker 部署 flink"（无路径）
  → match_templates（词边界匹配；命中多个 → 让用户选，--yes 取最高分）
  → 交互问参数（版本/端口/目录）——--yes 时全取模板默认值
  → generate_project：渲染（TOML facts/files + 钩子）→ 落盘 ~/deployfix-workspace/<组件>/
  → 预览 compose + 确认 → run_diagnose(mission="bringup")
模板未命中 → LLM 兜底生成 → 解析 yaml → 校验 services → 同样预览确认
```

**匹配规则**：ASCII 别名按**词边界**匹配（`redis` 不会命中 `redisson`）；CJK 别名只能按子串；
**不做模糊子串兜底**（宁可匹配不到，也不要把组件选错）；一句话命中多个组件 → 让用户选。

### 5.12 退出收尾

`write_bg_pids`（后台进程登记）→ `prune_sessions`（终态+超期+保留窗口三重条件）；
异常路径**必须** `set_state("ERROR")`（否则该会话永远不回收）；`gc` 另有孤儿目录与 `kill_pids`
（**cmdline 与 bg 日志名对号才杀**，防 pid 复用）。

### 5.13 部署前环境自检

`up` / `ask` 的 deploy 分支在**创建会话之前**跑一遍自检：有 `block` 项且 `[selfcheck].block_on_error=true`
→ 打印「需要你手动完成」编号步骤后退出（不进 Agent 循环，省 token，也避免把"环境没准备好"误判成"部署失败"）。

**先自动修，修不了才找人**：

| 检查 | 自动修复 | 修不了时（→ 中止） |
|---|---|---|
| platform | — | Windows 原生 → 给 `wsl -d …` 命令 |
| docker_cli / daemon | **WSL interop 拉起 Docker Desktop + 轮询等待** | 给安装 + WSL Integration 步骤 |
| compose | — | compose 项目缺插件 → 中止；其他形态 → warn |
| ports | **改 compose 宿主端口**（逐行替换、备份 `.bak`、同步 meta 与 health_url） | 无 compose 可改 → warn / 改写失败 → 中止 |
| memory / disk | —（改 .wslconfig 要重启 WSL、清镜像是破坏性操作） | 给精确手动步骤并说明为何不自动做 |
| 镜像未拉取 | **按 `[mirror].container_registries` 逐源尝试**（各自独立超时），成功后打回原始标签 | 拉取失败 → 中止 + 给 pull 命令与原因 |
| files | **CRLF → LF**（幂等） | — |
| llm | 自动探测本地 Ollama；密钥取 `api_key` **或** `DEPLOYFIX_API_KEY` | 无 provider / 未就绪 / **配置的模型不在本地** → 中止 |

边界原则：**只自动做幂等或可回滚的事**；涉及重启宿主、删数据、代填密钥的一律中止并列出「需要你手动完成」。

### 5.14 服务底座与版本表

```text
internal/services/versions.toml   ← 镜像与可选版本的唯一维护点（升级只改这里）
        │
        ▼
internal/services                 ← ServiceSpec{key,title,category,image,ports,aliases,health,dep}
        ├── internal/deps::DepKeys        （由 registry 派生：有镜像且 dep=true）
        ├── internal/deps::service_block  （镜像 + 端口映射来自 spec；env/healthcheck 留在原处）
        └── internal/intake/templates/*.toml（service = "<key>" → 镜像/端口自动取注册表）
```

规则：**同一个组件的镜像/端口/就绪探测只能有一处定义**。镜像一律固定 tag（禁止 `:latest`，契约测试守住）。

### 5.15 WebUI：入口化 API + 对话流 + 流式输出

| API | 对应 CLI | 说明 |
|---|---|---|
| `GET /api/meta` | — | 入口清单 + 模板目录 + 能力标记（前端据此布局） |
| `GET /api/templates` | `templates --json` | 同一份模板目录 |
| `POST /api/ask` | `ask` | 四意图判定 → 判不准就反问 → 部署前先确认目录/端口 → 起会话或返回自检 |
| `POST /api/selfcheck` | `selfcheck` | 结构化自检报告（`checks/fixed/manual/blocked`） |
| `POST /api/sessions` | `up` / `diagnose` | 直接起会话（mission 决定分支） |

**流式链路**：`LLM 流式增量` → `llm_start` / `llm_delta` / `llm_end` → `SessionWorker` 入队（单调 `seq`）
→ 浏览器 `EventSource`（断线用 `Last-Event-ID` 续传）。**未收到任何增量时自动回退非流式**。

**事件目录**（前端 `handleEvent` 必须与之一致）：`project_ready` / `selfcheck_report` / `llm_start` /
`llm_delta` / `llm_end` / `state_changed` / `state_warning` / `tool_call` / `verify_result` /
`case_harvested` / `approval_request` / `approval_result` / `session_cancelled` / `session_done`（`_hb` 为心跳）。

**会话模型（三类）**：**长期**（`SessionWorker` + sessions.db，入库/可续诊/回放）·
**临时**（`ProgressJob`，不写库，完成后按 TTL 销毁）· **浏览**（只读视图，不占运行槽）。

**模板库**是独立视图（`#library`）：搜索 + 分类筛选 + 卡片网格，可预览 compose 或一键填入。
前端有 `KNOWN_ENTRIES` 白名单：服务端返回页面不认识的入口（典型是**旧进程**）一律不渲染并告警。

---

## 6. 常见开发任务（配方）

### 6.1 加一个工具

1. `internal/tools` 写 handler（返回 `ToolResult`，异常由 registry 兜底）；
2. `buildRegistry()` 注册 `ToolSpec`（参数用 `prop` / `propDefault`，整个 parameters 用 `toolParams`）；
3. 若涉及写操作 → handler 内走审批（参考 `FsPatch`）；
4. 加测试：`internal/tools/roots_test.go` + `internal/sandbox/analyzer_roots_test.go` 风格；
5. **同步硬计数**：`internal/tools/golden_test.go` 与 `assembly_test.go` 里的 `!= 14`、
   `acceptance/p220` 的文案、`acceptance/p224` 的判据；
6. **刷新金标**：`testdata/golden/tools/expected.json` 的 `default_schemas` / `default_names` →
   `python _scratch/round_src/make_snapshots.py` 重算指纹；
7. 若给 `tools.FS` / `VerifyEngine` 这类接口加方法 → **所有实现者全部补齐**。

### 6.2 加一条状态边 / 护栏

- 状态边：`internal/agent/state.go` 的 `AllowedTransitions`（加边要同步单测）；
- 护栏：`internal/agent/agent.go` 读配置（`internal/config` 模板加注释）→ 循环里想清楚**插在停滞护栏之前还是之后** → 补金标（含"不误伤"用例）。

### 6.3 加依赖模板

见 §5.8；测试加在 `internal/deps/order_test.go` + `internal/deps/golden_test.go`。

### 6.4 加 CLI 命令

- 命令树是**生成物**（`tree.go` 头注写了重生成步骤）—— 手改会被下一次重生成冲掉，`_go_extras` 里记着 Go 侧新增项；
- 复用主流程时**不要改其签名**（四个调用方）；
- 新命令优先薄壳：逻辑放独立模块，便于单测；
- 加进 README 命令表。

### 6.5 加意图分支

`internal/intake`：`INTENTS` + 分类 prompt + 规则兜底关键词 + `internal/cli` 的 `ask` 路由 + 对应测试。

### 6.6 加组件模板 / 加自检项

- **组件模板是数据驱动**：在 `internal/intake/templates/` 加一个 `<key>.toml` ——
  `key/title/aliases/category` + `[[params]]` + `[facts]` + `[files]`（`{param}` 占位、`{image}` 取注册表镜像）；
  需要条件逻辑才用 `hook`。加完跑契约测试（会遍历全部模板，自动覆盖新模板）；
- **新增组件 checklist**：① 镜像 tag 必须**实际拉取验证存在**；② 别名遵守护栏（ASCII ≥3 字符、
  CJK ≥2 字符、跨模板不得互为子串）；③ 只做脚手架的组件在注册表里 `dep=false` 并在 `versions.toml` 加镜像；
  ④ 端口/健康地址要与 compose 一致（契约测试会校验）；
- **自检项**：`internal/selfcheck` 里 `report.add(Check(...))`，**必须给定性结论**（ok/warn/block）与**可执行 fix**，并补测试。

### 6.7 加一个宿主工具链

1. `src/internal/services/toolchains.toml` 加一段（`urls` + `container_image` 必填）；
2. `internal/toolchain` 的 need 映射把 `local_hint` 映射到它（`env_plan`/`selfcheck`/`tools` 命令自动带上）；
3. 若该工具的构建步骤要特殊化，改 `internal/intake` 的 `DeriveLocalSteps`；
4. 补测试：解析优先级（wrapper/host/过旧/已装/可装/容器/无）、真实归档解包（**不联网**）、shim 内容；
5. 文档同步 [toolchain.md](../ops/toolchain.md) 的"新增一个工具链"小节。

**边界**：只做「免 root、解包即用、可校验」的工具；需要 apt/系统服务的不要进这张表。

---

## 7. 数据与存储布局

```yaml
~/.deployfix/
├── config.toml                     # 默认值见 config.DEFAULT_CONFIG_TOML（唯一事实来源）
├── sessions.db                     # sessions / commands / patches(diff) 三表
└── sessions/<id>/
    ├── transcript.jsonl            # run_start/llm/tool（replay 数据源）
    ├── bg_pids.json                # 后台进程登记（gc --kill-stale）
    ├── logs/                       # 命令全文 + bg-<name>-<pid>-<ts>.log
    ├── backup/ + snapshots.jsonl   # 文件快照（rollback 数据源）
    └── ...
~/deployfix-workspace/<组件>/         # 自然语言建工程的默认落盘目录
├── docker-compose.yml + README.md（+ deploy.sh）
└── .deployfix-scaffold.json        # 生成时的镜像/端口/内存/健康地址（自检与验证的事实来源）
~/deployfix-data/kb/                # 可配置 kb.path
├── kb.db                           # cases / error_sigs / kb_fts(trigram) / kb_chunks
├── chroma/                         # 向量集合 kb_docs（metadata 记录 embedding_model）
└── fetch_state.db                  # kb sync 增量（kb_seen）
~/deployfix-data/models/            # fastembed ONNX 模型缓存（DEPLOYFIX_EMBED_CACHE 可覆盖）
```

> **`transcript.jsonl` 里只有 4 种记录形状**：`run_start`（会话开头一次）· `llm`（每次模型调用一条）·
> `tool`（模型主动调用的普通工具）· `tool` + `"internal": true`（引擎自己跑的内部探测，`mark_done` 强制验证时）。
> **控制类工具（`submit_plan` / `mark_done` / `mark_stuck` / `ask_user`）不单独落 tool 轨迹** —— 它们的调用已在
> `llm` 记录里，结局又都走了用户可见的通道（`ask_user` 的问答还额外发一条 `user_answered` 事件）。

**不要提交**：`kb/kb.db`、`kb/chroma/*`（仓库里存在但属数据）。有守卫（`internal/kb/write_test.go`）——
测试写脏它们会直接 fail；手工改动请 `git checkout --` 还原。

---

## 8. 测试与验收纪律

### 8.0 三档（**别搞混**）

```bash
cd src && go test ./... -count=1      # 全量单测：各域金标重放 + TestGoldenSnapshots（快照指纹）
cd src && gofmt -l . && go vet ./...  # 格式（**输出为空**才是判据）+ 静态检查（linux + windows 目标）
python3 _scratch/round_src/make_snapshots.py --check   # 只校验冻结快照指纹 → SNAPSHOT_VERDICT=OK

bash _scratch/inner.sh go ./internal/<包> TestXxx       # ① 内循环：只跑一个包 / 一个测试（**不算验收**）
bash _scratch/verify_remote.sh                          # ② 提交闸门（**判据**）
bash _scratch/run_all_acceptance.sh                     # ③ 真机验收全量（单独跑，看 results.tsv，不看 rc）
```

- **行为保护现在是两层 + 一层指纹**：**Go 金标重放**（`internal/<包>/golden_test.go` 读
  `src/testdata/golden/<域>/expected.json` 逐字节比）+ **真机验收** + **`snapshot.json` 指纹**
  （改数据不改指纹 = 红）；
- **加新功能只写 Go**（实现 + Go 断言：属性 / 结构 / 退出码 / 字节数）—— **不新建金标域、不写 `regen.py`**；
- **不许**为了提速把真实子进程 / 真实 IO 测试改成打桩（历史上真 bug 正是这么抓到的）。

### 8.1 提交闸门 = 一条命令

```bash
bash /mnt/d/.new_project/_scratch/verify_remote.sh
```

任一不过就 `gate_verdict=FAIL`（日志 `_scratch/verify_remote.log`）：

| # | 检查 | 判据 |
|---|---|---|
| 1 | `gofmt -l src/internal src/acceptance src/scripts src/cmd tests` | **输出必须为空**（⚠ 有差异时 rc 仍是 0） |
| 2 | `go vet ./...` ×2 | `GOOS=linux` + `GOOS=windows` 各一遍，**都必须 0** |
| 3 | `GOOS=windows GOARCH=amd64 go build ./...` | 交叉编译过（**Windows 上绝不 `go build`**，一律 WSL 里交叉编） |
| 4 | `go test -count=1 ./...` | 全部包 ok，无 FAIL（`-count=1` 关缓存） |
| 5 | **冻结契约快照** `make_snapshots.py --check` | 每域 `snapshot.json` 指纹必须匹配 |
| 6 | Python 守卫 **9 个文件** | 文档地图 / 死链 / **文档一致性** / 严格审计 / 界面源锚点 / 界面视图 / 主题 / 设置表单 / 模板选项 / 验收分档 |
| 7 | `ruff check tests src/testdata` | 用 venv 里的 ruff 可执行文件，**在仓库根**跑 |

**内循环**（改一行就跑，秒级，**不是验收**）：

```bash
bash /mnt/d/.new_project/_scratch/inner.sh go ./internal/agent     # 内部会 cd src；不加 -count=1
bash /mnt/d/.new_project/_scratch/inner.sh vet ./internal/agent    # 只对点名的包跑两遍 GOOS
```

**验收全量是单独一档**（不进闸门）：`bash _scratch/run_all_acceptance.sh`，
判读看 `_scratch/accept_sweep/results.tsv` 的 `ACCEPT_RESULT=`，**不看 rc**。
程序数**现算**：`cd src && go list ./acceptance/... | wc -l`。

### 8.2 测试写在哪（Go 约定，三条就够）

| 文件名 | 管什么 |
|---|---|
| `internal/<pkg>/assembly_test.go` | **装配守卫**：这个包该走真实现、不该打桩/不该直连 subprocess 的边界 |
| `internal/<pkg>/golden_test.go` | **契约对账**：拿 `src/testdata/golden/<域>/` 的冻结数据重放 |
| `internal/<pkg>/<主题>_test.go` | 具体行为 |

跨实现判据（需要参考实现才有意义的）**参考实现不在时会响亮 skip 并打印解包命令** ——
**不静默通过、不降级成"只跟自己比"**。

### 8.3 发版与会话收尾

用户提的任务全部做完后统一走《任务收尾仪式》（**现行口径以 `AGENTS.md` 铁律 3 为准**）——
bump **三处** → roadmap 版本行 → `_scratch/verify_remote.sh` 闸门 → commit → `git tag -a`（必须 == HEAD）
→ **构建 + 真机验收** → **文档同步** → handoff 收尾。

> **两档构建纪律没变**：**默认档**只构建到 `dist/gobuild/`（中间版本不发行）；用户明确说
> 「正式构建 / 出包 / 发行 / 打包」才走**正式档**（`dist/artifacts/` + 渠道 + 装机 + prune）。
> 可复制脚本：`_scratch/round_batch16/blockD/build_engine_release.sh`（引擎）、
> `build_client_release.sh`（客户端）、`build_setup_release.sh`（安装器，**载荷要显式给**）、
> `build_linux_packages.sh`（.deb / AppImage）。

---

## 9. 已知坑（血泪清单，改代码前扫一眼）

| 坑 | 结论 |
|---|---|
| 计划被拒后状态停在 PLAN | 已补 `PLAN→DIAGNOSE` 边；新增回退路径先查状态表 |
| 失败验证被算作"推进" | 已改为仅 ok 计入；加"推进来源"时保持该口径 |
| `verify_probe` 曾无审批执行写操作 | 已接 T1 通道；**任何工具内部写操作都要走审批** |
| 审批"先弹窗后拒 cwd" | 顺序要求：**先做机械校验，再进入审批** |
| `docker compose down` 不带 `-f` | 已修；所有 compose 调用都要走 `internal/compose` 的解析 |
| BM25 unicode61 中文失效 | 已迁移 trigram（旧库自动迁移） |
| 文档向量误用 query 模式 | 索引用 `embed_docs`、查询用 `embed`，别混 |
| harvest 步骤过滤死代码 | 曾因"argv[0] in (docker/git) 提前 continue"导致 compose 步骤永不沉淀；现在按 **tier≥1 + exit 0** |
| 案例只进 cases 表不建索引 | write-through（`HarvestIndexCase`）已接；新写入路径记得调用 |
| `--yes` 越过 T3 danger 词 | 已修（yes 审批器拒 T3） |
| pid 复用误杀 | `kill_pids` 校验进程 cmdline 与 bg 日志名 |
| 内部异常会话永不回收 | 异常路径必须写 `ERROR` 终态 |
| WSL interop 进程 pid 不可靠 | 判定以端口为准；清理用 Windows 侧 taskkill |
| 代理环境变量污染并发 | 网关用 `trust_env`，**禁止再改全局环境变量** |
| `--yes` 与 `--no-auto` 同时给出 | **`--no-auto` 优先**并提示（"不部署"是更保守的显式诉求） |
| LLM 把「URL + 说明文字」整段当 location | 凡"LLM 产出直接当参数用"的字段，都要在边界处归一化；**URL 不含空格、本地路径可含空格**，别一刀切 |
| 本机 `mvn` 版本过旧 | 过旧**等同于没有**（否则构建出的产物/插件行为不可预期） |
| 工具链 PATH 只对 DeployFix 派发的命令生效 | 用户级安装**不改** shell 启动文件、不动 `/usr`，这是有意为之（不污染用户环境） |
| 别假设向量检索可用 | 默认**纯 BM25**；写新代码时**不得**直接 import 向量库，用 `KnowledgeBase.mode` 判断 |
| 向导/引导类代码的"改动纪律" | 只读模式（`--yes`/`--json`/非 TTY）**绝不**写文件、装东西、起进程；写用户配置前先备份 `.bak`，且**行级替换保留注释** |
| 诊断包/日志类功能**必须先脱敏再落盘** | 只按"值形态"脱敏会漏 → 必须**键名兜底 + 值形态**两道防线；新增任何"打包用户现场"的功能都要写"整包反查密钥"的测试 |
| 安装/打包类代码：清单与脚本的顺序 | 任何「生成的产物 + 描述它的清单」都必须「先写全部文件，再算清单」；模板字符串一律替换后**断言占位符已消失** |
| shim 里 `command -v mvn` 会找到自己 | shim 的兜底路径**在生成时就写死**，不做运行时探测 |
| preflight 同组件多来源重复行 | 逐条契约不变，展示层按组件合并；改对比表先看 §5.11 |
| 生成的脚本带 CRLF | 挂进 Linux 容器报 `no such file or directory`；落盘强制 LF，自检还会兜底自动改 |
| 环境问题混进 Agent 循环 | 会烧 token 且把"环境没准备好"误判成"部署失败"；`up`/`ask` 前置自检闸门（§5.13） |
| LLM 探测只查"服务在跑" | Ollama 在跑但配置的模型没拉 → 请求 404，Agent 循环白退避；自检必须**核对配置的模型是否存在** |
| 自动改 compose 端口 | 必须**逐行文本替换 + 先备份 `.bak`**，不要用 yaml 库重写（会丢注释与格式）；改完同步 scaffold 的 ports/health_url |
| registry-mirrors 卡住不换源 | Docker **只在失败时**切换镜像源，**卡住时不会换**；自检必须自己逐源 + 独立超时 |
| 长操作无输出 = 看起来卡死 | 长操作必须流式输出或至少打印进度回调 |
| 自检只读配置判 LLM | 密钥可能来自 `DEPLOYFIX_API_KEY` → 自检必须按同一规则取"有效密钥" |
| 目录已存在就报错退出 | 用户视角是"白跑一遍"：应给复用/覆盖/换目录/取消的选择，复用必须**不动用户文件** |
| 模板别名子串污染 | ASCII 别名必须词边界匹配 + 导入期拒绝过短/跨模板子串包含；**不做模糊兜底** |
| 同一组件两处写镜像/端口 | `internal/services` + `versions.toml` 是唯一事实来源；契约测试守住 |
| 一句话命中多个组件 | 不能静默取一个；让用户选，`--yes` 取最高分并提示 |
| 用带格式说明的占位符渲染 | 会把 mongo 探测的 `{ping:1}` 吞成 `{ping}`；必须用只匹配 `{IDENT}` 的 `RenderPlaceholders` |
| 依赖镜像用 `:latest` | 不可复现且容易拉到坏版本；`versions.toml` 一律固定 tag，契约测试守住 |
| 子进程输出严格解码 | 中文 Windows interop 输出 **GBK**，严格解码会把 Web 请求打成 500；一律走 `internal/proc` 的解码 |
| 审批 waiter 只 set 不出队 | 必须"取结果即出队"，`None` 才是真超时（否则点"允许"也会被判超时自动拒绝） |
| `log_line` 事件没有落点 | 前端必须在 `llm_end` 时**预建运行中工具卡**，否则实时输出被丢弃（看起来像卡死） |
| 改了前端但没重启 web | `/` 每次从磁盘读 HTML（新），但 `/api/meta` 由**进程内代码**生成（旧）⇒ 出现"页面有新入口、服务端没有"；**改后端后必须重启 `deployfix web`** |

---

## 10. 接手第一步 Checklist

- [ ] **Go 侧全绿**：`cd src && go build ./... && go test ./... -count=1 && gofmt -l . && go vet ./...`
      （`gofmt -l` **输出为空**才算过）+ `python3 _scratch/round_src/make_snapshots.py --check` → `SNAPSHOT_VERDICT=OK`
- [ ] `DeployFix.exe init` + `doctor` 通过（LLM 可用）
- [ ] 跑一遍 `DeployFix.exe up demo`（44 秒，看它自己修完并验绿），再看 `report <id>`
- [ ] 读 `src/internal/agent/`（主循环）+ [flowchart.md](flowchart.md) 对齐主循环
- [ ] 挑一个真实问题，按 §6 配方动手，提交前对照 §9 坑清单自查
