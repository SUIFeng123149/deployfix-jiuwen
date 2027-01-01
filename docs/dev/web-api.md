# DeployFix Web API

DeployFix 引擎在本机提供 HTTP + SSE 接口。当前实现同时保留两代接口面：`/api/v1/*` 是客户端与界面使用的主接口，`/api/*` 是更早的会话 / Agent 接口。路由与响应以 `src/internal/httpapi` 的生产代码为准。

## 鉴权与传输

| 项目 | 说明 |
|---|---|
| 服务地址 | 默认 `127.0.0.1:8988`；端口占用时在 `8988`–`8998` 内顺延。实际 host / port / pid / version / home 写在 `~/.deployfix/engine/engine.json`，其中不含 token。 |
| token 来源 | `~/.deployfix/engine/token`。token 为空或文件不存在时不校验。 |
| 传法 | 请求头 `X-DeployFix-Token: <token>`，或查询参数 `?token=<token>`。SSE 的 `EventSource` 不能自定义请求头，因此事件流使用查询参数。 |
| 鉴权范围 | 路径以 `/api/v1` 开头且不以 `/health` 结尾的请求都要 token（`GET /api/v1/health` 为探活豁免）；`/api/*` 是仅限本机回环使用的旧接口，不鉴权。 |
| 鉴权失败 | HTTP 401，`{"error":{"code":-32000,"message":"缺少或错误的 X-DeployFix-Token"}}`。 |
| 错误码 | 当前实际使用的主要是 `-32000`（鉴权）、`-32602`（参数 / 业务请求错误）、`-32603`（内部错误）。 |

错误响应不是统一形状，客户端不能假设所有错误都带 `error.code` 或 `data.kind`：

1. 多数 `/api/v1` 内部错误：`{"error":{"code":-32603,"message":"..."}}`。
2. FastAPI 风格请求校验错误（HTTP 422）：`{"detail":[{"input":...,"loc":["body","location"],"msg":"...","type":"..."}]}`。
3. 连接、部署项目、远程会话等业务错误（HTTP 400 / 404 / 409）：`{"message":"..."}` 或 `{"error":{"code":-32602,"message":"..."}}`，按具体接口。
4. 会话、回滚、模板等业务错误：`{"detail":"..."}`。
5. 未匹配路由兜底：HTTP 404，`{"detail":"Not Found"}`。

SSE 响应类型为 `text/event-stream`。普通帧格式如下；心跳约每 10 秒一次，内容为 `data: {"type":"_hb","seq":0}`，没有 `id:` 行：

```text
id: 1
data: {"seq":1,"type":"...","payload":{...}}

```

不同事件流的续看方式不同：会话与自检事件流使用 `Last-Event-ID`；openJiuwen 与远程会话事件流使用 `?after=<seq>`。具体见各接口。

## `/api/v1/*`（客户端与界面的主接口，**64 条路由里 42 条在这**）

