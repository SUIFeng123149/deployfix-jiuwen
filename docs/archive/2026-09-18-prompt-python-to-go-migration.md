# 妙手（DeployFix）Python → Go 全面重构 · 提示词工程指南

> **归档说明（2026-09-29）**：这份是 **Python → Go 全面重构的提示词工程指南**（基准 v0.56.53）。
> **归档时间**：2026-09-29（v0.56.75 之后）｜**归档来源**：`deployfix/prompt.md`（仓库根，原文逐字未改，仅插入本说明）。
> **归档原因**：**迁移已完成** —— Go 引擎 / Go 客户端 / Go 单文件安装器都在发行链上（`DECISIONS` D45 / D54 / D64），
> Python 版按 `DECISIONS` **D52** 作为保留备份（`src/**`、`dist/artifacts/**` 不许动）；
> 本文描述的"分批复刻 Python 行为"过程已经走完，留在仓库根会让人以为重构仍在进行。
> 现行架构见 [`go-architecture.md`](../go-architecture.md)（逐版记录见
> [`go-architecture-history.md`](go-architecture-history.md)），教训见 [`go-lessons.md`](../go-lessons.md)，
> 现状一页纸见 [`go-migration-notes.md`](go-migration-notes.md)。
> **说明**：本文件只作历史留档，**不再随代码更新**；判据以现行文档与代码为准。
> 归档时只做了两处**非内容**调整：① 顶部插入本段头注；② 正文里有 **1 处**原来是"仓库根相对"的链接
> （`docs/go-architecture.md`）改写成 `../go-architecture.md` —— 否则它在本目录下是死链。文字一字未改。


> **基准版本 v0.56.53** ｜ **事实底稿审查时间 2026-09-18** ｜ 目标：把**整个项目**（引擎 + CLI + HTTP/SSE 服务 +
> stdio agent + 部署后管理 + 远程能力 + 客户端壳 + 打包/安装/更新/渠道）用 **Go** 重写，**行为等价、契约不变**。
>
> 与 `docs/`（31 份）的分工：`docs/` 讲**业务怎么做**；本文只讲**怎么把 Python 换成 Go 而用户察觉不到**。
> 每次与 AI 对话：先贴 **§1 事实底稿**（一次即可），再贴**当前阶段那段提示词**，最后贴**要迁移的模块代码**。

---

## 0. 使用前必读（四条铁律，违反其一 = 这一次重构白做）

1. **契约优先冻结，再动实现**。这个项目的"用户"不止是人：还有**已装出去的客户端（0.56.53）**、
   winget/apt 渠道、remote 目标的旧引擎、以及把 `~/.deployfix` 当数据库读的外部脚本。
   **协议 v1、HTTP 路由、CLI 命令树、数据文件与 SQLite schema、产物命名**这五类东西
   在 Go 版里必须**逐字节兼容**；内部结构随便换。→ 见 §3 冻结清单。
2. **测试是真理**。现有 **122 个测试文件 / 2099 个 test 函数（pytest 收集 2217 项，2 skipped）**
   定义了行为边界。Go 版要么**让同一批测试继续通过**（黑盒契约测试，见 §7），要么为
   被替换的内部测试写**等价的 Go 测试 + 金标对账**。**不许**为了好过而放宽断言。
3. **一次只迁一个包**。每次输入"一个 Python 模块（或一组同层模块）+ 它的验收命令"，
   产出"一个 Go 包 + 它的 Go 测试 + 它接上的验收证据"。**禁止**一次性重写半个项目。
4. **真机验收优先于"编译通过"**。主战场是 **Windows 11 + WSL2 + Docker Desktop**，
   真机上有大量"只有真机才现形"的坑（GBK 输出、隐藏控制台、8.3 短路径、`taskkill`、
   PowerShell CIM、PyInstaller 时代留下的路径习惯）→ 见 §5、§6。

---

## 1. 事实底稿：当前项目长什么样（2026-09-18 / v0.56.53，可直接粘给 AI）

### 1.1 规模（`src/deployfix`，实测）

| 指标 | 数值 |
|---|---|
| Python 源文件 | **110 个**，**39,770 行**（顶层 48 个文件占 22,429 行 + 16 个子包） |
| 界面 | `src/deployfix/web/static/index.html` **4,945 行**（单文件原生 JS/CSS，**无构建步骤**，Go 版用 `embed` 直接服务） |
| 测试 | `tests/` **122 个文件 / 2099 个 test 函数**；全量 pytest **2217 passed / 2 skipped，约 18 分钟** |
| 文档 | `docs/` **31 份 Markdown**（windows.md 781 行、onboarding.md 704、client-roadmap.md 448、release.md 383…） |
| 内置模板 | `intake/templates/*.toml` **16 个**（redis/nginx/mysql/postgres/mongo/rabbitmq/elasticsearch/qdrant/ollama/portainer/grafana/nacos/wordpress/minio/kafka/flink） |
| 数据文件 | `services/versions.toml`(35) `toolchains.toml`(214) `container_backends.toml`(101) `services/registry.py`(187) |

### 1.2 模块地图（按行数，Go 迁移的"包清单"）

| 行数 | 模块 | 职责（一句话） |
|---|---|---|
| 2804 | `web/app.py` | FastAPI 薄层：**51 条路由**（`/api/*` 旧面 + `/api/v1/*` 新面）、SSE 事件流、token 鉴权、`X-DeployFix-Token` |
| 2687 | `cli/main.py` | Typer 全部命令 + 8 个子命令组（见 §3.3） |
| 1426 | `deployed.py` | 「我的项目」登记表：状态现算、启动/停止/重启/日志、端口归属与冲突（v0.56.53） |
| 1186 | `release.py` | 发布清单/更新检查/下载校验（`versions.json`、sha256、平台词表与老键兼容） |
| 1094 | `tools/builtin.py` | **13 个内置工具**的实现 + 输出证据优先截断（见 §3.5） |
| 1077 | `capabilities.py` | 能力表（唯一分支依据）：宿主/容器/形态/服务/工具链/LLM/KB + 缺口清单 |
| 1068 | `core/agent.py` | Agent 主循环：护栏、预算、压缩、终局判定 |
| 1046 | `toolchain.py` | mvn/gradle 等用户级安装 + 容器 shim（不动系统） |
| 967 | `client_installer.py` | 客户端安装/校验/卸载/回滚（`install.json`、逐文件 sha256） |
| 923 | `preflight/selfcheck.py` | 部署前自检：三态结论 + 自动修复（拉镜像/改端口/起 Docker Desktop） |
| 877 | `linux_package.py` | Linux 三件（zip / .deb / AppImage） |
| 864 | `connections.py` | 远程目标注册表（`remotes.json`，凭据只存引用） |
| 825 | `verify/engine.py` | **8 种验证策略**（见 §3.6） |
| 721 | `intake/reuse.py` | 增量部署复用事实（git/产物/依赖/环境补丁，v0.56.49） |
| 688 | `winhost.py` | Windows 原语（存活/命令行/终止/监听/服务/内存） |
| 678 | `intake/scaffold.py` | 模板加载/渲染 + LLM 兜底 → 落盘部署工程 |
| 674 | `remote.py` | ssh 探针 / bootstrap（推包+解压+自检）/ AgentChannel（v1 协议 over ssh） |
| 665 | `intake/deploy_detect.py` | 形态识别（compose/dockerfile/script/systemd/helm/k8s/local）+ 健康目标 + Node 端口证据链 |
| 662 | `agent_stdio.py` | stdio agent：NDJSON v1 会话/审批/回放 |
| 628 / 574 | `win_setup.py` / `win_setup_gui.py` | Windows 一键安装器（exe，内嵌引擎包） |
| 621 | `engine.py` | 引擎生命周期（`engine.json`/`token`/`engine.log`，幂等 start、端口顺延） |
| 609 | `shellenv.py` | 命令形态：argv 切分/规划、Windows `cmd /c` 与操作符处理 |
| 582 | `config.py` | 配置：`DEFAULT_CONFIG_TOML` 是**唯一事实来源**；数据目录解析（`DEPLOYFIX_HOME` → `home.txt` → 默认） |
| 566 | `keychain.py` / 382 `secrets_store.py` | 凭据引用（keyring / 私钥文件）+ 私钥 0600 与 Windows ACL 收紧 |
| 563 / 558 | `client.py` / `installer.py` | 客户端壳（三档降级）/ 引擎分发安装 |
| 550 | `known_issues.py` | 已知问题库（命中即给结论） |
| 544 | `winservice.py` | Windows 服务/开机自启（免提权优先：启动文件夹） |
| 525 / 501 | `client_packaging.py` / `packaging.py` | PyInstaller 客户端产物 / 引擎分发包（bundle.json + 树哈希） |
| 478 | `win_installer.py` | 一键安装器打包（exe 内嵌引擎 zip） |
| 440 | `release_repo.py` | apt 仓库（`Packages`/`Release` 索引） |
| 406 / 406 | `intake/discover.py` / `setup_wizard.py` | 项目接入 → ProjectProfile / 三步开箱向导 |
| 402 / 361 / 350 | `llm/gateway.py` / `container_env.py` / `remote_deploy.py` | LLM 网关（流式/工具调用/代理双路由）/ 容器环境探测 / 远程一键部署编排 |
| 416 / 455 / 645 | `sandbox/*` / `ui/*` / `kb/*`+`rag/*` | 审批与快照 / 终端渲染 / 知识库（默认 BM25） |
| 273 / 146 | `env/fingerprint.py` / `errors/*` | 环境指纹 / 错误模型 |
| 其余 | `eval_runner.py`、`gc.py`、`fs_clean.py`、`netproxy.py`、`storage.py`、`settings.py`、`diagnostics.py`、`artifacts.py`、`deps/*`、`proc.py` | 见 §4 迁移表 |

### 1.3 五个"单一事实来源"（Go 版**必须**保持同一份数据，不能各写一份）

1. **镜像与版本** → `services/versions.toml`（契约测试守住；镜像禁 `:latest`）
2. **服务定义** → `services/registry.py` 的 `ServiceSpec`（镜像/端口/分类/别名/就绪探测；`DEP_KINDS` 由它派生）
3. **配置默认值** → `config.py::DEFAULT_CONFIG_TOML`（新装用户拿到的就是这份文本，含注释）
4. **工具链** → `services/toolchains.toml`
5. **产物命名与落点** → `artifacts.py`（`deployfix-<kind>-<platform>-<arch>-<version>[.ext]`；`dist/artifacts` vs `dist/build`）

### 1.4 外部契约（跨进程 / 跨版本 / 跨语言，**不许变**）

| 契约 | 内容 | 为什么不能变 |
|---|---|---|
| **stdio 协议 v1** | JSON-RPC 2.0 + NDJSON 单行帧；`PROTOCOL_VERSION = 1`；单帧上限 **8 MiB**；裸 `\n`/`\r`/`U+2028`/`U+2029`/`\x00` 禁止出现在帧内 | 已装出去的客户端/remote 编排线都用它连引擎 |
| **错误码** | `-32700` 解析 / `-32600` 非法请求 / `-32601` 未知方法 / `-32602` 参数错 / `-32603` 内部；执行类 `-32000` auth、`-32001` not_found、`-32002` state、`-32003` 协议不兼容；`error.data.kind ∈ {auth,not_found,state,internal,protocol}` | 客户端**按 kind 分支**，不是按数字 |
| **帧形状** | `ok(id,result)`、`fail(id,code,message,data)`、`event(session_id,seq,type,payload)`（无 `id`）、`approval.request(session_id,request_id,…)`（无 `id`，请求/响应语义）、`env_report = {protocol,agent,capabilities}` | 客户端解析器逐字段写死 |
| **HTTP 面** | `/api/*`（旧，无 token）+ `/api/v1/*`（**除 `/health` 外都要 `X-DeployFix-Token`**，SSE 允许 `?token=`）；SSE 支持 `Last-Event-ID` | 现有 `index.html` 直接打这些路径 |
| **CLI 面** | 顶层命令 + 8 个子命令组（§3.3）；`version` 输出含 `vX.Y.Z`；`templates --json`、`doctor` 等输出形状被文档与验收脚本解析 | 用户脚本、验收脚本、文档都引用 |
| **数据文件** | `~/.deployfix/{config.toml, deployed.json, procs.json, remotes.json, sessions.db, sessions/<id>/, engine/, keys/, deploy-logs/}`；JSON 键名与 SQLite 表结构见 §1.5 | 升级时**必须能读旧文件**（幂等迁移，不丢数据） |
| **引擎文件** | `engine/{engine.json, engine.pid, token, engine.log}`；`engine.json = {host,port,pid,started_at,version,home}`（**不含 token**）；token 单独 0600 | 客户端壳/CLI/远程 bootstrap 都按这些文件名找 |
| **产物命名** | `deployfix-client-<platform>-<arch>-<version>.zip` / `-setup-windows-x86_64-…exe` / `-engine-<version>.zip` / `.deb` / `.AppImage`；平台词表 `windows|linux|macos` + `x86_64|arm64`，**老键（`darwin-*`/`*-aarch64`）读取侧仍认** | 更新器按 `versions.json` 的键与文件名下载 |

### 1.5 数据与文件布局（`~/.deployfix`，本机实测）

