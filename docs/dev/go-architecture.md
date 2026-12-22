# Go 重构 · 阶段一：架构与选型（P1 交付物）

> 状态：**内容核对到 v0.56.85**（首次落地 v0.56.53）｜文档地图：[README.md](../README.md)
> **一句话：Go 重构阶段一（架构与选型）的交付物 —— 结论 + 一句话理由 + 被否的方案为什么不行；§10.4 是开工前硬检查清单。**
>
> **维护（改动时看这段）** —— ⚠ **先记住布局换算，再读 §4 / §8 / §10**：
> - Go 模块根 = **`src/`**（模块路径 `deployfix/src`）：**所有 go 命令先 `cd src`**，金标域在 `src/testdata/golden/**`；Python 参考实现已归档出 `src/` → `python-reference/`（tar + `extract.sh`，按需解包）；
> - ⚠ 金标机制**已换代**：每域 `regen.py` + `tests/test_go_golden.py` 退役 ⇒ **冻结快照 + `snapshot.json` 指纹**（Go 侧 `TestGoldenSnapshots`），最新说明见 [golden-snapshots.md](golden-snapshots.md)；
> - ⚠ §4.1 的 Go 包 ↔ Python 模块对位表是**刻意的对照表、保留原文**；§10–§12 的"实测/守卫条数"是**历史数字**，不当现状读；
> - 逐版落地记录已移出：[archive/go-architecture-history.md](../archive/go-architecture-history.md)（搜 `§13.N`）；
> - 本文的 `prompt.md §N` 一律指已归档的迁移指南：[archive/2026-09-18-prompt-python-to-go-migration.md](../archive/2026-09-18-prompt-python-to-go-migration.md)。

---

## 0. 一页结论（TL;DR）

| 决策 | 结论 | 一句话理由 |
|---|---|---|
| 语言 / 版本 | **Go 1.22**（`go 1.22` + `GOTOOLCHAIN=local`） | 1.22 起标准库 `net/http` 支持 `GET /api/v1/x/{id}` 模式路由，51 条路由不必引第三方路由器 |
| 模块形态 | **单模块 monorepo**（`go.mod` 在 **`src/`**，模块路径 **`deployfix/src`**） | 过渡期 Python（仓库根 `tests/`）必须与 Go 共存（strangler），`dist/` 产物命名合同不变；**2026-10-07 起 Go 独占 `src/`**，Python 参考实现归档到 `python-reference/` |
| HTTP | 标准库 `net/http` + 三个手写中间件（token / 访问日志 / CORS） | 路由形状简单、无第三方依赖；FastAPI 的 OpenAPI 生成不是契约（契约是 51 条路由本身） |
| SSE | 手写 `text/event-stream` | 事件 `type`/`seq` 序列是**契约**，自己写才控得住 `Last-Event-ID`、心跳与断开语义 |
| CLI | **手写命令树**（`internal/cli`，`tree.go` 注册）—— ⚠ **2026-10-07 订正：不是 cobra** | ~30 顶层命令 + 8 个子命令组、需要 `--help`/补全/`--flag` 形状与 typer 对齐。**实测**：`src/go.mod` / `src/go.sum` / 全树 `*.go` 对 `cobra`/`pflag` **零依赖**（`go.mod` 的直接依赖只有 `BurntSushi/toml`、`go-webview2`、`x/sys`、`x/text`、`yaml.v3`、`modernc.org/sqlite`），命令树是手写的 |
| TOML | 读：`BurntSushi/toml`；**写：按行模板替换**（不整文件重排） | `config.toml` 里有用户的注释与顺序，重排 = 破坏用户文件（§3.12 数据语义） |
| YAML | `gopkg.in/yaml.v3` | compose / k8s 清单解析；注意 YAML 1.1 的 `on/off/yes/no` 布尔坑 |
| SQLite | **`modernc.org/sqlite`（纯 Go）**，FTS5+trigram **已 spike 通过**（见 §2） | 无 cgo → 交叉编译与静态单文件；不通过时备选 `mattn/go-sqlite3`（需 cgo，见 §2） |
| 日志 | `log/slog`（JSON handler）+ 自写按大小轮转 | 关键行文案是契约（脚本会 grep），结构化输出便于诊断包脱敏 |
| 单实例 / 锁 | `engine.json` + `O_EXCL` pid 文件；Windows 用 `LockFileEx` | 文件名与语义是跨进程契约（§3.4），不能换成"内存里的锁" |
| 子进程 | **唯一入口 `internal/proc`**：隐藏控制台 + 容错解码 + 超时 + 进程组 | D1 债：Python 侧 20+ 处绕过封装导致"频繁闪控制台"；Go 侧用源码守卫测试钉死 |
| Windows 原语 | `x/sys/windows`（`CreateProcess` 标志 / `LockFileEx` / SID+ACL） | 不引第三方 win 库；`winhost.py` 688 行逐函数对位（§5 清单） |
| WebView 壳 | `webview_go` + **三档降级**（窗口 → 系统浏览器 → 打印 URL） | 降级链与现客户端一致；"装不上任何依赖也要能跑起来"是硬要求 |
| 打包 / 安装 / 更新 | **自写**（zip/tar + `install.json` 逐文件 sha256 + 延迟替换） | 安装布局（`app/`、`app.old-*`、`.update/`）、清单 schema 与更新语义都是合同；NSIS/msi 会改掉布局 |
| 测试 | `go test ./...` + **冻结契约快照**（Go 重放 `expected.json` + `snapshot.json` 指纹） | ⚠ **2026-10-07 订正**：原文写 `-race` + "跨语言金标（同一份请求集合喂两侧）"—— 跨语言对账**已退役**（Python 归档），换成冻结快照（见 [golden-snapshots.md](golden-snapshots.md)）；`-race` 仍可用但不在闸门口径里 |
| 通信机制 | **保持本地 HTTP + SSE + stdio NDJSON v1**，不引 gRPC/IPC | 已装 0.56.53 客户端按 v1 工作；换协议＝立刻不兼容（见 §3） |

---

## 1. 选型表（逐项：结论 / 为什么 / 否掉的方案为什么不行）

### 1.1 HTTP 路由与中间件

- **结论**：标准库 `net/http`（Go 1.22 的 `ServeMux` 模式路由：`mux.HandleFunc("GET /api/v1/deployed/{name}", …)`）。
- **为什么**：51 条路由（见 [web-api.md](web-api.md)）都是"路径 + 方法"，1.22 的模式路由足够；
  路径参数语法与 FastAPI 的 `{name}` 形状接近，迁移时能一对一读。
- **否掉的**：
  - `gin` / `echo` / `fiber`：为 51 条路由引入框架与它的中间件生态，收益只有"少写 20 行"，
    代价是多一层依赖 + 响应头/错误形状要重新对齐；
  - `go-chi/chi`：如果将来需要"路由分组 + 中间件栈"再引——现在 `mux` 的 `Handle("GET /…")` 已够；
  - 保持 FastAPI：与"换 Go"的目标冲突，且 PyInstaller 误报/体积问题无法解决。
- **注意**：FastAPI 的自动 422 校验错误体、`HTTPException` 的 detail 形状**不是**契约的一部分
  （界面只读 `ok`/`detail`/`error` 等自有字段），但**状态码是**——要在金标测试里钉住状态码。

### 1.2 SSE（`/api/v1/events` 等）