### 健康、能力、协议与诊断

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/health` | 无鉴权探活 | 返回 `ok`、`version`、`protocol`。 |
| GET | `/api/v1/capabilities` | 本机能力表，默认缓存 30 秒 | 查询参数 `refresh=true` 强制重探。返回 `protocol`、`engine`、`host`、`container`、`container_env`、`forms`、`services`、`toolchains`、`llm`、`kb`、`generated_at`、`cache_ttl_s`、`from_cache`、`capabilities_missing`。相关闸门：`DEPLOYFIX_CAPS_ALLOW_CONTAINER`、`DEPLOYFIX_CAPS_ALLOW_LOCAL_HTTP`。 |
| GET | `/api/v1/protocol` | 协议与传输元信息 | 返回 `protocol`、`transport`（`http+sse`、`stdio`）、`methods`、`engine`（`version`、`pid`）。 |
| GET | `/api/v1/diagnostics` | 生成诊断包 | 查询参数 `selfcheck` 默认 `false`、`sessions` 默认 `20`、`anonymize` 默认 `false`。返回 `meta`、`missing`、`files`；包含脱敏配置、引擎信息、日志、会话摘要等，不应泄露 API key 或 token。 |
| GET | `/api/v1/connections/capabilities` | 本地与远程目标的能力矩阵 | 查询参数 `local` 默认 `true`、`timeout` 默认 `30`、可重复传 `name`。返回 `names`、`dimensions`、`by_remote`、`errors`；维度包括 `os`、`python`、`container`、`compose`、`systemd`、`k8s`、`toolchain`、`kb`。 |

### 模型（LLM）与设置

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/llm` | LLM 配置现状 | 永不回显完整 key。返回 `configured`、`provider`、`key_source`、`config_path`、`providers`（每项含 `name`、`model`、`base_url`、`has_key`、`kind`、`key_hint`）、`env_var`、`hint` 等。 |
| POST | `/api/v1/llm/key` | 保存 LLM key | body：`api_key` 必填，去空白后至少 16 个字符，不得含空格、制表符或换行；`provider` 可选。写入 `config.toml`，必要时生成备份。响应包含 `saved`、`saved_to`、`note`，密钥不回显完整值。 |
| GET | `/api/v1/llm/presets` | 供应商预设表 | 返回 `presets` 与 `default`（默认 `deepseek`）。预设数据源为 `internal/llm`。 |
| POST | `/api/v1/llm/models` | 联网获取模型清单 | body 可省略或为空对象；可选字符串字段 `provider`、`base_url`、`api_key`，字段类型错误返回 422。网络闸门关闭、供应商未单独配置 key 或缺少接口地址时，可能仍是 HTTP 200，但 `ok:false`、`gate_closed:true` 或 `models:[]`。 |
| POST | `/api/v1/llm/verify` | 真实请求验证模型连接 | body 可选 `provider`；省略或空字符串表示检查全部 provider。指定不存在的 provider 时当前实现会回落到全部 provider，不是 404。返回 `ok`、`provider`、`model`、`ms`、`detail`、`results`，`detail` 中的密钥会掩码。 |
| GET | `/api/v1/settings` | 读取全部可改设置项 | 返回分组与每项的当前值、默认值、来源、生效范围等，并带 `version`；密钥只回掩码。 |
| PATCH | `/api/v1/settings` | 修改设置项 | body 必须是 `{"items":[{"path":"client.close_action","value":"exit"}]}`。空 `items`、未知路径或非法值返回 400 与 `error.code=-32602`。成功返回最新设置快照，并附带 `result` 与 `version`。 |

`PATCH /api/v1/settings` 请求体示例：

```json
{"items":[{"path":"client.close_action","value":"exit"}]}
```