```
~/.deployfix/
├── config.toml (+ .bak)          7209 字节；[llm] [[llm.providers]] [embedding] [rerank] [approval]
│                                 [agent] [toolchain] [kb] [verify] [sandbox] [scaffold] [deploy]
│                                 [selfcheck] [mirror] [update]（键名见 §1.6）
├── deployed.json                 3877 字节；「我的项目」登记（含 start_cmds/ports/env_patches）
├── procs.json                    76 字节；妙手启动过的后台进程（pid/root/cwd/argv/port/created）
├── remotes.json                  873 字节；远程目标（凭据只存**引用**）
├── sessions.db (+ -shm/-wal)     225 KB；SQLite 三张表：
│      sessions(id PK, state, project_root, deploy_method, iteration, summary, payload, created_at, updated_at)
│      commands(id AUTOINCREMENT, session_id, argv, tier, approval, exit_code, ts)
│      patches(id AUTOINCREMENT, session_id, path, approved, ts)
├── sessions/<id>/                transcript.jsonl / snapshots.jsonl / bg_pids.json / backup/ / logs/NNN-*-run.out|.err
├── engine/                       engine.json / engine.pid / token / engine.log
├── keys/                         私钥（0600 / Windows ACL 只允许本人）
├── secrets/                      机密（不落明文进 config）
└── deploy-logs/                  本地形态后台服务的 stdout（每启动一条一个文件）
```

### 1.6 配置面（`config.toml` 关键键，Go 版解析后必须**逐键等价**）

| 段 | 键（默认值） |
|---|---|
| `[llm]` | `timeout_s=240`；`[[llm.providers]]`：`name/base_url/model/api_key/priority`（默认 DeepSeek `api` 优先 + 本机 `ollama` 兜底） |
| `[embedding]` `[rerank]` | `mode=local`、`model=…MiniLM-L12-v2`、`hf_endpoint=https://hf-mirror.com`；`rerank.enabled=false` |
| `[approval]` | `timeout_s=300`（超时**自动拒绝**）+ `tier0/tier1/tier2/tier3` 策略 |
| `[agent]` | `max_iterations=30`、`budget_tokens=1500000`、`budget_warn_pct=60`、`budget_ask_pct=85`、`closure_reserve_pct=20`、`continuation_rounds=30`、`max_continuations=3`、`command_timeout_s=1500`、`log_tail_lines=30`、`stall_warn/stop_rounds=3/6`、`explore_warn/stop_rounds=6/10`、`write_warn_rounds=6`、`fix_attempts_limit=3`、`verdict_on_escalate=true`、`tool_output_chars=0`、`max_context_chars=80000`、`context_keep_messages=12`、`stream_llm=false` |
| `[toolchain]` | `auto_install=true`、`dir=~/.deployfix/tools`、`verify=true`（sha512）、`offline_dir=""` |
| `[kb]` | `path=~/deployfix-data/kb`、`vector=false`（默认纯 BM25）、`index_on_harvest=true`、`github_repos=[…]`、`github_token=""`、`sync_issues_per_repo=30` |
| `[verify]` `[sandbox]` `[scaffold]` | `wait_window_s=30`；`allow_elevation=false`；`workspace=~/deployfix-workspace`、`llm_fallback=true` |
| `[deploy]` `[selfcheck]` | `mode=auto`；`enabled/auto_fix/auto_pull/auto_remap_ports/auto_start_docker=true`、`daemon_wait_s=120`、`pull_timeout_s=600`、`block_on_error=true` |
| `[mirror]` `[update]` | 容器镜像加速 `docker.m.daocloud.io`、二进制加速前缀；`manifest_url`、`enabled=true`、`ttl_s=86400`、`channel=stable` |

### 1.7 平台事实与地雷（**Windows 是第一优先级**）

- **编码**：中文 Windows 的 `powershell.exe`/`cmd.exe` 输出是 **GBK/CP936**，而 Python 侧按 locale 严格解码会
  `UnicodeDecodeError` 打崩请求 → 现有 `proc.decode_output` 的**多级容错解码**（UTF-8 → GBK → locale → replace）
  **必须**在 Go 里等价实现（`golang.org/x/text/encoding/simplifiedchinese`）。
- **控制台闪窗**：所有子进程必须**默认隐藏控制台**（`CREATE_NO_WINDOW`），否则用户看到"频繁闪黑框"。
- **PowerShell 5.1 读 `.ps1` 按 ANSI(GBK) 解码** → 生成脚本**必须带 BOM**（不带就把中文变乱码并吃掉引号）。
- **GUI exe 不等你**：`--windowed`（GUI 子系统）产物在 PowerShell 里 `& exe args` **立刻返回**，
  读它写的文件会读到旧值 → 用它必须 `Start-Process -Wait` 或 `subprocess.run` + 轮询产物。
- **`taskkill` / `netstat -ano` / `Get-CimInstance`** 是 Windows 侧取进程、端口、命令行的唯一现实手段；
  且**拿不到就降级**（不许猜、不许编造）。
- **8.3 短路径**（`C:\PROGRA~1\…`）与反斜杠：`shlex.split(posix=True)` 那类 POSIX 切分会吃掉反斜杠 → 现有
  `shellenv.split_command_line`/`plan_command` 的规则要照搬（否则 `'"C:\…java.exe"' is not recognized`）。
- **WSL 与 Windows 混合**：引擎跑在 Windows，Docker 在 WSL；`ssh`、`wsl.exe` 的输出与退出码要按平台翻译；
  WSL interop 下 `netstat`/`which` 可能命中 Linux 版本（现有 `winhost` 用 `.exe` 后缀区分）。
- **无 mac 机器**：macOS 产物**从不构建**，文档里如实标注（Go 交叉编译也不能假装测过）。

### 1.8 为什么换 Go（量化收益，给决策用的）

| 维度 | 现状（Python + PyInstaller） | Go 版预期 |
|---|---|---|
| 客户端体积 | 单目录 **235 MB**（onedir，含解释器与依赖） | **20–40 MB** 量级（单二进制 + WebView 系统组件） |
| 启动时间 | 引擎冷启动数秒（解释器 + import 全量依赖） | 百毫秒级 |
| 杀软误报 | PyInstaller 引导器是**高频误报样本** | 显著降低（无自解压引导器） |
| 并发 | GIL + 线程；SSE/子进程/LLM 流式都要靠线程与锁 | goroutine + context 原生 |
| 跨平台构建 | **不交叉编译**（Windows 产物只能在 Windows 构建） | `GOOS/GOARCH` 交叉编译（GUI 壳仍需目标平台） |
| 依赖面 | FastAPI/uvicorn/pydantic/typer/rich/httpx… 26 个包闭包 | 标准库为主，依赖 ≤ 10 个 |
| 部署/运维 | 需要 Python 运行时（`--from-uv` 自举） | 单文件可搬运 |
| **全量测试** | 2217 项 / **18 分 09 秒**（**完全串行**；每次"起一次产品"固定成本 **5.45 s**） | 预期 **3–6 分钟**串行 / **1–3 分钟**包级并行；**下限 1.5–3 分钟**（真实 docker/网络不吃语言红利）——实测底稿与算法见 **§7.2**，**基线必须同文件系统对比**（drvfs 会放大 Python 侧，见 §7.2.1；同一仓库搬到 ext4 后 Python 侧只剩 10:47） |

> 收益要**可验证**：里程碑验收必须给出"体积/冷启动/内存/并发 500 次 SSE 连接"的实测对比（§10 DoD）。

### 1.9 风险登记（Top 12，按影响排序）

| # | 风险 | 表现 | 缓解 |
|---|---|---|---|
| R1 | **SQLite FTS5 + trigram 分词器** | 现 KB 用 `fts5(trigram)` 让中文可命中；`modernc.org/sqlite`（纯 Go）**不一定带 trigram** | 先做 spike（§3.9）；不行则 `mattn/go-sqlite3`（cgo，牺牲纯静态）或自带 trigram FTS 表实现 |
| R2 | **协议 v1 逐字段兼容** | 一个字段名错 → 已装客户端连不上/白屏 | 冻结清单 + **协议金标测试**（同一份帧喂 Python 与 Go，比对 JSON） |
| R3 | **Windows 进程/端口/服务语义** | `taskkill` 树杀、pid 复用误杀、CIM 命令行、服务状态 | 把 `winhost.py` 的**每个函数**列成 Go 验收清单（§5），真机逐条跑 |
| R4 | **子进程输出编码与闪窗** | GBK 乱码、UnicodeDecodeError、黑框闪烁 | 统一走 `internal/proc`（容错解码 + 隐藏控制台），源码扫描守卫测试 |
| R5 | **LLM 流式 + 工具调用分片** | 流式 delta 拼接、tool_calls 按 index 合并、未吐字回退非流式、代理双路由 | 网关层先写**金标回放测试**（录制真实响应 → 离线回放） |
| R6 | **审批与安全边界** | T3 永不自动放行、`--yes` 不越过 danger、拒绝提权（`sudo`/`sc create` 只给命令） | 策略层做成**纯函数 + 真值表测试**，先照搬 Python 真值表 |
| R7 | **数据文件向后兼容** | 用户 `deployed.json`/`procs.json`/`sessions.db` 是 0.4x 时代起累积的 | 读取侧「缺字段容忍 + 不回写空值」；写侧原子替换；迁移只增不减 |
| R8 | **打包/更新链路** | `install.json` 逐文件 sha256、更新器按**版本号**比较、`app.old-*` 让位 | 先用 Go 复刻**校验与回滚**语义，再换实现 |
| R9 | **界面零改动** | `index.html` 4,945 行单文件，任何接口形状变化都白屏 | Go 只做"服务它 + 实现它要的接口"，**不改前端**；用现有 `tests/test_ui_views.py` 守卫 |
| R10 | **远程链路（ssh + bootstrap）** | 推包 → 远端解压 → 自检 → v1 协议握手 | 远端**可以继续是 Python 引擎**（协议兼容）；Go 侧优先做客户端/编排 |
| R11 | **测试迁移成本** | 2099 个 test 函数（多数是行为契约） | 分三层（§7）：黑盒契约直接复用 / golden 对账 / 真机验收重写；**不追求 1:1 移植内部单测** |
| R12 | **"翻译腔"与并发缺陷** | Python 思维写 Go（到处 `any`、滥用 goroutine、无 context） | 每个包迁移后跑 §6 的并发/竞态验收（`-race`）+ 审查提示词（阶段九） |

### 1.10 已知债清单（审查中发现，Go 版**顺手修掉**，并在迁移日志里记一笔）

| # | 现状（Python） | Go 版怎么做 |
|---|---|---|
| D1 | **20+ 处 spawn 绕过统一封装** → "无控制台产物每次起子进程都新建窗口"（用户报过"频繁闪控制台"） | 所有子进程走**唯一** `internal/proc.Run`（窗口/编码/超时/日志一处收口）+ 源码守卫测试 |
| D2 | `os.kill(pid,0)` 在 Windows 抛 WinError 87，曾被误当存活探测（客户端第二次启动直接崩） | 只有 `platform.PidAlive` 一个入口 + 守卫测试禁止裸用 |
| D3 | `storage.MIGRATE_ITEMS` 里写了 `kb`/`backup`，但默认 KB 在 `~/deployfix-data/kb`（**不在数据目录**）→ `migrate()` 静默搬不到 | 搬迁清单**从解析后的真实路径派生**，或把 KB 纳入数据目录（二选一，别两处都写） |
| D4 | `container_backends.toml` 的 `compose_cmd`/`compose_style`/`recommended` 与 `capabilities.py` 的 6 个枚举常量是**死代码**（无读取方） | 不迁死代码；若保留字段，必须有读取方 + 契约测试 |
| D5 | `artifacts.artifact_name()` 有 `arch` 参数但**从未使用**（命名里没有 arch 段） | 明确取舍：要么把 arch 写进名字（破坏兼容），要么删参数——**保持现有名字**（兼容优先），删参数 |
| D6 | pytest marker `network` 注册了但**零使用** → 文档里的离线命令 `-m "not slow and not network"` 是空操作 | Go 侧要么真正接线（需要外网的用例打标记），要么从文档里删掉这个承诺 |
| D7 | **没有 CI**（无 `.github/workflows`），全部闸门靠本地仪式 | 补最小 CI：lint + 单测 + 三平台交叉编译 smoke（真机验收仍留本地） |
| D8 | 诊断包 `engine.json` 先 `pop("token")`、密钥靠"键名兜底 + 值形态"两道防线 | 照搬两道防线，并加一条测试："把真密钥塞进配置 → 整包反查不到" |
| D9 | PowerShell 5.1 按 ANSI 读 `.ps1`（无 BOM 就乱码并吃掉引号）；生成的 `.cmd` 必须纯 ASCII + CRLF | Go 生成脚本时统一 `utf-8-sig`/CRLF 规则 + 测试钉住 |

---

## 2. 阶段一：Go 架构与选型（提示词 P1）