- **结论**：手写 `text/event-stream`（`http.Flusher` + `context` 取消 + 15s 心跳）。
- **为什么**：现在的事件序列（`type` / `seq` / payload 关键字段）是契约，前端 `index.html` 按它渲染；
  自己写才能精确控制重连（`Last-Event-ID`）、心跳注释行、以及"客户端断开立刻停止推送"。
- **否掉的**：`r3labs/sse`、`centrifugo` 之类：它们引入自己的 wire 约定（事件 id/重连语义），
  与现状不一致就要在前端或中间层做适配，得不偿失。

### 1.3 CLI

- **结论（2026-10-07 订正）**：**手写命令树**，落在 `src/internal/cli`（`tree.go` 是命令树规格，
> `run_*.go` 是各命令体）；`src/cmd/deployfix/main.go` 是引擎与 CLI 的二进制入口，
> 另有 `src/cmd/deployfix-client` 与 `src/cmd/deployfix-setup` 两个 main。
> **2026-10-08 补**：参考实现里**从来不是命令树一支**的那几个模块入口，Go 侧也做成独立二进制
> （**冻结树一个字没动**，根仍是 32 个 `subs`）：`src/cmd/deployfix-release`（`python -m deployfix.release`）、
> `deployfix-release-repo`（`release_repo`）、`deployfix-installer`（`installer`）、
> `deployfix-client-installer`（`client_installer`）、`deployfix-linux-package`（`linux_package`）、
> `deployfix-win-installer`（`win_installer`）——
> 构建脚本 `_scratch/round_p4/build_dev_tools.sh`，产物落 `dist/gobuild/`。
> **2026-10-12 补**：第六条 `deployfix-win-installer`（在册候选 ②）晚了两天 —— 它的
> `manifest` 子命令正文面（`win.WingetManifests` / `win.ValidateManifest`）早就迁完，
> 缺的只是命令体装配；`build` 子命令**响亮回未迁移**（参考实现在那里起 PyInstaller，
> Go 版没有也不造那一步，见 `internal/install/win/notmigrated.go` 的 `NotNeededModules`）。
> 同轮把 `_scratch/channels_wsl_*.sh` / `channels_win_*.py` 从 `python -m deployfix.*`
> （`src/deployfix` 归档后是**死链**）改成调这几个 Go 工具。
> ⚠ **本节原先写的是 `spf13/cobra` + `pflag` —— 那是错的**：`src/go.mod` / `src/go.sum` 与全树 `*.go`
> 对 cobra/pflag **零命中**，命令树从来是手写的（只有几处历史注释里还提着 cobra，见下）。
- **为什么能不用框架**：命令树规格（命令名 / 8 个子命令组 / flag / help 文本）是**从参考实现的 click 对象导出**的
  （`src/internal/cli/cli.go` 文件头写明），形状本来就固定；自己写解析 + `help.go` / `richtable.go`
  能把 `--help` 文案与 typer 逐字对齐 —— 引框架反而要多对一层。
- **代价（要认）**：补全、`-f value` / `--flag=value` 的各种写法、错误文案都得自己保证；
  所以命令树的"每条命令要么真跑、要么响亮登记未迁移"这条账是**现算**的
  （`src/internal/cli/CommandPaths()` / `ImplementedCommands()`，不靠人记清单）。
- **契约**：命令名/flag 名**逐字不变**（脚本与文档在调它）；stdout 形状（§3.10 的"stdout 形状"段）不变。
- **遗留的错标**（不属本文范围，但读代码时会撞到）：`src/internal/release/notmigrated.go` 与
  `src/internal/install/notmigrated.go` 的注释里还写着"cobra 顶层命令注册" —— 那是**迁移期的口径**，
  Go 侧实际要做的是在 `src/internal/cli/tree.go` 里注册（本轮文档改动**没有改代码**）。

### 1.4 TOML（`config.toml`、`services/*.toml`）

- **结论**：读用 `BurntSushi/toml`；**写 `config.toml` 时按行做模板替换**（保留注释/顺序/空行）。
- **为什么**：`config.toml` 是**用户文件**——用户会加注释、调顺序；`encode` 整个结构会把这些抹掉
  （Python 侧的 `config.set` 就是"按键改值"的语义，见 §3.12）。`services/*.toml` 是**我们自己的**
  资源文件，只读 + `embed`，随便解析。
- **否掉的**：`pelletier/go-toml/v2`（写侧同样会重排，且 `interface{}` 映射多）；
  "读-改-写"整文件（破坏注释）；"另起一份 Go 配置"（违反单一事实来源 D8）。

### 1.5 YAML

- **结论**：`gopkg.in/yaml.v3`。
- **为什么**：compose 与 k8s 清单解析，需要保留 `map[string]any` 的宽松解析 + 顺序敏感场景用 `yaml.Node`。
- **否掉的**：`sigs.k8s.io/yaml`（走 JSON 中转，丢 YAML 特性）；自己写（YAML 的边界太多）。

### 1.6 SQLite（含 FTS5 + trigram，R1）

见 §2（含 spike 结论与命令）。

### 1.7 日志

- **结论**：`log/slog` + JSON handler 写 `engine/engine.log` 与 `sessions/<id>/logs/*`；
  自写按大小轮转（或 `gopkg.in/natefinch/lumberjack.v2`，若允许第三方）。
- **为什么**：日志**关键行文案**是契约（`_scratch/accept_*.py` 会 grep，例如 `✓ 发布 <v>（<channel>）`），
  `slog` 的 `msg` 就是那行文案，结构化字段另存；诊断包脱敏按字段名处理更简单。
- **否掉的**：`logrus`/`zap`（第三方 + 与标准库 logger 的桥接成本）；纯 `fmt.Fprintf`
  （丢掉结构化字段，诊断包与测试断言都要靠正则）。

### 1.8 单实例 / 锁

- **结论**：`engine/engine.json`（host/port/pid/started_at/version/home）+ `engine/engine.pid`；
  启动时 `O_CREATE|O_EXCL` 写 pid，Windows 上另加 `LockFileEx` 独占锁；token 每次 start 重发（32 hex / 0600）。
- **为什么**：这些文件名与字段是**跨进程契约**（客户端壳、远程编排、验收脚本都读它们）。
- **否掉的**：只靠端口探测判"已在跑"（现状的坑：端口被别的进程占着会误判，v0.56.53 刚修过一轮）；
  第三方锁库（`gofrs/flock` 可用，但 `LockFileEx` 直接调更少一层）。

### 1.9 子进程与信号

- **结论**：`internal/proc` 唯一收口 —— `os/exec` + `SysProcAttr{HideWindow:true, CreationFlags:CREATE_NO_WINDOW}`
  + 输出容错解码（UTF-8 → GBK → `errors="replace"` 语义）+ 超时（默认 300s）+ 进程组（`taskkill /T /F` / `kill(-pgid)`）。
- **为什么**：D1 债（20+ 处绕过封装 → 闪控制台）在 Python 里是靠"记得调用"维持的，
  Go 侧要用**源码守卫测试**禁止裸 `exec.Command`。
- **否掉的**：各处直接 `exec.Command`（历史 bug 就是这么来的）；引 `go-cmd/cmd`（封装太厚，隐藏窗口/编码仍要自己写）。

### 1.10 Windows 原语

