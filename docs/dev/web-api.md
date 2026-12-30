# 界面服务端接口面（HTTP API）

> 状态：**内容核对到 v0.56.140**（首次落地 未标注）｜文档地图：[README.md](../README.md)
> **一句话：界面这一层的 HTTP 接口面（路由分组 / token 的两种传法 / 错误码 / SSE），与引擎协议不是一回事。**
>
> **维护（改动时看这段）**：
> - ⚠ **单一事实来源 = `src/internal/httpapi`**（路由全注册在 `httpapi.go` 的 `routes()`）；
> - ⚠ **守卫 = `src/internal/httpapi/docs_routes_test.go`**：加/删路由不改本文的表格**直接 fail** ⇒ 改路由必须同步改本文；
> - ⚠ SSE **不能设请求头**，所以允许 `?token=`；破坏性动作必须显式点名、密钥永不回显、新能力优先放 `/api/v1/*`；
> - 相关：[protocol.md](protocol.md)（引擎协议 v1，跟本文不是一回事）、[client-shell.md](../release/client-shell.md)（壳怎么开界面）、[settings.md](../use/settings.md)（设置页用哪几条）。

> **可交互配图（架构图工作台）**：[图：Web 请求生命周期（时序图）](../.archify/sequence-web-request-lifecycle-20261014-144500/web-request-lifecycle.html)
> —— 取界面 → 鉴权 → 路由分发 → 起会话 → SSE 流式回推 → 审批回推 → 响应收场，画成 standalone HTML，含安全通道与异步事件的区分。

## 0. 三句话

1. 界面与引擎**同进程**：引擎起的就是这个 `httpapi.Server`，界面是它 `go:embed` 进来的那一份
   （`src/internal/webstatic/static/index.html` —— **唯一界面源**，见 `D66`）；
   默认 `127.0.0.1:8988`（占用则在 8988..8998 内顺延，实际端口写在 `~/.deployfix/engine/engine.json`）。
2. 两代接口面并存：**`/api/v1/*`**（v0.13.0 起的"客户端/远程只依赖这一层"）与 **`/api/*`**（更早的会话/Agent 面，本机 UI 在用）。
3. **鉴权**：`/api/v1/*` 除 `/api/v1/health` 外都要 token；`/api/*` 保持无鉴权（仅本机回环）。

## 1. 鉴权与传输

| 项 | 事实 |
|---|---|
| token 来源 | `~/.deployfix/engine/token`（`internal/engine` 读；空/无文件 = 不校验） |
| 传法 | 请求头 `X-DeployFix-Token: <token>` **或** 查询串 `?token=<token>`（两者同权） |
| 为什么允许查询串 | 浏览器 `EventSource`（SSE）**不能设请求头** —— 只认头就等于"事件流永远 401"（v0.56.15 修） |
| 豁免 | `GET /api/v1/health`（供引擎管家探活：只回版本与协议版本） |
| token 会换（v0.56.136） | 引擎**每次 `start` 都重发** token，旧 token 立即失效；而界面地址里的 `?token=` 是导航那一刻写死的 ⇒ 引擎重启（换版 / 托盘退出再开 / 崩溃被拉起）后，已经开着的那一页每个 `/api/v1` 都 401。出口在客户端：托盘「打开界面」会比对新令牌，不一致就重新导航一次；界面把 401 显示成「页面令牌已失效（引擎重启过）」而不是裸错误（`DECISIONS` D87）。 |
| 失败形态 | `401` + `{"error": {"code": -32000, "message": "缺少或错误的 X-DeployFix-Token"}}` |
| 错误码 | 与引擎协议共用 `internal/protocol` 的错误码：`-32000 auth` / `-32001 not_found` / `-32002 state` / `-32003 unsupported_protocol` / `-32602 invalid_params` / `-32603 internal`；`data.kind` 给语义字符串，客户端**只按 `kind` 分支**即可 |
| 事件流（SSE） | `GET /api/sessions/{session_id}/events`、`GET /api/selfcheck/{job_id}/events`、`GET /api/v1/remote/sessions/{bridge_id}/events` —— `text/event-stream`，支持 `Last-Event-ID` 续看 |
| 404 兜底 | `s.mux.HandleFunc("/", s.notFound)` —— **一切未注册路径**都落到它（见 §6 的"没接线就不注册"） |

## 2. `/api/v1/*`（客户端与界面用的主面，**64 条路由里 42 条在这**）