```markdown
角色：你是一位资深跨平台系统架构师，精通 Python 与 Go，熟悉 Windows 原生开发（Win32/WebView2/CIM）
      与 Linux 打包（deb/AppImage）。

背景：我有一个已经在生产使用的项目「妙手（DeployFix）」——把任意开源项目一键部署到本机并自动排障。
现状：**纯 Python**（110 个文件 / 39,770 行 / 122 个测试文件 / 2099 个测试函数），用 PyInstaller 打成
      Windows onedir 客户端（235 MB）+ Linux zip/deb/AppImage + 引擎分发包；引擎同时提供：
      ① Typer CLI（约 30 个命令 + 8 个子命令组）② FastAPI HTTP/SSE 界面（51 条路由，前端是单文件
      index.html）③ stdio agent（NDJSON JSON-RPC v1 协议，给客户端壳与远程编排用）
      ④ 引擎生命周期（engine.json/token/engine.log）⑤ 部署后管理（登记表/启停/日志/端口冲突）
      ⑥ 远程目标（ssh 探针 + bootstrap + 隔着 ssh 跑 v1 协议）。
约束（硬性）：
  - 已装出去的 0.56.53 客户端必须**继续能用**：协议 v1、HTTP 路由、CLI 命令、数据文件
    （~/.deployfix 下的 config.toml/deployed.json/procs.json/remotes.json/sessions.db）**一个字段都不能变**。
  - 主平台是 Windows 11（+WSL2 Docker），其次 Linux；**没有 mac 机器**（macOS 产物不做，只写配方）。
  - 界面 `web/static/index.html`（4945 行，无构建步骤）**不改**，Go 只用 embed + HTTP 服务它。
  - 不许提权：`sudo`/`sc create` 这类只允许"给用户可复制的命令"，绝不代跑。

目标：把**整个项目**用 Go 重写（引擎 + CLI + HTTP/SSE + stdio agent + 部署后管理 + 远程 + 打包/安装/更新/渠道），
      行为等价、体积更小、启动更快、无 PyInstaller 误报、可交叉编译（除 GUI 壳）。

任务（只输出设计，不写业务代码）：
1. **选型**：给出 Go 技术选型表并说明理由（HTTP 路由、SSE、CLI、TOML/YAML、SQLite、日志、单实例锁、
   子进程与信号、Windows 原语、WebView 壳、打包/安装器/更新器、测试）。
   —— 明确回答：SQLite 用 `modernc.org/sqlite`（纯 Go，无 cgo）还是 `mattn/go-sqlite3`（cgo），
   以及 **FTS5 + trigram 分词器**（现有 KB 中文检索依赖它）在这两个驱动上的可用性怎么验证。
2. **通信机制**：客户端壳 ↔ 引擎用哪种（保持"本地 HTTP + SSE + stdio 协议 v1"还是换 gRPC/IPC）？
   给出对比与推荐；**推荐必须能保证已装客户端兼容**。
3. **仓库结构**：给出 monorepo 目录树（`cmd/` `internal/` `pkg/` `dist/` `docs/`），标明每个 Go 包
   对应哪几个 Python 模块（先给"顶层一屏"级别的树，逐包细节留到阶段四）。
4. **迁移批次**：把 110 个文件按依赖分层排成 6 批（P0 基础设施 → P5 可选向量），每批给出
   "入口条件 / 出口验收"。
5. **风险与回滚**：针对上面 R1–R12 给出你的处理策略与"什么时候必须停下来找用户确认"。

输出要求：Markdown；选型给"结论 + 一句话理由 + 被否掉的替代方案为什么不行"；
不写具体业务代码；最后给一张"阶段一交付物清单（可勾选）"。
```

---

## 3. 阶段二：契约冻结（提示词 P2 + 冻结清单）

> **这是全项目最关键的一步**：先把"外部看得见的东西"变成**测试**，再谈实现。

```markdown
角色：你是负责"行为等价重构"的技术负责人。

背景：我要把 DepolyFix 从 Python 重写到 Go，且**已装出去的客户端不能察觉**。
因此先把外部契约冻结成"可执行的规格"，任何 Go 实现都必须通过它们。

输入材料（我会提供给你）：
  - 现有 Python 的协议层（protocol.py）、HTTP 层（web/app.py）、CLI（cli/main.py）；
  - 现有测试里与这些契约相关的文件（tests/test_web.py、test_agent_stdio.py、test_cli_ask.py、
    test_engine.py、test_ui_views.py 等）。
任务：
1. 输出一份**契约冻结清单**（表格），每行：契约项 / 精确形状（字段名与类型、错误码、退出码、
   文件路径）/ 现有测试文件 / 需要新增的"跨语言金标测试"。
2. 为每类契约设计**跨语言对账方法**：
   - 协议：同一批帧分别喂 Python 与 Go 的编解码，断言 JSON 逐字节相同（键序无关）；
   - HTTP：用同一份请求集合打两个引擎，断言 状态码 + JSON 形状 + SSE 事件序列（type/seq）相同；
   - CLI：同一批命令，断言 stdout 关键行、退出码；
   - 数据文件：Go 读 Python 写的文件、Python 读 Go 写的文件，双向断言。
3. 标出**哪些地方允许不一样**（例如内部日志文案、进度百分比），并给出理由。
输出要求：Markdown 表格 + 每个契约一个小节；"允许不一样"的清单必须显式列出，避免以后扯皮。
```

### 3.1 协议 v1 冻结摘要（Go 实现必须逐条满足）

| 项 | 规格 |
|---|---|
| 版本 | `PROTOCOL_VERSION = 1`；`check_protocol`：非整数/bool/`<1`/`>1` → `UnsupportedProtocol`（`-32003`） |
| 编码 | NDJSON：**一帧一行，UTF-8，不转义非 ASCII**（`ensure_ascii=false`），以 `\n` 结束 |
| 单行不变量 | 帧内禁止裸 `\n`、`\r`、`U+2028`、`U+2029`、`\x00`（写出前校验，宁可报错也不吐半帧） |
| 单帧上限 | **8 MiB**（`readline(limit)` 取不到换行即判超长 → 明确报错，**不许**截断重试静默丢数据） |
| 成功响应 | `{"jsonrpc":"2.0","id":…,"result":{…}}`（`result` 必须是对象） |
| 错误响应 | `{"jsonrpc":"2.0","id":…,"error":{"code":…,"message":…,"data":{"kind":…,…}}}`（`null` 字段丢弃） |
| 事件（通知） | `{"jsonrpc":"2.0","method":"event","params":{"session_id","seq","type","payload"}}` |
| 审批（请求/响应） | `{"jsonrpc":"2.0","method":"approval.request","params":{"session_id","request_id",…}}` |
| 握手结果 | `{"protocol":1,"agent":{…},"capabilities":{…}}`（能力表异常 → `{}`，握手不能因此失败） |
| 序列与回放 | `seq` 会话内单调递增；`session.replay(since_seq)` 去重保序；对端无缓冲 → 如实 `replayable=false` |
| 方法（**字面清单**，未知方法的报错文案也要一致） | `hello` / `capabilities` / `ping` / `session.start` / `session.stop` / `session.list` / `session.replay` / `approval.resolve` / `selfcheck`；未知方法 → `fail(-32601, "未知方法: X（v1 支持: …）")` |
| 通知语义 | **无 `id` 或 `id=null` 的请求不回帧**（通知）；`params` 非对象 → `-32602 "params 必须是对象"` |
| 帧解析失败 | `-32700 "帧无法解析: …"`，**循环继续**（不退出） |
| EOF | stdin 关闭 → **退出码 0**，同时取消在跑会话并 join 转发线程 |
| 日志去向 | agent 的诊断日志走 **stderr**（`[agent] …`）；stdout **只放协议帧** |
| 并发上限 | 同进程活跃会话 ≤ **32**（超出 → 报错）；已完成会话保留 **8** 个；replay 环形缓冲 **2000** 条 |
| `session.start` | `location?/text?/mission?/auto_deploy?`；`mission ∈ {"", "bringup"}`；`auto_deploy=true` 折叠成 bringup；**不接受 `template`/`params`**（→ `-32602`）；返回 `{session_id:"s"+10hex, intent, location, mission}` |
| `selfcheck` | 回包与 HTTP `/api/selfcheck` 同形（给了 location 时附 `project`） |

### 3.2 HTTP 面（51 条，Go 路由表按此逐条实现）

- **静态**：`GET /`（单文件界面，`embed` 服务，响应头与内容一致）
- **旧面 `/api/*`（无 token，前端在用）**：`/api/meta`、`/api/templates`、`/api/templates/{key}/preview`、
  `/api/ask`、`/api/selfcheck`、`/api/selfcheck/start`、`/api/selfcheck/{job_id}/events`(SSE)、
  `/api/sessions`(POST/GET)、`/api/sessions/gc`、`/api/sessions/{id}`(GET/DELETE)、
  `/api/sessions/{id}/events`(SSE)、`/api/sessions/{id}/pending`、`/api/sessions/{id}/approve`、
  `/api/sessions/{id}/cancel`、`/api/sessions/{id}/resume`、`/api/sessions/{id}/transcript`、
  `/api/sessions/{id}/tool-output/{index}`
- **新面 `/api/v1/*`（除 `/health` 外要 `X-DeployFix-Token`，SSE 允许 `?token=`）**：
  `health`、`capabilities`、`protocol`、`diagnostics`、`settings`(GET/PATCH)、`llm`(GET) + `llm/key` + `llm/verify`、
  `connections`(GET/POST) + `connections/capabilities` + `connections/{name}`(PATCH/DELETE) + `connections/{name}/probe`、
  `remote/bundle`、`remote/sessions`(POST) + `remote/sessions/{bridge_id}/events`(SSE) + `…/approve` + `…/stop`、
  `deployed`(GET) + `deployed/{id}`(GET/DELETE) + `deployed/{id}/{action}` + `deployed/{id}/stop-holders`、
  `detect`、`storage` + `storage/cleanup` + `storage/data-dir`、`pick-folder`、`open-folder`
- **鉴权**：缺失/错误 token → `401` + `{"error":{"code":-32000,"message":"缺少或错误的 X-DeployFix-Token"}}`；
  **只有 `/api/v1/*` 需要 token（`/api/v1/health` 除外）**，`/api/*` 与 SSE 全程免 token
- **SSE 线格式（三条流实现完全一致，Go 必须逐字节对齐）**：`id: <seq>\ndata: <json>\n\n`
  （JSON `ensure_ascii=false`）；每 **10 秒**心跳 `data: {"type":"_hb","seq":0}\n\n`；
  远程桥结束帧**不带 id**：`{type, seq:0, payload:{result,error,approvals}}`
- **关键回包形状**：`/api/v1/health` → `{ok,version,protocol}`；`/api/v1/protocol` →
  `{protocol,transport:["http+sse","stdio"],methods[],engine{version,pid}}`；`/api/sessions/{id}/pending` →
  `{session_id,approvals[],budgets[],count,done}`；`/api/sessions` 列表每项含 `duration/running/waiting`；
  `POST /api/sessions/{id}/approve` 过期请求 → **409**（不是 500）；`DELETE` 运行中的会话 → 409
- **`/api/ask` 回包键**（前端逐字段用）：`intent/needs_input/kind(confirm|clarify)/questions/warnings/
  deploy_options/scaffolded/session_id/mission/location/container_env_warning/reuse/source_kind/remote`
- **`GET /`**：返回 `static/index.html` + `Cache-Control: no-store`（Go 用 `embed` 服务同一份文件）

### 3.3 CLI 命令树（Go：`cobra`，命令名与 flag **逐字**保持）

- 顶层：`version` `init` `setup` `client` `web` `up` `ask` `diagnose` `resume` `report` `replay` `rollback`
  `selfcheck` `doctor` `gc` `status` `templates` `check` `diag` `update` `install-client` `uninstall-client`
  `pick-folder`（隐藏）`agent`
- 子命令组：
  - `engine`：`start` `stop` `status` `serve`（隐藏）
  - `kb`：`sync` `drop` `reindex` `search` `case` `review` `vote`
  - `tools`：`list` `install` `remove`
  - `remote`：`add` `list` `secret` `doctor` `remove` `probe` `capabilities` `deploy`
  - `deps`：`up` `down`
  - `eval`：`run`
  - `config`：`list` `get` `set`
  - `service`：`plan` `install` `uninstall` `status`
- **被脚本/文档引用的输出形状**：`version`（含 `vX.Y.Z`）、`templates --json`、`doctor`、`status`、
  `engine status`（与 `engine.json` 一致）、`install-client --dry-run`、`update --json`

### 3.4 引擎生命周期（文件名与语义冻结）

```
engine/
├── engine.json   {host,port,pid,started_at,version,home}   ← 唯一 pid 事实来源；原子写（.tmp → replace）
├── engine.pid    冗余 pid（以 engine.json 为准）
├── token         0600，单独文件（**不进 engine.json**）
└── engine.log    引擎日志（stop 时保留）
```

- **幂等 start**：`engine.json` 存在 + pid 存活 + `/api/v1/health` 200 + **当前 token 被接受** → 直接复用
- **端口**：默认 **8988**，被占用则在 **8988..8998** 顺延，实际端口写入 `engine.json`
- **stop**：`SIGTERM` → 等待 → `SIGKILL`（Windows 走 `taskkill /T /F`）；清 `engine.json`/`engine.pid`，**保留** `token`/`engine.log`
- **僵死处理**：pid 活但 health 不通 → 报错但**保留** `engine.json`（后续按 pid 精确回收）

### 3.5 工具表（13 个内置 + 3 个控制类；名字给 LLM，**不许改**）

| 工具 | 作用 | 审批 |
|---|---|---|
| `read_file` | 读项目内文件（相对项目根，`offset` 起读） | T0 免审 |
| `search` | 项目内文本搜索（错误关键字/配置片段） | T0 |
| `env_info` | 环境指纹（OS/docker/运行时/端口） | T0 |
| `logs_fetch` | 取容器/服务/文件日志（含 systemd） | T0 |
| `exec_command` | 执行命令（**唯一的写操作入口**；支持 `background=true`；cwd 必须在项目根内；timeout 1–7200s；必须给 justification） | 由 `sandbox.analyzer` 分级；**未知命令默认 T2**；`sudo`/`su` 一律 **deny** |
| `fs_patch` | 改/建/删项目文件（`old` 片段须**全局唯一**，否则拒；自动备份 + 审计） | **T1（实现里硬编码）** |
| `verify_probe` | 验证目标（compose up + ps + 端口/HTTP 探测） | compose/dockerfile → **T1**（被拒则降级成只读 `ensure=False`）；其它形态 T0 |
| `env_plan` | 声明需要的运行时（`env_plan` 结果进自检） | T0 |
| `wait_service_ready` | 等服务就绪（端口/HTTP/健康检查） | T0 |
| `service_events` | 取服务事件（k8s/compose） | T0 |
| `kb_search` | 知识库检索（BM25/向量） | T0 |
| `known_issue_lookup` | 已知问题库命中即给结论 | T0 |
| `http_probe` | HTTP 探测（状态码/JSON/关键字段） | T0 |
| `submit_plan` / `mark_done` / `mark_stuck` | **控制类**：由 Agent 层拦截（不在工具注册表里执行） | — |

