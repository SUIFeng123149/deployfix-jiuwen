# 引擎运维与客户端集成（v1）

> 状态：**内容核对到 v0.56.174**（首次落地 v1）｜文档地图：[README.md](../README.md)
> **一句话：本地引擎（起/停/探活/落 `engine.json`）怎么运维，客户端壳怎么按顺序接上它。**
>
> **维护（改动时看这段）**：
> - 端口与超时六个常量的单一事实来源 = `src/internal/engine/engine.go`（`DefaultPort=8988` / `PortScanLast=8998` /
>   `ReadyIntervalS` / `ReadyTimeoutS` / `DefaultWaitS` / `DefaultStopTimeoutS`），改这里一处；
> - `engine.json` 的键与"`token` 落盘前被剔掉"也在同文件；安全模型见 `src/internal/httpapi`；
> - ⚠ 传输矩阵的判据是 `httpapi` 里的 `"transport": ["http+sse","stdio"]`，**别自己拼 `uvicorn`**（那是 Python 时代框架名，Go 侧落点是 `internal/engine`）；
> - ⚠ 全文行号会随重构漂移 ⇒ **按符号名搜**；§8 只有**前瞻性设计**（没有"协议版本比对"这段代码），别当现状断言；
> - 协议细节见 [protocol.md](protocol.md)；路线与阶段见 [client-roadmap.md](client-roadmap.md)。

## 1. 三个角色，一份代码

| 角色 | 命令 | 用途 |
|---|---|---|
| 引擎服务 | `deployfix engine start \| stop \| status` | 本机长期运行的执行体，客户端壳拉起它 |
| 引擎前台 | `deployfix engine serve <host> <port>` | 内部用（`start` 通过它拉起；调试时可手跑） |
| 远程 agent | `deployfix agent --stdio` | 目标机执行体，客户端经 SSH/管道驱动（P2 起为远程主路径） |

客户端壳**不要**自己拼端口、token、进程启动参数 —— 只用 `engine start/stop/status` 与 `/api/v1`
（原来这里写的是"别自己拼 `uvicorn`"，那是 Python 时代的框架；现行引擎是
`internal/engine` 起的 Go 进程）。

## 2. 生命周期

```
engine start                       engine status                engine stop
   │                                   │                            │
   ├─ 读 engine.json ─ 有 + pid 活 + /api/v1/health 200 ─→ 直接复用（幂等，不换 token）
   ├─ 清理陈旧文件（pid 已死的残留）
   ├─ 选端口：默认 8988，占用则 8989…8998 顺延（显式 --port 被占 → 明确报错）
   ├─ 生成新 token（32 hex → engine/token，0600）
   ├─ 拉起 `engine serve`（新会话，stdout/stderr → engine/engine.log）
   ├─ 轮询就绪直到 `/api/v1/health` 200 **且**当前 token 被接受（默认 30s，失败杀子进程并附日志尾部）
   └─ 写 engine/engine.json，打印 host/port/token 路径
```

要点（v0.56.75 复核：四条都在 `internal/engine/lifecycle.go` 的 `Start`/`Stop` 里逐行对得上，
常量在 `engine.go:65–88`）：
- **幂等**：重复 `start` 不会重启、不会换 token；客户端壳可以每次启动都无脑调一次。
- **token 轮换**：真正 start 时重新生成，旧 token 立即失效（防呆：卸载/重启后旧凭据自然作废）。
- **端口顺延**：避免"装了却起不来"；实际端口以 `engine.json` 为准，不要假设 8988。
- **stop 幂等**：先 SIGTERM 后 SIGKILL；清理 `engine.json`/`engine.pid`，**保留** `token` 与 `engine.log` 供排查。

> **可交互配图（架构图工作台）**：[图：本地引擎生命周期（状态图）](../.archify/lifecycle-engine-lifecycle-20261014-150000/engine-lifecycle.html)
> —— 上面那段 `engine start/stop` 的 standalone HTML 版本，含复用、旧实例占端口、启动超时三个出口与 SIGTERM→SIGKILL 收尾，支持暗色主题与逐条点选路径。

## 3. 文件布局（冻结）