### 2.1 健康 / 能力 / 协议 / 诊断

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| GET | `/api/v1/health` | **无鉴权**：版本 + 协议版本 | — |
| GET | `/api/v1/capabilities` | 能力表：**UI 分支的唯一依据**（禁止按客户端 OS 分支）；30s TTL 缓存 | `refresh=true` 强制重探 |
| GET | `/api/v1/protocol` | 协议/方法表元信息（客户端据此协商） | — |
| GET | `/api/v1/diagnostics` | 现算诊断信息（版本、平台、路径、容器后端…） | — |
| GET | `/api/v1/connections/capabilities` | 连接能力矩阵（各目标支持哪些动作） | — |

### 2.2 模型（LLM）与设置

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| GET | `/api/v1/llm` | LLM 配置现状（**永不回显完整 key**，只回掩码与来源） | — |
| POST | `/api/v1/llm/key` | 写入 LLM key（落 `config.toml`，自动备份） | body：`api_key`（必填，≥16 位、不含空格换行）、`provider` |
| GET | `/api/v1/llm/presets` | **预设表**（8 家 + 自定义；`internal/llm` 的 `presets.go` 是单一事实来源） | — |
| POST | `/api/v1/llm/models` | **联网取模型清单**（闸门后面）；空 body **合法**（回去问已配置的第一条 provider） | body：可选 `provider` |
| POST | `/api/v1/llm/verify` | 真发一次最简请求验证 key（= `deployfix doctor` 那一步） | body：`provider`（可选，指定就只测它） |
| GET | `/api/v1/settings` | 全部**可改**设置项：当前值 / 默认值 / 来源 / 生效范围（密钥只回掩码） | — |
| PATCH | `/api/v1/settings` | 改设置（与 `deployfix config set` 同一份 spec） | body：`spec` |

### 2.3 连接与远程

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| GET | `/api/v1/connections` | 目标清单（**不显示秘密**） | — |
| POST | `/api/v1/connections` | 新建目标 | body：`host` `user` `port` `name` `root` `auth` `password` `identity` `key_pem` `key_name` `key_passphrase` `proxy_jump` `python` `spec` |
| PATCH | `/api/v1/connections/{name}` | **编辑已有连接**（v0.56.43）：只改显式传的字段；改名连带搬凭据引用 | body：`new_name` `host` `port` `user` `root` `auth` `password` `keep_password` `identity` `keep_identity` `key_*` `proxy_jump` `tags` `enabled` |
| POST | `/api/v1/connections/{name}/probe` | 体检（真连一次） | — |
| DELETE | `/api/v1/connections/{name}` | 删除登记（凭据按 `auth` 形态清理） | — |
| GET | `/api/v1/remote/bundle` | 找可推送的**引擎分发包**（解析顺序含安装根 `engine.zip`） | — |
| POST | `/api/v1/remote/sessions` | 起一条远程部署会话（SSE 直播） | body：`connection` `location` `mission` `bundle` `bootstrap` `auto_deploy` `auto_allow_tier0` |
| GET | `/api/v1/remote/sessions/{bridge_id}/events` | 远程会话事件流（SSE，`Last-Event-ID` 续看） | — |
| POST | `/api/v1/remote/sessions/{bridge_id}/approve` | 审批（**走本地策略**，T3 永不自动放行） | body：`request_id` `allow` |
| POST | `/api/v1/remote/sessions/{bridge_id}/stop` | 停掉会话 | — |