- **审批分级**：T0 只读（`auto`）／T1 项目内写（`confirm-once`/`auto`/`confirm-always`）／
  T2 系统级或项目外路径（`confirm-always`，**每次**）／T3 危险（`rm -rf`、`dd`、`docker system prune`、
  `git reset --hard`、`find /` 等：必须用户**显式**确认，且**无快照直接拒绝**）。
- **`sudo`/`su` 出现在 argv 里一律 deny**（项目策略拒绝提权，与"提权步骤永不代跑"一致）。
- **会话级"同类命令都允许"只对 T1 且非危险生效**；T2/T3/danger 永不记忆。
- **T3/danger 的确认词是字面量 `danger`**：`y`/`d` 不算（要有 UI 文案一样的行为）。
- **审批超时**（默认 300s，`0`=永不）→ **自动拒绝**；Web 侧等待期间每 5s 心跳 + 30s 倒计时提示；
  CLI 头部/EOF → 拒绝；`--yes` 也不越过 danger。
- **未知工具** → `ok=false` + 可用工具清单；工具实现抛异常 → `ok=false`（**不打断循环**）。
- **工具名必须匹配 `^[a-z][a-z0-9_]*$`**（LLM 供应商要求函数名不能带点）。
- **输出截断**：命中报错标记（exception/caused by/traceback/error/fatal/失败/错误…）时保留
  "标记处上下文 + 末尾"，并**显式标注省略了多少字符**（静默丢内容会导致模型看不到根因）。

**（v0.56.108 订正：上表四处与实际不符，2026-10-19 工具契约审计逐行核对发现）**

1. **`exec_command` 不是"唯一的写操作入口"** —— `fs_patch` 也是写（T1，硬编码），
   两者并列。`exec_command` 是**唯一的任意外部进程入口**；写文件应优先用 `fs_patch`
   （有唯一匹配校验 + 快照 + diff 回执）。
2. **`wait_service_ready` 只支持两种等待**：非 k8s 形态 `port`（→ `verify.WaitPortReady`，
   探 127.0.0.1）、k8s/helm 形态 `app`+`namespace`（→ `verify.WaitK8sPods`）。
   **没有 HTTP 等待、没有健康检查等待** —— 那两件事归 `verify_probe`（`ensure=true` 时会 up/build 再探）。
3. **`http_probe` 不回 JSON / 不提取关键字段** —— 它回状态码 + 响应头 + 响应体前 N 字符
   （`body_chars`，默认 400，上限 4000）。JSON 字段判断只能由模型自己从 body 里读。
   （v0.56.108 起它支持 `method` / `headers` / `body`，能发 POST/PUT/PATCH/DELETE/HEAD。）
4. **`env_plan` 不"声明"任何东西** —— 它是纯只读：输出工具链/运行时/集群现状 + 建议命令序列 +
   端口冲突预检，**不写回 ctx、不影响自检**。需要看"当前真实环境"另有 `env_info(refresh=true)`。

另：v0.56.108 新增**第 14 个内置工具 `list_dir`**（列一层目录，含空目录；`read_file` 对目录只回
"不是文件"），工具总数为 **14 内置 + 3 控制类 = 17**。完整现行契约表见
[`docs/ops/tool-contract.md`](../ops/tool-contract.md)。

### 3.6 验证策略（8 种，成功判据写死）

`verify_compose`（容器 Up/healthy + 端口 + HTTP + compose ps）、`verify_dockerfile`（EXPOSE 深检 + 端口/HTTP）、
`verify_script`（脚本退出码 + 端口）、`verify_local`（**端口权威** + 进程，无端口则看后台进程）、
`verify_services`（Windows 服务状态，免提权路径）/`verify_systemd`（`systemctl is-active` + journal 摘要）、
`verify_k8s`（Pod 深检：Ready/重启次数/事件）、`verify_helm`（release 状态 + 工作负载）。
**纪律**：只到"进程还在"不算成功；要给出"目标 URL 的预期结果 + 异常行消失"这类证据。

### 3.7 能力表（`/api/v1/capabilities`，客户端**只按它分支**）

顶层键：`host`（os/distro/arch/kernel/is_wsl/shell/elevation）、`container`（docker/podman/nerdctl + 守护进程状态）、
`forms`（compose/dockerfile/script/systemd/helm/k8s/local 可用性）、`services`（systemd 等）、
`toolchains`（mvn/gradle/node/python/kubectl/helm…各自 install/host/user/container/wrapper/none）、
`llm`（provider 配置 + 可达性 + ollama）、`kb`（路径/案例数/是否向量）、`capabilities_missing`（**可行动的缺口清单**）。
非确定性探测有 **TTL 缓存（30s）**，`?refresh=true` 强制现算。

### 3.8 产物与渠道（命名即合同）

- 交付物 → `dist/artifacts/`：`deployfix-client-windows-x86_64-<v>.zip`、
  `deployfix-setup-windows-x86_64-<v>.exe`、`deployfix-engine-<v>.zip`（平台无关）、
  `deployfix-client-linux-x86_64-<v>.zip|.deb|.AppImage`、`release/versions.json`、`apt/`、`winget/`
- 中间产物 → `dist/build/<kind>-<platform>/`（onedir / spec / work；随时可删）
- `.deb` 的**文件名**用我们的词表，包内 `Architecture:` 仍写 Debian 的 `amd64`
- 安装根仍叫 `<安装根>\engine.zip`（界面「首次推送引擎」与 `/api/v1/remote/bundle` 认这个名字）
- **构建两档纪律**（工作区规则，Go 版也要守）：默认只构建到 `dist/build/` 并用它真机验收；
  **只有用户明确说"正式构建/出包/发行"**才打包 `dist/artifacts/` + 渠道 + 装机 + 覆盖式清理

### 3.9 必须先做的 spike（半天，决定 R1）

> **进度（2026-09-18）**：① 与 ④ **已执行并 PASS**（结论与可复跑命令见
> [docs/go-architecture.md](../go-architecture.md) §2 与 §9）；② ③ 待真机（需交叉编译到 Windows）。
> 阶段一（架构与选型，即本文件 §2 的 P1）交付物：`docs/go-architecture.md`。

1. `modernc.org/sqlite` 打开 `CREATE VIRTUAL TABLE … USING fts5(..., tokenize='trigram')`；插入中英混排语料，
   跑 `MATCH` 断言中文可命中；若不支持 → 试 `mattn/go-sqlite3`（cgo）→ 再不行 → 自带 FTS 表/倒排实现。
   → **PASS**：SQLite 3.46.0 + ENABLE_FTS5；与 Python 3.37.2 查询行为逐行一致；真实 `kb.db`（5049 行）双向可读。
2. `webview_go` 在 Windows 11 起窗口加载本地 `index.html`，验证 WebView2 存在性探测与"无依赖降级到浏览器"。**（待做）**
3. `x/sys/windows` + `CREATE_NO_WINDOW` 起子进程并**捕获 GBK 输出**（用 `cmd /c chcp 936 & echo 中文` 造样本）。**（待做）**
4. `embed.FS` 服务 4945 行 `index.html`，确认响应头/大小与现引擎一致。
   → **PASS**：254152 字节、`Content-Type`/`Content-Length`/正文 sha256 与现引擎一致。

### 3.10 跨进程契约清单（Go 版**逐项**对齐；来源：代码审计，行号为 Python 侧）

**文件/目录名**（外部按名字找，不许改）：
`engine/engine.json`{host,port,pid,started_at,version,home}、`engine/token`（32 hex，0600，**每次 start 重发**）、
`engine/engine.pid`、`engine/engine.log`；`config.toml`(+`.bak` 只留最早一份)、`home.txt`（数据目录指针，**固定在 `~/.deployfix/home.txt`**）；
`deployed.json`、`procs.json`、`remotes.json`（0600）、`sessions.db`(+`-wal`/`-shm`)、`update.json`；
`sessions/<id>/{transcript.jsonl, snapshots.jsonl, bg_pids.json, backup/, logs/NNN-<argv0>-run.out|.err, logs/bg-<argv0>-<pid>-<ts>.log}`；
`projects/<repo>-<hash>/`、`keys/<name>.pem`、`secrets/<slug>.env`、`tools/<key>-<ver>/` + `tools/bin/<shim>`、`deploy-logs/<slug>-<ts>-<rand>.log`；
安装侧：`install.json`、`install.log`、`README.txt`、`app/`、`app.old-<ver>/`、`.update/{payload/,apply.cmd}`、`uninstall.cmd|uninstall.sh`、`DeployFix.cmd`、`DeployFix.vbs`；
产物侧：`bundle.json`、`client-bundle.json`、`versions.json`、`client.spec`、`setup.spec`、`deployfix.manifest`。
**注意**：`install.json` 有**两套 schema**（客户端 vs 引擎安装），名字相同、字段不同，别混。

**环境变量**：`DEPLOYFIX_HOME`（数据根，要传给引擎子进程）、`DEPLOYFIX_INSTALL_ROOT`、`DEPLOYFIX_PYTHON`、
`DEPLOYFIX_ROOT`、`DEPLOYFIX_ENGINE_BUNDLE`、`DEPLOYFIX_NO_UPDATE_CHECK`、`DEPLOYFIX_NO_HIDDEN_CONSOLE`、
`DEPLOYFIX_API_KEY`、`DEPLOYFIX_ASKPASS_FILE`、`DEPLOYFIX_EMBED_KEY`、`DEPLOYFIX_NO_SYSTEM_PROXY`、
`APPIMAGE`、`XDG_DATA_HOME`、`LOCALAPPDATA`、`SYSTEMROOT`。

**退出码**（脚本/验收依赖）：`agent --stdio` = 会话退出码；`engine status` 掉线 → 1；`check` 失败 → 1；
`doctor` 无可用 provider → 1；`update` 坏 `--form` → 2 / 下载或应用失败 → 1 / 无更新或已禁用 → 0；
`install-client` 失败 → 1；`uninstall-client` 未安装 → 1；`pick-folder` → 0/2/3 且**最后一行 stdout 是一个 JSON 对象**；
Setup.exe → 0（成功/取消/dry-run）/1（失败）/2（缺 payload）。

**stdout 形状**（被正则解析）：`妙手（DeployFix）v<semver>`（安装/打包侧取最后一个 `\d+\.\d+(\.\d+)*`）；
`client --url-only` = 单独一行 URL + 一行 `窗口后端：X`；`release publish` 打 `✓ 发布 <v>（<channel>）`；
apt 打 `OK 仓库：…` + `deb [trusted=yes] …`；winget 打 `  <kind>: <path>`；
`✓/✗/⚠` 在 GBK 控制台降级成 `OK/x/!`（Go 侧同样处理）。

**单一事实来源**（不许各写一份）：`engine.json` = 引擎端点与 pid；`install.json` = 已安装版本；
`config.toml` = 唯一配置；`services/{versions,toolchains,container_backends}.toml` + `registry.py` = 镜像/工具链/容器后端/服务定义。

### 3.11 Agent 循环与护栏（数值即契约；调参会改变用户可感知行为）

- **状态机（11 态 + 转移表）**：`INTAKE→FINGERPRINT→DIAGNOSE`；`DIAGNOSE→{PLAN,EXECUTE,VERIFY,ESCALATE}`；
  `PLAN→{APPROVE,ESCALATE,DIAGNOSE}`；`APPROVE→{EXECUTE,DIAGNOSE,ESCALATE,VERIFY,PLAN}`；
  `EXECUTE→{OBSERVE,VERIFY,DIAGNOSE,PLAN,ESCALATE}`；`OBSERVE→{DIAGNOSE,VERIFY,ESCALATE}`；
  `VERIFY→{SUCCESS,DIAGNOSE,ESCALATE}`；`SUCCESS→HARVEST`（**唯一终态**）；`ESCALATE→DIAGNOSE`。
  **非法转移只告警不崩**（Python 侧如此）；每轮把状态重钉回 `DIAGNOSE`，除非处于 `APPROVE`/`EXECUTE`。
- **每轮顺序**（Go 里保持同一顺序）：取消检查 → 收口段心跳事件 → 预算闸门 → 上下文压缩 → LLM 调用 →
  usage 事件 → 追加 assistant 消息 → 分发 tool_calls → 探索护栏 → 写偏航警示 → 停滞护栏 → 预算闸门（二次）。
- **护栏数值**：探索 `explore_warn=6 / explore_stop=10`（连续"只读未推进"轮）；停滞
  `stall_warn=3 / stall_stop=6`（签名 = 状态 + 排序后的工具名 + 末条工具输出末 300 字符；deque 长 12）；
  写偏航 `write_warn=6`（**只警告不终止**）；修复尝试 `fix_attempts_limit=3`（硬限，超限转人工）。
- **"有推进"的定义**：用了控制类工具 / `verify_probe` 成功 / `exec_command`·`fs_patch` 成功且 `tier>=1` / 状态发生变化。
- **收口段（`_guards_suspended`）**：已定位根因或强制收口时 —— 探索护栏关闭、停滞阈值 ×2、修复次数护栏不变。
- **预算闸门三级**：① 迟到选择（stop→升级 / close→强制收口）；② token 占比 ≥ `max(100-closure_reserve, budget_ask)`
  且未定位根因 → 强制收口 + 注入指令；`budget_warn_pct`(60) **只发事件、绝不阻塞**，`budget_ask_pct`(85) 才询问；
  ③ `iteration >= max_iterations`(30，bringup 取 `max(30, 90)`) → 询问；答 "continue" ⇒ 上限 += `continuation_rounds`(30)，最多 3 次。
