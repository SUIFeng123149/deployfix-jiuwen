# DeployFix 引擎协议 v1（冻结）

> 状态：**内容核对到 v0.56.174**（首次落地 v1）｜文档地图：[README.md](../README.md)
> **一句话：引擎协议 v1 的可实施展开 —— 帧格式、握手、方法表、事件、错误码、鉴权与传输矩阵、版本协商。**
>
> **维护（改动时看这段）**：
> - ⚠ **v1 内只增不改**：已有方法的 params/result 字段语义不得变更；破坏性变更必须升 `PROTOCOL_VERSION`，并让旧客户端收到可读升级提示（见 §7）；
> - 实现落点：纯消息层 `src/internal/protocol/protocol.go`，stdio 服务端 `src/internal/agentstdio/agent.go`；判据常量（`ProtocolVersion` / `MaxLineBytes` / `ErrOversize` / `KnownMethods`）都在 Go 侧，**以代码为准**；
> - 回归：`src/internal/protocol/golden_test.go`、`src/internal/agentstdio/agentstdio_test.go` + 金标域 `src/testdata/golden/protocol`、`src/testdata/golden/agentstdio`；
> - 示例里的版本号取**发布当时的值**，别当常量抄；§8 那 13 KB 逐帧实录已归档：[archive/protocol-legacy.md](../archive/protocol-legacy.md)。

> **可交互配图（架构图工作台）**：[图：引擎协议握手与调用链（时序图）](../.archify/sequence-engine-protocol-20261014-144500/engine-protocol.html)
> —— 客户端壳 ↔ 引擎的握手、HTTP 鉴权、会话生命周期与异常收场画成 standalone HTML，含异步事件与安全通道的区分。

---

## 1. 帧格式

- **NDJSON**：一帧一行，`\n` 结尾，UTF-8 编码，**不转义非 ASCII**（中文/emoji 原样可读）。
- 每帧是一个 JSON 对象，必须含 `"jsonrpc": "2.0"`。
- 三种帧：

| 种类 | 形状 | 说明 |
|---|---|---|
| 请求 | `{"jsonrpc":"2.0","id":<int|str>,"method":"...","params":{...}}` | 客户端 → 引擎 |
| 响应 | `{"jsonrpc":"2.0","id":<同请求>,"result":{...}}` | 引擎 → 客户端 |
| 错误 | `{"jsonrpc":"2.0","id":<同请求或 null>,"error":{"code":..,"message":..,"data":{..}}}` | 引擎 → 客户端 |
| 通知 | `{"jsonrpc":"2.0","method":"event"\|"approval.request","params":{...}}` | 引擎 → 客户端，**无 `id`**，不期待响应 |

规则与边界（都已在实现里落地）：

- **一帧一行是硬不变量**：`dumps` 会校验帧内不含裸 `\n`/`\r`/`U+2028`/`U+2029`/NUL，
  违者抛错而不是往流里写半帧。
- **空行是合法填充**（管道/编辑器常见），读入时跳过；**EOF = 流正常结束**（agent 退出码 0）。
- **半帧是错误**：一行没有以 `\n` 结束（对端写一半就断了、或该行超过 8 MiB）→ 引擎报
  `-32700`，不会静默截断（截断片段可能仍是合法 JSON，会被误当成完整请求）。
- **单帧上限 8 MiB**（`MAX_LINE_BYTES`）。超限即协议错误：长输出（命令日志）走文件 +
  索引引用（`payload.tool_index` → `GET /api/sessions/{id}/tool-output/{i}`），不进事件帧。
- **stdout 只放协议帧**：agent 的一切诊断信息走 **stderr**。父进程若把 stderr 也接进
  解析器，会看到非 JSON 行 —— 这是设计如此，不是 bug。
- 客户端**只按自己的 `id` 匹配响应**，把无 `id` 的帧一律当通知。会话内事件 `seq` 与服务端
  响应的 `id` 取值空间可能重叠（见 §4 注），不要用 `id` 去索引事件。
- 参数缺失/类型不符 → `-32602`；未知方法 → `-32601`；处理异常 → `-32603`，且异常永远
  不会冒到进程外（agent 不会因为一帧畸形就退出）。

## 2. 传输与鉴权矩阵

同一批消息体在两条通道上复用：

| 通道 | 端点 | 鉴权 | 事件推送 | 适用 |
|---|---|---|---|---|
| **stdio** | `deployfix agent --stdio`（stdin/stdout 管道） | 隐式：只有能起进程/能 SSH 登录的人才有管道 | 无 `id` 通知（`event` / `approval.request`） | 本机客户端壳、P2 远程 `ssh host 'deployfix agent --stdio'` |
| **HTTP** | `GET /api/v1/health`、`GET /api/v1/protocol`、`GET /api/v1/capabilities`；会话面是 `POST /api/sessions`、`GET /api/sessions/{id}/events` | `X-DeployFix-Token` **或** `?token=`（`$DEPLOYFIX_HOME/engine/token`，0600，每次 `start` 重新生成） | SSE `/api/sessions/{id}/events`（带 `Last-Event-ID` 续传） | 本机 Web/多客户端、需要浏览器/无 SSH 的场景 |