```
$DEPLOYFIX_HOME/engine/
├── engine.json      # {"host","port","pid","started_at","version","home"}（version 取自构建版本，不是写死的常量）
├── token            # 0600，32 hex；请求头 X-DeployFix-Token
├── engine.log       # 引擎 stdout/stderr（append）
└── engine.pid       # 冗余 pid（engine.json 为准）
```

> 旧内容（写死 `"version":"0.13.0"` 的 engine.json 示例）已归档：[archive/engine-legacy.md](../archive/engine-legacy.md)。

`$DEPLOYFIX_HOME` 默认 `~/.deployfix`（Windows 客户端 P1 会把它指向 `%LOCALAPPDATA%\DeployFix`）。

## 4. 安全模型（P0 现状）

| 面 | 鉴权 | 说明 |
|---|---|---|
| `/api/v1/health` | **无** | 只返回 `{ok, version, protocol}`，供探活；不含任何环境信息 |
| `/api/v1/*` 其余 | **必须** `X-DeployFix-Token` | token 文件 0600；缺失或不匹配 → `401` + JSON-RPC 风格错误体 |
| 绑定地址 | 默认 `127.0.0.1` | 非本地绑定必须显式 `--host`，并要求 token |

> 旧内容（表里"/api/* 旧面……随后废弃"那一行，以及下面两段开发态例外与安全边界的 P0/P2 表述）已归档：[archive/engine-legacy.md](../archive/engine-legacy.md)。

**仍然成立的开发态事实**（v0.56.75 复核：`s.serve` 的中间件对 `/api/v1*` 里**路径不以 `/health`
结尾**的那些逐条比对 token，`expected == ""` 时**不锁**；`expected` 来自 `Deps.Token`，生产装配读的
就是 `engine/token`）：`engine/token` 文件不存在时（没跑过 `engine start`，例如手工
`deployfix web` 调 UI），v1 面**不启用**鉴权（`internal/httpapi/httpapi.go`：`Token` 为空 = 不锁）；
客户端壳应始终走 `engine start`（它会生成 token）。

## 5. 客户端集成顺序（壳的实现清单）

```text
1) engine start                  → 拿到 base_url / token
2) GET /api/v1/health            → 确认活着（无 token）
3) GET /api/v1/protocol          → 协议版本 + 方法表（判断是否需要升级壳或引擎）
4) GET /api/v1/capabilities      → 能力表（带 token）→ 据此渲染 UI（形态可用性、缺失引导）
5) 业务调用：session.start / 事件流 / approval.resolve（见 protocol.md）
6) engine stop（退出时；可选择"后台继续"而保留引擎）
```

**UI 分支铁律**：只按第 4 步的 capabilities 分支，**禁止**按"客户端所在 OS"分支。
例：Windows 客户端连到 Linux 目标时，systemd 相关功能应显示；连到 Windows 目标则不显示。

## 6. 传输矩阵

现在可用的两条通道（都是 v0.13.0 起就有、至今仍是现行实现）（v0.56.75 复核：
`internal/httpapi/httpapi.go:537` 的 capabilities 里 `"transport": ["http+sse", "stdio"]`；
stdio 侧见 `internal/agentstdio/constants.go` 的 `KnownMethods` 九条）：

| 传输 | 状态 | 用途 |
|---|---|---|
| HTTP + SSE（`/api/*` + `/api/v1/*`） | ✅ 已有 | 本机 UI、客户端壳、自动化 |
| stdio（NDJSON JSON-RPC） | ✅ 已有 | `ssh host 'deployfix agent --stdio'`（远程主路径） |

**没有的东西别当成"计划中"**：全树不存在"直连 TCP + TLS 的常驻 agent"，也没有 TLS 服务端
（`internal/**` 里 `tls` 只出现在 TTL 变量名、错误串匹配表与"禁止 import `crypto/tls`"的装配守卫里）。
远程走 SSH 通道，不是 TLS。

> 旧内容（把 stdio 标成"⏳ P2 主路径"、把 TLS 标成"⏳ P2"的那张表）已归档：[archive/engine-legacy.md](../archive/engine-legacy.md)。

## 7. 故障排查