- **结论**：`golang.org/x/sys/windows`（`CreateProcess` 标志、`LockFileEx`、`LookupAccountName`/SID、
  `MoveFileEx` 延迟替换）+ `internal/winhost` 逐函数对位。
- **为什么**：`winhost.py`（688 行）已在真机逐条验证过（§5 清单），Go 侧要**逐函数**给出等价物 + 真机验收。
- **否掉的**：第三方 win 库（`winc`、`go-ole`）：多一层依赖，且 ACL/SID 这类细节仍要落到 x/sys。

### 1.11 WebView 壳

- **结论**：`github.com/webview/webview_go`；**三档降级**：WebView2 窗口 → 系统默认浏览器 → 仅打印 URL。
- **为什么**：与现客户端降级链一致（`client.py` 的 ADR-8a）；无 WebView2 的机器也必须能用。
- **否掉的**：Wails / Lorca（都把"壳"变成框架，绑定资源打包与前端构建；而我们**界面零改动**，只要一个窗口）。

### 1.12 打包 / 安装 / 更新 / 渠道

- **结论**：全部**自写**：引擎 bundle（`bundle.json` + 树哈希）、客户端 onedir、Setup.exe（内嵌引擎 zip）、
  Linux zip/.deb/AppImage、`install.json`（逐文件 sha256）、更新器（数字比版本 + 24h TTL + 3s 超时 +
  失败静默 + 延迟替换 `app.old-<ver>`）、`release/apt/winget` 渠道。
- **为什么**：安装布局、清单字段、更新语义都是**已发出去的合同**（§8 清单 schema 与更新语义）。
- **否掉的**：NSIS / msiexec（会改安装布局与注册表行为，违反"不写 PATH / 不改注册表"）；
  `go-update`（语义与"延迟替换 + app.old"不同）；自动生成 AppImage 的第三方工具（现有产物命名是合同）。

### 1.13 测试

- **结论**：`go test ./... -race` + 三层等价测试（黑盒契约 / 金标对账 / 真机验收），见 prompt.md §7。
- **为什么**：Python 侧的 2099 个测试是"行为契约"的载体；Go 侧要**复用同一批输入**做对账，
  而不是重写一批"看起来等价"的测试。
- **否掉的**：只写 Go 单测（无法证明与 Python 等价）；把 Python 测试翻译成 Go（工作量大且会丢断言细节）。
- **补充**：并发/竞态用 `-race`；`GOMAXPROCS` 与 `go test -p` 的并行度要与"测试隔离"（临时 `DEPLOYFIX_HOME`
  + 端口段）一起设计，否则固定端口会互相踩（Python 侧 `_scratch/accept_*.py` 已是这个形状）。

---

## 2. SQLite 与 FTS5 + trigram（R1：**已 spike 通过**）

### 2.1 背景（为什么它是 R1）

知识库（KB）的中文检索依赖 `CREATE VIRTUAL TABLE … USING fts5(…, tokenize='trigram')`
（`~/deployfix-data/kb/kb.db`，见 prompt.md §1.5/§3.13）。`kb.db` 是**用户既有的外部数据**：
Go 版必须能读写 Python 建的同名表，且中文检索行为一致——否则老用户的知识库直接失效。

### 2.2 结论（**已 spike 通过**，证据见 §2.3）

| 顺序 | 方案 | 结论 |
|---|---|---|
| ① 首选 | `modernc.org/sqlite`（纯 Go 转译，无 cgo） | **可用（PASS）**：内置 **SQLite 3.46.0 + ENABLE_FTS5**；`fts5(tokenize='trigram')` 建表、中文/英文/数字子串 `MATCH` 全部命中；**与 Python 系统 SQLite 3.37.2 的查询行为逐行一致（含 `bm25()` 分数到小数点后 4 位）**；**真实 kb.db（5049 行、20 MB、由 3.37.2 建立）双向可读且排序一致** |
| ② 备选 | `mattn/go-sqlite3` + build tag `sqlite_fts5` | 需要 cgo：放弃 `CGO_ENABLED=0` 的纯静态 / 交叉编译（Windows 与 Linux 产物要各自在目标平台编），代价大 |
| ③ 最后手段 | 自带倒排/FTS 实现 | **会改 `kb.db` 的 schema**（破坏"与 Python 引擎互读"），除非用户同意，否则不做 |

### 2.3 验证方法与**实测结果**（可复跑）

```bash
bash /mnt/d/.new_project/_scratch/spike_fts5.sh            # 合成语料对账 → SPIKE_FTS5=PASS
bash /mnt/d/.new_project/_scratch/spike_fts5_real_kb.sh   # 真实 kb.db（只读副本）→ SPIKE_FTS5_REAL_KB=PASS
python3 /mnt/d/.new_project/_scratch/dump_kb_schema.py    # 导出真实 kb.db 的 DDL（P0/P3 逐字对位用）
```

**结果（日志：`_scratch/spike_fts5.log`、`_scratch/spike_fts5_real_kb.log`）**：

| 检查项 | Go（modernc / SQLite 3.46.0） | Python（系统 SQLite 3.37.2） | 判定 |
|---|---|---|---|
| `CREATE VIRTUAL TABLE … fts5(…, tokenize='trigram')` | OK | OK | 一致 |
| `MATCH "端口冲突"`（4 字中文） | `[1]` | `[1]` | 一致 |
| `MATCH 端口`（2 字中文） | `[]` | `[]` | 一致（trigram **最小匹配长度 3**，两侧同样命中不了；Python 的 `_escape` 也会丢弃 <3 的词元） |
| `MATCH 8080` / `"docker-compose"` | `[1]` / `[2]` | `[1]` / `[2]` | 一致（数字、带连字符的**带引号短语**） |
| `MATCH docker-compose`（未加引号） | ERROR | ERROR | 一致（FTS5 语法错误 → 两侧都走"报错即空结果"） |
| 真实调用路径（`_escape` → 每词加引号 + `AND`）6 组查询 | 逐行一致 | 逐行一致 | **DIFF=EMPTY** |
| `bm25()` 分数（4 位小数） | `1:-2.8558` / `5:-3.5550` / `3:-1.6953` | 同左 | 一致（跨 SQLite 大版本） |
| **真实 kb.db**（5049 行，3.37.2 建立）7 组查询 | `docker compose 端口` → 5 条命中，顺序与分数一致 | 同左 | **DIFF=EMPTY** |
| 交叉读：Python 读 Go 建的库 / Go 读 Python 建的库 | 均命中 | 均命中 | 双向可用 |

> `kb.db` 的真实 schema（只读导出，P0/P3 必须**逐字**复制）：
> `cases`(292 行) / `error_sigs` / `kb_chunks(doc_id TEXT PRIMARY KEY, text TEXT)` /
> `kb_fts` = `CREATE VIRTUAL TABLE kb_fts USING fts5(text, title, url, doc_id, tokenize='trigram')`
> （另有 fts5 影子表 `kb_fts_{config,content,data,docsize,idx}`）。

### 2.4 迁移陷阱（spike 直接量出来的"隐性行为"，P0/P3 必须显式处理）