### 连接与远程

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/connections` | 目标连接清单 | 返回 `{"connections":[...]}`，不显示秘密。 |
| POST | `/api/v1/connections` | 新建连接 | body：`host`、`user`、`port`、`name`、`root`、`auth`、`password`、`identity`、`key_pem`、`key_name`、`key_passphrase`、`proxy_jump`、`python`、`spec`。成功返回 `ok`、`name`、`spec`、`proxy_jump`、`auth`、`identity`、`secrets_stored`、`connections`；密码和私钥口令写入系统凭据库，不回显。业务错误为 `{"message":"..."}`。 |
| PATCH | `/api/v1/connections/{name}` | 编辑已有连接，只改显式传入字段 | body：`new_name` / `name`、`host`、`port`、`user`、`root`、`auth`、`password`、`keep_password`、`identity`、`keep_identity`、`key_pem`、`key_name`、`key_passphrase`、`proxy_jump`、`tags`、`enabled`。改名会迁移凭据引用。返回 `ok`、`name`、`notes`、`secrets_stored`、`auth`、`item`、`connections`。业务错误为 `{"message":"..."}`。 |
| POST | `/api/v1/connections/{name}/probe` | 探测 SSH 可达性与主机指纹 | 受 `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS` 控制。闸门关闭时返回 HTTP 200 且 `ok:false`、`reachable:false`、`gate_closed:"DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"`，不会执行 ssh。闸门开启时执行 ssh / ssh-keyscan，返回 `reachable`、`host_key`、`host_key_type`、`host_key_changed` 等，并可能把探测结果写回登记的 `last_probe`。 |
| DELETE | `/api/v1/connections/{name}` | 删除连接登记并清理对应凭据 | 返回 `ok` 与最新 `connections`；不存在返回 404 `{"message":"..."}`。 |
| GET | `/api/v1/remote/bundle` | 查找可推送的引擎分发包 | 返回装配层解析到的分发包信息。 |
| POST | `/api/v1/remote/sessions` | 启动远程部署会话 | `connection`、`location` 必填；`mission` 默认 `bringup`，传入 `deploy` 会归一为 `bringup`；`auto_deploy` 默认 `true`；可选 `bundle`、`bootstrap`、`auto_allow_tier0`。返回 `bridge_id`、`connection`、`location`、`mission`。缺少必填字段返回 400 错误对象，连接不存在返回 404 错误对象。 |
| GET | `/api/v1/remote/sessions/{bridge_id}/events` | 远程会话 SSE | 使用 `?after=<seq>` 补发，不是 `Last-Event-ID`。结束时发送一条没有 `id:` 的 `_remote_done` 帧，`seq:0`，payload 含 `result`、`error`、`approvals`。`seq=0` 的事件不参与 `after` 过滤。bridge 不存在返回 404 错误对象。 |
| POST | `/api/v1/remote/sessions/{bridge_id}/approve` | 处理远程会话审批 | body：`request_id`、`allow`。缺少 `request_id` 返回 400 错误对象；bridge 不存在返回 404 错误对象。 |
| POST | `/api/v1/remote/sessions/{bridge_id}/stop` | 请求停止远程会话 | 返回停止请求结果；bridge 不存在返回 404 错误对象。 |

远程事件流收尾帧示例：

```json
{"type":"_remote_done","seq":0,"payload":{"result":null,"error":"","approvals":[]}}
```

### 部署后管理（已部署项目）

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/deployed` | 已部署项目清单 | 返回 `{"deployed":[...]}`。生产实现会为每行补充或保留 `status`、`conflicts`、`start_cmds`、`start_cmd`、`ports`、`env_patches`、可用的 `access_points` / `group`，以及持久化的 `last_result`、`last_message`。`status.state` 可能为 `running`、`stopped`、`failed`、`unknown`、`conflict`、`partial`。`conflicts` 项含 `port`、`kind`（`registry` / `process` / `both`）、`others`、`holders`、`message`。 |
| GET | `/api/v1/deployed/{item_id}` | 单个项目详情 | 返回 `item`、`status`、`conflicts`。项目不存在返回 404 `{"message":"没有这个项目：..."}`。 |
| POST | `/api/v1/deployed/{item_id}/{action}` | 执行项目生命周期或查看动作 | `action` 支持 `start`、`stop`、`down`、`restart`、`logs`、`status`、`blockers`、`open`。项目不存在返回 404 message；未知动作返回 400 message。`start` 遇到端口冲突返回 `{"ok":false,"blocked":"port_conflict","conflicts":[...],"message":"..."}`；已运行返回 `{"ok":true,"already_running":true,"message":"..."}`。 |
| POST | `/api/v1/deployed/{item_id}/stop-holders` | 结束用户确认过的端口占用进程 | body 必须包含非空 `targets` 列表，每项形如 `{"pid":1234,"cmdline":"..."}`。`targets` 为空或缺失返回 400 `{"message":"没给要结束的进程（targets 为空）"}`；项目不存在返回 404 message。当前命令行与传入 `cmdline` 不一致时跳过，避免 PID 复用误杀。返回 `ok`、`killed`、`skipped`、`procs`、`message`。 |
| DELETE | `/api/v1/deployed/{item_id}` | 摘除项目登记 | 默认只摘登记，不动容器和文件。`?purge=1` 会先停止服务、再删除工程目录、再摘登记；布尔值支持 `1` / `true` / `yes` / `on` 与对应假值，非法布尔值返回 422 `bool_parsing`。非 purge 且项目不存在返回 200 `{"ok":false}`；purge 且不存在返回 404 message。 |