> v0.56.75 复核（**这一行被推翻并就地订正**）：旧文写的是 `POST /api/v1/rpc` ——
> 全树**没有这个路由**（`internal/httpapi/httpapi.go:329–498` 的注册表里没有它，`grep '/rpc'`
> 零命中；HTTP 面不是 JSON-RPC 端点，JSON-RPC 帧只走 stdio）。本机 HTTP 面的实况是：
> 能力/协议用 `GET`、会话用 `POST /api/sessions`（+ `/{id}/cancel|resume|approve`）、
> 自检用 `POST /api/selfcheck*`，事件走 SSE。
> 另一处订正：**`?token=` 与请求头同权**（`httpapi.go:505–521`：先读头，头为空再读查询串 ——
> 浏览器 `EventSource` 不能设请求头，所以这是有意设计）。

- **默认只绑 `127.0.0.1`**；非本地绑定必须显式 `--host` 且强制要求 token。
- HTTP 请求体 = 一帧（同一 JSON 对象），响应体 = 一帧；SSE 的 `data:` 行也是同一批
  消息体的 JSON。
  > v0.56.75 复核：后半句（"HTTP 请求体/响应体就是一帧"）**只在 stdio 侧成立** ——
  > HTTP 面各端点收发的是各自的载荷（capabilities 表、会话载荷…），不是通用 JSON-RPC 帧。
- stdio 通道下 `id` 由客户端生成；服务端不假设连续性（可用时间戳/自增整数）。
- **审批的两种表达**（roadmap §2.3 冻结的二选一）：
  - stdio：`approval.request` **通知**（带 `request_id`），客户端用 `approval.resolve`
    **请求**回传 —— 请求/响应语义更适合单管道双向通信；
  - HTTP/SSE：保留 `event(type="approval_request")` + `POST /api/sessions/{id}/approve`
    （兼容现状，浏览器刷新即重连 SSE）。

## 3. 握手

```json
→ {"jsonrpc":"2.0","id":1,"method":"hello","params":{"protocol":1,"client":"deployfix-cli/0.56.75"}}
← {"jsonrpc":"2.0","id":1,"result":{"protocol":1,
                                    "agent":{"name":"agent","version":"0.56.75","pid":123},
                                    "capabilities":{ ... 见 §5 ... }}}
```

> v0.56.75 复核：形状逐条与 `internal/agentstdio/agent.go:410` 的 `methodHello` +
> `protocol.EnvReport`（`internal/protocol/serialize.go:121–128`）一致，只有示例里的版本号
> 是当时的取值（`0.13.0`），已按当前构建版本订正。`agent.name` 是写死的 `"agent"`
> （`agent.go:738–744`），`agent.pid` 取注入的 `PID()`。

- `params.protocol` 是客户端支持的协议版本（整数）。缺省时按"只问能力"处理（等价
  `capabilities`），响应里仍回 `protocol`，由客户端自行比对。
- 兼容性判定（`check_protocol`）：
  - `1 <= client_protocol <= PROTOCOL_VERSION` → 通过（低版本客户端由能力表降级适配）；
  - `client_protocol > PROTOCOL_VERSION`、`< 1`、非整数（含 `true`）→ 不通过。
- 不通过时的响应（客户端据此提示"升级/降级"）：

```json
← {"jsonrpc":"2.0","id":1,"error":{"code":-32003,
      "message":"协议版本不兼容：对端 protocol=2，本机支持 1（请升级或降级到 protocol 1）",
      "data":{"kind":"protocol","required":2,"supported":1,
              "hint":"请升级或降级客户端后重连"}}}
```

- `params.client` 只作排查用：引擎会把它记进 `capabilities.client`，**不影响**任何行为判定。
- 握手之后，服务端**不要求**客户端先发一次 `capabilities`：`hello` 的 result 已含全套能力表。

## 4. 方法表（v1 冻结集）