- **LLM 失败**：连续重试 ≤4 次，退避 `5*2^n` 秒；`verdict_on_escalate` 时转人工前追加一次轻量终局判定（四种结论标签）。
- **控制类工具由 Agent 层拦截**（不在工具注册表执行）：`submit_plan`（→PLAN→APPROVE，重置计数、记根因）、
  `mark_done`（→强制 VERIFY，内部跑 `verify_probe`，成功才 SUCCESS→HARVEST + 落案例）、`mark_stuck`（立即升级）。
- **每轮无工具调用**：第 1 次提示、第 2 次升级。
- **上下文压缩**：总长 > `max_context_chars`(80000，bringup 40000) 时触发；在最后一条 user 消息处切、尾部保留
  `context_keep_messages`(12，bringup 8) 条且对齐 user/assistant 边界；被替换段压成一条摘要（含首个失败输出）；
  **压缩后要自检消息协议**（不许出现孤儿 tool 消息），不合法就放弃压缩。
- **transcript**：`transcript.jsonl` 每行含 `ts`(UTC ISO) + `t_ms`(会话内毫秒)。

### 3.12 数据层语义（"绝不把已有值覆盖成空"是硬规矩）

- **数据目录解析顺序**：`DEPLOYFIX_HOME` > `~/.deployfix/home.txt` 首行 > `~/.deployfix`；
  指针文件**不在数据目录内**（否则先有鸡还是先有蛋）。**教训**：Python 侧有"导入期常量 vs 调用期函数"两套路径，
  曾把测试 key 写进真实配置 → Go 侧**只保留一套**（显式传入 + 启动时解析一次），禁止包级 init 里定路径。
- **原子写**：所有 JSON/引擎信息先写 `<name>.tmp` 再 `replace`；`procs.json`/`engine.json` 都如此。
- **合并语义（读取侧一律容忍，写入侧不许清空）**：`register` 对"没给的字段"保留旧值（显式空 = 不清空）；
  `start_cmds` 给了就整体替换、`start_cmd` 自动取第一条；`ports` 去重且 `port`=第一个；
  `env_patches` **按 key 合并、新值优先**；`settings.normalize_providers`：`api_key` 为空 → 回退原值，
  **空列表且原本有 provider → 直接拒绝**（v0.50.0 真机事故）；`secrets_store.save(merge=True)` 空值不覆盖；
  `remotes.update`：`None`=不动 / `""`=显式清空。
- **配置改值必须"行级文本改"**（保留注释、缩进、顺序；Python 侧明确拒绝"解析→序列化"）——
  **Go 的 TOML 库多为全量重写会抹掉用户注释，这块必须自研行级 patch 或引入保序 AST**。幂等：值没变就不写、不备份。
- **登记表自愈**：`start_commands()` 是读取侧唯一入口（老登记只有一条也兼容 + 去重归一化）；
  `refresh_start_commands()` 从会话库补齐并落盘（干净就不写）。
- **进程登记**：同 pid 覆盖旧行；**杀不掉的留在表里**（不许假装清干净）；pid 复用**两道锁**
  （创建时间晚于登记 + 命令行首 token），读不到命令行 → 保守判"不可杀"。
- **`commands` 表 `argv` 是 JSON 文本**（解析要容错）；`sessions` 表有迁移列 `tokens`、`patches` 有 `diff`。
- **GC 只回收终态会话**（HARVEST/ESCALATE/SUCCESS/CANCELLED/ERROR/BLOCKED）且超期；孤儿目录另行清理。
- **搬迁**：目标必须不存在/为空；copy→校验缺项→**补搬 `sessions.db-wal/-shm`**→改指针→（move 时）删旧；
  任何异常 rmtree 目标并报"没有改动原数据"。**已知 bug**：搬迁清单里写着 `kb`/`backup`，但默认 KB 在
  `~/deployfix-data/kb`（不在数据目录）→ Go 侧要么修清单、要么把 KB 纳入数据目录（**只能二选一，别两边都写**）。

### 3.13 KB / 自检 / 快照（Go 版必须复刻的判据）

- **KB**：默认 `~/deployfix-data/kb/kb.db`（SQLite）：`cases(id PK, sig_hash, kind, stack, deploy_method,
  symptom, root_cause, steps, verification, session_id, env_snapshot, status, votes, created_at)`、
  `error_sigs(sig_hash PK, kind, structured, normalized_text, first_seen, hit_count)`、
  FTS5 虚表 `kb_fts(text,title,url,doc_id, tokenize='trigram')`（老库从 `unicode61` 自动重建迁移）、
  `kb_chunks(doc_id PK, text)`；可选向量目录 `kb/chroma`（模型不匹配 → 提示 `kb reindex`）。
  分块 500/50 重叠；查询：错误签名精确命中 → 向量 + BM25 取 2×top_k → RRF 融合（K=60，权重 0.6/0.4）→ 可选 rerank；
  签名 = 结构化 sha1[:10]（module|code|exception|msg_head|exit_code）否则文本指纹。**只在 `mark_done` 成功时落案例**
  （steps = tier≥1 且成功的审计命令 + patch diff；status="candidate"），落库前必过 `mask_patterns` 打码。
  向量依赖缺失 → `VectorDepsMissing` → 降级 BM25 并记 `vector_error`（**不许因此崩**）。
- **自检（14 项，三态 ok/warn/block）**：`deploy_mode_auto`、`platform`、`docker_cli`、`docker_daemon`、`compose`、
  `ports`、`memory`、`disk`、`images`、`toolchain_<key>`（含 java）、`proxy`、`files`(CRLF)、`path_io`、`llm`。
  **可自动修**：起 Docker Desktop 并轮询（`daemon_wait_s` 120s）、按镜像加速源逐源拉取后 tag 回原引用（含 NO_PROXY 重试，
  `pull_timeout_s` 600s）、端口冲突改 compose 映射（备份 `.bak` + 同步脚手架 meta）、CRLF→LF（≤50 个 `*.sh`）、
  用户级装工具链或写容器 shim、按项目声明装指定 JDK。
  **绝不自动修（一律 manual + block）**：WSL 内存配置、磁盘回收、缺 API key/Ollama 模型、不支持的 JDK 版本、
  工具链安装失败且无 docker、compose 端口改写失败、Windows 容器模式切换。`blocked or manual` ⇒ 调用方中止。
- **快照/回滚**：`snapshots.jsonl` 追加 `{kind: patch_backup|exec_pre, path, backup_path, payload{argv,git_head,git_status}, ts}`，
  备份落 `backup/<sha1(relpath)[:8]>-<name>`；T3 首次写操作会先建基线快照；回滚**逆序**恢复，
  "备份不存在 = 当时是新建的文件" → 删除；**回滚不做 git reset**；容器形态 `compose down -f <compose_file>`，
  本地形态读 `sessions/<id>/bg_pids.json` 停进程，systemd/k8s/helm 只给人工指引。

---

## 4. 阶段三：按包迁移（提示词 P3 + 迁移表）

```markdown
角色：你是精通 Python 与 Go 的资深工程师，正在做**行为等价**迁移。

背景：项目「妙手（DeployFix）」从 Python 迁到 Go（PyPI 包名 deployfix）。本次只迁 **一个包**：
      【Python 模块路径，例如 src/deployfix/procs.py】
      → 【目标 Go 包，例如 internal/procs】

输入材料：
1. Python 源码（我会整段贴给你，或告诉你文件路径与行数范围）；
2. 它依赖的兄弟模块（我会一并贴出接口）；
3. 它对外暴露的契约（见下方"契约"小节，来自我给的冻结清单）；
4. 与它相关的现有测试文件路径。

硬性要求：
- **契约不变**：函数/命令/字段名、JSON 键、文件路径、错误码、退出码、日志关键行——照搬；
  允许内部实现、类型名、文件切分与 Python 不同。
- **idiomatic Go**：`context.Context` 贯穿可取消路径；错误用 `%w` 包装 + `errors.Is/As`；
  不要 `panic` 传业务错误；不要 `interface{}`/`any` 满天飞；共享状态用 channel/锁显式保护。
- **不引第三方依赖**，除非我批准（并说明为什么标准库不够）。
- **每个导出函数都要有 Go 测试**，测试名与断言意图对齐 Python 侧同名测试。
- **写文件**：先写 `.tmp` 再 `os.Rename` 原子替换；**读文件**：缺字段/坏文件要"降级 + 如实汇报"，不抛崩。
- **Windows/POSIX 双分支**：用 `runtime.GOOS` 分文件（`_windows.go` / `_linux.go`），
  公共逻辑与平台逻辑分开，平台层**不许**依赖业务层。

输出要求（按顺序）：
1. 一段"迁移前对照"：Python 侧有哪些**隐式行为**（异常被吞、字典序、mtime 精度、编码、超时默认值），
   你在 Go 里怎么显式表达（逐条 1 行）。
2. 完整 Go 源文件（含包注释：职责 + 为什么这么写 + 与 Python 的差异）。
3. 完整 Go 测试文件（含表驱动用例 + 边界条件 + 一个真实文件/子进程的集成用例）。
4. "验收命令"：怎么证明这个包等价（例如 `go test ./internal/procs/... -race`、
   与 Python 侧跑同一批输入比对 JSON）。
5. "已知未覆盖"清单：哪些 Python 行为你没搬、为什么（例如依赖 CPython 特有语义）。
```

### 4.1 迁移批次与包映射表（按依赖顺序；每批可独立验收）

| 批次 | Python 模块 | Go 包（建议） | 验收要点 |
|---|---|---|---|
| **P0 基础设施** | `config.py` | `internal/config` | 数据目录解析（env → `home.txt` → 默认）；`DEFAULT_CONFIG_TOML` **逐字节**一致（新装用户拿到同一份文本）；`config get/set` 语义 |
| | `errors/*` | `internal/errs` | 错误类型与用户可见文案 |
| | `proc.py` | `internal/proc` | 容错解码（UTF-8→GBK→replace）、隐藏控制台、超时 |
| | `shellenv.py` | `internal/shellenv` | `split_command_line`/`plan_command` 的 Windows 规则；拒绝畸形命令 |
| | `protocol.py` | `internal/protocol` | 帧编解码 + 单行不变量 + 错误码表（金标对账） |
| | `models.py` | `internal/models` | ProjectProfile / HealthTarget / EnvFingerprint 字段名 |
| | `artifacts.py` | `internal/artifacts` | 命名矩阵 + 平台词表（含老键别名） |
| | `services/*.toml` + `registry.py` | `internal/services` | `embed` 四个 TOML；`ServiceSpec` 派生 `DEP_KINDS` |
| | `core/events.py` | `internal/events` | 事件总线（订阅/退订/SSE 桥） |
| | `core/session.py` | `internal/store` | SQLite 三表 schema **一字不差**；`payload` 摊平规则 |
| | `known_issues.py` | `internal/kb/known` | 命中规则与结论文案 |
| **P1 平台与登记** | `winhost.py` | `internal/winhost` | §5 清单逐条真机验收 |
| | `procs.py` | `internal/procs` | `procs.json` 语义；pid 复用两道锁；存活判定 |
| | `deployed.py` | `internal/deployed` | 登记合并规则；状态现算；端口归属/冲突（v0.56.53 语义）；启停拦阻 |
| | `connections.py` + `secrets_store.py` + `keychain.py` | `internal/remote/registry`、`internal/secrets` | 凭据只存引用；私钥 0600 + Windows ACL；**密钥永不落盘** |
| | `storage.py` + `diagnostics.py` | `internal/storage`、`internal/diag` | 位置清单/搬迁/清理；诊断包**脱敏**（键名兜底 + 值形态） |
| | `gc.py` + `fs_clean.py` | `internal/gc`、`internal/fsx` | 退出码/孤儿目录/残留进程；删不掉时列出占用者 |
| | `netproxy.py` + `container_env.py` | `internal/netproxy`、`internal/containerenv` | 代理双路由 + 直连记忆；Docker Desktop 拉起（**只用真 exe**） |
| **P2 接入与执行** | `intake/{locations,stack_detect,deploy_detect,discover,reuse,scaffold}.py` + `templates/*.toml` | `internal/intake/*` | 形态判定优先级；Node 端口证据链；`endpoints` vs `health_targets`；复用事实 |
| | `env/fingerprint.py` + `capabilities.py` | `internal/env`、`internal/caps` | 能力表键与语义 + 30s TTL 缓存 |
| | `sandbox/{analyzer,policy,snapshot}.py` | `internal/sandbox/*` | T0–T3 真值表；快照与回滚 |
| | `tools/{ctx,registry,builtin}.py` | `internal/tools` | 13 个工具逐一对齐；证据优先截断；`log_index` 同源编号 |
| | `verify/engine.py` | `internal/verify` | 8 策略成功判据 |
| | `preflight/selfcheck.py` | `internal/selfcheck` | 三态 + 自动修复 + 阻断 |
| | `deps/*` | `internal/deps` | 依赖编排（compose 生成/起停/端口递增） |
| | `toolchain.py` | `internal/toolchain` | 用户级安装（sha512 校验、安全解包）+ 容器 shim |
| **P3 智能与接口** | `llm/gateway.py` + `llm/prompts.py` | `internal/llm` | 流式 + tool_calls 分片 + 代理 + 回退；提示词模板逐字一致 |
| | `kb/*` + `rag/*` | `internal/kb`（+ `internal/vector` 可选） | FTS5 trigram（见 R1）；案例写入与检索；向量可选降级 |
| | `core/{state_machine,agent}.py` | `internal/agent` | 状态机转移表；护栏/预算/压缩/终局判定 |
| | `web/app.py` + `static/index.html` | `internal/web` | 51 条路由 + SSE + token；界面**不改**（embed） |
| | `cli/main.py` | `cmd/deployfix` + `internal/cli` | 命令树 + flag + 输出形状 |
| | `agent_stdio.py` | `cmd/deployfix`（`agent --stdio`） | 帧级兼容（金标） |
| | `engine.py` | `internal/engine` | §3.4 生命周期语义 |
| **P4 客户端与分发** | `client.py` | `internal/clientshell` + `cmd/deployfix` 默认动作 | 三档降级链（WebView → 浏览器 → 打印 URL） |
| | `packaging.py`、`client_packaging.py` | `internal/packaging` | 引擎 bundle（`bundle.json` + 树哈希 + 干净环境自检）；客户端产物 |
| | `win_installer.py`、`win_setup*.py` | `internal/install/win` | Setup.exe 内嵌引擎包；`install.json` 逐文件 sha256；验不过回滚 |
| | `linux_package.py` | `internal/install/linux` | zip/.deb/AppImage；`.deb` Architecture=amd64 |
| | `installer.py`、`client_installer.py` | `internal/install` | 安装/校验/卸载/`--purge`；不写 PATH/不改注册表 |
| | `release.py`、`release_repo.py`、winget/apt 渠道 | `internal/release` | `versions.json` schema；**按数字比版本**；sha256 必校；apt 索引 |
| | `update*.py`（更新器） | `internal/update` | 24h TTL + 3s 超时 + 失败静默；延迟替换 `app.old-*` |
| | `service*`/`winservice.py`、`setup_wizard.py`、`settings.py` | `internal/service`、`internal/wizard`、`internal/settings` | 提权边界（只给命令）；向导三步；设置页接口 |
| **P5 可选/收尾** | `kb` 向量路径（chromadb/fastembed 对位） | `internal/vector`（build tag） | 缺依赖时降级 BM25（与现状一致），不许因此崩 |
| | `eval_runner.py` | `internal/eval` | 18 场景评测跑法（可作为等价性回归） |