`start`、`stop`、`down`、`restart` 的最终结果会由生产装配 `deployed.SystemEnv(home)` 回写到 `deployed.json`：

- 更新对应行的 `last_result` 与 `last_message`；成功写入时响应增加 `persisted_result`，写盘失败时增加 `status_write_error`，不把失败伪装成成功。
- `last_result` 规则：`requires_confirmation:true` → `unknown`；成功且动作是 `start` 或 `restart` → `running`；成功且动作不是 `start` / `restart` → `stopped`；失败 → `failed`。
- `GET /api/v1/deployed` 里的 `status` 是当前实时计算的状态；`last_result` / `last_message` 是最近一次生命周期操作持久化回 `deployed.json` 的结果，两者不是同一个字段。

### 存储位置与系统交互

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/storage` | 查看数据目录与落盘占用 | 返回 Footprint 信息：`home`、`home_source`、`pointer`、`default_home`、`rows`、`junk_count`、`junk_size`。 |
| POST | `/api/v1/storage/cleanup` | 清理可确认的临时残留 | body 可省略；可选布尔字段 `dry_run`。返回 `ok`、`dry_run`、`freed`、`freed_human`、`removed`、`skipped`、`message`。不触碰第三方文件。 |
| POST | `/api/v1/storage/data-dir` | 查看或迁移数据目录 | body：`path` 必填；可选 `migrate`、`move`、`dry_run`，其中 `move` 默认 `true`。缺少或空白 `path` 返回 400 `{"message":"没给目标目录"}`；业务返回 `ok:false` 时转成 400 message。 |
| POST | `/api/v1/pick-folder` | 打开系统目录选择器 | body 必须是 JSON 对象，空 body 返回 422；`remote` 默认 `false`，`initial` 可选字符串。`remote:true` 返回 HTTP 200：`{"ok":false,"supported":false,"message":"这是远程目标..."}`。 |
| POST | `/api/v1/open-folder` | 用系统文件管理器打开本机目录 | body 必须含字符串 `location`，缺失或类型错误返回 422。返回 `ok`、`message`，可用时含 `path`。 |

### openJiuwen 四 Agent 工作流

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/jiuwen/status` | 读取 openJiuwen 运行时与最近工作流状态 | 返回运行时、模型、MCP、沙箱、记忆、Agent 进度和最近工作流状态。常见字段：`status`、`run_id`、`project`、`mission`、`agents`、`agent_progress`、`sandbox`、`memory`、`workflow_completed`、`project_verdict`、`verification`、`observations`、`flow`、`executions`、`run_memory` 等。状态枚举：`unknown`、`unavailable`、`needs_configuration`、`ready`、`running`、`completed`、`failed`。四个 Agent：`IntakeScout`、`DependencyPlanner`、`Diagnoser`、`Verifier`。 |
| POST | `/api/v1/jiuwen/probe` | 只探测运行时依赖、模型与 MCP 状态 | 不启动 Agent 工作流，返回 `Status` JSON。 |
| POST | `/api/v1/jiuwen/start` | 启动一次四 Agent 工作流 | body：`project`、`mission`、`deploy_method`、`run_id`。非法 JSON 返回 400 `error.code=-32602`；已有工作流在运行、目录不存在或运行时错误返回 409 错误对象；成功返回 HTTP 202 与完整 `Status` JSON。工作流串行执行，已有工作流运行时拒绝再次启动。 |
| GET | `/api/v1/jiuwen/events` | 读取当前工作流事件流 | SSE，使用 `?after=<seq>` 补发；非数字 `after` 按 0 处理。先补历史再跟随实时事件，收到 `workflow_completed` 或 `runtime_failed` 后收尾；心跳约每 10 秒一次。 |
| GET | `/api/v1/jiuwen/runs/{run_id}/status` | 按 run_id 查询当前工作流状态 | 当前 `status.run_id` 与路径不匹配时返回 404 错误对象；匹配时返回完整 `Status` JSON。 |
| GET | `/api/v1/jiuwen/runs/{run_id}/events` | 按 run_id 读取事件流 | SSE，使用 `?after=<seq>` 补发。当前 `status.run_id` 非空且不匹配时返回 404 错误对象；流中会过滤 `run_id` 不匹配的事件，收到 `workflow_completed` 或 `runtime_failed` 后收尾。 |