| 现象 | 原因 | 处理 |
|---|---|---|
| `engine start` 超时 | 引擎进程起不来（依赖缺失/端口被防火墙拦/日志里有异常） | 看 `engine/engine.log` 尾部（错误信息已附带）；`engine serve` 前台跑一次看完整堆栈 |
| `engine start` 报「health 通了但当前 token 不被接受」 | 端口上挂着**旧实例**（陈旧进程/断电残留），engine.json 指向它 | 报错信息里已指明；`engine stop`（或 `pkill -f 'DeployFix engine serve'`）后重新 `start` |
| `engine start` 报端口被占 | 显式 `--port` 指定了被占端口 | 去掉 `--port`（自动顺延），或换端口 |
| `engine status` 说未运行但进程在 | engine.json 丢失/被删 | `engine stop` 清理后重新 `start`；必要时 `ps aux \| grep 'DeployFix engine serve'` 核对 |
| `/api/v1/capabilities` 401 | 客户端没带 token | 读 `engine/token`，加请求头 `X-DeployFix-Token` |
| 旧 UI 打不开 | 客户端连的是别的端口 | 端口可能顺延了：以 `engine.json` 的 `port` 为准 |
| 残留进程 | 硬杀/断电 | `deployfix gc --kill-stale`（会话级）或 `engine stop`；`ps aux \| grep 'DeployFix engine serve'` 核对 |

> **启动即校验 token**（v0.13.0 加固，**v0.56.75 复核仍成立**）：`start()` 不仅探 `/api/v1/health`，还会带当前 token 访问
> `/api/v1/protocol` —— 只有"活着 **且** 接受当前 token"才算就绪。这样客户端壳可以安全假设
> "`start()` 成功 ⇒ 立即可用"，不会在第一次业务请求时吃到莫名其妙的 401。

> v0.56.75 复核（`internal/cli/run.go` 的 `gc` 命令树 + `internal/cli/run_gc.go`：
> `--kill-stale` 是**会话级**的，不会杀引擎进程本身）：上表七行的处理动作逐条对得上；
> 两处进程匹配串按 Go 侧实况订正 —— 引擎前台是**同一份客户端二进制**带 `engine serve`
> 子命令跑起来的（发行包里名字是 `DeployFix` / `DeployFix.exe`，
> `internal/engine/lifecycle.go:17–24` 的 `selfCommand` 冻结态分支），
> 所以旧文里那条 Python 时代的 `grep 'engine import'` 已经匹配不到任何东西。

## 8. 版本与升级

> v0.56.75 复核：**这一节是前瞻性设计，不是现状** —— `/api/v1/protocol` 只回
> `{protocol, agent, capabilities}`（`internal/protocol/serialize.go:119–128`），
> 全树没有"客户端启动时比对协议版本并提示升级/降级"的那段代码。
> 下面三条按"目标行为"读，不要当成"已经这样了"。

- 协议版本独立于产品版本：`/api/v1/protocol` 返回 `protocol` 与方法表；
- 客户端**启动时**比对：引擎协议 < 客户端要求 → 提示"升级引擎"并给出 `engine stop && engine start`；
  引擎协议 > 客户端认识 → 提示"升级客户端"（不要硬连，避免半兼容状态）；
- 引擎与客户端**同机时由客户端壳负责升级**（P1）；远程时由客户端推送/提示（P2）。

## 9. 与 CLI 的关系

`deployfix <command>`（ask/up/diagnose/check/tools…）目前是**直连实现**，不经过引擎进程；
P1 起逐步改成"协议客户端"（同一套 `/api/v1` 调用），以便 CLI 也能操作远程目标。
在此之前，CLI 与引擎**共享同一份 `~/.deployfix` 数据**（会话库、KB、工具链），互不冲突。

> v0.56.75 复核：第一句**仍然成立** —— `internal/cli` 整包没有 HTTP 客户端
> （全包只出现 `api/v1` / `BaseURL()` 的**文案与适配器**：`internal/cli/engine.go:27–47`、
> `run_client.go:199–205`，"协议客户端"那一半在 Go CLI 里**还没开始**）。
> 命令树在 `internal/cli/tree.go` 里注册（**32 个顶层命令 + 8 个子命令组**，递归共 64 个节点；
> 现算：`src/internal/cli/testdata/command_tree.json` 的 `root.subs`）—— 与本文第 1 节的
> 四个引擎/agent 角色**并存**，互不冲突。