| # | Python 侧的行为 | Go 里必须怎么写 | 不写会怎样 |
|---|---|---|---|
| T1 | `len(w) >= 3` 是**字符数** | `utf8.RuneCountInString(w)` | 中文 3 字 = 9 字节 → 用 `len()` 会把 1 字中文（3 字节）也当成"够长"，查询串与 Python 不一致 |
| T2 | `re` 的 `\w` 是 **Unicode 语义**（含 CJK、其它文字） | `[\p{L}\p{N}_]+`（Go 的 `\w` 只有 ASCII） | 含非 ASCII 字母的 token 会被切碎，查询串不同 |
| T3 | 词元不足时返回**裸** `zznope`（**不带引号**） | 同样返回 `zznope`，别自作聪明加引号 | 查询串不同（行为相同，但对账会红） |
| T4 | 查询报错时 `except OperationalError: return []` | `errors.As` 到驱动错误后返回空结果，**不 panic** | 未加引号的标点查询（`docker-compose`）会直接崩 |
| T5 | 报错文案由驱动决定（Python：`no such column: compose`；Go：`SQL logic error: no such column: compose (1)`） | **不要求文案一致**（进"允许不一样"清单），只要求"报错 → 空结果" | 把文案当契约会白做工 |
| T6 | `text[:400]` 是**字符**切片 | `[]rune(text)[:400]`（注意越界与 UTF-8 边界） | 中文截断成半个字（无效 UTF-8） |
| T7 | `bm25()` 分数在 3.37.2 与 3.46.0 上实测一致 | 仍建议把 `score` 进"允许微小差异"清单 | 将来升级驱动时对账会红（预期内的差异 vs 真 bug 分不清） |

### 2.4 落地纪律（写进 P0/P3 验收）

- `internal/store` 与 `internal/kb` 都必须只用**同一份 schema 文本**（来源：Python 侧 `kb/db.py` 与
  `core/session.py` 的 DDL，逐字复制），并加"schema 一致性守卫测试"；
- `modernc.org/sqlite` 是**唯一**允许直接 `import _` 的地方（其余代码只认 `database/sql`），
  这样将来换驱动只改一处；
- 连接参数要与 Python 侧一致（`journal_mode=WAL`、`busy_timeout`），否则并发写会出现
  `database is locked`（Python 侧已有 `-wal`/`-shm` 文件，见 §1.5）。

---

## 3. 通信机制：客户端壳 ↔ 引擎

### 3.1 结论

**保持现状**：本地 HTTP + SSE（界面/编排）＋ stdio NDJSON JSON-RPC v1（客户端壳与远程编排），
**不引入 gRPC / IPC / 命名管道**。

### 3.2 为什么

1. **兼容是硬约束**：已装出去的 0.56.53 客户端按 v1 协议与 51 条 HTTP 路由工作（prompt.md §3.1/§3.2）。
   换协议 = 已装用户立刻不可用，而"用户重装客户端"不是可接受的升级路径。
2. **形态已被验证**：HTTP+SSE 解决"界面实时刷新"；stdio 帧可以**穿 ssh 的 stdin/stdout**
   （`deployfix remote` 的 bootstrap 就是这么做的），换成 gRPC 要重做远程链路。
3. **性能不是瓶颈**：这条链路上的时间是 docker 构建、依赖下载、LLM 流式——协议开销占比可忽略。

### 3.3 否掉的方案

| 方案 | 为什么不行 |
|---|---|
| gRPC（HTTP/2 + protobuf） | 不兼容已装客户端；需要两端同时升级；穿 ssh 要额外隧道；为"内部调用"引入代码生成与 IDL 维护 |
| Windows 命名管道 | 只在 Windows 有效（Linux/WSL 要另一套）；远程不可用；客户端壳的三档降级链会分叉 |
| Unix domain socket | Windows 支持不完整；远程不可用 |
| 自研二进制协议 | 无收益，且丢掉"用 curl/浏览器就能调"的可调试性（验收脚本大量依赖这一点） |

---

## 4. 仓库结构（monorepo，顶层一屏）

> ⚠ **下面这棵树是迁移期的位置（2026-10-07 之前）**：当时 Go 模块根 = 仓库根，`src/deployfix/` 是 Python。
> **现在**：`go.mod` + `cmd/` + `internal/` + `testdata/` + `assets/` + `acceptance/` + `scripts/`
> 全在 **`src/`** 下，Python 参考实现搬去 `python-reference/`（详见文首的布局变更表）。
> 2026-10-08 已按实况**重列 `internal/` 的包**（原树的 `env/` `caps/` `update/` `service/` `wizard/`
> `vector/` 是**规划期的名字**，实际叫 `envfingerprint/` `capabilities/` `release/` `winservice/`
> `setupwizard/` `kb/`（向量检索在 `kb/` 内），本轮订正）。

```
deployfix/
├── src/go.mod / src/go.sum          # **Go 模块根**，module 路径 `deployfix/src`（§4.3 的"模块名待定"已定）
├── src/cmd/
│   ├── deployfix/main.go            # 引擎与 CLI（命令树是**手写**的 —— 不是 cobra，见 §1.3 订正）
│   ├── deployfix-client/main.go     # 客户端壳
│   └── deployfix-setup/main.go      # 单文件安装器（D54；`go:embed` 真载荷）
├── src/internal/                    # **68 个顶层包**（下面按层列，完整清单见 docs/dev/onboarding.md §4）
│   ├── 地基：config errs proc shellenv protocol models artifacts services events store registry
│   │        golden goldentest pyref hostpath pyjson pytext pyyaml
│   ├── 平台与登记：winhost winres winservice procs deployed gc secrets remote connections
│   │        storage diag netproxy containerenv folderpick nativewindow tray reuse
│   ├── 接入与执行：intake envfingerprint capabilities selfcheck deps toolchain compose k8senv
│   │        sandbox tools verify stackid
│   ├── 智能层：llm kb agent assemblyguard checker doctor eval settings ui
│   └── 对外与分发：httpapi web webstatic agentstdio cli install packaging release clientshell
│            setupinstall setupwizard
├── src/internal/webstatic/static/index.html   # **唯一界面源**（`go:embed` 进引擎，D66）
├── src/testdata/golden/             # 金标（**现在是冻结契约快照**：每域 `{cases,expected,snapshot}.json`）
├── src/acceptance/                  # **真机验收程序（Go，66 个包 / 65 个目录）** —— 不是 `_scratch/accept_*.py` 的对位
├── python-reference/                # ← **Python 参考实现已归档出 src/**（tar + extract.sh + _ref.py）
├── tests/                           # Python 测试（**仍在仓库根**，测的是归档那份参考实现；2026-10-08 起不跑）
├── docs/                            # 文档（含本文）
└── dist/                            # 产物：`gobuild/`（开发）与 `artifacts/`（交付物），命名合同不变
```

> **可交互配图（架构图工作台）**：[图：Go 实现分层结构（架构图）](../.archify/architecture-go-layers-20261014-135423/go-layers.html)
> —— 把上面这棵树按依赖方向压成七层的 standalone HTML 版本，支持暗色主题与节点溯源高亮。

### 4.1 Go 包 ↔ Python 模块对位（顶层一屏，细化留 P3/P4）