openJiuwen SSE 帧示例：

```json
{
  "seq": 1,
  "type": "agent_started",
  "payload": {
    "agent": "IntakeScout",
    "state": "INTAKE",
    "mode": "live",
    "summary": "",
    "detail": "",
    "code": ""
  }
}
```

`payload` 始终包含 `agent`、`state`、`mode`、`summary`、`detail`、`code`；按事件条件附带 `run_id`、`project`、`expected_root`、`ok`、`invoked`、`tool`、`args`、`call_id`、`output`、`duration_ms`、`exit_code`、`iteration`、`elapsed_s`、`workflow_completed`、`project_verdict`。`verification`、`observations`、`executions`、`memory` 等属于状态响应字段，不是每个 SSE 帧都包含。

### 项目识别

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| POST | `/api/v1/detect` | 识别本机目录的项目事实 | body 必须是 JSON 对象且含字符串 `location`。非法 JSON、缺字段、类型错误返回 422 FastAPI `detail`；非目录或识别失败返回 400 `{"message":"..."}`。成功返回 `ok`、`root`、`stack`、`stacks`、`deploy_method`、`local_hint`、`compose_file`、`health_targets`、`endpoints`、`warnings`、`port`、`git_url`、`head_commit`。`endpoints` 只给宿主侧可达的访问点（`label`、`port`、`url`、`kind`）；`health_targets` 是内部健康目标标签，形如 `service:port`。 |