> **顺序纪律**：P0 没绿不进 P1；每个批次结束跑一次"契约金标 + 真机验收"，并把结果写进迁移日志。

---

## 5. 阶段四：平台层（提示词 P4）

**要迁移的 Windows 原语（`winhost.py`，688 行，已在真机逐条验证过）**

| 分组 | 函数 | 必须做对的地方 |
|---|---|---|
| 平台判定 | `native_windows` / `interop_only` / `is_windows` / `host_os` / `interop_available` / `windows_exe` | **interop 下只认 `.exe`**（裸 `netstat` 会命中 `/usr/bin/netstat` → 静默 0 行） |
| 进程 | `pid_alive`（`tasklist /FI`；POSIX `os.kill(pid,0)`）、`process_command`（CIM `.CommandLine`；POSIX `/proc/<pid>/cmdline`）、`process_created`（CIM `CreationDate`→epoch；POSIX `/proc/<pid>/stat` 第 22 项 + btime）、`kill_pid`（`taskkill /PID n /T /F`；rc≠0 时用 `!pid_alive` 兜底） | `os.kill(pid,0)` **在 Windows 会抛 WinError 87，不能当存活探测**；CIM `CreationDate` 是**本地时间** |
| 监听/服务 | `listeners_with_pid`（`netstat -ano`，只认 `LISTENING`；认 `[::]`/`%zone`）、`listen_ports`、`service_state`（`sc query`，输出含 `1060` → `NOT_INSTALLED`） | 中文列宽会错位 → **只认 PID 列**；"信息: 没有运行的任务匹配指定标准" → 空 |
| 控制台/GUI | `console_state`、`ensure_hidden_console`（无控制台时 `AllocConsole` + `ShowWindow(0)`，逃生死开关 `DEPLOYFIX_NO_HIDDEN_CONSOLE`）、`show_hidden_gui_window`（治 `.vbs` 隐藏启动） | "终端一直闪"的根因：无控制台产物每次起子进程都被 Windows 新建窗口 |
| 其它 | `memory_mb`、`os_caption`、`enable_crlf_safe_scripts`（`.cmd/.bat/.ps1`→CRLF，其余→LF）、`which_tool`、`summarize` | 全部纪律：**绝不抛、绝不猜**（拿不到 → 零值 + 明确原因） |

**命令形态（`shellenv.py`，Go 必须照搬的判据）**：
- 分流：POSIX `sh -c`；Windows 按内容选 `powershell -Command`（默认）或 `cmd /c`（命中 `%VAR%`/`&&`/`for /f`/`>nul`/`findstr` 等 cmd 特征）；
- powershell 一律 `-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command` + **UTF-8 前缀** + **退出码尾**
  （`; exit $LASTEXITCODE` 语义）——没有尾巴就是"失败了也报成功"的假绿；
- `.ps1` **不用 `-File`**（会把"最后一句原生命令失败"报成 0）；
- **明确拒绝**（不许静默当字面参数）：① 引号外的 shell 操作符 `2>&1 && || > < | & ^`（工具**不经过 shell**）→ 给三条替代
  （拆多次 `exec_command` / 写 `.cmd` 再执行 / `background=true`）；② 被转义吃掉反斜杠的畸形路径
  （`C:PROGRA~1Javajdk-21binjava.exe`）；③ WSL interop 下露出的 `cmd.exe`/`powershell.exe`；
  ④ POSIX 上的 `.cmd`/`.bat`、Windows 上找不到非 system32 的 Git Bash 时的 `.sh`；
- Windows 切词：`shlex` 的 `posix=False` + 手工脱成对引号（`posix=True` 会吃掉反斜杠）。

```markdown
角色：你是精通 Windows 原生开发的 Go 工程师（Win32 API、进程/服务/端口、PowerShell/CIM、编码）。

背景：DepolyFix（Python）的引擎跑在 **Windows 11**（Docker 在 WSL2），也要支持 Linux；平台适配层
      （winhost.py / winservice.py / proc.py / shellenv.py / fs_clean.py）积累了 688+ 行的真机经验，
      每条都有"为什么这么写"的注释（中文 Windows 的 GBK 输出、CIM 本地时间、8.3 短路径、
      伪存活探测、控制台闪窗、启动文件夹免提权……）。

任务：按上表把每个函数翻译成 Go（`internal/winhost`，`_windows.go`/`_linux.go` 分文件），并为每个函数给出
      **真机验收命令与期望输出**（我会在 Windows 上跑）。

硬性要求：
1. **拿不到就降级**（零值 + 明确原因），绝不猜、绝不编造进程名/端口/服务状态；
2. 所有子进程默认隐藏控制台（`CREATE_NO_WINDOW`）且**容错解码**（UTF-8 → GBK → cp936 → big5 → locale → replace，永不抛）；
3. 解析器对着**真样本**写：中文 Windows 的 GBK 输出、中文表头、`信息: 没有运行的任务匹配指定标准`、
   Linux 的 `LISTEN`（与 Windows 的 `LISTENING` 区分）、CIM `ConvertTo-Json` 的本地时间字符串；
4. 用 `golang.org/x/sys/windows` + `syscall`（对应 Python 侧的 ctypes：EnumWindows/ShowWindow/AllocConsole、
   advapi32 的 Credential 结构体 + UTF-16LE blob、OpenProcessToken/GetTokenInformation、version.dll VS_FIXEDFILEINFO）；
   注意结构体对齐与 UTF-16 转换；
5. POSIX 分支与现有 Linux 行为一致（`ss -ltnpH`、`systemctl`、`/proc/<pid>/cmdline`）；
6. 输出：Go 源文件 + 测试（可注入假 runner）+ **真机验收清单**（一条命令 → 期望结果）。
```

**顺带修掉 Python 侧的三笔债**（Go 里天然没有，但要写测试钉住）：
① "无控制台产物每次起子进程都开新窗口"（Python 侧 20+ 处 spawn 绕过统一封装）→ Go 侧**所有**子进程走同一个
`internal/proc.Run(ctx, argv, opts)`，窗口/编码/超时/日志一处收口；
② `os.kill(pid,0)` 被误用为存活探测 → Go 侧只有 `platform.PidAlive`；
③ `console=False` 产物 + `.vbs` 隐藏启动导致 GUI 隐形 → Go 用 `runtime.LockOSThread` + 显式 `ShowWindow` 恢复。

**真机验收怎么跑（工作区既有手法，Go 版沿用）**：沙箱里 Windows OpenSSH 会被拦 → 用
`Invoke-CimMethod Win32_Process Create` 把命令放到沙箱进程树之外；验收脚本放 `_scratch/accept_*.py`
（或 Go 版 `accept_*.go`），每条断言打印 PASS/FAIL 并给证据。

---

## 6. 阶段五：并发与进程模型（提示词 P5）

```markdown
角色：你是 Go 并发与系统编程专家。

背景：DepolyFix 的引擎要同时做：Agent 主循环（LLM 流式 + 工具调用）、HTTP/SSE 多客户端、
      子进程管理（构建/启动服务/探针）、定时任务（更新检查/GC）、远程 ssh 通道、标准输入输出协议。
      Python 版靠线程 + 锁 + 事件队列；Go 版要用 goroutine + context + channel 重做，
      但**外部行为不变**。

任务：
1. 设计**对象生命周期**：引擎进程 → 会话（session）→ Agent 循环 → 工具调用 → 子进程；
   每层的 context 取消传播、超时、清理顺序（谁先关、谁负责 kill 子进程组）。
2. **单实例与并发安全**：引擎锁（engine.json + pid + token）；同一项目只能有一个部署会话；
   `procs.json`/`deployed.json` 的并发写（文件锁 or 单写者 goroutine）。
3. **流式写入串行化**：SSE 每客户端一个 writer goroutine + 有界 channel（慢客户端不许拖垮引擎）；
   stdio 帧写入串行化（一行一帧，不许交错）；日志文件追加写。
4. **取消语义**：HTTP `POST /api/sessions/{id}/cancel`、stdio `session.stop`、用户 Ctrl-C、
   预算闸门 → 都要让"正在跑的子进程"被终止且**退出码被如实记录**（不许谎报成功）。
5. **背压与限额**：子进程输出读取（避免管道塞满）、大日志落盘（RunIO 语义）、
   工具输出回传 LLM 的截断（证据优先）。
6. **可观测**：`log/slog` 结构化日志 + 会话轨迹（transcript.jsonl 追加） +
   `stage_progress` 心跳（长操作不许静默）。

输出要求：先用文字写"生命周期表 + 竞态清单"，再给关键代码骨架（不要业务细节），
最后给 `go test -race` 的验证方式与 3 个必测竞态场景（stop 与工具调用并发、慢 SSE 客户端、
取消时子进程回收）。
```

**并发验收（Go 版硬要求）**：
- 所有并发包用 `go test -race`；
- 必测场景：① `cancel` 与 `exec_command` 并发；② 200 个并发 SSE 连接 + 一个慢客户端；
  ③ 引擎 `stop` 时有正在跑的构建子进程；④ 同项目两个会话并发启动（第二个必须被挡）；
  ⑤ `procs.json` 并发写（多会话同时起服务）。

---

## 7. 阶段六：测试与等价验收（提示词 P6）