| Go 包 | Python 模块 | 备注 |
|---|---|---|
| `internal/config` | `config.py` | `DEFAULT_CONFIG_TOML` 逐字节一致；数据目录解析顺序（`DEPLOYFIX_HOME` → `home.txt` → 默认） |
| `internal/errs` | `errors/*` | 错误类型 + 用户可见文案 |
| `internal/proc` | `proc.py` | **唯一**子进程入口（隐藏窗口 / 容错解码 / 超时 / 进程组） |
| `internal/shellenv` | `shellenv.py` | Windows 命令形态（`split_command_line` / `plan_command` / 运算符拦截） |
| `internal/protocol` | `protocol.py` | 帧编解码 + 单行不变量 + 错误码表 |
| `internal/models` | `models.py` | `ProjectProfile` / `HealthTarget` / `EnvFingerprint` 字段名 |
| `internal/artifacts` | `artifacts.py` | 命名矩阵 + 平台词表（含老键别名） |
| `internal/services` | `services/*.toml` + `registry.py` | `embed` 三个 TOML（sha256 进金标）；`ServiceSpec` → `DepKeys`（16 类） |
| `internal/events` | `core/events.py` | 事件总线（订阅/退订/SSE 桥） |
| `internal/store` | `core/session.py` | SQLite 三表 schema 一字不差；`payload` 摊平规则 |
| `internal/registry` | `deployed.py` + `procs.py`（文件层） | `deployed.json`/`procs.json`：容错读 + 字节形状 + 原子替换 + 启动命令去重/已知端口 |
| `internal/kb/known` | `known_issues.py` | 命中规则与结论文案 |
| `internal/winhost` | `winhost.py` | §5 清单逐条真机验收 |
| `internal/procs` / `internal/deployed` | `procs.py` / `deployed.py` | pid 复用两道锁；登记合并；端口归属/冲突（v0.56.53 语义） |
| `internal/web` | `web/app.py` + `static/index.html` | 51 条路由 + SSE + token；界面 embed |
| `cmd/deployfix` + `internal/cli` | `cli/main.py` + `agent_stdio.py` | 命令树 + 帧级兼容 |

### 4.2 过渡期共存规则（**重要**）

1. **Python 侧在 P0–P4 期间不删**：它是"金标参照"（同一批输入喂两侧对账），也是远端可继续跑的引擎；
2. **`dist/` 的命名与目录合同不变**（`artifacts.py` 的命名矩阵），Go 产物**新增**而不是替换：
   过渡期产物名里用 `-go` 或版本号区分（**正式替换那一版由用户拍板**，见 §6 停手条件）；
3. **`web/static/index.html` 一份两用**：过渡期 Python 从 `src/deployfix/web/static/index.html` 读，
   Go 从 `web/index.html` 读——**内容必须逐字节相同**，加守卫测试比对（避免"改了界面只改一边"）。
   最终（P4 收尾）再决定物理位置（保留 Python 那份作为唯一真源 + Go 用 `go:embed` 指向它，
   或用 `packaging` 阶段同步）。

### 4.3 待定（阶段二要问用户的）

> **2026-10-07 订正：两条都已落地** —— 模块名 = **`deployfix/src`**（不是 `github.com/<owner>/...`，
> 见 `src/go.mod` 第一行）；**没有引入 vendor**（依赖走 `GOMODCACHE` / 代理，见 §8.3）。
> 下面两条保留为"当初的待定项"。

- **模块名**：`github.com/<owner>/deployfix` 还是其它？（影响所有 import 路径，早定早省事）
  → **实际定为 `deployfix/src`**。
- **是否引入 vendor**：内网/离线机器上 `go mod download` 可能不通 → `go mod vendor` 把依赖随仓库走
  （代价：仓库变大、升级要重跑 vendor）。→ **实际未引入 vendor**（仓库里没有 `vendor/`）。

---

## 5. 迁移批次（6 批：入口条件 / 出口验收）

> 顺序纪律：**上一批出口验收不过，不开始下一批**；每批结束跑一次"契约金标 + 真机验收"并写进迁移日志。

| 批次 | 范围（Python → Go） | 入口条件 | 出口验收（可执行判据） |
|---|---|---|---|
| **P0 基础设施** | `config` `errors` `proc` `shellenv` `protocol` `models` `artifacts` `services` `events` `store` `kb/known` | Go 工具链就绪；`testdata/golden/` 目录与帧样本已就位 | `go test ./internal/... -race` 全绿；`DEFAULT_CONFIG_TOML` 与 Python 逐字节相同（diff 断言）；协议帧**金标**：同一批帧两侧编解码 JSON 一致；`sessions.db` schema 与 Python DDL 一字不差（DDL 比对测试）；`internal/proc` 的 GBK 容错解码用真样本通过 |
| **P1 平台与登记** | `winhost` `procs` `deployed` `connections`+`secrets`+`keychain` `storage`+`diag` `gc`+`fs_clean` `netproxy`+`container_env` | P0 出口全绿 | §5 Windows 原语清单**逐条真机 PASS**；`procs.json`/`deployed.json` **双向读写**（Python 写的 Go 读、Go 写的 Python 读）；端口归属/冲突与 v0.56.53 语义一致（真机三场景）；诊断包脱敏反查无泄漏 |
| **P2 接入与执行** | `intake/*` `env/fingerprint`+`capabilities` `sandbox/*` `tools/*` `verify/engine` `preflight/selfcheck` `deps/*` `toolchain` | P1 出口全绿 | 形态判定/`endpoints`/复用事实与 Python 对账（同一项目目录两侧输出一致）；T0–T3 真值表逐条一致；13 个工具逐个对位（含 `log_index` 同源）；8 种验证策略成功判据一致；自检三态一致 |
| **P3 智能与接口** | `llm/*` `kb/*`+`rag/*`（向量可选） `core/{state_machine,agent}` `web/app.py` `cli/main.py` `agent_stdio` `engine.py` | P2 出口全绿 | **51 条路由**黑盒金标（状态码 + JSON 形状 + SSE 事件序列）全绿；CLI 命令树与 stdout 关键行一致；**已装 0.56.53 客户端壳能连 Go 引擎完成一次部署**（这是 P3 的"毕业考试"）；状态机 11 态转移表一致 |
| **P4 客户端与分发** | `client.py` `packaging.py`+`client_packaging.py` `win_installer`+`win_setup*` `linux_package` `installer`+`client_installer` `release*`+渠道 `update*` `service*`/`winservice` `setup_wizard` `settings` | P3 出口全绿 | 六件交付物**命名与内容合同**一致（`bundle.json`/`client-bundle.json`/`versions.json` 字段逐键）；`install.json` 逐文件 sha256 校验通过；更新器语义（版本比较/24h TTL/失败静默/延迟替换）真机验证；apt/winget 渠道产物可用 |
| **P5 可选与收尾** | KB 向量路径（build tag） `eval_runner` | P4 出口全绿 | 缺向量依赖时**降级 BM25 且不崩**（与现状一致）；18 场景评测跑法可用；**切主**：Go 成为默认实现、Python 保留为参照（由用户拍板，见 §6） |

---

## 6. 风险处理与"什么时候必须停下来找用户确认"

R1–R12 见 prompt.md §1.9；处理策略与**停手条件**如下（停手 = 不猜、不硬来，先问）：