### 2.4 部署后管理（「我的项目」）

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| GET | `/api/v1/deployed` | 已部署项目清单（登记表） | 每项含 `start_cmds`/`ports`/`env_patches`（v0.56.49 起：环境补丁 `[{key,value,source}]`，抽屉「环境补丁」那一行的数据源）与 **`conflicts`**（v0.56.52：端口冲突 —— `{port,kind,others[],holders[],message}`，`kind` = `registry`（另一个已登记项目也声明了该端口）/`process`（真被别的进程占着）/`both`；远程目标的端口不与本机串味）。`status.state` 除 `running`/`stopped`/`failed`/`unknown` 外，**v0.56.53 起还有 `conflict`**（端口被别的项目/进程占着 —— **不是本项目在跑**；界面据此显示「端口被占用」并让按钮保持「启动」）。列表页只做**登记重叠**比较（零子进程） |
| GET | `/api/v1/deployed/{item_id}` | 单项详情（含真实端口/URL/启动命令/日志位置/环境补丁） | v0.56.52 起同样带 `conflicts`（抽屉那行红字与「看谁占着端口」按钮的数据源） |
| POST | `/api/v1/deployed/{item_id}/{action}` | **真去操作**：`start` / `stop` / `down`（停干净）/ `restart` / `logs` / `status` / `blockers`（谁占着目录）/ `open`（文件管理器打开） | v0.56.53 起 `start` 可能返回 `{"ok": false, "blocked": "port_conflict", "conflicts": [...]}`：端口被**别的项目/进程**占着时**不启动**（说明里给三条出路）；本项目已经在跑时返回 `{"ok": true, "already_running": true}`（不重复起）。⚠ 注册顺序：`stop-holders` **必须排在 `{action}` 之前**（否则被通配吃掉，v0.56.43 实测）—— Go 的 `ServeMux` 按"最具体优先"选，但顺序照抄参考实现 |
| POST | `/api/v1/deployed/{item_id}/stop-holders` | 结束**用户确认过**的占用进程 | body：`targets: [{pid, cmdline}]`（命令行对不上**不杀**） |
| DELETE | `/api/v1/deployed/{item_id}` | 默认只摘登记（不动容器/文件） | `?purge=1` = 停干净 → 删工程目录 → 摘登记（破坏性必须显式点名） |

### 2.5 存储位置与系统交互

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| GET | `/api/v1/storage` | 列出所有落盘位置（现算大小 + 谁写的 + 能不能改） | — |
| POST | `/api/v1/storage/cleanup` | 清妙手可确认的临时残留（`_MEI*` / `deployfix-*`）；**不碰**第三方 | body：`dry_run` |
| POST | `/api/v1/storage/data-dir` | 查看/搬迁数据目录（失败一步不动） | body：`path` `move` `migrate` `dry_run` |
| POST | `/api/v1/pick-folder` | 弹**系统**目录选择器（界面「浏览…」） | body：`initial` `remote`（**真正的远程目标** → 如实拒绝；仓库地址不算远程，v0.56.46） |
| POST | `/api/v1/open-folder` | 用系统文件管理器打开**本机**目录 | body：`location` |
| GET | `/api/v1/jiuwen/status` | openJiuwen 运行时、模型、MCP、沙箱、记忆及最近工作流状态 | 无 |
| POST | `/api/v1/jiuwen/probe` | 只探测运行时依赖，不启动 Agent | 无 |
| POST | `/api/v1/jiuwen/start` | 启动一次四 Agent 工作流 | body：`project` `mission` `deploy_method` |
| GET | `/api/v1/jiuwen/events` | 四 Agent 工作流事件流（SSE，`?after=` 补发） | 无 |
| GET | `/api/v1/jiuwen/runs/{run_id}/status` | 按 run_id 查询当前四 Agent 工作流状态；run_id 不匹配回 404 | 无 |
| GET | `/api/v1/jiuwen/runs/{run_id}/events` | 按 run_id 读取四 Agent 工作流事件流（SSE，`?after=` 补发） | 无 |
| POST | `/api/v1/detect` | 现算一个本机目录的项目事实（形态/端口/依赖…） | body：`location`；回包即 `facts_of()`：`health_targets` 是 `服务标签:端口`（容器语义），**`endpoints`** 才是能打开的地址（v0.56.52：`[{label,port,url}]`，只给宿主侧端口 —— `expose:`/k8s/systemd 不给，拿不准宁可不给），另有 `warnings`（**刷新后的**接入期告警，项目就位后旧话会被撤掉） |

## 3. `/api/*`（更早的会话与 Agent 面，本机 UI 在用，**无鉴权**）

### 3.1 元信息与模板

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `/api/meta` | 引擎元信息（版本、平台、路径、能力摘要） |
| GET | `/api/templates` | 模板库（`src/internal/intake/templates/*.toml`） |
| GET | `/api/templates/{key}/preview` | 模板预览（生成前的文件清单/内容摘要） |