| method | params | result | 备注 |
|---|---|---|---|
| `hello` | `{protocol, client?}` | `{protocol, agent:{name,version,pid}, capabilities}` | 握手；版本不兼容 → `-32003` |
| `capabilities` | `{}` | `capabilities`（§5） | 每次调用实时取（不缓存旧值，能力可能因装完 docker 而变） |
| `ping` | `{}` | `{pong:true, ts}` | `ts` 为 epoch 秒（float）；无副作用，可做守护心跳 |
| `session.start` | `{location?, text?, mission?, auto_deploy?}` | `{session_id, intent, location, mission}` | 起会话并**立即**开始推事件（§6）；`text` 走意图判定 |
| `session.stop` | `{session_id}` | `{stopped:true}` 或 `{stopped:false,note}` | 取消会话：置取消标志 + 释放挂起审批 |
| `session.list` | `{limit?}` | `{sessions:[{id,state,created_at,summary,project_root}], limit, count}` | `limit` 缺省 20，夹在 1..200 |
| `session.replay` | `{session_id, since_seq?}` | `{events:[{seq,type,payload}], since_seq, buffered?}` 或 `{events:[], note}` | 断线重连补发（§6） |
| `approval.resolve` | `{session_id, request_id, allow}` | `{resolved:true/false, note?}` | 与 Web 的 `resolve_approval` 同一套语义 |
| `selfcheck` | `{location?, fix?}` | 自检报告（同 `POST /api/selfcheck`） | `fix` 缺省 `true`（能自动修就修）；带 `location` 时附加 `project{root,stack,deploy_method}` |

`session.start` 细节：

- `location`：项目路径或 git URL。URL 后跟的中文说明会被切掉
  （`https://github.com/a/b 帮我部署` → `https://github.com/a/b`）。
- `text`：自然语言。**没有 `location` 时**才用它判定意图与路径（与 `web/app.py::ask`
  同一套 `classify_intent`；LLM 不可用时规则兜底，入口永不阻塞）。判定出的 `intent`
  原样回给客户端（`deploy|preflight|debug|""`）。
- `mission`：`""`（诊断）或 `"bringup"`（部署托底）。`mission` 为空且 `auto_deploy=true`
  时折算成 `"bringup"`；两者都缺省 → 诊断。
- 会话执行 = Web 的 `SessionWorker`（线程 + 事件队列 + 阻塞审批桥 + 取消/超时），
  **同一条代码路径**，不是重写。
- `template` / `params`（工程脚手架）**不在 agent 里**：越界写用户目录属 Web/CLI 入口职责。
  传了会得到 `-32602` 与明确说明，而不是被静默忽略。
- 同步性：`location` 不存在这类错误发生在 worker 线程内，表现为随后的
  `event(type="session_done", payload.state="ERROR")`，**不是** `session.start` 的同步错误 ——
  与 Web 行为一致（HTTP 也先返回 `session_id`）。

## 5. 事件与通知

```json
{"jsonrpc":"2.0","method":"event","params":{"session_id":"s1234","seq":7,
                                            "type":"tool_call","payload":{...}}}
{"jsonrpc":"2.0","method":"approval.request","params":{"session_id":"s1234","request_id":"a1",
                                            "tier":1,"kind":"command","detail":"docker compose up",
                                            "danger":false,"payload":{...}}}
```

- `seq` **会话内单调递增，从 1 开始**，与 `session.replay(since_seq)` 同一编号空间。
  > 实现注：stdio agent 直接复用 `SessionWorker` 的 `seq`（SSE 的 `Last-Event-ID` 续传用的
  > 就是它），以保证 `event.seq` 与 `replay` 的 `since_seq` 不会错位。副作用是：同一会话内
  > 若干方法响应的 `id` 可能与事件 `seq` 取到相同整数 —— 客户端必须只按自己的 `id` 匹配响应。
- 常见 `type`（引擎既有事件，客户端按需分支；未知 `type` 必须**忽略而不是报错**，
  这是 v1 允许的向前兼容空间）：
  `project_ready`、`state_changed`、`tool_call`、`log`、`approval_request`、
  `approval_result`、`selfcheck_report`、`session_cancelled`、`session_done`、`internal_error`。
- `session_done` 的 `payload` 是会话结果 `{state, summary, iterations, tool_calls}`；
  `iterations` 的单位**只有一个**：已执行的工具调用轮次（与 `max_iterations` 的计费口径一致；
  v0.56.110 起转人工路径也用它 —— 改前那条路报的是 assistant 消息条数，两个数不可比）；
  收到它表示该会话不再有新事件（事件泵随即退出）。`state` 取值来自引擎状态机：
  `SUCCESS`（部署/诊断成功）、`ESCALATE`（需人工介入）、`HARVEST`（成功并已沉淀案例）、
  `BLOCKED`（部署前自检阻断）、`CANCELLED`（被 `session.stop` 取消）、
  `ERROR`（内部错误终止）；中间态（`INTAKE`/`DIAGNOSE`/`PLAN`/`EXECUTE`/`OBSERVE`/`VERIFY`）
  只出现在 `state_changed` 事件里。
- `approval.request` 的 `request_id` 取自引擎内部 `req_id`；`allow` 必须是布尔值。
  审批有**超时/取消**两条竞态路径：`approval.resolve` 返回 `{"resolved": false}` 是正常结果
  （过期/未知/会话已结束），客户端丢弃弹窗即可，不必重试。