| # | 策略 | **必须停手找用户**的条件 |
|---|---|---|
| R1 SQLite FTS5 | 已 spike 通过（§2）；`modernc` 为主，`mattn` 为备 | ① 若 `modernc` 在**真机**（Windows + 既有 `kb.db`）上出现中文检索行为差异；② 若要走"自带 FTS 实现"（会改 `kb.db` schema） |
| R2 协议 v1 兼容 | 帧级金标测试（同一批帧两侧对账） | 金标出现任何**字段级**差异且不能归因于"允许不一样"清单 |
| R3 Windows 进程/端口/服务 | `winhost` 逐函数对位 + 真机验收 | 某个原语在 Go 里**没有等价物**（例如某个 ACL 语义），需要改产品行为 |
| R4 子进程编码/闪窗 | `internal/proc` 唯一入口 + 源码守卫测试 | 契约要求的文案与容错解码无法同时满足 |
| R5 LLM 流式与 tool_calls | 金标回放（录制真实响应 → 离线回放） | 出现**无法回放**的分片形态（例如某家代理的非标准流） |
| R6 审批与安全 | 策略层纯函数 + 真值表 | 真值表与 Python 不一致 **且** 无法判断哪边对（安全边界，不许猜） |
| R7 数据文件兼容 | 双向读写测试 + "缺字段容忍、不回写空值" | 出现**必须改 schema** 才能表达的新语义 |
| R8 打包/更新链路 | 先复刻校验/回滚语义再换实现 | 需要改动**安装布局或清单字段**（已发出去的合同） |
| R9 界面零改动 | Go 只服务它 + 现有 UI 守卫测试 | 界面为了适配 Go 需要改动（说明契约没对齐，停下来查） |
| R10 远程链路 | 远端可继续是 Python 引擎（协议兼容） | 需要在远端装 Go（涉及用户机器，必须先问） |
| R11 测试迁移成本 | 三层（黑盒契约 / 金标 / 真机） | 某类测试**无法跨语言复用**且成本失控 |
| R12 "翻译腔" | `-race` + 代码审查提示词 | 出现需要**全局重构**才能规避的并发缺陷 |
| **R13（新增）切换时刻** | 逐批替换、始终可回滚 | **把 Go 设成默认/替换主安装/发新渠道** 之前 —— 必须用户明确说"正式构建/发行" |

> **一般停手线**：任何需要"改契约、改数据 schema、动用户已安装的东西、或猜安全边界"的动作，
> 都先停下来问用户；其余问题自己扛（查代码、写测试、真机验证）。

---

## 7. 阶段一交付物清单（可勾选）

- [x] 选型表（13 项，含结论 / 理由 / 否掉的方案）
- [x] SQLite 驱动结论 + FTS5 trigram 的**可复跑 spike**（`_scratch/spike_fts5.sh`）
- [x] 通信机制对比与推荐（保持 HTTP + SSE + stdio v1）
- [x] monorepo 目录树 + Go 包 ↔ Python 模块对位 + 过渡期共存规则
- [x] 6 批迁移表（入口条件 / 出口验收）
- [x] 风险策略 + 停手条件（R1–R12 + 新增 R13 切换时刻）
- [x] Go 工具链与开发环境（§8）
- [x] spike 1：FTS5 + trigram（**PASS**：合成语料 DIFF=EMPTY + 双向读写 + `bm25` 分数一致）
- [x] spike 1b：**真实 kb.db**（5049 行 / 20 MB / SQLite 3.37.2 建立）在 modernc 3.46.0 上读+排序一致（**PASS**）
- [x] spike 4：`embed.FS` 服务 `index.html`（**PASS**：254152 字节、头与正文哈希与现引擎一致）
- [ ] spike 2：`webview_go` 起窗口 + WebView2 探测（**待做**：需要 Windows 上的 GUI 验证）
- [ ] spike 3：`CREATE_NO_WINDOW` 起子进程 + GBK 捕获（**待做**：需要交叉编译到 Windows 后真机跑）
- [ ] 阶段二：契约冻结清单（prompt.md §3 已有草稿，需落成 `testdata/golden/` 的可执行规格）

---

## 8. 开发环境（Go 工具链与"在哪跑"）

### 8.1 工具链（用户态安装，不需要 sudo）

本机 `sudo` 需要密码，所以 Go 走**用户态 tarball**（`_scratch/install_go.sh`）：

```bash
bash /mnt/d/.new_project/_scratch/install_go.sh     # → ~/go-toolchain/go/bin/go
source /mnt/d/.new_project/_scratch/goenv.sh        # GOROOT/PATH/GOPROXY/GOCACHE…
go version                                          # go1.22.12 linux/amd64
```

| 变量 | 值 | 为什么 |
|---|---|---|
| `GOTOOLCHAIN` | `local` | 禁止 Go 自动下载工具链（内网/离线环境不要 surprise） |
| `GOPROXY` | `https://goproxy.cn,direct` | 国内可达（实测 200）；`proxy.golang.org` 时通时不通 |
| `GOSUMDB` | **`off`** | 实测 `sum.golang.org` 与 `sum.golang.google.cn` 在本机都连不上（`connection reset by peer`）→ 关掉在线校验；**模块哈希仍写进 `go.sum`**，之后每次构建照 `go.sum` 校验（TOFU）；要恢复严格校验时把 `GOSUMDB` 改回 `sum.golang.org` 并保证它可达 |
| `GOMODCACHE` | `$HOME/go/pkg/mod` | ext4（快） |
| `GOCACHE` | `$HOME/.cache/go-build` | ext4（快） |
| `GOFLAGS` | `-mod=mod` | 允许 `go mod tidy` 自动补 `go.sum`（默认 `-mod=readonly` 在缺条目时直接报错） |

### 8.2 在哪跑（沿用工作区 D26「两棵树」）

- **Go 的编译与测试在 ext4 沙盒里跑**：`~/new_project/deployfix`（`_scratch/ext4.sh` 负责同步）。
  Go 的缓存目录都在 `$HOME`（ext4），所以 `go build ./...` / `go test ./...` 都是 ext4 速度；
- **D: 仍是权威副本**：源码编辑、git、产物落点（`dist/`）、Windows 侧真机验收都在 D:；
- **交叉编译产物落 D:**：`(cd src && GOOS=windows go build -o ../dist/build/go/deployfix.exe ./cmd/deployfix)`
  （⚠ **2026-10-07 起 Go 命令要在 `src/` 里跑** —— 原文没有 `cd src` 与输出路径的 `../`）
  （Windows 侧能直接跑它做真机验收）。

### 8.3 网络依赖（**这是本轮发现的唯一外部约束**）

- P0 起就需要第三方模块（`modernc.org/sqlite`、`BurntSushi/toml`、`yaml.v3`、~~`cobra`~~）；
  ⚠ **2026-10-07 订正**：**没有 cobra** —— `src/go.mod` 的直接依赖只有
  `BurntSushi/toml`、`jchv/go-webview2`、`golang.org/x/sys`、`golang.org/x/text`、
  `gopkg.in/yaml.v3`、`modernc.org/sqlite` 六个（另有一批 `// indirect`），
  命令树是 `src/internal/cli` 里手写的。
  实测 `goproxy.cn` / `mirrors.aliyun.com` / `go.dev` 均可达（HTTP 200），模块下载正常；
- 若将来在**受限网络**上工作：`go mod vendor` 把依赖随仓库走（`GOFLAGS=-mod=vendor`），
  或把 `GOMODCACHE` 一起带过去（离线缓存）。

---

## 9. spike 4：`embed.FS` 服务 `index.html`（**PASS**）

```bash
bash /mnt/d/.new_project/_scratch/spike_embed.sh      # Go 侧 embed+服务+自请求 vs Python 引擎 TestClient
```