### 3.2 自然语言入口与自检

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| POST | `/api/ask` | 自然语言入口（Web 版 `deployfix ask`）：先问清楚再动手 | body（`AskBody`）：`project` `template` `params` `auto_deploy` 等。确认卡回包自带 `source_kind`（`git`/`path`，v0.56.46）与 `remote`（**恒为 `False`**：location 是 git URL **不等于**部署目标是另一台机器，它只是"代码从哪来"，会被克隆到**本机**目录；真正的远程部署走 `/api/v1/remote/*`）；**v0.56.49 起**回包还带 `reuse`（`internal/reuse` 的复用事实：`skip`/`env_patches`/`git`/`build`/`deps`/`advice`，确认卡文案里写清"这次是增量部署：可跳过 …"），确认后同一份报告进 `deploy_options["reuse"]` → 首条消息的复用段。**同一个仓库的已有克隆不再 409**（= 增量部署），异源目录仍 409 并点名"该目录当前是另一个仓库：…" |
| POST | `/api/selfcheck` | 部署前自检（同步跑完） | body（`SelfcheckBody`）：`location` `fix` |
| POST | `/api/selfcheck/start` | 自检（异步 job，配 SSE 看进度） | — |
| GET | `/api/selfcheck/{job_id}/events` | 自检进度流（SSE） | `Last-Event-ID` |

### 3.3 会话（Agent 主循环）

| 方法 | 路径 | 作用 | 关键参数 |
|---|---|---|---|
| POST | `/api/sessions` | 起一条会话（诊断或部署托底） | body（`CreateSession`）：`location` `mission`（`""`=诊断 / `bringup`=部署）/ `deploy_dir` / `port` / `deploy_mode` |
| GET | `/api/sessions` | 会话列表 | — ；每行除 `duration`/`running`/`waiting` 外，v0.56.184 起另带 `detail_days`（当前「完整对话保留期」，设置项 `history.detail_days`，默认 7）/ `detail`（这条会话还能不能打开完整对话）/ `detail_until`（到期时刻，过了保留期为空）。判据的起点是 `updated_at`（= 会话结束那一刻），服务端现算，前端不自己数天数 |
| GET | `/api/sessions/{session_id}` | 会话状态 | — |
| GET | `/api/sessions/{session_id}/events` | **事件流（SSE）**：状态机每一步、工具调用、日志 | `Last-Event-ID` |
| GET | `/api/sessions/{session_id}/pending` | 待确认的询问（审批 / 预算检查点 / **提问卡** `kind == "question"`，v0.56.190） | — |
| POST | `/api/sessions/{session_id}/approve` | 审批 / 预算检查点 / **提问卡**应答 | body（`ApproveBody`）：`req_id` `approved` `choice`（`continue`/`close`/`stop`）`selected`。**提问卡**（`kind == "question"`，v0.56.190）把用户写的那句话放在 `selected[0]`：`approved=true` + 有值 = 用户答了，`approved=false`（或超时）= 跳过，模型收到的是如实的「用户没有回答」 |
| POST | `/api/sessions/{session_id}/cancel` | 取消（落终态，可 resume） | — |
| POST | `/api/sessions/{session_id}/resume` | 续跑 | — |
| DELETE | `/api/sessions/{session_id}` | 删会话记录 | — |
| POST | `/api/sessions/gc` | 回收旧会话 | body（`GcBody`）：`keep`（默认 20）`max_age_days`（默认 14） |
| GET | `/api/sessions/{session_id}/transcript` | 会话转录（给"导出/复盘"用） | — |
| GET | `/api/sessions/{session_id}/tool-output/{index}` | 取某次工具调用的完整输出 | — |
| POST | `/api/sessions/{session_id}/attach` | **接入一个仓库组件**（「前后端分离两仓」那条，Go 版新增）：会话进行中追加组件 | body：`{location, role, deploy_dir, port}` —— `location` 必填（空 → **400**「location 不能为空」，与 `POST /api/sessions` 同一条口径）；`role` 可缺（认不出的角色原样保留）；`deploy_dir`/`port` 走与建会话同一套 normalize |
| GET | `/api/sessions/{session_id}/components` | **读组件清单**（一次会话恰好两个组件：`role`/`location`/`root`/`port`/`deploy_dir`） | — |
| GET | `/api/v1/sessions/{session_id}/rollback/preview` | **回滚预览（只读）**：交回「会恢复/删除哪些文件、服务那一侧会做什么、现在能不能跑」。界面先拿它渲染确认清单，用户点「确认回滚」才走下面那条 POST。**闸门关着照样能看**（`gate.open=false` 只说明现在点确认跑不了） | 无 body；404 / 409（还在跑）/ 400（没有项目根）与 POST 同口径；`files[].action` = `restore` / `delete`，`service.kind` = `compose`/`local`/`dockerfile`/`systemd`/`k8s`/`none` |
| GET | `/api/v1/sessions/{session_id}/rollback/check` | **重新核验（只读）**：`probe` 再算一遍并交回（`{session_id, ok, project_root, deploy_method, probe}`）。回滚卡片上的核验是**回滚那一刻**的快照；用户按提示停掉残留容器/占端口的程序之后，点「重新核验」就调这条 —— 不必再回滚一次（那是破坏性动作）。只连回环、不走子进程，闸门关着也能调；没有 `confirm`。老会话无 `health_targets` 回落 `health_ports`，两者都没有 ⇒ `probe.ran=false` 并说明原因。<br>`probe` 的措辞还看 `facts.health_baseline`（v0.56.135：会话收尾时每个目标端口通不通）：部署时通、现在不通 ⇒「被回滚停掉」；部署时就不通 ⇒「**不是回滚造成的**」；没有基线的老会话只写「没有应答」，**不归因**。 |
| POST | `/api/v1/sessions/{session_id}/rollback` | **回滚这次会话改过的文件**（Go 版新增，2026-10-23）：恢复快照 + 按部署方式下线，返回过程行，**并带回一次只读核验的结论**（v0.56.129：`check:{ran,ok,lines,reason}` —— `compose` 数还在跑的容器、`local` 数残留 pid 记录；`ran=false` 表示这一档没有可自动核验的服务面或闸门关着，**不是**“没问题”；v0.56.132 又加了 `probe:{ran,ok,lines,reason,ports}` —— 从会话行读 `facts.health_ports`，**回环探测**这些端口：回滚后连不上才是正常的，连得上就是「可能没停干净，也可能是别的程序占了这个端口」，`ran=false` 表示这次会话没留下端口记录（旧版本会话）；v0.56.140 再往前一步 —— **动手之前先照一张相** `before:{ran,ok,serving,listening,lines,reason,ports}`：回滚会把服务停掉，事后再问只能问出必然结论，所以「当时到底能不能用」必须在 `Perform` 之前就记下来。`serving`（这套服务真的在应答）与 `listening`（只是有人在听）分开计数 —— 有人在听不许冒充服务在跑；`before` 只是补充，**不改 `ok`、也不改回滚结论**）。⚠ 它在 **`/api/v1`**（破坏性动作必须带 token），而上面那一族的 `/api/*` 无鉴权 | body：`{"confirm": true}` —— **不给就 400**（说清后果，连回滚都不进）；404「会话不存在：…」/ 409「会话还在跑…」或闸门关着 / 400「没有项目根…」。**核验失败不改结论**：回滚已经做完，`check` 只降级成一行说明（`reason`），HTTP 仍是 200 |