- 客户端断线重连：记住最后收到的 `seq` → `session.replay(session_id, since_seq=最后seq)` 补齐。
  > v0.56.75 复核：`session.replay` 的 `since_seq` 非整数 → `-32602`（`limit` 同理，
  > `internal/agentstdio/agent.go:574–586`：缺省 20、夹在 `1..200`）。
- **`session.replay` 的边界（重要）**：补发数据来自 **agent 进程内存**（每会话尾部
  2000 条）。agent 重启、会话由别的进程/HTTP 侧创建、或断线太久超出缓冲时，返回
  `{"events":[], "since_seq":N, "note":"..."}` —— **不报错**。此时应退回 HTTP 侧
  `GET /api/sessions/{id}/transcript` 做历史回放。P0 不做落盘事件流。

## 6. 错误码

| code | 名称 | kind | 何时出现 |
|---|---|---|---|
| `-32700` | parse error | `protocol` | 帧不是合法 JSON / 非对象 / 超长 / 无换行结尾 |
| `-32600` | invalid request | `protocol` | 缺 `method` 或不是字符串 |
| `-32601` | method not found | `protocol` | 未知方法（message 里列出 v1 支持集） |
| `-32602` | invalid params | `protocol` | 参数缺失/类型不符（`allow` 非布尔、`limit` 非整数…） |
| `-32603` | internal error | `internal` | 引擎内部异常（**绝不冒到进程外**） |
| `-32000` | auth | `auth` | 鉴权失败（HTTP token 缺失/错误；stdio 一般用不到） |
| `-32001` | not found | `not_found` | 会话/请求 id 不存在 |
| `-32002` | state | `state` | 状态不允许（并发会话超上限等） |
| `-32003` | unsupported protocol | `protocol` | 版本不兼容（`hello`） |

- 执行类错误（`-32000..-32099`）的 `error.data` 一定带 `kind`（`auth|not_found|state|internal`），
  客户端**建议只看 `kind` 分支**，不硬编码数字。
- 标准码（`-32700..-32600`）的 `kind` 统一为 `protocol`。
- 通知（无 `id`）出错时**不回错误帧**（JSON-RPC 2.0 语义）：否则 `id:null` 的错误帧会被
  客户端误认成"某个请求的响应"。诊断信息只进 stderr。

## 7. 版本协商与升级提示

1. 客户端先看 `/api/v1/health` 或 `hello` 的 `result.protocol`；`capabilities.protocol` 同值。
2. 客户端本地协议版本 > 引擎 → **升级引擎**（或按用户意愿继续用降级能力表）。
3. 客户端本地协议版本 < 引擎 → 引擎仍接受（`1..N` 全兼容），但客户端应提示
   "有新能力可用（如 compose 形态、SSE 重连）"。
4. 引擎返回 `-32003` → 一句话提示用户：`required` / `supported` 两个字段可直接拼出
   "请把客户端升到 X / 降到 Y"。
5. `capabilities.capabilities_missing[]` 是**功能级**降级提示（severity + actions），
   UI 应优先展示它（比"版本号不匹配"更贴近用户要做什么）。

## 8. 逐帧实录

> 旧内容（v0.13.0 的逐帧实录 —— 握手/能力表里写死的 `0.12.0`、`deployfix-cli/0.13.0`、
> `kb.cases: 292`、`container.version: 29.7.2` 等当时的真实取值）已归档：[archive/protocol-legacy.md](../archive/protocol-legacy.md)。
> 需要一份**现在**的实录：`deployfix agent --stdio` 起一条，按 §3 的握手与 §4 的方法表对帧即可。

## 9. P0 不做（明确边界）

- 不做事件落盘（`session.replay` 只覆盖进程内缓冲；历史回放走 HTTP transcript）；
- 不做 stdio 通道的 token 鉴权（能拿到管道的人已经能执行命令，再叠 token 只是形式）；
- 不做方法级权限分级（审批闸门在引擎内部的 `ToolContext.request_approval`，与 Web 同源）；
- 不做流式 LLM 增量转发（stdio 客户端拿到的是聚合后的 `tool_call`/`log`/`state_changed` 事件）。
  > v0.56.75 复核（**后半句就地订正**）：旧文写"`llm_stream` 只在 Web/SSE 侧" ——
  > 实际上 `llm_stream` 全树**只有一处**：能力表里那个写死的 `true`
  > （`internal/httpapi/httpapi.go:738`，与 Python 侧 `src/deployfix/web/app.py:2095` 同形），
  > 那是**声明**不是实现；`internal/web/**` 里没有任何流式增量转发代码。
  > "stdio 客户端拿到聚合事件"这一半成立。