```markdown
角色：你是测试架构师，负责"行为等价"的可证明性。

背景：现有 Python 侧 **122 个测试文件 / 2099 个 test 函数**（pytest 收集 2217 项；`-m "not slow"` 快层、
      `not slow and not network` 离线层、全量约 18 分钟）。这些测试大量直接验证**用户可见行为**
      （HTTP 形状、CLI 输出、协议帧、登记表语义、Windows 平台层），是这次重写的"真理"。
      纪律：**不许**为了好过而放宽断言，也不许把"真实子进程/真实 IO"的测试改成打桩。

任务：设计三层等价性测试体系，并给出目录与命令。
  第一层｜**黑盒契约测试（跨语言共用）**：把 Python 侧那些"对着进程/接口"的测试抽成**与语言无关**的用例
        （YAML/JSON 描述：请求 → 期望），Python 跑一遍、Go 跑一遍，断言两份结果一致。
        覆盖：HTTP 51 条路由（含 SSE 事件序列）、CLI 命令树、stdio 协议帧、数据文件读写、
        引擎生命周期（start/stop/幂等/端口顺延）。
  第二层｜**金标对账（golden）**：录制真实输入（LLM 流式响应、compose ps 输出、netstat/ss 输出、
        GBK 样本、目标项目目录快照）→ 两侧回放，比对结构化输出。
        重点：LLM tool_calls 分片拼接、验证引擎结论、能力表字段、截断策略、复用事实（reuse）。
  第三层｜**真机验收**：把现有 `_scratch/accept_*.py`（装机验收、真实项目验收、端口冲突验收、
        复用事实验收）改写成 Go/跨语言脚本，在**真 Windows + 真项目（D:\test / D:\test2）**上跑，
        每条断言打印 PASS/FAIL 与证据命令。

输出要求：
1. 测试目录结构（Go 侧 `internal/**/*_test.go`、`testdata/golden/**`、`acceptance/**`）；
2. 第一层用例格式定义（一个请求集合的 YAML schema + 两侧 runner 设计）；
3. 一份**优先级清单**：先迁哪些测试（P0 契约）→ 哪些可以晚点（内部单测）；
4. "差异白名单"：明确列出允许不一致的输出（日志文案、耗时字段），其余不一致一律当 bug。
```

**等价性验收的判定口径（写进迁移日志）**：
- 同一份请求集合，两侧返回的 **JSON 键集合与值**（忽略时间戳/耗时/pid）必须一致；
- SSE：事件 `type` 序列一致，`payload` 关键字段一致（`seq` 只要求单调）；
- 数据文件：Go 写的文件必须能被 **0.56.53 的 Python 引擎**读（反之亦然）——双向读取测试；
- 真机：`D:\test`（Spring Boot + Vue，8080/9527）与 `D:\test2`（BiliLens，8080/5173）两个真实项目
  能完成"识别 → 增量复用 → 起服务 → 验证 → 登记 → 启停 → 日志"全链路。

### 7.1 现有闸门清单（Go 侧必须等价保留，**不许降级**）

| 闸门 | 现状 | Go 侧对应做法 |
|---|---|---|
| 全量测试 | `uv run pytest`：122 文件 / 2099 test 函数（收集 2217 项），约 18 分钟；`-m "not slow"` 快层（~5 分钟） | `go test ./...` 全量 + `-short` 快层；契约用例单独一组可并行 |
| 静态检查 | **`uv run ruff check src tests` 必须全绿**（与 pytest 同为提交闸门；规则集显式固定，禁裸 except / try-except-pass 无理由 / `subprocess.run` 缺 `check=`） | `go vet` + `staticcheck` + `golangci-lint` 全绿；`errcheck` 不许忽略错误 |
| 真实 IO 纪律 | "**不许**为了提速把真实子进程/真实 IO 测试改成打桩"（工作区铁律 + D9 决策，四处钉住） | 同样保留：真起引擎/真端口/真 `cmd.exe`/真 SQLite |
| 源码扫描守卫 | 例：`src/` 里每个 `text=True` 必须同窗有 `errors=`；`client.py`/`engine.py` 必须调 `ensure_hidden_console()`；非平台层不许出现 `os.kill(pid,0)` | 用 `go/ast` 写等价守卫测试（禁止 `os.FindProcess` 当存活探测、禁止 `exec.Command` 不带 `CREATE_NO_WINDOW`） |
| 文档守卫 | `test_docs_{map,links,web_api}.py`：每份文档在地图里、链接不烂、**路由双向一致**、每份文档有状态页眉 | 同一套思路用 Go 写（或保留 Python 侧守卫跑在 Go 产物上） |
| 缓存卫生 | `conftest` 两个 autouse：不许写脏仓库 `kb/`、每个测试清能力表 TTL 缓存 | Go 侧等价的测试夹具 + `-count=1` 禁用测试缓存 |
| 验收脚本 | `_scratch/accept_*.py`（16 个）：临时 `DEPLOYFIX_HOME` + 真进程/真端口 + `PASS/FAIL` 计数 + 非零退出码 + 收尾清理断言 | `acceptance/*_test.go` 或独立 `accept_*.go`，同一形状（可被 CI/人工一键跑） |
| 提交闸门 | 无 CI（`.github/workflows` 不存在）——全靠本地仪式：bump 五处 → roadmap 行 → 全量 → commit → tag==HEAD → 构建 → 真机验收 → handoff | 建议 Go 版**补上 CI**（至少 lint + 单测 + 交叉编译 smoke），其余仪式保留 |

### 7.2 全量测试会快多少（实测底稿 + 预期区间 + 怎么把它变成实测）

**结论**：会明显快（预期 3–6 倍墙钟），但快的原因**主要不是"编译型语言"**，而是三件事：
① 现有套件里有一批测试**每次都真起一次产品进程**（单次固定成本 **5.45 s**，全是解释器 + 导入）；
② 每起一个 Python 辅助进程也要 **0.127 s**（Go 同位置约 1–5 ms）；
③ Go 的 `go test` **原生**支持包级并行与结果缓存，而现在套件**完全串行**（本机 32 核，未装 `pytest-xdist`）。
**真正的下限来自"真实等待"**（docker 构建、引擎就绪轮询、网络超时、稳定窗口 `sleep`）——这部分换语言一分钱都不省。

**实测底稿（2026-09-18，WSL Ubuntu-22.04，v0.56.53，本机 32 核；脚本 `_scratch/measure_*.{sh,py}`，报告 `_scratch/measure_report.txt`）**：

| 项 | 实测 | 说明 |
|---|---|---|
| 全量 | 2217 项 / **1089.93 s**（18:09） | `_scratch/full_0.56.53.log`；均值 **0.49 s/项** |
| 收集 + 导入（零测试执行） | **33 s** | `pytest --collect-only -q` → 纯会话开销就占了 3% |
| `python -c pass` | **0.127 s** | 裸解释器启动；同机原生二进制对照 `/bin/true` = **0.001 s** |
| `python -m deployfix version` | **5.45 s** | 每次"起一次产品"的固定成本 |
| `python -c import deployfix.cli.main` | 5.26 s | 导入成本就是这个量级 |
| `python -c import deployfix.web.app` | **6.47 s** | 引擎/HTTP 面启动的**下限**（还没绑端口） |
| `python -c import deployfix.engine` | 2.31 s | |
| `tests/test_console_safe.py` | 35 项 / **97 s** | `--durations`：单条 **25.26 s**，其后 5.91 / 5.12 / 5.12 / 5.06 / 4.39 / 4.37 / 4.34 s——**全是 `python -m deployfix …` 起进程** |
| `tests/test_winhost.py` | 40 项 / 40 s | 真 Windows 互操作；**被调用的 `PING.EXE`/`powershell` 换语言不会变快** |
| `tests/test_engine.py` | 29 项 / 24 s | 真引擎进程生命周期 |
| `tests/test_client_installer.py` | 67 项 / 26 s | 真跑启动器 |
| 纯逻辑文件 74 个（无子进程/TestClient/sleep） | **509 s** | 均值 ~0.4 s/项，但 `--durations` 显示单条 `call` 普遍 <0.04 s、首个测试 `setup` 1.5–1.7 s → **成本摊在夹具与真实 IO 上，不是"某几个慢测试"（千刀万剐）** |
| spawn 型文件 | 16 个文件 / **371 个测试函数** | 这些文件每次起产品都付上表那 5.45 s |

**预期区间（预测，非实测；Go 代码尚不存在，本机 WSL 也没装 Go）**：
- 单片串行 `go test ./...`：**约 3–6 分钟**；
- 包级并行（`-p`）+ 只在需要时 `-race`：**约 1–3 分钟**；
- 无改动重跑：`go test` 缓存命中 → **秒级**（Python 无对应能力；现有习惯是 `-p no:cacheprovider`）；
- **下限 1.5–3 分钟**：真实 docker / 网络超时 / 稳定窗口不吃语言红利（v0.14.1 已诊断过：agent 循环重试 12.8 s、真 chromadb 11.2 s、能力表真探 10.4 s、`verify_dockerfile` 真 docker 10.0 s×2、网关真代理超时 9.0 s×3）；
- 并行必须有**隔离**（每测试一个临时 `DEPLOYFIX_HOME` + 独立端口段），否则固定端口 / 共享 `~/.deployfix` 会互相踩——`_scratch/accept_*.py` 已经是这个形状，照抄即可；
- 反向提醒：`-race` 让被测代码慢 2–10 倍；若把 Python 侧保留成"金标回放"跑在热循环里，省下来的时间会被吃掉——**金标只跑一个独立 job**。

**怎么把预测变成实测（半天工作量，建议在阶段三第一批之后就做）**：迁 4 组最有代表性的测试，与 Python 原版逐组对表：

| 组 | Python 原版实测 | Go 侧要证明的 |
|---|---|---|
| ① 产品进程 spawn（`test_console_safe.py` 等价） | 35 项 / 97 s | 单次"起产品"从 5.45 s → 毫秒级 |
| ② 真引擎生命周期（`test_engine.py` 等价） | 29 项 / 24 s | 起停/幂等/端口顺延等价 |
| ③ 真 Windows 互操作（`test_winhost.py` 等价） | 40 项 / 40 s | 省掉 Python 侧开销，被调程序不变 |
| ④ TestClient 型契约（`test_v1_api.py` / `test_agent_stdio.py`） | 各 ~24 s | 不进程化也能覆盖契约 |
| **合计** | **≈ 185 s** | 给出"每组秒数 + 全量外推"，写进迁移日志 |

> 这条就是 §1.8「收益要可验证」在**测试维度**的落地：DoD 里的"测试速度"必须附这张对表，否则不算完成。

#### 7.2.1 同日补测：文件系统位置的影响（**基线修正，别跳过**）

上面全部数字都在 `/mnt/d`（WSL 的 **drvfs** 挂载）上量的。把同一份仓库放到 WSL **原生 ext4** 再量一遍，
差别大到会改变结论（用户追问「项目挂在 /mnt/d 下是不是也拖慢了」后补测）：

| 项 | `/mnt/d`（drvfs，原位置） | 只把 `.venv` 挪到 ext4 | 整份搬到 ext4 |
|---|---|---|---|
| `python -c pass` | 214 ms | **30 ms** | 21 ms |
| `python -m deployfix version` | 6.66 s | **1.70 s** | **0.34 s** |
| `import deployfix.web.app` | 8.2 s | — | **0.45 s** |
| `pytest --collect-only` | 29.1 s | — | **1.7 s** |
| `tests/test_config.py` | 12.6 s | 3.1 s | **0.5 s** |
| `tests/test_console_safe.py` | 98.8 s | 37.1 s | **11.8 s** |
| `tests/test_engine.py` | 28.5 s | 8.4 s | **3.0 s** |
| `tests/test_winhost.py`（真 Windows 互操作） | 34.3 s | 24.2 s | 19.7 s |
| **全量套件** | **18:09** | 17:07（单次采样，与单文件结论不符，存疑） | **10:47 / 11:40**（两次采样，1.6×） |

三条结论（写进迁移决策）：

1. **§7.2 上表的"Python 固定成本"里混着一大块"WSL 挂载开销"，不是语言开销。**
   判断 Go 的真实收益，基线**必须在同一文件系统上量**（建议 ext4；至少两侧一致），否则会把文件系统问题算到语言头上。
2. 但这条对 Go **有利而非不利**：Go 产物是**单文件二进制**，没有"扫 site-packages + 逐模块打开几百个文件"的模式。
   也就是说那 8.2 s 的 import，Go 只需要打开**一个**文件；`python -c pass` 的 214 ms → 21 ms 里，
   大部分是 CPython 在 drvfs 上的文件操作，而不是"解释器慢"。
3. **搬迁不是免费的**，实测到的三条硬约束（都要先处理）：
   - `tests/test_windows_shims.py`：依赖"仓库在 Windows 可见路径下"（`.cmd` shim 从 PATH 解析），
     在 ext4 副本上**真的失败**（`test_real_cmd_shim_resolves_from_path_without_extension`）；
   - `docs/README.md` 里有一条 `../../handoff/PLAYBOOK.md`：**仓库不自包含**，只搬 `deployfix/` 会断开
     （`tests/test_docs_links.py` 会红）——要么连 `handoff/` 一起搬并保持相对位置，要么改这条链接；
   - Windows 侧**构建**（PyInstaller 打 Windows 客户端）要求仓库在 Windows 可见路径下：
     `cmd.exe` 不支持 UNC 作为当前目录，走 `\\wsl.localhost\...` 会在生成 `.cmd` 的构建链上踩坑。
     现实做法是"ext4 放工作副本、D: 留一份供 Windows 构建/验收的克隆"，并把这套同步写进 handoff。

**已落地（2026-09-18，本轮按用户决定实施）**：采用**两棵树**（决策 D26）：

| | `D:\.new_project\deployfix`（**权威**） | `~/new_project/deployfix`（WSL ext4 **测试沙盒**） |
|---|---|---|
| 干什么 | 编辑、git、构建（`dist/`）、Windows 侧真机验收 | **只跑测试 / 跑产品命令**，可随时 `rm -rf` 重建 |
| 命令 | `cd /mnt/d/.new_project/deployfix && uv run …` | `bash /mnt/d/.new_project/_scratch/ext4.sh pytest …`（先增量 `rsync`，排除 `.git`/`.venv`/`dist`） |
| 环境 | Windows 可见（PyInstaller / `_scratch/accept_*.py` 的绝对路径都指这里） | `handoff/`、`_scratch/` 是**指回 D: 的符号链接**（docs 守卫要 `deployfix/../handoff/` 存在） |
| 建/刷新 | —— | `bash _scratch/ext4_setup.sh`（`--deps` 时顺带 `uv sync`） |

**为什么不把权威副本也搬进 ext4**（两条硬约束，Go 版同样适用）：
① Windows 侧构建与 267 处验收脚本的绝对路径都要求"仓库能被 Windows 看到"；
② 实测**AI 的文件工具写不了 WSL 侧** —— `\\wsl.localhost\…` 上 `link()` 直接 `ENOTSUP`
（工具的"临时文件 + 原子替换"落不下去），权威副本放 ext4 会让每次改代码都多一道
"写 D: → 拷进 WSL"的绕行，得不偿失。
**顺带修掉的一个真假设**：`tests/test_windows_shims.py` 原来让 `cmd.exe` 在**仓库目录**下执行
（仓库搬到 `/home/...` 后当前目录成了 UNC，`cmd.exe` 吐一行 GBK 警告 → `text=True` 直接
`UnicodeDecodeError`）；现在显式给 Windows 侧 cwd + `errors="replace"`，与"仓库在哪"解耦。

---

## 8. 阶段七：打包与分发（提示词 P7）

```markdown
角色：你是 DevOps / 发布工程师，精通 Go 交叉编译与 Windows/Linux 安装包。

背景：现在用 PyInstaller 打包：Windows onedir 客户端 235 MB、Setup.exe 内嵌引擎 zip、
      Linux zip/deb/AppImage、apt 仓库与 winget 清单；命名规则与目录分工**已经是合同**
      （dist/artifacts 交付物 / dist/build 中间产物；platform 词表 windows|linux|macos + x86_64|arm64，
      老键 darwin-* / *-aarch64 读取侧仍认）。
      安装/更新语义：install.json 记每个文件的 sha256；更新器**按数字比版本**、24h TTL、3s 超时、
      失败静默、延迟替换（app.old-<旧版本>）。
      工作区还有一条构建纪律：**默认只构建到 dist/build/ 并用它真机验收；只有用户明确说
      "正式构建/出包/发行" 才打包 dist/artifacts/ + 渠道 + 装机 + 清理**。

任务：
1. 设计 Go 侧的构建矩阵：`GOOS/GOARCH` 与 `CGO_ENABLED=0` 的组合；哪些产物必须目标平台本机构建
   （GUI 壳/安装器）——给出理由；
2. 产物形状：单二进制 + zip/deb/AppImage + Setup.exe（NSIS/Inno 或 Go 生成脚本）+ winget/apt 元数据；
   命名与目录**照抄现有合同**；给出"产物清单表"（文件名模式 → 内容 → 校验方式）；
3. 引擎分发包：保持"纯 Python 包"还是改成"Go 二进制 + manifest"？——**两者都要**：
   旧 client/remote 仍要能推 Python 引擎包（协议兼容期），Go 引擎是新的默认；
4. 安装器/更新器：复刻 install.json 与更新语义（含 sha256 校验、失败回滚、`app.old-*` 让位）；
5. CI：GitHub Actions 工作流（tag 触发 → 构建矩阵 → 上传 Release → 生成 winget/apt 元数据），
   注意"Windows 产物只能在 Windows 构建"与"macOS 无机器 → 不构建但如实标注"。
输出要求：完整 workflow YAML + 构建脚本（Go 或 PowerShell/bash）+ 一张"发布前人工核对清单"。
```

### 8.1 清单 schema 与更新语义（Go 必须逐键一致；来源：代码审计）

| 文件 | 键 | 备注 |
|---|---|---|
| `bundle.json`（引擎包） | `schema(=1), version, created_at, python_requires, packages{name:version}, file_count, size_bytes, tree_sha256, entrypoints{posix:"engine", windows:"engine.cmd"}` | `tree_sha256` = 对排序后的 `"相对路径:文件sha256\n"` 再取 sha256；Go 版若是二进制 bundle，键名照旧但 `packages` 可为空 |
| `client-bundle.json` | `schema(=1), version, platform, exe, file_count, size_bytes, data_files, smoke[{cmd,passed,output}], ok, created_at` | 构建期冒烟结果要落盘（"构建成功 ≠ 能用"） |
| `versions.json`（发布清单） | `schema(=2), version, channel("stable"), released_at, base_url, packages{<平台>:{url,sha256,size_bytes,file_count,format[,name][,notes][,formats{zip\|deb\|appimage:{…}}]}}[,notes][,min_version]` | JSON `indent=2, ensure_ascii=False`；**平台键**`windows-x86_64`/`linux-x86_64`/`macos-arm64`，**老键 `darwin-*`/`*-aarch64` 读取侧仍认** |
| `update.json`（更新状态） | `{checked_at(float), manifest_url, latest, formats[], update\|null}` | 24h TTL；`--force` 绕过；任何失败静默 → `null` |
| `install.json`（客户端） | `schema(=1), kind("client"), version, platform, installed_at, root, exe, app_dir, data_dir, launcher, shortcuts[], from_archive, files{rel:sha256}, file_count, size_bytes` | **用 `utf-8-sig` 读**（容忍 BOM）；`files` 不含 `app.old-*`/`.update/` |
| `install.json`（引擎安装） | `schema, version, installed_at, root, engine_dir, runtime, runtime_managed_by_uv, bundle_tree_sha256, data_dir, launcher, files, file_count, size_bytes` | 与客户端同名不同 schema |

**更新器语义（照抄，别"优化"）**：版本比较用**元组逐段比**（`"0.10.0" > "0.9.0"`），
`parse_version` 遇到第一个非数字段就停 → **预发布版本（`1.2.0-rc1`）永远不会被推送**（保持这个行为或显式改需求）；
`verify_package` **拒绝空 sha256**（"清单里没有 sha256：拒绝安装未校验的包"），校验不过当场删除；
应用更新：先 stage + 探测 `version` → 同版本直接成功（no-op）→ `app` 改名 `app.old-<旧版本>` →
改名被占（Windows 文件锁）→ 落 `\.update\payload` + `apply.cmd`（**纯 ASCII + CRLF**，等 `tasklist` 里没有
DeployFix 再执行）→ 失败回滚（删新 `app`、把备份改回来、恢复 install.json 原文）。
AppImage 更新 = ELF 头校验 + `os.replace` 换位（有 `.old` 回滚）；deb 更新 = `ar` 头校验后
**只给 `sudo dpkg -i` 命令**（提权永不代跑）。

**渠道产物**：apt 仓库 `<out>/{pool/<component>/<首字母>/<Pkg>_<Ver>_<Arch>.deb, dists/<suite>/<component>/binary-<arch>/Packages(.gz), dists/<suite>/Release}`，
`Release` 里 SHA256 段落**前面不留空行**、行格式 `" <hash> <size 宽16> <name>"`，**故意不签名**（源里写 `[trusted=yes]`）；
winget 三件套 `DeployFix.DeployFix{,.installer,.locale.en-US}.yaml`，`ManifestVersion 1.10.0`、
`InstallerType exe`、`Scope user`、静默开关 `/S`、`InstallerSha256` **大写**、`ProductCode DeployFix`；
Setup.exe 是 **onefile + `console=False`**，切参数 `/S|/silent|/quiet|/qn`、`/uninstall|-u`、`--purge`、`--dry-run`、
`--console`、`--gui`、`--with-docker|--no-docker`、`--root|--dir`、`--json`，退出码 0/1/2；
ARP 卸载项写 `HKCU\...\Uninstall\DeployFix`（`NoModify=1, NoRepair=1`）。

---

## 9. 阶段八：迁移策略与回滚（提示词 P8）

```markdown
角色：你是负责"在线系统替换"的架构师。

背景：用户机器上已经装着 0.56.53（Python 引擎 + Python 客户端壳），数据目录 `~/.deployfix` 里是
      长期累积的真实数据（登记表/会话库/密钥/工具链）。我要把引擎与 CLI 换成 Go，
      **用户不能为此手工迁移数据、也不能丢历史**。

任务：设计"strangler（绞杀者）"迁移方案：
1. **并存期**：Go 引擎与 Python 引擎怎么共存？给出方案（例如：同数据目录、同端口由"谁是引擎"决定、
   用 capability/protocol 版本协商让壳选择；或按"新命令走 Go、旧命令回退 Python"）。
2. **切换开关**：命令行/环境变量/配置文件怎么在不改用户习惯的前提下切换引擎？
   出现问题时**一键回退**的路径是什么（保留旧产物 + 数据不迁移即可回退）？
3. **数据兼容**：明确"读取旧数据必须成功、写入必须让旧引擎仍可读"的验证方式；
   需要 schema 变更时必须**只增不改**。
4. **影子对账**：在真实会话上并行跑 Python 与 Go（不产生副作用），比对结论/事件流，
   给出一份"对账指标表"（事件数、工具调用序列、验证结论、耗时、token）。
5. **回滚判据**：出现哪些现象必须立即回退（给可判定条件，不要"感觉不对"）？
输出要求：方案 + 分阶段时间线 + 每个阶段的验收与回滚动作 + 一张"回退演练清单（怎么演）"。
```

---

## 10. 阶段九：验收 Definition of Done（Go 版替换完成的标准）

- [ ] **契约**：协议 v1 / 51 条 HTTP / CLI 命令树 / 数据文件 / SQLite schema / 产物命名，**金标对账全绿**
- [ ] **兼容**：0.56.53 的 Python 引擎与 Go 引擎**互读数据目录**；0.56.53 客户端壳能连 Go 引擎完成一次部署
- [ ] **真机**：`D:\test`、`D:\test2` 两个真实项目全链路通过（识别 → 复用 → 起服务 → 验证 → 登记 → 启停 → 日志）
- [ ] **平台**：§5 的 Windows 原语清单逐条真机 PASS；无黑框闪窗；GBK 输出可读
- [ ] **安全**：T3 永不自动放行；危险命令真值表与 Python 版一致；私钥永不落盘；诊断包脱敏反查无泄漏
- [ ] **并发**：`go test -race ./...` 全绿；§6 的 5 个竞态场景各有一段验收记录
- [ ] **性能**：单二进制体积、冷启动、内存、200 并发 SSE ——与 Python 版**实测对比表**（有数据）
- [ ] **测试速度**：全量测试墙钟 **≤ 6 分钟**（串行；不含真实 docker/网络组时限另计），并附 §7.2 那张"逐组对表"的实测数据（Python 185 s → Go ? s）
- [ ] **测试**：第一层契约用例 100% 通过；第二层金标对账通过；第三层真机验收脚本可重复执行
- [ ] **分发**：六件交付物（+ 渠道）按合同命名产出；`install.json`/更新器语义一致；**清理只留当前版本**
- [ ] **文档**：`docs/` 里与实现相关的章节同步（引擎布局/协议/打包/安装/更新/Windows 章节），
      并给出"从 Python 到 Go 的迁移说明"（给人看的，不是给 AI 的）
- [ ] **纪律**：构建两档（默认 `dist/build` 验收；正式构建才 `dist/artifacts` + 渠道 + 装机 + prune）
- [ ] **密钥**：迁移日志、提交信息、文档、诊断包里**没有**任何密钥/令牌明文

---

## 附录 A：常用占位符

| 占位符 | 说明 |
|---|---|
| `【Python 模块路径】` | 例如 `src/deployfix/procs.py`（一次只填一个） |
| `【目标 Go 包】` | 例如 `internal/procs` |
| `【契约】` | 从 §3 冻结清单里复制该模块涉及的那几行 |
| `【验收命令】` | 例如 `go test ./internal/procs/... -race` + 一条真机命令 |
| `【真实项目】` | `D:\test`（Spring Boot+Vue，8080/9527）或 `D:\test2`（BiliLens，8080/5173） |
| `【版本号】` | 例如 `0.57.0`（Go 版建议**新起大版本**，避免与 0.56.x 语义混淆） |

## 附录 B：事实自查命令（改完/升级后复核本文数字）

```bash
# 源码规模与最大模块
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && find src/deployfix -name "*.py" | xargs wc -l | sort -rn | head -20'
# 测试规模（文件数 / test 函数数）
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && ls tests/test_*.py | wc -l && grep -rc "def test_" tests/*.py | awk -F: "{s+=\$2} END {print s}"'
# HTTP 路由条数与清单
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && grep -oE "@app\.(get|post|put|delete|patch)\(\"[^\"]+\"" src/deployfix/web/app.py | sort | uniq'
# CLI 命令与子命令组
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && grep -nE "@app\.command|add_typer" src/deployfix/cli/main.py | head -60'
# 数据目录实况（Windows）
powershell -NoProfile -Command "Get-ChildItem $env:USERPROFILE\.deployfix -Force | Select-Object Name,Length"
# 产物现状（只读，别动）
powershell -NoProfile -Command "Get-ChildItem D:\.new_project\deployfix\dist\artifacts | Select-Object Name,Length"
# 测试成本底稿（§7.2 的实测数字：全量/收集/单次起产品/分桶）
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && uv run pytest --collect-only -q | tail -1'
wsl -d Ubuntu-22.04 -e bash -lc 'cd /mnt/d/.new_project/deployfix && uv run python /mnt/d/.new_project/_scratch/measure_spawn_cost.py'
wsl -d Ubuntu-22.04 -e bash -lc 'bash /mnt/d/.new_project/_scratch/measure_final.sh && cat /mnt/d/.new_project/_scratch/measure_report.txt'
```

## 附录 C：Go 依赖选型表（建议，最终以 spike 结论为准）

| 用途 | 首选 | 备选 / 说明 |
|---|---|---|
| CLI | `spf13/cobra` + `pflag` | `urfave/cli`；补全脚本要能生成 |
| HTTP 路由 | 标准库 `net/http`（Go 1.22 `ServeMux` 模式路由）或 `go-chi/chi` | 轻依赖优先；51 条路由 + 中间件（token/日志/CORS） |
| SSE | 手写 `text/event-stream`（无依赖） | 务必处理 `Last-Event-ID` 与客户端断开 |
| TOML | `BurntSushi/toml` | 写 `config.toml` 时**用模板字符串**保证注释与现版一致 |
| YAML | `gopkg.in/yaml.v3` | compose/k8s 清单解析（注意 YAML 1.1 布尔词坑） |
| SQLite | `modernc.org/sqlite`（纯 Go） | **先验 FTS5+trigram**；不行则 `mattn/go-sqlite3`（cgo） |
| 日志 | `log/slog`（JSON handler）+ `lumberjack` 轮转 | 关键行文案与现版对齐（脚本会 grep） |
| 单实例/锁 | `gofrs/flock` 或 `O_EXCL` pid 文件 + `engine.json` | Windows 用 `LockFileEx` |
| 子进程/信号 | `os/exec` + `x/sys/windows`、`syscall` | 隐藏控制台、进程组、`taskkill /T /F` |
| 编码 | `x/text/encoding/simplifiedchinese` + `transform` | 容错解码链：UTF-8 → GBK → replace |
| WebView 壳 | `webview/webview_go` | 或 Wails v2；**必须保留"无 GUI 依赖 → 浏览器 → 打印 URL"降级链** |
| 托盘（可选） | `getlantern/systray` | 与现版相同的菜单项 |
| Windows 版本信息/图标 | `josephspurrier/goversioninfo` / `go-winres` | 供 Setup.exe 与 exe 元数据 |
| 安装器 | NSIS 或 Inno Setup（脚本由 Go 生成） | 保持 `install.json` 语义与静默参数 |
| 测试 | `testing` + `testdata/golden` + `httptest` + `os/exec` 黑盒 | 表格驱动 + 真机验收脚本 |
| 竞态/静态检查 | `go test -race`、`go vet`、`staticcheck`、`golangci-lint` | 与 ruff 同等地位：必过 |

---

> **最后提醒**：这次重构的成败标准不是"Go 代码写得多漂亮"，而是**用户察觉不到换了语言**
> （客户端能连、数据没丢、命令一样、部署结果一样），以及**分发变轻变快**。
> 每迁一个包就留一条证据（测试结果 / 真机输出 / 对账数据），攒到 §10 那张 DoD 清单里。