## 4. 静态页面

| 方法 | 路径 | 作用 |
|---|---|---|
| GET | `/{$}` | 界面本体（`webstatic` 里 `go:embed` 的单文件 `index.html`；壳用 `?token=` 打开）。⚠ 模式是 **`/{$}`**（只匹配根路径本身），其余一切路径落到兜底 404 |

## 5. 加/改接口时的规矩

1. **改完本文**（`docs/dev/web-api.md`）—— 否则 `src/internal/httpapi/docs_routes_test.go` fail（这是故意的）；
2. **`/api/v1/*` 的路由要么有鉴权、要么显式豁免**（豁免只在 v1 鉴权中间件里写，别在路由里另开洞）；
3. **破坏性动作必须显式点名**（例：`?purge=1`、`stop-holders` 要带 `cmdline` 核对）；
4. **密钥永不回显**（只回掩码与来源）；
5. 界面加新能力时，**优先放进 `/api/v1/*`**（`/api/*` 是历史面，只做兼容）；
6. ⚠ **具体路径必须注册在 `{action}` 这类通配路由之前**（顺序照抄既有写法，别"整理"）。

## 6. 路由是"按接线注册"的（⚠ 读路由表前先懂这条）

`Server.routes()` 里**几乎每条路由都包在 `if s.deps.XXX != nil` 里**：
**钩子没接，路由就根本不注册 → 404**（不会出现"能调但里面是空实现"的半成品）。

- 每条路由都要在 `internal/web` 装配时接上对应的 dep 才有；
- "哪些端点是**只有钩子存在才注册**的"这份账本在
  `src/internal/httpapi/wiring_test.go` 的 `nilHookRoutes` + `TestNilHooksDoNotRegisterRoutes`
  —— **加一个"可选"端点要同时登记到那张表**；
- 三条 `{item_id}` 路由**必须**在那张表里（v0.56.43 的实测教训）；
- 兜底 `s.mux.HandleFunc("/", s.notFound)` **永远注册**，所以"未接线"表现为 **404 而不是 500**。