**实测（两侧逐字节一致）**：

| 项 | Go（`//go:embed` + `http.ServeContent`） | Python（现引擎 FastAPI） |
|---|---|---|
| 嵌入字节 / 源文件字节 | 254152 / 254152（`embed_equals_file=true`） | 254152 |
| `status` | 200 | 200 |
| `Content-Type` | `text/html; charset=utf-8` | `text/html; charset=utf-8` |
| `Content-Length` | 254152 | 254152 |
| 正文 sha256 | `dcc0a429…5082` | `dcc0a429…5082` |

- **结论**：界面**零改动**可直接 `embed` 进单二进制，且响应头/正文与现引擎一致
  （`Content-Type`/`Content-Length` 已可写进金标断言）。
- **注意**：`go:embed` 只能吃**本包目录内**的文件 → 若最终把界面留在
  `src/deployfix/web/static/index.html`，需要 P4 决定"单一真源 + 构建期同步到 `web/`"，
  否则会出现两份界面（R9 的隐患）；上表用同一份文件的副本验证了"内容一致时可替换"。

---

## 10. 阶段二：契约冻结（**14 个契约域全部跑通**：P0 的 11 个 + HTTP + CLI + 数据文件）

> ⚠ **本节写于"跨语言对账"时期，路径与命令都要换算**（2026-10-07）：
> ① 金标域在 **`src/testdata/golden/<域>/`**（本节写的是 `testdata/...`）；
> ② 每域的 `regen.py` **已退役**（只留档、不进指纹），`tests/test_go_golden.py` **已删除**；
> ③ 若要**有意**重建某域金标，命令仍成立但要加 `src/` 前缀，并且**必须**跑一次
> `python3 _scratch/round_src/make_snapshots.py` 重算指纹（否则 Go 侧 `TestGoldenSnapshots` 红）。
> 现行机制以 [golden-snapshots.md](golden-snapshots.md) 为准；**本节保留的是"当时为什么这么冻"**。

阶段二的目标（prompt.md §3）：先把"外部看得见的东西"变成**可执行的规格**，再谈实现。
落地形态 = `testdata/golden/<契约域>/{cases.json, expected.json, allowed_differences.json}`：

| 文件 | 谁写 | 规则 |
|---|---|---|
| `cases.json` | 人（**输入与边界**） | 只描述输入；每条一个 id |
| `expected.json` | **参考实现生成**（`regen.py`） | **不许手改**；改行为就重新生成 —— ⚠ **2026-10-07 起它是冻结基线，生成器已退役**，改它必须显式重算指纹 |
| `allowed_differences.json` | 人（**批准差异 + 理由**） | 清单外任何差异 = 测试失败；过期/无理由条目也算失败 |

### 10.1 已跑通的十一个契约域

**（a）协议 v1（`testdata/golden/protocol/`，59 个用例）**

```bash
# 参考侧（Python）：生成 / 校验金标（沙盒里跑，输出必须写回 D:）
bash _scratch/ext4.sh python testdata/golden/protocol/regen.py \
     --out /mnt/d/.new_project/deployfix/testdata/golden/protocol/expected.json
bash _scratch/ext4.sh python testdata/golden/protocol/regen.py --check \
     --out /mnt/d/.new_project/deployfix/testdata/golden/protocol/expected.json
# Go 侧：对账（ext4 沙盒里跑；`_scratch/go_test.sh` 会先同步再 gofmt+vet+test）
bash _scratch/go_test.sh
# 金标守卫（2026-10-07 起）：冻结快照指纹，**不再**跑 tests/test_go_golden.py（已删除，D73）
python3 _scratch/round_src/make_snapshots.py --check   # → SNAPSHOT_VERDICT=OK
```

覆盖：解析 20 例（大整数 id、`1.0`/`1e3`、非标但 Python 能吃的 NaN/Infinity、重复键、尾随垃圾、
非对象顶层、Unicode 转义键、空白行）、构造 23 例（5 个构造器 + 4 个必须报错的输入）、
版本协商 9 例（`0/-1/2/true/false/1.0/"1"/null/1`）、错误码归类 12 例、
`read_message` 6 例（空行跳过、无换行结尾报错、EOF、半帧）。

**（b）配置（`testdata/golden/config/`，22 个写操作用例 + 5 个目录解析用例）**

```bash
# 生成（同时写回 expected.json 与 Go 侧 embed 的默认模板）
bash _scratch/ext4.sh python testdata/golden/config/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/config
bash _scratch/ext4.sh python testdata/golden/config/regen.py --check \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/config
```

覆盖三类，判定都尽量"逐字节"：

| 类别 | 判据 | 例子 |
|---|---|---|
| **默认模板** | `internal/config/default_config.toml`（Go `//go:embed` 的那份）与 Python `DEFAULT_CONFIG_TOML` **逐字节相同**（sha256 写在 expected.json 里） | 新装用户拿到的 `config.toml` 与 0.56.53 完全同一份文本 |
| **解析语义** | 默认模板解析后的**规范化文本**相同 | `providers` 数组表、整数字面量、布尔 |
| **写操作** | 输出文件文本**逐字节**（注释/缩进/空行都保留）+ 改动清单 + `.bak` 内容（只留最早一份） | 行尾注释保留、`#` 在字符串里不误判、段尾插入位置、`[[llm.providers]]` 整段重写、`api_key` 幂等 |
| **目录解析** | `DEPLOYFIX_HOME` > `~/.deployfix/home.txt` > 默认；坏指针/注释指针回默认 | `home.txt` 里写 `# 注释` 必须被忽略 |

> **金标的一条通用经验**：参考实现的报错文案里常带**临时目录**（每次不同）→ regen 里必须把它
> 归一成 `<TMP>`，否则金标不可复现、守卫永远红（本轮踩到并修掉）。

**（c）子进程层（`testdata/golden/proc/`，12 个解码用例 + 10 个 run 用例）**

```bash
bash _scratch/ext4.sh python testdata/golden/proc/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/proc
```

覆盖 **v0.11.1 的真实故障**（中文 Windows 的 GBK 输出把 Web 请求打成 500）与 **v0.39.0 的闪窗现场**：

| 类别 | 判据 | 例子 |
|---|---|---|
| **解码** | 字节样本（hex 由 regen 从 `text+encoding` 或 `parts`/`hex` 派生并记进金标）→ 文本**完全相同** | GBK 中文、Big5、UTF-8 BOM、非法字节流、NUL/控制符、**UTF-8+GBK 混排**（整块解码 → 先成功的编码赢，实测会退到 Big5） |
| **运行** | `returncode` / `stdout` / `stderr` 相同；超时与 check 失败只比**归类** | GBK stdout/stderr、二进制垃圾、退出码、`input_text`、`cwd`、`env`、超时杀进程、`check=true` |
| **不变量** | `CREATE_NO_WINDOW = 0x08000000`、候选编码顺序逐字一致；**其它包不许裸 `os/exec`**（`exec_guard_test.go` 扫描，反证过会红） | 对应 Python 侧两条源码扫描守卫（`text=True` 必须带 `errors=`；起控制台工具必须带 `hidden_kwargs()`） |