### 会话回滚

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/v1/sessions/{session_id}/rollback/preview` | 只读回滚预览 | 返回 `session_id`、`ok`、`project_root`、`deploy_method`、`gate`（`open`、`env`）、`files`（每项 `path`、`action` 为 `restore` 或 `delete`）、`service`（`kind`、`summary`、`command`、`pids`）、`notes`。闸门关闭时仍可查看，`gate.open=false` 只说明当前不能执行。会话不存在 404、仍在运行 409、没有项目根 400，错误形状为 `{"detail":"..."}`。 |
| GET | `/api/v1/sessions/{session_id}/rollback/check` | 只读重新核验服务侧状态 | 重新探测并返回 `session_id`、`ok`、`project_root`、`deploy_method`、`probe`（`ran`、`ok`、`lines`、`reason`、`ports`）。只做本机回环探测，不走子进程，闸门关闭时也能调用，不需要 `confirm`。会话不存在 404、仍在运行 409、没有项目根 400，错误形状为 `{"detail":"..."}`。 |
| POST | `/api/v1/sessions/{session_id}/rollback` | 执行会话回滚 | 必须显式传 `{"confirm":true}`；没有确认返回 400 `{"detail":"..."}`，并说明破坏性后果。会话不存在 404；仍在运行或回滚闸门关闭 409；没有项目根 400，均为 `detail` 错误。成功返回 `session_id`、`ok`、`project_root`、`deploy_method`、`lines`、`before`、`check`、`probe`：`before` 为停止前探测（含 `ran`、`ok`、`serving`、`listening`、`lines`、`reason`、`ports`），`check` 为回滚后服务核验（`ran`、`ok`、`lines`、`reason`），`probe` 为端口探测（`ran`、`ok`、`lines`、`reason`、`ports`）。核验失败不改回滚结论，HTTP 仍为 200。 |

## `/api/*`（旧本机会话与 Agent 接口，无鉴权）

### 元信息与模板

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/api/meta` | 入口与界面元信息 | 返回 `version`、`entries`、`advanced`、`session_kinds`、`templates`、`container_env`、`capabilities`。 |
| GET | `/api/templates` | 模板目录 | 返回数组，每行含模板信息与 `default_root`。模板源在 `src/internal/intake/templates`。 |
| GET | `/api/templates/{key}/preview` | 按默认参数只渲染模板、不落盘 | 返回渲染结果；模板不存在返回 404 `{"detail":"..."}`。 |

### 自然语言入口与自检

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| POST | `/api/ask` | 自然语言入口 | body 为 JSON 对象：`text` 必填字符串；可选字符串 `project`、`template`、`deploy_dir`、`deploy_mode`；`params` 若提供必须是对象。缺失或类型错误返回 422 FastAPI `detail`。成功返回确认 / 复用信息。 |
| POST | `/api/selfcheck` | 同步部署前自检 | body 可省略；可选字符串 `location`，布尔 `fix` 省略时默认 `true`。返回自检报告，典型字段：`blocked`、`summary`、`fixed`、`manual`、`checks`，有项目时可能含 `project`。 |
| POST | `/api/selfcheck/start` | 启动异步自检任务 | body 可省略；可选 `location`、`fix`。注意：当前实现中省略 `fix` 时实际为 `false`，只有显式真值才开启修复，与同步 `/api/selfcheck` 的默认值不同。返回 HTTP 200：`{"job_id":"j0123456789","kind":"transient"}`，`job_id` 为 `j` + 10 位十六进制。 |
| GET | `/api/selfcheck/{job_id}/events` | 自检进度 SSE | 使用 `Last-Event-ID` 补发。事件类型包括 `progress`、`job_done`、`job_error`；`job_done` 的 payload 含 `result` 与 `transient:true`，`job_error` 的 payload 含 `error`。任务不存在返回 404 `{"detail":"自检任务不存在"}`。 |

自检闸门环境变量：

- `DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`：环境自检子进程。
- `DEPLOYFIX_SELFCHECK_ALLOW_NETWORK`：本地模型探测。
- `DEPLOYFIX_SELFCHECK_ALLOW_WRITE`：自动修复写盘。

### 会话（Agent 主循环）

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| POST | `/api/sessions` | 新建诊断或部署会话 | body：`location` 必填且非空；可选 `mission`、`deploy_mode`、`deploy_dir`、`port`、`text`。缺失或类型错误返回 422 `detail`；`location` 为空白返回 400 `{"detail":"location 不能为空"}`。返回 `session_id` 与 `deploy_options`。 |
| GET | `/api/sessions` | 会话列表 | 直接返回数组，每行包含 `id`、`duration`、`running`、`waiting`、`detail_days`、`detail`、`detail_until`，可能含 `mission`。 |
| GET | `/api/sessions/{session_id}` | 读取活会话或历史会话 | 活会话返回实时状态；历史会话返回 `session_id`、`done:true`、`result`（`state`、`summary`、`iterations`、`tool_calls:null`、`project`）。不存在返回 404 `{"detail":"会话不存在"}`。 |
| GET | `/api/sessions/{session_id}/events` | 会话事件流 | SSE，使用 `Last-Event-ID` 补发。事件为 `seq`、`type`、`payload`；约每 10 秒发送无 `id:` 的心跳。会话不存在返回 404 `{"detail":"会话不存在"}`。 |
| GET | `/api/sessions/{session_id}/pending` | 读取待确认的询问 | 包括审批、预算检查点与提问卡（`kind == "question"`）。会话不存在返回 404 `{"detail":"会话不存在"}`。 |
| POST | `/api/sessions/{session_id}/approve` | 应答审批、预算检查点或提问卡 | body：`req_id` 必填字符串；`choice` 可选字符串（如 `continue` / `close` / `stop`）；`approved` 布尔；`selected` 字符串列表。缺少或类型错误返回 422 `detail`。 |
| POST | `/api/sessions/{session_id}/cancel` | 取消会话，落入终态后可 resume | 无必需 body，返回装配层结果。 |
| POST | `/api/sessions/{session_id}/resume` | 以上次会话结论为种子开新会话 | 无必需 body，返回新会话信息。 |
| DELETE | `/api/sessions/{session_id}` | 删除会话记录 | 无必需 body，返回装配层结果。 |
| POST | `/api/sessions/gc` | 回收旧会话与孤儿数据 | 当前 handler 不读取请求体；生产实现固定 `keep=20`、`max_age_days=14`。返回 `kept`、`max_age_days`、`removed_sessions`、`removed_orphans`。 |
| GET | `/api/sessions/{session_id}/transcript` | 读取会话回放轨迹 | 返回 `session_id`、`items`；没有轨迹返回 404 `{"detail":"无回放轨迹"}`。 |
| GET | `/api/sessions/{session_id}/tool-output/{index}` | 读取某次工具调用的完整输出 | `index` 非整数返回 422 `int_parsing`；成功返回 `index`、`file`、`text`，`text` 最多保留末尾 20000 个字符并合并 stderr。无对应输出返回 404，`detail` 说明该调用没有落盘完整输出。 |
| POST | `/api/sessions/{session_id}/attach` | 会话进行中接入仓库组件 | body：`location` 必填且非空；可选 `role`、`deploy_dir`、`port`。缺失或类型错误返回 422 `detail`；`location` 空白返回 400 `{"detail":"location 不能为空"}`。返回组件接入结果。 |
| GET | `/api/sessions/{session_id}/components` | 读取会话的组件清单 | 返回 `session_id` 与 `components`。 |

## 静态页面

| 方法 | 路径 | 作用 | 关键参数与响应 |
|---|---|---|---|
| GET | `/{$}` | 界面根页面 | 只匹配根路径 `/`，其余未知路径落入 `httpapi` 的 404 `{"detail":"Not Found"}`。标准装配由外层 `internal/webstatic` 提供 `go:embed` 的 `static/index.html`，同时由该包装层提供 `/favicon.ico`；`/favicon.ico` 不属于 `internal/httpapi` 注册的路由表。 |

## 维护规则

1. 单一事实来源是 `src/internal/httpapi` 的生产代码。`src/internal/httpapi/docs_routes_test.go` 会校验本文覆盖全部 `HandleFunc` 路由、没有幽灵路由，并校验路由总数与 `/api/v1/*` 数量格式，所以加删路由必须同步更新本文。
2. 路由按依赖接线注册：`Server.routes()` 中多数路由包在 `if s.deps.XXX != nil` 内，钩子没接就不注册并表现为 404。新增可选端点时同步维护 `src/internal/httpapi/wiring_test.go` 的 `nilHookRoutes` 与 `TestNilHooksDoNotRegisterRoutes`。
3. `/api/v1/*` 的新能力必须有鉴权或显式豁免；豁免只写在 v1 鉴权中间件。SSE 因浏览器限制允许 `?token=`。
4. 破坏性动作必须显式确认或点名，例如回滚要求 `{"confirm":true}`、`DELETE /deployed/{id}` 要求 `?purge=1`、`stop-holders` 要核对 `cmdline`。
5. 密钥永不回显完整值；配置、诊断包、连接接口只返回掩码、来源或凭据库引用。
6. 新界面能力优先放入 `/api/v1/*`；`/api/*` 是兼容旧本机 UI 的历史接口面。具体路径必须注册在 `{action}` 这类通配路由之前。