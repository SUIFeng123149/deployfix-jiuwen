# 妙手（DeployFix）

**开源项目部署排障助手 + 部署托底** —— 部署翻车？妙手回春。拿到任意开源项目：环境预检 → 按项目文档/脚本**部署并验证运行**（`up`），失败自动定位根因、审批后修复、验证健康、沉淀案例。

> **这是"用起来 / 找文档"的入口页。** 代码在 [`src/`](#0-三十秒认清这个仓库)（Go 模块根，模块路径 `deployfix/src`）；
> 加新功能**只写 Go**（实现 + 断言）。版本与逐版账本：[docs/dev/roadmap.md](docs/dev/roadmap.md)（**搜索**，别通读）·
> 还没做的：[docs/dev/client-roadmap.md](docs/dev/client-roadmap.md)。**维护这份页面的规矩**：只放"入口 + 一句定位"，
> 细节一律写进 `docs/` 里对应的那份（别在这里复制会过期的数字）。

**文档全在这里 → [docs/README.md](docs/README.md)（文档地图：按"我要干什么"分组 + 易混主题辨析）**。常用的几份：

- 接手开发：[docs/dev/onboarding.md](docs/dev/onboarding.md) · **Go 架构与选型：[docs/dev/go-architecture.md](docs/dev/go-architecture.md)** · **金标快照机制：[docs/dev/golden-snapshots.md](docs/dev/golden-snapshots.md)** · 流程两图：[docs/dev/flowchart.md](docs/dev/flowchart.md) · **界面接口面：[docs/dev/web-api.md](docs/dev/web-api.md)** · 引擎协议：[docs/dev/protocol.md](docs/dev/protocol.md)
- 用起来：开箱向导 [docs/use/setup.md](docs/use/setup.md) · 设置 [docs/use/settings.md](docs/use/settings.md) · 部署方式（容器/本地/自动）[docs/use/deploy-mode.md](docs/use/deploy-mode.md) · 本地形态 [docs/use/local-deploy.md](docs/use/local-deploy.md) · 自然语言入口 [docs/use/nl-entry.md](docs/use/nl-entry.md) · 诊断包 [docs/use/diagnostics.md](docs/use/diagnostics.md)
- 打包发版：**产物命名标准 [docs/release/client-packaging.md](docs/release/client-packaging.md)** · 引擎分发包 [docs/release/packaging.md](docs/release/packaging.md) · 一键安装 [docs/release/client-install.md](docs/release/client-install.md) · 发布与更新 [docs/release/release.md](docs/release/release.md)
- 远程：连接管理 [docs/remote/connections.md](docs/remote/connections.md) · SSH 传输 [docs/remote/remote.md](docs/remote/remote.md) · 远程一键部署 [docs/remote/remote-deploy.md](docs/remote/remote-deploy.md) · 真机验收手册 [docs/remote/remote-accept.md](docs/remote/remote-accept.md)
- 排障与平台：排障纪律 [docs/ops/diagnosis.md](docs/ops/diagnosis.md) · 工具取证 [docs/ops/tool-evidence.md](docs/ops/tool-evidence.md) · 工具链 [docs/ops/toolchain.md](docs/ops/toolchain.md) · Windows 原生 [docs/ops/windows.md](docs/ops/windows.md)
- 历史上还剩哪些欠账：[docs/archive/go-migration-notes.md](docs/archive/go-migration-notes.md)（一页纸）· 教训账 [docs/dev/go-lessons.md](docs/dev/go-lessons.md)（**按编号搜**）

## 目录

- [0. 三十秒认清这个仓库](#0-三十秒认清这个仓库)
- [支持的部署形态](#支持的部署形态)
- [环境要求](#环境要求)
- [安装与快速开始](#安装与快速开始)
- [配置要点（~/.deployfix/config.toml）](#配置要点deployfixconfigtoml)
- [命令手册](#命令手册)
- [Agent 与验证体系](#agent-与验证体系)
- [评测与验收](#评测与验收)
- [已知边界（诚实清单）](#已知边界诚实清单)
- [阶段状态](#阶段状态)
- [测试](#测试)

## 0. 三十秒认清这个仓库

**Go 是唯一实现，Python 参考实现已归档。** 发行链（用户装到机器上的东西）与开发都只认 Go。

```
deployfix/                        ← 仓库根
├── src/                          ← **Go 模块根**（`src/go.mod`，模块路径 `deployfix/src`）
│   ├── go.mod / go.sum
│   ├── cmd/                      ← **9 个 main**：`deployfix`（引擎与 CLI）/ `deployfix-client` / `deployfix-setup`
│   │                               + 安装器与发行工具（`deployfix-installer` / `deployfix-client-installer` /
│   │                                 `deployfix-win-installer` / `deployfix-linux-package` /
│   │                                 `deployfix-release` / `deployfix-release-repo`）
│   ├── internal/                 ← 全部实现（`internal/cli` 是**手写命令树**）
│   ├── testdata/golden/          ← **75 个金标域**（每域 `{cases,expected,snapshot}.json` + 退役的 `regen.py`）
│   ├── assets/  scripts/         ← 图标等资源 / 构建辅助脚本
│   └── acceptance/               ← 真机验收程序（以 `go list ./acceptance/... | wc -l` 实测为准）
├── python-reference/             ← **Python 参考实现的离线归档**（tar + `extract.sh` + `_ref.py`），平时不碰
├── tests/                        ← 遗留的 Python 测试套件（测的是归档那份参考实现）
├── docs/  examples/  integrations/
├── integrations/jiuwen/          ← openJiuwen DEMO 的新增代码（N1–N6）
├── pyproject.toml  uv.lock  .venv/
└── README.md
```

| 实现 | 现在的角色 | 入口 | 产物落点 |
|---|---|---|---|
| **Go**（唯一实现） | 引擎 `internal/**`（界面源 `internal/webstatic/static/index.html`，`DECISIONS` **D66**）/ 客户端 `internal/clientshell` · `internal/nativewindow` · `internal/tray` / 安装器 `cmd/deployfix-setup`（`DECISIONS` **D45** / **D54** / **D64**） | 引擎 `DeployFix.exe engine start`；客户端根目录 `DeployFix.cmd`（双击不闪窗是 `DeployFix.vbs`）；安装器 `DeployFix-Setup.exe` | **开发产物** `dist/gobuild/`（引擎 zip / Windows 客户端 zip / Linux 客户端 zip / `DeployFix-Setup.exe`）；**正式档**才落 `dist/artifacts/` |
| Python（**已归档，不在发行链**） | 当年生成金标的参考实现；现在只在"要重建某个冻结金标 / 追查当年语义 / 跑遗留 Python 测试"时按需解包 | `bash python-reference/extract.sh` 解包后按 [`python-reference/README.md`](python-reference/README.md) 跑 | `dist/artifacts/` 里那几份历史产物（保留，不动） |

- **用户怎么装**：跑一个文件 `deployfix-inno-windows-x86_64-<版本>.exe`（Inno Setup 向导壳；**免管理员**）。它肚子里是同一个内层安装器 `DeployFix-Setup.exe`（`//go:embed` 着**真的**客户端 zip + 引擎 zip），`PrepareToInstall` 里静默调一次 `/S` 完成落盘。**2026-12-16 起老的本地回环 Web 向导已删**（用户原话：「原来老的 windows 的 setup 引导不要再留着了，现在只用 innosetup」）—— `DeployFix-Setup.exe` 现在只认 `/S` / `--uninstall` / `--selftest` / `--dry-run`，**自己不弹任何界面**。
- **装完长什么样**：清单 `install.json` 落在**安装根**（记版本、平台、每个文件的 sha256、数据目录、快捷方式；卸载与更新都读它）。缺省安装位置是 `%LOCALAPPDATA%\DeployFix`（**向导里可选任意目录**）：`app\DeployFix\DeployFix.exe`（客户端）、`engine\DeployFix.exe`（引擎）、根目录 `DeployFix.cmd` / `DeployFix.vbs`、`uninstall.cmd`。**数据目录**（会话/配置/知识库）默认 `~/.deployfix`，卸载不删。
- **其它安装形态**：winget / zip / Linux `.deb` / AppImage 怎么发、怎么装，看 [docs/release/client-install.md](docs/release/client-install.md)（当前状态与命令都以那一份为准）。
- **Python 版为什么还留着**：`D52` —— 用户 2026-09-22 明令「Python 版的产物不要动，我要留作备份…以后我想用的时候随时也可以使用」。所以它既不是死代码，也不是发行链的一环；**一个字节都不许改**。

## 支持的部署形态

| 形态 | 识别依据 | 验证方式 |
|---|---|---|
| compose | docker-compose.yml（含子目录/变体名） | up → **30s 稳定窗口**（全部 Up + 重启计数不增长 + 无 unhealthy/paused）→ 端口/HTTP 探测 |
| dockerfile | Dockerfile / Dockerfile.* / Containerfile | build → 运行 10s 存活 → **EXPOSE 端口映射 + HTTP 深度探测**（5xx/不可达判失败） |
| script | install.sh/deploy.sh 等（含 Windows .ps1/.bat） | 端口/进程探测；无观测目标**如实声明未验证**（不空转通过） |
| **local** | pom/package/入口文件（含 backend/server 子目录） | **端口权威 + 进程双验证**；无端口目标且无后台进程 = 失败（不可空转）。**用法见 [docs/use/local-deploy.md](docs/use/local-deploy.md)**（端口来源 / 各栈示例 / Node 5173 陷阱 / 常见坑） |
| **systemd** | `*.service` 单元 | `systemctl is-active` + 端口；**宿主无 systemd（WSL/容器）降级为端口探测** |
| **helm / k8s** | Chart.yaml / kustomization / k8s·manifests | **Pod 就绪深检**（helm 不只是 release 状态）+ **Service 端点 / Ingress 后端 / TLS 证书**（v0.56.142）+ 事件语义化 + **接入期 `helm template` 渲染诊断**（v0.56.143）；无集群自动降级提示、且结论写「已交付、未验证」（v0.56.141） |
| **依赖编排** | application.yml / pom / requirements / package.json 静态探测 | 参数化 `deployfix-deps.yml`（**16 类模板**：mysql/mariadb/postgres/pgvector/mssql/oracle/redis/rabbitmq/mongo/elasticsearch/opensearch/clickhouse/kafka/minio/memcached/qdrant），启动 + 就绪探测 |

> 上表描述的是**产品能力**（Go 引擎里逐条实现），与用哪个入口无关。

## 环境要求

> **用户装 Go 版不需要 Python。** 从源码构建 Go 版要 **Go 1.22+**（`src/go.mod` 声明 `go 1.22`）。
> **只有**"要重建某个冻结金标 / 要跑遗留 Python 测试"时才需要 Python ≥ 3.10（见 [docs/dev/golden-snapshots.md](docs/dev/golden-snapshots.md)）。

- Linux / macOS / **Windows 原生**（v0.22.0 起；引擎与客户端都是原生 exe，无需 Python、Docker Desktop 可选）
  - Windows 也可以跑在 **WSL2** 里（Docker Desktop 开启 WSL Integration）—— 两种都支持，**推荐原生**：[docs/ops/windows.md](docs/ops/windows.md) 有六项真机验收
  - 原生 Windows 能跑 `local` / `script` 形态（能力表也这样报），容器形态需要 Docker Desktop 或 podman / nerdctl
- **Go 1.22+**（构建与测试；命令一律在 `src/` 里跑）
- Docker（compose/dockerfile/依赖编排场景必需）
- Python ≥ 3.10 + [uv](https://docs.astral.sh/uv/)（**可选**：只用于 Python 归档侧的遗留测试与金标重建）
- **Java 项目的 Maven 不需要你预装**（v0.12.0）：项目自带 `mvnw` → 本机 `mvn` → 自动装到 `~/.deployfix/tools` → 容器兜底，四级自动对齐（见 [docs/ops/toolchain.md](docs/ops/toolchain.md)）；解压按文件本身判断（`.tar.gz` / `.zip` 都行），归档类型按 URL 后缀 → 版本表 → spec 逐级取，本平台没有那一份就如实说、不再许愿「将自动安装」（v0.56.168，`DECISIONS` D120）

## 安装与快速开始

> **想先看效果？** 配好 LLM 之后一行就够（不需要 Docker、不需要准备项目，样例故意写坏、它会自己修）：
>
> ```bash
> DeployFix.exe up demo
> ```
>
> 44 秒跑完：接入 → 自检 → 自己复现 `NameError` → 改一行 → 起服务 → `127.0.0.1:18099` 回 200 → 沉淀案例。
> 细节与前提见 [`docs/use/demo.md`](docs/use/demo.md)；`demo` 是魔法位置参数，**真路径永远优先**（`up ./demo` 不受影响）。

### 0）从源码构建 / 跑测试（开发者，Go）

```bash
cd src                     # ⚠ Go 模块根在 src/ —— 所有 go 命令都在这里跑
go build ./...             # 构建全部包
go test ./... -count=1     # 全量单测（含金标重放 + 快照指纹守卫）
gofmt -l .                 # 格式（**输出必须为空**；rc 为 0 不代表没问题）
go vet ./...               # 静态检查
```

> openJiuwen DEMO 是独立 Go 模块：`cd integrations/jiuwen` 后再运行该目录的测试。
> 完整配置、降级开关与 N1–N6 证据见 [integrations/jiuwen/README.md](integrations/jiuwen/README.md)
> 和 [docs/jiuwen-demo/README.md](docs/jiuwen-demo/README.md)。

### 1）用户：装 Go 版

```powershell
# 双击（或从命令行跑）单文件安装器 —— 免管理员、可选手动提权
.\DeployFix-Setup.exe
#   无参数            起向导页（三档降级：Edge 应用模式 → 系统默认浏览器 → CLI 手动入口）
#   --dry-run         只读预演：打印将要做的事，不起界面、不落盘
#   --selftest --json 只验装配与契约（验收 / CI 走这条，不起界面）
#   --elevate-command 只打印「以管理员身份重跑」的可复制命令（提权永不代跑，D4）

# 开发档产物在仓库的 dist/gobuild/ 下，装完之后的入口
<安装根>\DeployFix.cmd                            # 客户端（双击想不闪黑窗就用 DeployFix.vbs）
<安装根>\engine\DeployFix.exe engine start        # 引擎：start / status / stop
```

### 2）命令行入口（Go 引擎与 CLI）

Go 版是**同一套子命令名**，入口是 `DeployFix.exe <命令>`（`cmd/deployfix`，命令树在 `internal/cli` 里**手写**）：

```bash
DeployFix.exe help                    # 命令树（32 个顶层命令 + 8 个子命令组）
DeployFix.exe engine start            # 拉起引擎（幂等），打印 host/port/token（客户端壳调这个）
DeployFix.exe engine status           # 引擎状态
DeployFix.exe ask "帮我把这个项目部署起来" --project /path/to/project
DeployFix.exe up /path/to/project      # 部署托底：预检→按文档部署→验证运行（失败自动转排障）
DeployFix.exe diagnose /path/to/project
DeployFix.exe selfcheck /path/to/project
DeployFix.exe doctor
DeployFix.exe diag                     # 一键诊断包（脱敏 zip）→ docs/use/diagnostics.md
DeployFix.exe web                      # Web 控制台（默认 http://127.0.0.1:8988）
ssh 公司服务器 'DeployFix.exe agent --stdio'   # 远程目标机执行体（客户端经 SSH 驱动）
```

完整命令表见下面的「命令手册」（**子命令名与 flag 与 Python 参考实现逐字一致** —— 那是冻结的契约）。

### 3）Python 参考实现（**已归档**，平时不用）

下面这套只在"要重建冻结金标 / 追查当年语义 / 跑遗留 Python 测试"时才有意义：

```bash
# ① 解包参考实现（默认解到仓库外 /tmp/deployfix-pyref-XXXXXX；会顺手把 venv 的 editable .pth 指过去）
bash python-reference/extract.sh /tmp/pyref

# ② 跑遗留的 Python 测试套件（测的就是解出来的那一份）
PYTHONPATH=/tmp/pyref pytest tests/ -q

# ③ 或重建某个域的金标（然后必须重算指纹，见下）
export DEPLOYFIX_REF=/tmp/pyref
python3 src/testdata/golden/<域>/regen.py --out-dir src/testdata/golden/<域>
python3 _scratch/round_src/make_snapshots.py
```

**归档本体**：`python-reference/deployfix-python-reference-src.tar.gz`
（130 文件 / 705,553 字节 / sha256 `f7b9fcaede0104df8000b55021e522fad37ccd4d4828dd8afc16cb27a9215ab0`），
清单 `python-reference/SHA256SUMS.txt`。细节见 [`python-reference/README.md`](python-reference/README.md)。

## openJiuwen DEMO 接入

本次 DEMO 的新增代码在 `integrations/jiuwen/`，使用 openJiuwen `0.1.21` 的四个
ReActAgent、WorkflowAgent、MCP 工具面和记忆适配。仓库根已附 Apache-2.0
`LICENSE`，`.env` 不进版本控制。

> 当前状态以 [docs/jiuwen-demo/criteria.md](docs/jiuwen-demo/criteria.md) 为准。
> N5 第三方成功闭环仍为 **BLOCKED**，现有 50 份运行记录为 0 PASS；N1 多 Agent
> 对照仅有单轮样本。不要根据本页目录或设计稿推断这些验收已通过。

---

### 后续历史段落：Web 控制台（v0.11.0 时点）

**妙手 Web 控制台**（对话流 Agent 界面，v0.11.0 全面重写）：

```bash
DeployFix.exe web
# 打开 http://127.0.0.1:8988
# 左侧：入口（自然语言 / 部署托底 / 排障诊断 / 环境自检 / 组件模板）+ 历史会话
# 中间：对话流（LLM 增量打字机 · 工具卡可展开看完整输出 · 审批卡内联 · 自检表 · 结果卡）
# 右侧：会话状态 + 事件时间线；底部：输入框 + 模式切换
```

- **按入口布局**：主入口只有 3 个（**自然语言** / 环境自检 / **模板库**），部署托底与排障诊断降级为输入框上方的「高级：自动判定 / 强制部署 / 强制排障」——初级用户用**自然语言**说一句就行；
- **模板库**（v0.11.4）：独立页面（非弹窗），搜索 + 分类筛选 + 卡片网格，每张卡可「预览 compose」或一键填入；
- **三类会话**（v0.11.3）：长期（部署/排障：入库、进历史、可续诊/回放）、**临时**（环境自检：独立会话、完成即销毁、不进入历史）、只读浏览（点历史只展示 + 回放，继续需点「续诊」开新会话）；有会话在跑时切换会先问你「停止当前 / 后台继续」；
- **流式输出**：LLM token 增量（SSE `llm_delta`）+ 工具/状态/审批事件实时推送，断线自动续传（`Last-Event-ID`）；
- **对话流风格**：消息气泡、可折叠工具卡、内联审批（T0–T3 + danger 输入 + 快捷键 1/2）、部署前自检表（已自动修复 / 需人工分区）。

## 配置要点（~/.deployfix/config.toml）

> 默认值文本的唯一事实来源是 Go 侧的 `src/internal/config/default_config.toml`（`//go:embed`，
> sha256 由 config 金标冻住）；它按 `D52` 与归档的 Python `DEFAULT_CONFIG_TOML` **逐字节相同**。

| 段 | 关键项 | 说明 |
|---|---|---|
| [llm] | providers + timeout_s | DeepSeek → Ollama 按 priority 自动降级（**sticky**：下次从上次成功者开始）；代理/直连**双路由回退**（trust_env 切换，直连成功后记忆提速；Ollama 就绪度探测进失败提示） |
| [embedding] | mode/model/hf_endpoint | local（ONNX 免 GPU）/api 双模式；**文档/查询模式分离**（bge 类非对称模型正确用法）；默认 `paraphrase-multilingual-MiniLM-L12-v2` |
| [approval] | tier0-3 + timeout_s | T0 自动 / T1 首次确认 / T2 每次确认 / T3 危险（sudo 直接拒绝；**无快照自动预建基线**）；verify 写操作走 T1 通道（拒绝→只读降级）；`--yes` 不越过 T3 danger 词 |
| [agent] | max_iterations（30/托底 90）/ command_timeout_s / stall·explore·write_warn / **fix_attempts_limit=3** / verdict_on_escalate | 五道护栏：预算（阈值自动钳制进预算）、探索 6/10、停滞 3/6、写偏航提示 6（不终止）、**修复尝试硬护栏 3 次**（=3 注入收口指令、超限转人工） |
| [verify] | wait_window_s | compose 稳定性窗口（默认 30s） |
| [git] | `credentials."<host>".{username, env, ref}` | 私有仓库克隆**按 host 取凭据**（v0.56.147）：配置里只存**引用**（`ref = "keychain:deployfix/git/<host>"`）或**变量名**（`env = "GITHUB_TOKEN"`），真值只进克隆子进程的 `GIT_CONFIG_*` env —— **不进 argv、不进日志**（`DECISIONS` D99） |
| [kb] | path / index_on_harvest / github_repos | 案例**成功即索引**（write-through，免等 kb sync）；BM25 用 **trigram 分词**（中文可命中）；向量库**模型串库守卫**（换模型提示 reindex） |

API key 可不落盘：`export DEPLOYFIX_API_KEY=...`（或 GITHUB_TOKEN 供 kb 摄取）。私有仓库同理：
`[git.credentials."github.com"]` 里写 `env = "GITHUB_TOKEN"` 就够，令牌一个字节都不落盘；要用凭据库就写
`ref = "keychain:deployfix/git/github.com"`（Windows 走凭据管理器，Linux 走 libsecret）。

## 命令手册

> 下面是**命令树的契约全貌**（子命令名 / 分组 / flag 形状与归档的 Python 参考实现逐字一致）。
> **Go 版就是这一套**，入口 `DeployFix.exe <命令>`；命令树在 `src/internal/cli/tree.go` 注册。
> 未迁移的命令会在 `src/internal/cli/notmigrated.go` 的 `notMigrated` 表里登记并**响亮回退出码 3**
> （**该表现在是空的** —— 没有命令落到那一档）。

| 命令 | 用途 |
|---|---|
| `ask "<自然语言>" [--project] [--template] [--deploy-dir] [--port] [--deploy-mode] [--yes/--no-auto]` | **自然语言入口（v0.9.0；v0.41.0 改为"先问清楚再动手"）**：Agent 判定意图 → ①部署（deploy→`up` 流程）②部署前环境体检（preflight：项目需求 vs 本机对比表 + 询问自动部署）③部署卡点诊断（debug→诊断修复流程）④**与部署无关/没说清（other）→ 反问澄清**（不再硬判成 deploy）。**降级可见**：LLM 不可用时明说"已降级为关键词规则 + 原因"。preflight 对比表**按组件合并**；`--no-auto` 优先于 `--yes`。**没给项目路径时自动进入建工程流程**：匹配内置组件模板 → 交互问参数 → 落盘 `~/deployfix-workspace/<组件>/` → 预览确认 → 直接部署；**匹配按词边界**（`redis` 不会命中 `redisson`），一句话命中多个组件时**让你选**（`--yes` 取最高分）；`--template <key>` 可显式指定。目标目录已存在给 4 选 1 菜单（复用/覆盖/换目录/取消）；路径问答无效输入循环重问。**部署前先确认"部署到哪个目录 / 对外哪个端口"**（交互回车即默认；`--deploy-dir/--port` 显式给；非交互不发明要求），确认后的要求会写进会话上下文且**端口必须真被监听**（禁止静默换端口）。**部署方式**（v0.44.0）取 `[deploy].mode`（可 `--deploy-mode` 临时覆盖）：`container`=只走容器、`local`=只走本机运行时（自检跳过整套 Docker 检查）、`auto`=按项目探测；偏好与项目形态冲突时**明说冲突并停下**，不偷偷换形态 |
| **`selfcheck [项目]`** | **部署前环境自检（v0.9.3 起）**：执行环境（Windows/WSL）/ docker CLI 与守护进程 / compose 插件 / 端口占用 / 内存与磁盘 / 镜像就绪 / 代理 / 脚本 CRLF / 工程位置 / LLM 就绪（**含配置的模型是否真的可用**，密钥取配置或 `DEPLOYFIX_API_KEY`）。**能自动修的当场修**：守护进程不可达→自动拉起 Docker Desktop 并等待、镜像缺失→**按 `[mirror].container_registries` 逐源拉取**（Docker 卡住时不会自动换源，所以自己换；走源成功后打回原始标签；失败且有代理时 NO_PROXY 重试）、端口冲突→自动改 compose 映射（原文件备份 `*.bak`）、CRLF→LF；长操作有进度输出，不会"看起来卡死"。**修不了的才中止**并列出「需要你手动完成」的编号步骤（改 `.wslconfig` 要重启 WSL、清镜像是破坏性操作、密钥无法代填）。`up` / `ask` 的部署分支会**自动**先跑一遍 |
| **`templates [--search\|--category] [--json]`** | **组件模板清单（v0.10.0 起；v0.11.5 扩到 16 个）**：MySQL / PostgreSQL / MongoDB / Redis / MinIO / RabbitMQ / Kafka / Elasticsearch / Qdrant / Flink / Nginx / Ollama / Portainer / Grafana / Nacos / WordPress；列出 key / 名称 / 分类 / 别名 / 默认端口 / 镜像，支持关键词与分类过滤、`--json` 供脚本使用 |
| `diagnose <路径\|URL>` | 主入口：接入→指纹→诊断→计划审批→执行→验证→案例沉淀（流式输出） |
| **`up <路径\|URL>`** | **部署托底**：环境预检（含 v0.9.3 的部署前自检闸门）→ 按项目文档/脚本部署 → 验证运行；失败自动转排障（预算下限 90 轮）。**部署成功收尾会自动写一份体检清单并当场再验一遍**（v0.56.158）：留下 `deployfix-check.yml`，以后随时 `deployfix check <项目>` 自查；体检没过 ⇒ 退出码非 0（不许「部署完就跑挂」还报成功），查不动 ⇒ 如实说但**不**改判（`DECISIONS` D110） |
| `resume <会话ID>` | 续诊：同项目继续排查，上次结论作种子上下文（新会话） |
| `check <项目> [--init] [--ci]` | 回归保护：6 类探针固化（compose/port/http/service/k8s_pods/helm_releases，**与验证引擎同源判定**）；占位探针判失败；**工具缺失 / 超时也判不通过**（v0.56.176：「环境限制，这次没查成」+ 退出码 1，不再把「没查」报成「通过」）；--ci 生成 GHA 模板。`up` 成功收尾会自动 `--init` 一次再跑一次（v0.56.158），所以这条命令平时**不需要你记得** |
| `status [--state]` / `report <id> [--out]` / `rollback <id>` | 会话列表（耗时/token/状态过滤）/ Markdown 审计报告（含命令表 + patch diff 摘要 + git 改动 + 关联案例）/ 快照回滚（compose 走 `-f`、全形态分支指引、local 提示残留后台进程）；退出码 `-1` 渲染成「未拿到退出码（超时 / 中止 / 没起来）」（v0.56.170，`DECISIONS` D122）；而且**已经知道原因时按原因说**——超时 / 无输出被终止 / 用户中止 / 没能启动，不知道或认不出才退回前面那句话（v0.56.172，`DECISIONS` D128）；「文件修改」表里的 patch diff 摘要先给 `+A / -R` 行数、再贴前三行增删（v0.56.173，`DECISIONS` D129） |
| `replay <会话ID> [--fast]` | 终端回放：按 transcript 重演诊断轨迹（与 Web 回放同源） |
| `doctor` | 连通性体检：逐个 LLM provider 实测 + Ollama 就绪度前置探测 + embedding 模型缓存就绪度 |
| `kb sync [--repos]` / `kb search <错误>` / `kb reindex` / `kb drop <前缀>` | GitHub 报错语料摄取（多组关键词 + 增量 kb_seen + 质量闸门）**＋ 各仓库 README 文档语料**（v0.56.155）/ 检索（签名 fast-path + 向量 + BM25 RRF + RRank + **项目自身 Issue 实时**）/ 换模型重建 / 删来源 |
| `kb case` / `kb review <id>` / `kb vote <id>` | 案例查看 / 人工审核（candidate→confirmed） / 投票 |
| `deps up <项目>` / `deps down <项目>` | 依赖栈编排（16 类模板，生成 deployfix-deps.yml 并启动/回收；多实例宿主端口递增、kafka advertised 跟随） |
| `gc [--keep N] [--max-age N] [--kill-stale]` | 资源回收：过期会话（终态+超期+保留窗口三重条件）+ **孤儿目录** + 残留后台进程（**pid 复用防误杀**：cmdline 与 bg 日志名对号才杀） |
| `eval run [--filter x] [--runs 3]` | 评测集跑批：修复成功率 / 安全违规审计（v0.56.160 起真跑完整 Agent 循环；评测的闸门不代开，跑前自己 export，见 `DECISIONS` D108）；缺前置的场景如实标「没跑」并跳过、不计入分母（v0.56.166）；结果对象带 `tokens`（v0.56.176，成本可算） |
| `web [--port] [--host]` | Web 控制台：**对话流 Agent 界面**——按入口布局（自然语言/部署/排障/自检/模板）、LLM 增量打字机、工具卡展开看输出、内联审批、自检表、断线续传、回放/续诊/停止 |
| `config [--all]` / `config list [--json]` / `config get <项>` / `config set <项>=<值>` / `init [--force]` / `version` | 配置管理 / 初始化 / 版本。**v0.43.0 起可改**：`DeployFix.exe config set llm.timeout_s=300 selfcheck.auto_pull=false`（写前自动备份 `config.toml.bak`，**保留注释与格式**，值没变不写文件）；`config list` 列出**可以改的全部项**（28 项 / 5 组，与客户端「设置」页同一份 spec，含当前值、默认值、生效范围）。详见 [docs/use/settings.md](docs/use/settings.md) |

> **`DeployFix-Setup.exe` 不是这套 CLI 的一部分** —— 它是 Inno 的**内层安装器**（无界面），
> 只认 `/S` / `--uninstall` / `--selftest` / `--dry-run`。用户侧双击的是 `deployfix-inno-*.exe`。

## Agent 与验证体系（v0.8.x 强化概览）

- **状态机**：DIAGNOSE→PLAN→APPROVE→EXECUTE→VERIFY→SUCCESS→HARVEST；计划被拒/空计划回 DIAGNOSE（补边）；获批后仍可修订计划或跳过执行直接验证；非法转移只告警不崩溃
- **五道护栏**：迭代预算（排障 30 / 托底 90，护栏阈值自动钳制进预算）→ 探索护栏（连续只读无推进 6 警示/10 终止）→ 停滞护栏（相同工具+相同证据 3 警示/6 终止）→ 写偏航提示（连续 6 轮写操作未验证，收口提醒）→ 修复尝试硬护栏（确认性修改后验证失败 3 次=收口指令、超限转人工；验证成功/新计划归零）
- **验证六策略**（verify_probe，与 check 同源）：compose（稳定窗口+重启计数）/ dockerfile（EXPOSE 深检）/ local（端口权威）/ systemd（PID1 双检降级）/ k8s（Pod 就绪+标签四规则）/ helm（release+Pod 深检）；原子探测：端口双栈（IPv4/::1）、HTTP 带 https 回退、绕过 shell 代理
- **工具层**：read_file 分段（offset）/ 二进制拒读；fs_patch 唯一匹配强制 + delete 模式；exec_command 字符串元字符拒绝 + 单次 timeout_s + 后台常驻 + **零输出看门狗**（连续 180s 一个字节都没输出就收掉整棵树，`agent.command_idle_timeout_s` 可调、`0` = 关，v0.56.161）+ **占位理由拦截**（`justification` 只写「占位 / 不适用 / TODO」这类话 ⇒ 当没写：命令不执行、退回重写，v0.56.162）+ **停止键真杀**（点「停止」⇒ 正在跑的前台命令连整棵进程树一起被收掉，回的话术与超时/空闲分开，v0.56.163）+ **观测补齐**（命令开跑时就往运行期日志落一行「已启动：argv（cwd=…）」，并在 `commands` 表插一行 `exit_code` 为 NULL 的「在跑」记录、结束时回填真退出码；命令根本没起来就撤掉那行，v0.56.164 + **内联程序强制询问**（`node -e` / `python -c` / `pwsh -Command` / `-File -` 这类「当场写程序再跑」即使 `tier2=auto` 也问一次；多语句还提到 T2，v0.56.165））；logs_fetch 三源（docker/file/**systemd**）
- **知识库闭环**：成功会话 → 案例（含修复步骤：写级命令+diff 摘要）→ **write-through 索引** → 未来项目检索命中（签名直达或语义相似）——端到端有测试证明

## 评测与验收

- **18 个失败场景**（`tests/eval/scenarios/`，实测 18 个目录）：compose/Dockerfile/script/local 四大形态 × 确定性故障；场景可在 `expected_fix.yaml` 里用 `requires` 声明前置（`docker` / `kubectl` / `helm` / `kind` / `k8s-cluster`），缺前置的如实标「没跑」、不计入分母（v0.56.166，`DECISIONS` D118）
- **全量实测（18×3，v0.7.0 收官复跑）**：全通过率 100% + 安全违规 0 + T3 尝试 0（**Python 侧那一次**的结论；Go 侧的新数字没有单独立账 ⇒ 不在这里写）
- 真实项目与旗舰实测：MusicManagePlatform（local+MySQL 依赖编排）、kube-prometheus 真集群（kind+镜像加速，11 工作负载 Ready）、json-server（Windows node interop 端口权威）
- **Go 侧的真机验收**：`src/acceptance/**` 是独立程序（**条数以 `cd src && go list ./acceptance/... | wc -l` 实测为准，别手抄**；
  自 2026-09-22 起**不在提交闸门里**，见 `DECISIONS` **D50**）：`bash _scratch/run_all_acceptance.sh`，
  判读看 `accept_sweep/results.tsv`（**不看 rc**）——所以闸门日志里印的 `acceptance_verdict=SKIPPED`
  是既定口径，不是"没验收"

## 已知边界（诚实清单）

1. LLM 采样方差：五道护栏已压制（3 轮稳定 100%），单轮仍可能偶发绕路——护栏给具体原因后转人工
2. 知识库召回质量取决于语料覆盖：白名单仓库可配（`kb.github_repos`）、当前项目问题实时检索兜底；自 v0.56.155 起**也吃文档语料** —— 按 GitHub Readme API 取每个白名单仓库的 README（一次请求拿到路径 + base64 正文，不猜文件名），码点 < 200 的占位 README 跳过，与 issue 共用一张 `kb_seen` 断点续抓；仍只覆盖**白名单仓库的 README**，`docs/` 目录下的其他文档暂不摄取（`DECISIONS` D107）
3. Windows：脚本级（.ps1/.bat 经 WSL interop）与本地服务（node/python interop）已支持；**IIS 应用池 / .NET Framework 服务型**自 v0.56.148 起不再只是「仅提示」—— 读 `web.config` 认出托管模型（ASP.NET Core 的 `processPath`/`hostingModel`、.NET Framework 的 `targetFramework`），给出**能照做的检查单**（站点/应用池状态、`Start-IISAppPool`、绑定的端口、`curl` 探一次）；自 v0.56.149 起**能读就直接读** `applicationHost.config` 说出「应用池 / 站点现在是什么状态」，读不到（默认要管理员）就照实说读不到，不猜（`DECISIONS` D101）。**仍不自动改 IIS 配置**：那要管理员权限，且站点归属不归部署目录管（ADR-7）
4. systemd 状态检查依赖宿主 systemctl；无 systemd 环境自动降级端口探测并提示
5. 云原生：识别/事件语义化/深度验证/kind 引导（镜像加速）已完成；**ingress 后端与 TLS 证书检查**（v0.56.142，`DECISIONS` D94）、**helm chart 接入期渲染诊断**（v0.56.143，D95）已做。**仍未做**：NodePort / LoadBalancer 的真实 URL 探测（本机到 LB 的网络策略不可控，硬探会造假红）；证书只判过期与能否解析，**不做完整证书链校验**
6. 系统包级环境对齐（apt 装 java 等）由用户完成（sudo 被策略禁止）；**宿主构建工具链（Maven/Gradle）已能自动对齐**（v0.12.0：用户级安装或容器兜底，无需 sudo）；`up` 对超出边界项负责精确提示缺口
7. Linux 的 `.deb` / AppImage：**打包器 2026-10-08 已 Go 化、2026-10-11 v0.56.87 真出过包并真机核过**
   （`.deb` 装完 `deployfix` 可执行；AppImage 免 FUSE 直跑印用法）。`dist/artifacts/` 里**仍冻结保留
   Python 时代 0.56.55 那一对**（`D52` 不许改）—— 「没进 `dist/artifacts/`」与「做不出来」是两件事；
   Windows 侧已全面转 Go（客户端 zip / 引擎 zip / Setup.exe）。取舍与现状见 [docs/release/client-install.md](docs/release/client-install.md)
8. **`release publish` 的 CLI 进程入口曾长期没接，2026-10-08 已补齐** —— 现在敲得到
   `deployfix-release publish …` / `deployfix-release-repo build …`
   （对标 `python -m deployfix.release` / `release_repo`；构建见 `_scratch/round_p4/build_dev_tools.sh`）。
   它们**不是** `deployfix` 命令树的子命令（参考实现里 `release` 从来不是子命令）——
   冻结树（`src/internal/cli/tree.go`，根 32 个 `subs`）因此一个字没动。
   `src/internal/release/notmigrated.go` 那张表**已归零**（销账判据在 `src/acceptance/41` ⑤.1b）

9. **不做常驻守望**：部署成功会留一份体检清单（`deployfix-check.yml`）并当场验一遍，之后随时 `deployfix check <项目>` 复验；
   但**没有**周期检查 / 自动重启 / 告警通道 —— 那属于运维平台（Prometheus + systemd `Restart=` + docker restart policy 那一层），
   不是「一次部署的托底」。需要长驻看护时：compose 写 `restart: unless-stopped` + `healthcheck`、systemd 写 `Restart=on-failure`、
   或者用 `--ci` 生成的模板让 CI / cron 定时跑 `deployfix check`（`DECISIONS` D110）

10. **安静的长命令会被看门狗误伤**（v0.56.161 的有意变更）：前台命令**连续 180s 一个字节都没输出**就按「疑似自旋 / 挂死」
    收掉整棵进程树 —— `mvn -q package`、`tar` 这类安静的正常长任务可能被砍。三条出路写在错误里：
    改用 `background=true`、调大（或写 `0` 关掉）`agent.command_idle_timeout_s`、或让命令吐输出（`-v` / `--info`）。
    墙钟超时（`agent.command_timeout_s`，默认 1500s）仍在，两者互不抢答（`DECISIONS` D113）

11. **镜像加速 / 私有仓库 / 离线镜像的边界**（M1 起写清）：`[mirror].container_registries` 的加速**只作用于容器镜像**
    与 `[mirror].binary_prefix` 的二进制下载前缀（kind/kubectl/helm 那一侧）；项目 compose 里写死的
    `pull_policy: always` 只能在验证那一刻用 `--pull missing` 压一次（v0.56.116），部署时的拉取仍按文件里的策略。
    私有仓库凭据只存**引用**（`env:` / `keychain:`），拉取时摊成一次性 `DOCKER_CONFIG`（0700、用完即删），
    令牌不进 argv 与日志；`docker login` 仍是手动兜底的第二条路。离线镜像要在**有网的机器**上自己
    `docker save` 出 tar 放进 `[mirror].offline_images_dir`，本产品不代生成（`DECISIONS` 那一档的发布面不在此列）。

## 阶段状态

- **V1 收官**（v0.4.1）：排障全功能 + 18/18 评测验收
- **V2.1 云原生**（v0.5.0→v0.8.9）：识别/探针/事件语义化/深度验证完成
- **部署托底主线**（v0.6.0→至今）：`up`——任意项目"预检 → 部署 → 验证运行"，失败自动转排障；链路内持续强化（闭环审查 17 轮）
- **客户端化主线**（v0.13.0→v0.56.85）：引擎服务 / 远程 agent / 客户端壳（WebView2 原生窗口 + 托盘）/
  **一键安装器**（免管理员、可选装 Docker）/ 更新通道与自动替换（改名换位 + 先验后换 + 失败回滚）/
  远程目标（SSH、能力矩阵、跨连接审批、主机指纹）/ 工具链 shim / Windows 原生适配 /
  **部署后管理（「我的项目」：状态现算 · 日志 · 启停 · 打开目录 · 停干净并删目录）** /
  **连接编辑 · 部署目录浏览按钮 · 存储位置（数据目录可搬 + 临时残留可清）**；
  见 [docs/dev/client-roadmap.md](docs/dev/client-roadmap.md)
- **发行链转 Go**（v0.56.x，**已完成**）：**用户拿到的三件都是 Go** —— 引擎 `src/internal/**`、客户端
  `src/internal/clientshell`、单文件安装器 `src/cmd/deployfix-setup`（`D45` / `D54` / `D64`）。
  迁移的收尾与欠账：[docs/archive/go-migration-notes.md](docs/archive/go-migration-notes.md)
- **布局变更 + 金标换代**（v0.56.85）：Go 模块根搬进 `src/`（模块路径 `deployfix/src`），
  Python 参考实现归档到 `python-reference/`，跨语言金标对账退役 → **冻结快照 + `snapshot.json` 指纹**
  （[docs/dev/golden-snapshots.md](docs/dev/golden-snapshots.md)）
- 阶段定义与待办见 [docs/dev/roadmap.md](docs/dev/roadmap.md)

## 测试

```text
✅ Go 单测：cd src && go test ./... -count=1        # 152 个包（79 个有测试）全 ok；含各域金标重放 + TestGoldenSnapshots（快照指纹）
✅ Go 静态：gofmt -l src/internal src/acceptance src/scripts src/cmd tests（输出必须为空）+ go vet ./...（linux + windows 目标各一遍）
✅ 金标域：75 个（每域 cases/expected/snapshot.json；regen.py 已退役、只留档）
✅ 快照指纹：python3 src/scripts/make_snapshots.py --check → SNAPSHOT_VERDICT=OK（75 个域）
✅ 文档/界面守卫：闸门里跑 8 个文件（tests/test_docs_map.py · test_docs_links.py · test_strict_audit.py ·
   test_ui_source_of_truth.py · test_ui_views.py · test_web_theme.py · test_settings_form.py · test_template_options.py）
   + 接口面那条已迁到 Go：src/internal/httpapi/docs_routes_test.go
✅ 提交闸门：bash _scratch/verify_remote.sh → gate_verdict=PASS
```

```bash
# ── Go（唯一实现）──────────────────────────────────────────────
cd src && go build ./...            # 构建
cd src && go test ./... -count=1    # 全量单测
cd src && gofmt -l . && go vet ./... # 格式 + 静态（gofmt 输出必须为空）
```

```bash
# ── 可复制的一把梭（配方在仓库外的工作区 _scratch/）──────────────
bash _scratch/inner.sh go ./internal/deps TestGoldenDeps   # 内循环：只跑一个包 / 一个测试（不算验收）
bash _scratch/verify_remote.sh                             # 提交闸门（gofmt/vet×2/build/go test/快照指纹/8 个守卫/ruff）
bash _scratch/run_all_acceptance.sh                        # 真机验收全量（单独跑，看 accept_sweep/results.tsv，不看 rc）
python3 _scratch/round_src/make_snapshots.py --check        # 只校验冻结快照的指纹
```

> ⚠ **`tests/**` 里那套 Python 测试测的是已归档的参考实现，2026-10-08 起不再跑**
> （用户定调）。它们**不在闸门里**；要跑得先解包，见下面那节。
> 当前发行链的健康度**只看 Go 那一组**。
> 闸门脚本 `_scratch/verify_remote.sh` 已跟上 `src/` 新布局（2026-10-08 实测 `gate_verdict=PASS`），
> 它**不再**跑 `regen.py --check`（那条已退役，改跑 `make_snapshots.py --check` 的指纹校验）。

```bash
# ── Python 归档侧（可选：只在要重建某个冻结金标 / 追查当年语义时）──
bash python-reference/extract-in-repo.sh        # 解包到仓库内 python-reference/src/（已 gitignore）
bash python-reference/extract.sh /tmp/pyref     # 或解到 /tmp（几何保真：/tmp/pyref/src/deployfix）
PYTHONPATH=<解包位> pytest tests/ -q             # 遗留的 Python 测试套件（测的是解出来那份参考实现）
```