> Go 侧三条实现细节（都靠金标钉住）：① x/text 的 GBK/Big5 解码器遇非法字节**吐 U+FFFD 而不报错**，
> 所以"这种编码成不成立"的判据是"无 error **且** 结果里没有 U+FFFD"；② 最终兜底按**每字节**一个
> U+FFFD（`strings.ToValidUTF8` 是每段一个，粒度不同会用文本差异暴露出来）；③ `cp936` 在 Go 侧
> 复用 GBK 码表（Python 的 cp936 是 GBK 超集，极少数边缘码位可能有差异 —— 目前金标没覆盖到）。

**（d）会话库（`testdata/golden/store/`，6 个操作序列 + 15 个耗时格式化用例）**

```bash
bash _scratch/ext4.sh python testdata/golden/store/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/store
```

三层判据（这是**第一个真正的双向数据文件**契约）：

| 层 | 判据 | 说明 |
|---|---|---|
| **结构** | 三张表（sessions/commands/patches）的**列元组**（cid/name/type/notnull/dflt/pk）+ **去掉空白后的 DDL token 序列**一致 | 含两步幂等迁移（`ALTER TABLE … ADD COLUMN tokens/diff`）—— 列**顺序**也要一致（Python 读 Go 写的库时按列名找，但 `SELECT *`/隐式 INSERT 会踩顺序） |
| **读回** | `get`/`list`/`commands`/`patches`/`facts` 的**规范化文本**一致（时间戳掩码成 `<TS>`，格式另由 `ts_regex` 钉住） | 覆盖 payload 摊平（facts+stack）、坏 JSON 容忍、`iteration`/`tokens` 的 NULL 语义、`list` 的 `created_at DESC` |
| **双向** | Go 写的库让**真 Python**（经 `internal/proc` 调 `readback.py`）读、Python 写的库（`make_py_db.py`）让 Go 读 —— 两侧读回包都必须等于金标那份 | 不用"冻结的二进制库文件"，而是**现场让参考实现写/读**，比快照更能证明兼容 |

> 时间戳是写盘时的 `now`（两侧必然不同）→ 金标把它掩码成 `<TS>`；但**格式**是合同：
> Python 是 `datetime.now(timezone.utc).isoformat(timespec="seconds")` → `2026-09-18T21:30:45+00:00`
> （**不是** RFC3339 的 `Z` 结尾），Go 侧用固定布局 `2006-01-02T15:04:05+00:00` 输出。

**（e）产物命名（`testdata/golden/artifacts/`，7 组共 55 个用例）**

```bash
bash _scratch/ext4.sh python testdata/golden/artifacts/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/artifacts
```

命名是**已经发出去的合同**（下载目录里靠它分辨版本/平台），所以这一层几乎全是纯函数 → 判据就是
**逐字相同**：

| 组 | 覆盖 |
|---|---|
| `arch`（7） | `AMD64`/`x64`/`aarch64` → `x86_64`/`arm64`；**未知架构原样返回**（不改写事实）；空白/大小写 |
| `platform`（7） | `Windows`/`Linux`/`Darwin`/`win32`/`linux2` → `windows`/`linux`/`macos`；未知系统原样拼 |
| `normalize`（11） | 老键（`darwin-x86_64`、`linux-aarch64`…）→ 新键；**没有 `-` 的键不做系统归一**（`darwin` 保持 `darwin`）；空串 → 空串 |
| `candidates`（6） | 查清单时的键顺序：新键在前 + 历史别名兜底（老客户端仍拿得到包） |
| `name`（12） | 三种 kind 的默认后缀、`v` 前缀剥离、`engine` 省略平台、老键归一、大小写容错，以及 4 个必须报错的输入（未知 kind / 缺版本 / 只有 `v` / client 缺平台） |
| `path`（6） | `<root>/dist/artifacts/<名>`、中间目录 `<root>/dist/build/<kind>[-<平台>]`、**已经是 `dist/artifacts` 时不叠层**、深 root |
| `find`（6） | 版本过滤（认 `v` 前缀）、倒序、**老布局 `dist/engine.zip` 回退**、未知 kind 用 `deployfix-*`、跳过目录 |

> **顺手修掉一笔已知债（D5）**：Python 的 `artifact_name(arch=…)` **从来没有用过**这个参数，
> 保留只会让调用方以为"传了就会写进名字"。Go 侧 `ArtifactName` **没有 arch 参数**，
> 名字形状也**不加 arch 段**（加了会破坏兼容）—— 由 `artifacts_test.go` 钉住段数防回归。

**（f）错误归一化与签名（`testdata/golden/errs/`，20 + 5 + 11 个用例）**

```bash
bash _scratch/ext4.sh python testdata/golden/errs/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/errs
```

为什么这层必须**逐字一致**：`sig_hash` 是知识库 `error_sigs` 表的**主键**（`~/.deployfix` 之外的
`~/deployfix-data/kb/kb.db`），也是"同一类错误只沉淀一次"的判据 —— Go 侧算出的哈希与 Python 不同，
就等于把用户已有的排障案例全丢了。

| 组 | 覆盖 |
|---|---|
| `normalize`（20） | ANSI 颜色、时间戳、UUID、hex、IP、版本号、POSIX/Windows/相对/UNC/中文路径、占位顺序、空白与空行折叠、中文相邻 token |
| `error_lines`（5） | 中英关键词、limit、**按字符**截到 300、无命中回空 |
| `signature`（11） | npm `ERESOLVE`、Python 异常类、docker `[exit=1]`、通用 `Error:` 前缀、`msg_head` ≤3 被丢弃、**`exit=0` 是假值**（哈希 = `sha1("")[:10]`）、纯文本指纹（token 集合 + 汉字 2 字被丢）、raw_text **按字符**截 500 |

> 这一层的第一版实现被金标抓出两个真错：`struct`/`structured` 打错（编译器抓的）与
> **路径正则的字符类拼错**（`[\p{L}\p{N}_].\- ]+` 这种"半成品字符类"导致 Windows/POSIX 路径一个都没占位）。

**（g）核心数据模型（`testdata/golden/models/`，3 个模型 + 10 个用例）**

```bash
bash _scratch/ext4.sh python testdata/golden/models/regen.py \
     --out-dir /mnt/d/.new_project/deployfix/testdata/golden/models
```

`ProjectProfile`/`HealthTarget`/`EnvFingerprint` 会被写进 `sessions.payload`（SQLite）并直接喂给界面 ——
**字段名即合同**，改一个键名老会话与前端就读到空值。三组判据：

| 组 | 判据 |
|---|---|
| `constants` | `DEPLOY_METHODS`/`STACK_PRIORITY`/`LOCAL_KINDS` **逐字且同序**（`STACK_PRIORITY` 决定主栈） |
| `fields` | 每个模型的**字段名与顺序**（Go 的 struct 声明序 == Python 的字段声明序）+ 非工厂默认值逐个对（工厂默认记 `<factory>`，其实际值由 dump 组覆盖） |
| `validate`（10） | 输入 JSON → `model_dump(mode="json")` 的**规范化文本 + 键序**；错误用例只要求"该报错就报错"（pydantic 的 `int_parsing`/`list_type` 错误码不进契约） |

覆盖：空实例要把**每个键**都写出来（None → `null`，不是省略）、`extra=ignore`（未知键被丢掉）、
嵌套 `health_targets`、`Path` 字段序列化成字符串、缺 `root` 报错、类型错误报错、三个 dict 默认空对象。

