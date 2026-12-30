// Package httpapi 是「Web/HTTP 面」的行为等价迁移的第一块（`src/deployfix/web/app.py`，2804 行）。
//
// P2 是个多轮的大面（HTTP 51 路由 / SSE 活流 / CLI 命令树 / 引擎装配）。**本包先立地基**：
// 路由 + **v1 鉴权中间件** + 「依赖已经迁完」的那批只读端点，其余端点按 §11.15 的清单
// 逐轮补齐（**没接线的一律走 404，不假装成功**）。
//
// 两条**逐字照抄**的鉴权纪律（v0.13.0 / v0.56.15）：
//   - `/api/v1*` 除 **路径以 `/health` 结尾**的都要求 token（`X-DeployFix-Token`）；
//   - **查询参数 `?token=` 与请求头同权** —— 浏览器 `EventSource`（SSE）**不能设请求头**，
//     只认头就等于"事件流永远 401"；页面本身就是客户端壳用 `?token=` 打开的（本机回环 + 只读流）；
//   - 注意一条**本身就是契约的差异**：遗留路径 `/api/sessions`（不带 v1）**不在中间件范围内**
//     （金标用例 `sessions_without_token` 钉住它）—— 迁移时"顺手统一"就把契约改了。
package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"

	"deployfix/src/internal/diag"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/settings"
	"deployfix/src/internal/store"
)

// ProtocolVersion 协议版本（`X-DeployFix-Token` 那一套 v1 面的版本号）。
const ProtocolVersion = 1

// AuthErrorCode 对应 `protocol.ErrorCode.AUTH`（JSON-RPC 风格的错误码）。
const AuthErrorCode = -32000

// InvalidParamsCode 对应 `protocol.ErrorCode.INVALID_PARAMS`。
const InvalidParamsCode = -32602

// InternalErrorCode 对应 `protocol.ErrorCode.INTERNAL`。
const InternalErrorCode = -32603

// isSettingsError 区分"设置项非法"（→ 400 + 原样文案）与"其它异常"（→ 500）。
func isSettingsError(err error) bool {
	var settingsErr *settings.Error
	return errors.As(err, &settingsErr)
}

// Deps 这一层的注入点（生产装配在引擎启动处，测试用假实现）。
//
// **没接的钩子 = 那个端点不注册**（走 404）—— 与"接线漏了就静默返回空"相比，
// 这是**故意的**：宁可 404 得明明白白，也不要让客户端拿到半成品（§10.4 第 43 条的教训）。
type Deps struct {
	// Version 引擎版本（`deployfix.__version__`）。
	Version string
	// ProtocolVersion 协议版本（默认 `ProtocolVersion`）。
	ProtocolVersion int
	// Token 当前引擎 token（`engine.read_token()`；空字符串 = 还没起引擎 → **不锁**，照抄参考实现）。
	Token func() string
	// Footprint `storage.Footprint()`（`/api/v1/storage`）。
	Footprint func() map[string]any
	// CleanupTemp `storage.CleanupTemp(dryRun)`（`POST /api/v1/storage/cleanup`）。
	CleanupTemp func(dryRun bool) map[string]any
	// ListRemotes `connections.list_remotes()`（`/api/v1/connections`）。
	ListRemotes func() ([]map[string]any, error)
	// ListDeployed 已部署项目（`/api/v1/deployed`）。
	ListDeployed func() ([]map[string]any, error)
	// ListSessions 会话列表（`/api/sessions`；**遗留路径，不鉴权**）。
	ListSessions func() ([]map[string]any, error)
	// CollectSessions `gc.prune_sessions()` 那一套（`POST /api/sessions/gc`）。
	CollectSessions func() (map[string]any, error)
	// SettingsSnapshot `settings.snapshot()`（`GET /api/v1/settings`）。
	SettingsSnapshot func() (map[string]any, error)
	// SettingsApply `settings.apply(items)`（`PATCH /api/v1/settings`）。
	// 「设置项非法」用 `*settings.Error` 表达 → 400；其它错误 → 500（与参考实现同一分工）。
	SettingsApply func(items any) (map[string]any, error)
	// Capabilities `capabilities.build_capabilities(config, use_cache=not refresh)`
	// （`GET /api/v1/capabilities`）—— 返回值原样当响应体（参考实现直接 return caps）。
	//
	// 值类型是 `any` 而不是 `map[string]any`：生产装配交出来的是**保序对象**
	// （`*pyjson.Object`，键序 = 参考实现 dict 字面量的顺序，§10.4 第 49 条），
	// `writeJSON` 认得它。
	Capabilities func(refresh bool) (any, error)
	// ConnectionCapabilities `connections.collect_capabilities(...).to_dict()`
	// （`GET /api/v1/connections/capabilities`）—— 三个入参对应 FastAPI 的三个查询参数
	// （`local` / `timeout` / 可重复的 `name`）。
	ConnectionCapabilities func(local bool, timeout int, names []string) (map[string]any, error)
	// MetaTemplates `/api/meta` 的 `templates` 段（`intake.template_catalog()`）。
	// **保序对象行**：行序与每行的键序都是响应体契约（`writeJSONOrdered`）。
	MetaTemplates func() ([]any, error)
	// ContainerEnvSummary `/api/meta` 的 `container_env` 段（真机探测；**闸门关着时
	// 如实报"未探测"**，见 `capabilities.UnprobedContainerEnv`）。
	ContainerEnvSummary func() any
	// Templates `GET /api/templates`：模板目录 + 每行的 `default_root`。
	Templates func() ([]any, error)
	// TemplatePreview `GET /api/templates/{key}/preview`：按默认参数只渲染不落盘。
	// 模板不存在 → `*intake.ErrTemplateNotFound` → **404 + 原样文案**（照抄 FastAPI 的
	// `HTTPException(404, f"模板不存在：{key}")`）。
	TemplatePreview func(key string) (any, error)
	// LLMStatus `GET /api/v1/llm`：LLM 配置现状（`llm.Deps.Status()` 的**保序载荷**）。
	// **永不回显完整 key**（只回掩码与来源）；读配置失败不回错误码，而是载荷里带 `error` 字段
	// （照抄参考实现的 `except Exception` 分支）。
	LLMStatus func() any
	// LLMSetKey `POST /api/v1/llm/key`：写 key（落 `config.toml`，自动备份）。
	// 两个入参是请求体里 `api_key` / `provider` 的**原值**（参考实现走 `str(x or "")`）。
	// `*llm.InvalidKeyError` → 400 + 原样文案；其它 error → 500。
	LLMSetKey func(apiKey, provider any) (any, error)
	// ── 用户第 3 条（供应商预设 + 联网取模型 + 补迁移 verify）────────────────
	//
	// 口径与上面一致：**没填 → 端点不注册 → 404**（`nilHookRoutes` 账本逐条断言）。

	// LLMPresets `GET /api/v1/llm/presets`：供应商预设表（**不联网**；单一事实来源在
	// `internal/llm/presets.go`，界面**不给第二份**）。
	LLMPresets func() any
	// LLMModels `POST /api/v1/llm/models`：**联网**取"这家供应商当前提供的模型"。
	//
	// body：`{provider, base_url, api_key}`（三者都可缺）。**为什么是 POST 而不是
	// `GET …?provider=`**：界面刚粘贴、还没保存的 key 也要能参与这次请求，而 GET 只能把
	// key 塞进 URL（URL 会进访问日志/历史/代理）⇒ key 只走请求体，**只用一次、不落盘、
	// 不回显**（`DECISIONS` D70 记了这条与方案 §3.5 的有意差异）。
	//
	// 业务结论一律 200 + `{ok, …, gate_closed, detail}` —— "没取到"是**预期结果**而不是
	// 服务端错误：闸门关着时 `ok=false, gate_closed=true`，界面把 `detail` 原样说给用户，
	// **绝不假装成功**（回空列表 = 假结论）。
	LLMModels func(provider string, baseURL string, apiKey string) (any, error)
	// LLMVerify `POST /api/v1/llm/verify`：逐 provider 真发一次最简请求（**补迁移** ——
	// 参考实现有这条路由，Go 侧原来没注册 ⇒ 界面「测试连接」必然 404）。
	// body：`{provider}`（可缺 = 全部 provider）。回 `{ok, provider, model, ms, detail, results}`。
	LLMVerify func(provider string) (any, error)
	// Detect `POST /api/v1/detect`：现算一个**本机已存在目录**的项目事实
	// （`intake.Deps.DetectProject` = `web/app.py` 的 `v1_detect` 路由体）。
	//
	// 两种"识别不了"用**点名**的错误类型表达 → 400 + 原样文案：
	// `*intake.DetectBadLocationError`（不是本机目录）/ `*intake.DetectFailedError`（推导失败，
	// 里面可能是 `reuse.ErrReuseGateClosed` 这类点名闸门的错误）；其它错误 → 500。
	// 返回值应当是**保序对象**（`ok` 在最前 → `writeJSONOrdered`）。
	Detect func(location string) (any, error)
	// Bundle `GET /api/v1/remote/bundle`：引擎分发包在哪（`packaging.Deps.FindEngineBundle`）。
	//
	// 响应体就是那个**保序对象**（`found / path / version / size_mb / candidates / hint`）——
	// 「找不到」**不是错误**（远端可能已经装过引擎了），所以这条钩子基本不返回 error。
	Bundle func() (any, error)
	// IndexHTML 首页静态文件路径（"" = 不提供 `/`）。
	IndexHTML string
	// PID 引擎自己的 pid（`/api/v1/protocol` 里如实报出去；0 = 用 os.Getpid）。
	PID int

	// ── P3 第一块：连接写接口 / 诊断包 / 已部署详情 / 会话详情 / SSE 三条活流 ──────
	//
	// 这些钩子的口径与上面完全一致：**没填就不注册那个端点**（404「Not Found」）。
	// 唯一的例外是 `LiveSession`（见它的注释）—— 没填表示"这个进程里没有活会话"，
	// 那是一个**事实**，不是桩。

	// Connections 连接写接口要的那组原语（`internal/connections` + 私钥导入 + 凭据库）。
	// 生产装配：`SystemConnections(cxDeps, gateEnv)`。
	Connections *ConnectionsWiring
	// Diagnostics `diagnostics.collect(config, with_selfcheck, sessions, anonymize)`
	// （`GET /api/v1/diagnostics`）—— 响应体的组装（`files` 按文件名字典序 + 转文本）在路由里。
	Diagnostics func(selfcheck bool, sessions int, anonymize bool) (*diag.Bundle, error)
	// DeployedDetail `GET /api/v1/deployed/{item_id}` 的载荷（`deployed.get` + `status` +
	// `port_conflicts`）；第二个返回值 = false → 404「没有这个项目：…」。
	DeployedDetail func(itemID string) (map[string]any, bool)
	// Sessions 会话库句柄（`~/.deployfix/sessions.db`，`internal/store`）。
	Sessions *store.Store
	// SessionFiles 会话目录（`<APP_DIR>/sessions/<id>`）—— transcript 与工具输出日志的根。
	SessionFiles func(sessionID string) string
	// LiveSession 活会话（参考实现的 `_WORKERS[id]`）：返回该会话的实时状态载荷。
	//
	// **没填 = 如实表示"这个进程里没有活会话"** —— Agent 循环（`core/agent.py`）是 P3 后续的
	// 大件，Go 引擎现在不可能有活会话。所以 `/api/sessions/{id}` 会走"历史会话 / 404"那条
	// 真实分支，而不是假装查过（§10.4 第 75 条：未迁移要响亮，不要静默降级）。
	LiveSession func(sessionID string) (any, bool)
	// SessionFacts 历史会话的**现场重识别**（`facts_of(refresh_facts(prepare_project(root)))`）；
	// 没填或拿不到 → 保持库里的那份（参考实现也是 `with contextlib.suppress`）。
	SessionFacts func(root string) (any, bool)
	// SessionPending `GET /api/sessions/{session_id}/pending` 的**未决询问**载荷
	// （参考实现的 `_WORKERS[id].pending()`）。
	//
	// **为什么与 `LiveSession` 分开**：那一条是"会话实时状态"
	// （`{session_id, done, result}`）、这一条是"现在在等你点什么的清单"
	// （`{session_id, approvals, budgets, count, done}`）—— 参考实现是**两个不同的对象**，
	// 合成一条钩子就会出现"两个端点回同一个载荷"（P3 第六块的真机验收 ③.5 抓到的就是这个）。
	// 没有 → 404「会话不存在」。
	SessionPending func(sessionID string) (any, bool)
	// SessionEvents `GET /api/sessions/{session_id}/events` 的活会话队列；没有 → 404。
	SessionEvents func(sessionID string) (*EventQueue, bool)
	// SelfcheckJobs 自检任务表（参考实现的 `_JOBS`）。
	SelfcheckJobs *ProgressJobs
	// SelfcheckWork `POST /api/selfcheck/start` 的工作体 —— 它产出的结果会变成 `job_done`
	// 帧里的 `result`。
	//
	// ⚠ 参考实现的工作体是 `web/app.py::_selfcheck_payload`（**未迁移**：自检载荷渲染那一层
	// 还在 Python 侧），所以生产装配**暂时不填** → 端点不注册（404）。填上它的时候，
	// **闸门审计由路由自己做**（见 `selfcheckGates`）：闸门关着时活流里先出现
	// "未执行（闸门未开：…）"帧，然后才轮到 `work` —— 活流不许绕过闸门（§10.4 第 55 条）。
	SelfcheckWork func(location string, fix bool, progress func(string)) (any, error)
	// RemoteEvents `GET /api/v1/remote/sessions/{bridge_id}/events` 的远端桥事件缓冲
	// （参考实现的 `_REMOTE_BRIDGES[id].sse(after)`）；没有 → 404「没有这个远端会话：…」。
	//
	// **它同时是三条远端写路由的"桥存在性"判据**（`remoteBridgeFor`）：桥在 → 有流。
	RemoteEvents func(bridgeID string) (*RemoteStream, bool)

	// ── P3 第十五块：远端编排链的三条写路由（W8）────────────────────────────────
	//
	// 口径与 `RemoteEvents` 一致：**没填 → 端点不注册 → 404「Not Found」**。
	// 拒绝形状是 `{"error": {"code": -32602, "message": …}}`（**不是** `{"detail": …}`）。

	// RemoteSessionStart `POST /api/v1/remote/sessions`：开一条远端会话（异步）。
	// `name`/`location` 已由路由 strip + 判空（缺 → 400）；`body` 原样交回装配层读其余选项
	// （`mission` / `auto_deploy` / `bootstrap` / `bundle` / `auto_allow_tier0`）——
	// 与参考实现"路由取两个必填字段、桥读选项"的分工一致。
	// 目标不在注册表里 → 交回 `*RemoteRouteError{Status: 404}`。
	RemoteSessionStart func(name string, location string, body *pyjson.Object) (any, error)
	// RemoteSessionApprove `POST /api/v1/remote/sessions/{bridge_id}/approve` 的**跨连接审批桥**。
	// 未知/过期的 `request_id` → `{"resolved": false}`（**不报错**）。
	RemoteSessionApprove func(bridgeID string, requestID string, allow bool) (any, error)
	// RemoteSessionStop `POST /api/v1/remote/sessions/{bridge_id}/stop`：请求停止跟随
	// （回 `{"stopping": true, "bridge_id": …}`；参考实现只置标志，远端由编排线自己收尾）。
	RemoteSessionStop func(bridgeID string) (any, error)
	// GateEnv 读闸门环境（nil → `os.Getenv`）。自检那条活流用它做**闸门审计**
	// （`/api/selfcheck/start` 的第一件事 —— 闸门关着就只推"未执行"帧）。
	GateEnv func(string) string

	// Jiuwen optional openJiuwen status, probe, start, and event stream.
	// All four routes share one dependency so a partial wiring cannot start
	// work that it is unable to observe.
	Jiuwen *JiuwenDeps

	// ── P3 第六块：会话写接口 + 自检同步端点 ──────────────────────────────────
	//
	// 口径与上面完全一致：**没填 → 端点不注册 → 404**（`nilHookRoutes` 账本逐条断言）。

	// SessionsCreate `POST /api/sessions`：起一条会话（`_spawn_session`）。
	// 返回体是 `{"session_id": …, "deploy_options": {deploy_dir, port}}`。
	// 部署要求非法（端口越界 / 目录被文件占用）→ 交回 `*web.OptionsError` 一类的
	// **带状态码的错误**（`HTTPStatus() int`）→ 400 + 原样文案。
	// v0.56.103（P1-⑤）：新增 `text` = 用户那句话的**原文**（可选；界面「直接部署」档
	// 以前只把 location 传上来，整句里"前后端都要起来"那部分被就地丢掉）。
	// 提取成交付要求（`intake.ExtractGoal`）在装配层做 —— 它要用规范化之后的 `location`
	// 才能把句子里的路径剥干净。`text` 为空或剥不出东西 ⇒ `deploy_options` 里**不出现**
	// `goal` 键 ⇒ 行为与加这一参之前**逐字节相同**。
	SessionsCreate func(location string, mission string, deployMode string,
		deployDir any, port any, text string) (any, error)
	// SessionCancel `POST /api/sessions/{session_id}/cancel` → `{"ok": true, "cancelling": true}`。
	SessionCancel func(sessionID string) (any, error)
	// SessionResume `POST /api/sessions/{session_id}/resume` → `{"session_id", "resume_of"}`。
	SessionResume func(sessionID string) (any, error)
	// SessionApprove `POST /api/sessions/{session_id}/approve`：审批与预算共用一条端点。
	// `hasChoice` = 请求体给了非空的 `choice`（走预算那条路）。
	// v0.56.77：`selected` = 用户在**计划审批卡**上勾选的交付单元（可选；空 ⇒ 不记，
	// 老客户端 / CLI / agentstdio 走这条 ⇒ 行为与今天逐字节相同）。
	SessionApprove func(sessionID string, reqID string, choice string,
		hasChoice bool, approved bool, selected []string) (any, error)
	// SessionDelete `DELETE /api/sessions/{session_id}` → `{"ok", "deleted", "note"}`。
	SessionDelete func(sessionID string) (any, error)
	// SessionAttach `POST /api/sessions/{session_id}/attach`（**Go 版新增**，用户第 2 条
	// 「前后端分离两仓」）：会话进行中追加一个仓库组件。
	//
	// body：`{location, role, deploy_dir, port}` —— `location` 必填（空 → 400
	// 「location 不能为空」，与 `POST /api/sessions` 同一条口径）；`role` 可缺（认不出的
	// 角色原样保留）；`deploy_dir` / `port` 走与建会话同一套 `normalize`（非法 → 400 原样文案）。
	//
	// 三档业务错误都由 `internal/web` 的 `*HTTPError` 带状态码交回：
	// 404「会话不存在」/ 409「会话还在接入项目（还没拿到项目根）」/ 400「组件目录不存在：…」。
	SessionAttach func(sessionID string, location string, role string,
		deployDir any, port any) (any, error)
	// SessionComponents `GET /api/sessions/{session_id}/components`（同上）→
	// `{"session_id": …, "components": [...]}`（活会话取内存、历史会话读
	// `<sessionDir>/attachments.json`；都没有 → 404「会话不存在」）。
	SessionComponents func(sessionID string) (any, error)
	// SessionRollback `POST /api/v1/sessions/{session_id}/rollback`（**Go 版新增**，2026-10-23 R1）。
	//
	// 背景：回滚的判据层（`agent.PerformRollback`）早有，但**生产调用点只有 CLI** ——
	// 界面里没有任何回滚入口，用户只能看着「已完成的写入不回滚」那行小字回到终端。
	//
	// **为什么在 `/api/v1` 而不是 `/api/sessions`**：回滚会真的恢复文件、按部署方式下线服务，
	// 而 `/api/*` 那一族是**无鉴权**的本机回环面（见 §1）—— 破坏性动作必须走带 token 的这一面。
	//
	// **确认在路由里**：请求体不给 `{"confirm": true}` → 400（连钩子都不会被调到）。
	// 四档业务错误由 `internal/web` 的 `*HTTPError` 带状态码交回：
	// 404「会话不存在：…」/ 409「会话还在跑…」或闸门关着（`agent.GatesClosedError` 原话）/
	// 400「没有项目根…」。
	SessionRollback func(sessionID string) (any, error)
	// SessionRollbackPlan `GET /api/v1/sessions/{session_id}/rollback/preview`（2026-10-23）。
	//
	// 为什么要有它：`POST …/rollback` 是破坏性动作，而前端的确认框只能写通用文案 ——
	// 用户在按下去之前看不到「会恢复哪几个文件、会停哪些服务」。这条只读接口把计划摊开。
	//
	// **只读所以用 GET**（不需要 `confirm`）：它不改任何文件、不起任何进程；
	// 但它仍然在 `/api/v1` 上（要 token）—— 计划里含项目绝对路径与会话细节，
	// 与 `GET /api/v1/sessions/{id}` 同一敏感度。
	//
	// 闸门关着**照样能看**：`gate.open=false` 只是告诉界面"现在点确认跑不了"。
	SessionRollbackPlan func(sessionID string) (any, error)
	// SessionRollbackCheck `GET /api/v1/sessions/{session_id}/rollback/check`（v0.56.134）。
	//
	// 回滚卡片上的核验是**回滚那一刻**的快照。用户按提示把残留容器停掉、把占端口的程序
	// 关掉之后，需要再问一次 —— 否则他只能再回滚一遍（破坏性动作）才看得到新结论。
	//
	// 只读 ⇒ GET、不要 `confirm`；同样在 `/api/v1`（要 token），因为载荷含项目绝对路径。
	SessionRollbackCheck func(sessionID string) (any, error)
	// SelfcheckRun `POST /api/selfcheck`（**同步版**）：空 `location` = 不接项目。
	SelfcheckRun func(location string, fix bool) (any, error)

	// ── P3 第十一块后半：自然语言入口 ──────────────────────────────────────────
	//
	// Ask `POST /api/ask`：`web.Ask` 本体（意图判定 → 路径判定 → 模板匹配/落盘 →
	// 确认卡 → 起会话）。入参是**已经过字段校验**的保序请求体（`AskBody` 的那 9 个字段）；
	// 返回值按**键序**写出（`writeJSONOrdered`）—— 成功响应的键序是契约。
	//
	// 业务层的 400（`text 不能为空` / 部署方式非法 / 端口越界 / 项目接入失败 / 模板参数不完整）
	// 与 409（目录已存在且非 DeployFix 生成 / 克隆目标非空且异源）都由 `*web.HTTPError`
	// 带状态码交回 → `{"detail": 原样文案}`。
	Ask func(body *pyjson.Object) (any, error)

	// ── P3 第十三块：`deployed` 写/动作面 + 存储位置 + 目录选择器（W4 六条端点）──────
	//
	// 口径与上面一致：**没填 → 端点不注册 → 404**。这一族的**拒绝形状是
	// `{"message": 原样文案}`**（不是 FastAPI 的 `{"detail": …}`）——参考实现那六条全部
	// `JSONResponse({"message": …}, 状态码)`（实测见 `_scratch/round_p3_13/refprobe.out`）。
	// 所以这一族走 `respondMessageError`（业务层用 `*web.HTTPError` 带状态码）。

	// DeployedStopHolders `POST /api/v1/deployed/{item_id}/stop-holders`：结束**用户确认过**
	// 的占用进程。第二个返回值 = false → 404「没有这个项目：…」。
	//
	// `targets` 为空是**路由自己的 400**（参考实现那两行就在路由里），不进这一层。
	DeployedStopHolders func(itemID string, targets []any) (any, bool)
	// DeployedAction `POST /api/v1/deployed/{item_id}/{action}`：八条动作的**判据层**
	// （`internal/deployed` 的 `Env.Action`）。
	//
	// 返回值是**三档**（三档的**次序**是契约，参考实现在路由里就是这个次序）：
	//   - `payload != nil, found=true`  → 200（各动作自己的形状）；
	//   - `payload == nil, found=false` → **404**「没有这个项目：<item_id>」；
	//   - `payload == nil, found=true`  → **400**「不认识的动作：<action>」。
	DeployedAction func(itemID string, action string) (any, bool)
	// DeployedRemove `DELETE /api/v1/deployed/{item_id}`：`purge=false` → 只摘登记
	// （回 `{"ok": <bool>}`，找不到也是 200）；`purge=true` → 停干净 + 删目录 + 摘登记，
	// 第二个返回值 = false → 404「没有这个项目：…」。
	DeployedRemove func(itemID string, purge bool) (any, bool)
	// StorageDataSetDir `POST /api/v1/storage/data-dir`：改数据目录（`migrate=true` 时先搬）。
	//
	// **状态码由路由读载荷里的 `ok` 决定**（参考实现就是 `if not out.get("ok")`）——
	// 载荷不是 `ok` → 400 + `{"message": <message> 或 "设置失败"}`。
	StorageDataSetDir func(target string, migrate bool, move bool, dryRun bool) (any, error)
	// PickFolder `POST /api/v1/pick-folder`：弹系统目录选择器（**本机**才弹；远程目标那条
	// 拒绝在路由里，是纯文案）。返回值是保序对象（`{ok, path}` / `{ok, cancelled, message}`
	// / `{ok, message}`）—— 由 `internal/folderpick` 的 `ChooseFolder` 给。
	PickFolder func(initial string) (any, error)
	// OpenFolder `POST /api/v1/open-folder`：用系统文件管理器打开一个**本机**目录。
	OpenFolder func(location string) (any, error)
}

// Server 是 HTTP 面（一个 `http.Handler`）。
type Server struct {
	deps Deps
	mux  *http.ServeMux
}

// New 按已接线的钩子注册路由（**没接的一律不注册 → 404**）。
func New(deps Deps) *Server {
	if deps.ProtocolVersion == 0 {
		deps.ProtocolVersion = ProtocolVersion
	}
	server := &Server{deps: deps, mux: http.NewServeMux()}
	server.routes()
	return server
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/v1/health", s.health)
	s.mux.HandleFunc("GET /api/v1/protocol", s.protocol)
	if s.deps.Footprint != nil {
		s.mux.HandleFunc("GET /api/v1/storage", s.storage)
	}
	if s.deps.CleanupTemp != nil {
		s.mux.HandleFunc("POST /api/v1/storage/cleanup", s.storageCleanup)
	}
	if s.deps.ListRemotes != nil {
		s.mux.HandleFunc("GET /api/v1/connections", s.connections)
	}
	if s.deps.ListDeployed != nil {
		s.mux.HandleFunc("GET /api/v1/deployed", s.deployed)
	}
	if s.deps.ListSessions != nil {
		s.mux.HandleFunc("GET /api/sessions", s.sessions)
	}
	if s.deps.CollectSessions != nil {
		s.mux.HandleFunc("POST /api/sessions/gc", s.sessionsGC)
	}
	if s.deps.SettingsSnapshot != nil {
		s.mux.HandleFunc("GET /api/v1/settings", s.settings)
	}
	if s.deps.SettingsApply != nil {
		s.mux.HandleFunc("PATCH /api/v1/settings", s.settingsPatch)
	}
	if s.deps.Capabilities != nil {
		s.mux.HandleFunc("GET /api/v1/capabilities", s.capabilities)
	}
	if s.deps.ConnectionCapabilities != nil {
		s.mux.HandleFunc("GET /api/v1/connections/capabilities", s.connectionCapabilities)
	}
	if s.deps.MetaTemplates != nil && s.deps.ContainerEnvSummary != nil {
		s.mux.HandleFunc("GET /api/meta", s.meta)
	}
	if s.deps.Templates != nil {
		s.mux.HandleFunc("GET /api/templates", s.templates)
	}
	if s.deps.TemplatePreview != nil {
		s.mux.HandleFunc("GET /api/templates/{key}/preview", s.templatePreview)
	}
	if s.deps.LLMStatus != nil {
		s.mux.HandleFunc("GET /api/v1/llm", s.llmStatus)
	}
	if s.deps.LLMSetKey != nil {
		s.mux.HandleFunc("POST /api/v1/llm/key", s.llmSetKey)
	}
	// ── 用户第 3 条：预设 / 取模型 / 测试连接（补迁移）──────────────────────
	if s.deps.LLMPresets != nil {
		s.mux.HandleFunc("GET /api/v1/llm/presets", s.llmPresets)
	}
	if s.deps.LLMModels != nil {
		s.mux.HandleFunc("POST /api/v1/llm/models", s.llmModels)
	}
	if s.deps.LLMVerify != nil {
		s.mux.HandleFunc("POST /api/v1/llm/verify", s.llmVerify)
	}
	if s.deps.Detect != nil {
		s.mux.HandleFunc("POST /api/v1/detect", s.detect)
	}
	if s.deps.Bundle != nil {
		s.mux.HandleFunc("GET /api/v1/remote/bundle", s.remoteBundle)
	}
	// ── P3 第一块：连接写接口 / 诊断包 / 已部署详情 / 会话详情 / SSE 三条活流 ──────
	if s.deps.Connections != nil {
		s.mux.HandleFunc("POST /api/v1/connections", s.connectionsCreate)
		s.mux.HandleFunc("PATCH /api/v1/connections/{name}", s.connectionsUpdate)
		s.mux.HandleFunc("DELETE /api/v1/connections/{name}", s.connectionsRemove)
		s.mux.HandleFunc("POST /api/v1/connections/{name}/probe", s.connectionsProbe)
	}
	if s.deps.Diagnostics != nil {
		s.mux.HandleFunc("GET /api/v1/diagnostics", s.diagnostics)
	}
	if s.deps.DeployedDetail != nil {
		s.mux.HandleFunc("GET /api/v1/deployed/{item_id}", s.deployedDetail)
	}
	if s.deps.Sessions != nil || s.deps.LiveSession != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}", s.sessionDetail)
	}
	if s.deps.SessionPending != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/pending", s.sessionPending)
	}
	if s.deps.SessionFiles != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/transcript", s.sessionTranscript)
		s.mux.HandleFunc("GET /api/sessions/{session_id}/tool-output/{index}", s.sessionToolOutput)
	}
	if s.deps.SessionEvents != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/events", s.sessionEvents)
	}
	if s.deps.SelfcheckJobs != nil && s.deps.SelfcheckWork != nil {
		s.mux.HandleFunc("POST /api/selfcheck/start", s.selfcheckStart)
	}
	if s.deps.SelfcheckJobs != nil {
		s.mux.HandleFunc("GET /api/selfcheck/{job_id}/events", s.selfcheckEvents)
	}
	if s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("GET /api/v1/remote/sessions/{bridge_id}/events", s.remoteEvents)
	}
	// ── P3 第十五块：远端编排链的三条写路由（W8）──────────────────────────────
	//
	// 三条共用 `RemoteEvents` 作为"桥存在性"判据（桥在 → 有流）⇒ **活流钩子没接上时
	// 三条写路由也不注册**（不会出现"能开桥但看不到事件"的半成品）。
	if s.deps.RemoteSessionStart != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions", s.remoteSessionStart)
	}
	if s.deps.RemoteSessionApprove != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions/{bridge_id}/approve", s.remoteSessionApprove)
	}
	if s.deps.RemoteSessionStop != nil && s.deps.RemoteEvents != nil {
		s.mux.HandleFunc("POST /api/v1/remote/sessions/{bridge_id}/stop", s.remoteSessionStop)
	}
	// ── P3 第六块：会话写接口 + 自检同步端点 ──────────────────────────────────
	if s.deps.SessionsCreate != nil {
		s.mux.HandleFunc("POST /api/sessions", s.sessionsCreate)
	}
	if s.deps.SessionCancel != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/cancel", s.sessionCancel)
	}
	if s.deps.SessionResume != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/resume", s.sessionResume)
	}
	if s.deps.SessionApprove != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/approve", s.sessionApprove)
	}
	if s.deps.SessionDelete != nil {
		s.mux.HandleFunc("DELETE /api/sessions/{session_id}", s.sessionDelete)
	}
	// ── 第 2 条（前后端分离两仓）：接入组件 + 读组件清单 ──────────────────────
	if s.deps.SessionAttach != nil {
		s.mux.HandleFunc("POST /api/sessions/{session_id}/attach", s.sessionAttach)
	}
	if s.deps.SessionComponents != nil {
		s.mux.HandleFunc("GET /api/sessions/{session_id}/components", s.sessionComponents)
	}
	// ── 2026-10-23（R1）：会话回滚入口（`/api/v1`：破坏性动作必须带 token）──────────
	if s.deps.SessionRollbackPlan != nil {
		s.mux.HandleFunc("GET /api/v1/sessions/{session_id}/rollback/preview", s.sessionRollbackPlan)
	}
	if s.deps.SessionRollbackCheck != nil {
		s.mux.HandleFunc("GET /api/v1/sessions/{session_id}/rollback/check", s.sessionRollbackCheck)
	}
	if s.deps.SessionRollback != nil {
		s.mux.HandleFunc("POST /api/v1/sessions/{session_id}/rollback", s.sessionRollback)
	}
	if s.deps.SelfcheckRun != nil {
		s.mux.HandleFunc("POST /api/selfcheck", s.selfcheckRun)
	}
	// ── P3 第十一块后半：自然语言入口 ──────────────────────────────────────────
	if s.deps.Ask != nil {
		s.mux.HandleFunc("POST /api/ask", s.ask)
	}
	// ── P3 第十三块：`deployed` 写/动作面 + 存储位置 + 目录选择器（W4 六条端点）────
	//
	// **具体路径必须注册在 `{action}` 通配路由之前**（参考实现路由表上那句注释，v0.56.43
	// 实测过：`/stop-holders` 会被通配路由吃掉、返回「不认识的动作：stop-holders」）。
	// Go 的 `http.ServeMux` 按"最具体的模式优先"选，两条注册先后不影响结论 ——
	// 但顺序照抄参考实现，免得下一轮有人"整理"时把它挪走。
	if s.deps.DeployedStopHolders != nil {
		s.mux.HandleFunc("POST /api/v1/deployed/{item_id}/stop-holders", s.deployedStopHolders)
	}
	if s.deps.DeployedAction != nil {
		s.mux.HandleFunc("POST /api/v1/deployed/{item_id}/{action}", s.deployedAction)
	}
	if s.deps.DeployedRemove != nil {
		s.mux.HandleFunc("DELETE /api/v1/deployed/{item_id}", s.deployedRemove)
	}
	if s.deps.StorageDataSetDir != nil {
		s.mux.HandleFunc("POST /api/v1/storage/data-dir", s.storageDataSetDir)
	}
	if s.deps.PickFolder != nil {
		s.mux.HandleFunc("POST /api/v1/pick-folder", s.pickFolder)
	}
	if s.deps.OpenFolder != nil {
		s.mux.HandleFunc("POST /api/v1/open-folder", s.openFolder)
	}
	if s.deps.Jiuwen != nil {
		s.mux.HandleFunc("GET /api/v1/jiuwen/status", s.jiuwenStatus)
		s.mux.HandleFunc("GET /api/v1/jiuwen/runs/{run_id}/status",
			s.jiuwenRunStatus)
		s.mux.HandleFunc("POST /api/v1/jiuwen/probe", s.jiuwenProbe)
		s.mux.HandleFunc("POST /api/v1/jiuwen/start", s.jiuwenStart)
		s.mux.HandleFunc("GET /api/v1/jiuwen/events", s.jiuwenEvents)
		s.mux.HandleFunc("GET /api/v1/jiuwen/runs/{run_id}/events",
			s.jiuwenRunEvents)
	}
	if s.deps.IndexHTML != "" {
		s.mux.HandleFunc("GET /{$}", s.index)
	}
	s.mux.HandleFunc("/", s.notFound)
}

// Handler 整个 HTTP 面（含 v1 鉴权中间件）。
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// serve 是 v1 鉴权中间件 + 路由（照抄 `@app.middleware("http")` 的判据）。
func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/api/v1") && !strings.HasSuffix(path, "/health") {
		expected := s.token()
		supplied := r.Header.Get("X-DeployFix-Token")
		if supplied == "" {
			supplied = r.URL.Query().Get("token")
		}
		if expected != "" && supplied != expected {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": map[string]any{"code": AuthErrorCode,
					"message": "缺少或错误的 X-DeployFix-Token"}})
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

// ── 端点 ─────────────────────────────────────────────────────────────────────

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.deps.Version,
		"protocol": s.deps.ProtocolVersion})
}

func (s *Server) protocol(w http.ResponseWriter, _ *http.Request) {
	pid := s.deps.PID
	if pid == 0 {
		pid = os.Getpid()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"protocol":  s.deps.ProtocolVersion,
		"transport": []any{"http+sse", "stdio"},
		"methods": []any{"hello", "capabilities", "ping", "session.start", "session.stop",
			"session.list", "session.replay", "approval.resolve", "selfcheck"},
		"engine": map[string]any{"version": s.deps.Version, "pid": pid},
	})
}

func (s *Server) storage(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.deps.Footprint())
}

func (s *Server) storageCleanup(w http.ResponseWriter, r *http.Request) {
	dryRun := false
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err == nil && body != nil {
		dryRun = truthy(body["dry_run"])
	}
	writeJSON(w, http.StatusOK, s.deps.CleanupTemp(dryRun))
}

func (s *Server) connections(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListRemotes()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"connections": rows})
}

func (s *Server) deployed(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListDeployed()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deployed": rows})
}

func (s *Server) sessions(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.ListSessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	if rows == nil {
		rows = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) sessionsGC(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.CollectSessions()
	if err != nil {
		writeError(w, http.StatusInternalServerError, -32603, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// settings `GET /api/v1/settings`：全部**可改**设置项 + 引擎版本（密钥类只回掩码）。
func (s *Server) settings(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.SettingsSnapshot()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["version"] = s.deps.Version
	writeJSON(w, http.StatusOK, payload)
}

// settingsPatch `PATCH /api/v1/settings`：改一批设置项 → 回"改完之后"的完整视图。
//
// 分工照抄参考实现：**设置项非法**（未知路径 / 类型不符 / 超范围）→ 400 + 原样文案；
// 其它异常 → 500。请求体解析失败当空 body（`with suppress` 同款）→ "没有要改的设置项"。
func (s *Server) settingsPatch(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body == nil {
		body = map[string]any{}
	}
	result, err := s.deps.SettingsApply(body["items"])
	if err != nil {
		if isSettingsError(err) {
			writeError(w, http.StatusBadRequest, InvalidParamsCode, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	payload, snapErr := s.deps.SettingsSnapshot()
	if snapErr != nil || payload == nil {
		payload = map[string]any{}
	}
	payload["result"] = result
	payload["version"] = s.deps.Version
	writeJSON(w, http.StatusOK, payload)
}

// capabilities `GET /api/v1/capabilities`：能力表（客户端 UI 的**唯一分支依据**）。
//
// `?refresh=true` 绕过 30s TTL 缓存重探（客户端装完容器后端 / 改完配置后带它复核）——
// 参考实现写的是 `use_cache=not refresh`，所以"参数缺席"与"参数为假"都走缓存。
// 响应体就是 `build_capabilities()` 的返回值本身（**不包信封**），`capabilities_missing`
// 由 `Build` 末尾追加（参考实现在路由里再赋一次值，等价）。
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	refresh := fastapiBool(r.URL.Query().Get("refresh"))
	payload, err := s.deps.Capabilities(refresh)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	// 能力表的**键序是契约**（`protocol / engine / host / container / …`，§10.4 第 49 条），
	// 而 `encoding/json` 只认 map（序列化时按键排序）→ 这一条走保序序列化器。
	writeJSONOrdered(w, http.StatusOK, payload)
}

// connectionCapabilities `GET /api/v1/connections/capabilities`：多目标能力矩阵。
//
// 三个查询参数的默认值与参考实现一致：`local=true`、`timeout=30`、`name` 可重复
// （`?name=prod-web&name=box5` 只取指定目标；一个都不给 = 全部已登记目标）。
func (s *Server) connectionCapabilities(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	local := true
	if raw := query.Get("local"); raw != "" {
		local = fastapiBool(raw)
	}
	timeout := 30
	if raw := query.Get("timeout"); raw != "" {
		if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			timeout = parsed
		}
	}
	var names []string
	if values, present := query["name"]; present {
		names = append([]string{}, values...)
	}
	payload, err := s.deps.ConnectionCapabilities(local, timeout, names)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	http.ServeFile(w, r, s.deps.IndexHTML)
}

// ── 入口清单 / 组件模板（`web/app.py` 的 `/api/meta` / `/api/templates*`）─────────

// metaEntries / metaAdvanced / metaSessionKinds / metaCapabilities 是 `/api/meta` body 里
// 那四段**静态字面量**（参考实现直接写在路由函数里）。它们的**键序与文案**都进 HTTP 契约
// （`TestMetaBodyMatchesGoldenSegments` 与 http 金标逐字比对）。
var (
	metaEntries = []any{
		pyjson.NewObjectFrom(
			pyjson.F("key", "ask"), pyjson.F("title", "自然语言"), pyjson.F("icon", "✦"),
			pyjson.F("hint", "一句话说清要做什么，自动判定部署 / 体检 / 排障")),
		// v0.51.0：环境自检不再做独立入口（用户报的：误点就立刻跳进自检）。
		pyjson.NewObjectFrom(
			pyjson.F("key", "templates"), pyjson.F("title", "组件模板"), pyjson.F("icon", "📦"),
			pyjson.F("hint", "一键生成可部署工程（flink / kafka / redis / nginx …）")),
		pyjson.NewObjectFrom(
			pyjson.F("key", "remotes"), pyjson.F("title", "远程目标"), pyjson.F("icon", "🖧"),
			pyjson.F("hint", "多台服务器：能力矩阵、远程部署、跨连接审批（deployfix remote 的图形版）")),
		pyjson.NewObjectFrom(
			pyjson.F("key", "settings"), pyjson.F("title", "设置"), pyjson.F("icon", "⚙"),
			pyjson.F("hint", "模型（名称/密钥/超时）、部署方式、自检开关、审批档位与更新通道")),
	}
	metaAdvanced = []any{
		pyjson.NewObjectFrom(pyjson.F("key", "auto"), pyjson.F("title", "自动判定"),
			pyjson.F("hint", "由 Agent 判定意图（推荐）")),
		pyjson.NewObjectFrom(pyjson.F("key", "deploy"), pyjson.F("title", "强制部署"),
			pyjson.F("hint", "直接走部署托底（mission=bringup）")),
		pyjson.NewObjectFrom(pyjson.F("key", "diagnose"), pyjson.F("title", "强制排障"),
			pyjson.F("hint", "直接走排障诊断（mission=\"\"）")),
	}
	metaSessionKinds = pyjson.NewObjectFrom(
		pyjson.F("persistent", "部署 / 排障：入库、进历史、可续诊与回放"),
		pyjson.F("transient", "环境自检：独立临时会话，完成即销毁、不进入历史"),
		pyjson.F("browse", "点历史会话：只读浏览 + 回放，需要继续时点「续诊」开新会话"),
	)
	metaCapabilities = pyjson.NewObjectFrom(
		pyjson.F("llm_stream", true), pyjson.F("events", true), pyjson.F("selfcheck", true),
		pyjson.F("approval", true), pyjson.F("replay", true), pyjson.F("settings", true),
	)
)

// meta `GET /api/meta`：入口清单 + 组件模板 + 能力标记（前端据此渲染布局）。
//
// body 的键序 = 参考实现那个 dict 字面量：version / entries / advanced / session_kinds /
// templates / container_env / capabilities（**响应体是契约**，所以走保序序列化器）。
func (s *Server) meta(w http.ResponseWriter, _ *http.Request) {
	templates, err := s.deps.MetaTemplates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if templates == nil {
		templates = []any{}
	}
	writeJSONOrdered(w, http.StatusOK, pyjson.NewObjectFrom(
		pyjson.F("version", s.deps.Version),
		pyjson.F("entries", metaEntries),
		pyjson.F("advanced", metaAdvanced),
		pyjson.F("session_kinds", metaSessionKinds),
		pyjson.F("templates", templates),
		pyjson.F("container_env", s.deps.ContainerEnvSummary()),
		pyjson.F("capabilities", metaCapabilities),
	))
}

// templates `GET /api/templates`：模板目录（每行带 `default_root`，前端预填部署目录）。
func (s *Server) templates(w http.ResponseWriter, _ *http.Request) {
	rows, err := s.deps.Templates()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if rows == nil {
		rows = []any{}
	}
	writeJSONOrdered(w, http.StatusOK, rows)
}

// templatePreview `GET /api/templates/{key}/preview`：按默认参数只渲染不落盘。
func (s *Server) templatePreview(w http.ResponseWriter, r *http.Request) {
	payload, err := s.deps.TemplatePreview(r.PathValue("key"))
	if err != nil {
		// 模板不存在 → FastAPI 的 `HTTPException(404, …)` 形状（`{"detail": …}`）。
		if isTemplateNotFound(err) {
			writeJSON(w, http.StatusNotFound, map[string]any{"detail": err.Error()})
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// isTemplateNotFound 区分"模板不存在"（→ 404 + 原样文案）与"模板自身渲染失败"（→ 500）。
func isTemplateNotFound(err error) bool {
	var notFound *intake.ErrTemplateNotFound
	return errors.As(err, &notFound)
}

// llmStatus `GET /api/v1/llm`：LLM 配置现状（**永不回显完整 key**，只回掩码与来源）。
//
// 响应体是**保序**的（键序 = 参考实现那个 dict 字面量 + 末尾 `update` 追加的三个键）。
func (s *Server) llmStatus(w http.ResponseWriter, _ *http.Request) {
	payload := s.deps.LLMStatus()
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// llmSetKey `POST /api/v1/llm/key`：写入 LLM key（落 `config.toml`，自动备份；不回显 key）。
//
// 请求体解析失败当空 body（`with contextlib.suppress(Exception)` 同款）→ "key 不能为空"。
// 校验失败 → 400 + **原样文案**；写盘失败 → 500。
func (s *Server) llmSetKey(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	var apiKey, provider any
	if body != nil {
		apiKey, _ = body.Get("api_key")
		provider, _ = body.Get("provider")
	}
	payload, err := s.deps.LLMSetKey(apiKey, provider)
	if err != nil {
		var invalid *llm.InvalidKeyError
		if errors.As(err, &invalid) {
			writeError(w, http.StatusBadRequest, InvalidParamsCode, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// readBody 读请求体（读不到 → 空字节，交给调用方走"空 body"那条路）。
func readBody(r *http.Request) []byte {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return nil
	}
	return data
}

// ── 用户第 3 条：预设表 / 取模型 / 测试连接（补迁移）──────────────────────────

// llmPresets `GET /api/v1/llm/presets`：预设表（**不联网**，读的是编译进去的那张表）。
func (s *Server) llmPresets(w http.ResponseWriter, _ *http.Request) {
	payload := s.deps.LLMPresets()
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// llmModels `POST /api/v1/llm/models`：联网取模型清单（闸门后面）。
//
// 请求体解析失败当空 body（与 `llmSetKey` 同款：`contextlib.suppress` 语义）——
// 空 body 也**合法**（回去问已配置的第一条 provider）。
func (s *Server) llmModels(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	provider, baseURL, apiKey := "", "", ""
	if body != nil {
		var ok bool
		provider, ok = validateStringField(w, body, "provider", false, "")
		if !ok {
			return
		}
		baseURL, ok = validateStringField(w, body, "base_url", false, "")
		if !ok {
			return
		}
		apiKey, ok = validateStringField(w, body, "api_key", false, "")
		if !ok {
			return
		}
	}
	payload, err := s.deps.LLMModels(provider, baseURL, apiKey)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// llmVerify `POST /api/v1/llm/verify`：真发一次最简请求（**补迁移**）。
//
// 失败（配置坏了 / provider 构造失败）→ 500 + 内部错误形状；逐 provider 的**业务结论**
// 一律在 200 的载荷里（`ok` / `results`），与参考实现一致。
func (s *Server) llmVerify(w http.ResponseWriter, r *http.Request) {
	var body *pyjson.Object
	if decoded, err := pyjson.DecodeObject(readBody(r)); err == nil {
		body = decoded
	}
	provider := ""
	if body != nil {
		var ok bool
		provider, ok = validateStringField(w, body, "provider", false, "")
		if !ok {
			return
		}
	}
	payload, err := s.deps.LLMVerify(provider)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// ── 识别面（`web/app.py` 的 `v1_detect`；P2 第十七块接线）────────────────────

// detect `POST /api/v1/detect`：现算一个本机目录的项目事实。
//
// 三条与参考实现逐字对齐的形状：
//
//   - **请求体缺 `location`** → FastAPI（pydantic）的 **422** + `{"detail":[{"input":…,
//     "loc":["body","location"],"msg":"Field required","type":"missing"}]}`（金标
//     `detect_bad_payload` 就是这一条）—— 不是 400、也不是 `{"message":…}`；
//   - **不是本机已存在的目录** → 400 + `{"message":"只能识别本机已存在的目录：<location>"}`
//     （路由自己 `JSONResponse(...)`，**不是** FastAPI 的 `HTTPException` 形状）；
//   - **推导失败**（`prepare_project` 抛）→ 400 + `{"message":"识别失败：<exc>"}`。
//
// 成功那条是**保序**的（`ok` 在最前）→ `writeJSONOrdered`。
func (s *Server) detect(w http.ResponseWriter, r *http.Request) {
	body, err := pyjson.DecodeObject(readBody(r))
	if err != nil {
		// 请求体不是 JSON 对象：FastAPI 回 `json_invalid` 那一族 —— 金标没覆盖它
		// （登记在 docs §12.16），这里按同一族的 422 处理，绝不当成"空 body"往下走。
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(nil,
			"json_invalid", "JSON decode error"))
		return
	}
	value, present := body.Get("location")
	if !present {
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(body,
			"missing", "Field required"))
		return
	}
	location, ok := value.(string)
	if !ok {
		// `location: 5` / `location: null`（类型不对）→ `string_type`。
		writeJSON(w, http.StatusUnprocessableEntity, fastapiValidation(value,
			"string_type", "Input should be a valid string"))
		return
	}
	payload, err := s.deps.Detect(location)
	if err != nil {
		if isDetectRejection(err) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"message": err.Error()})
			return
		}
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// isDetectRejection 区分"识别不了"（→ 400 + 原样文案）与"HTTP 层自己的故障"（→ 500）。
func isDetectRejection(err error) bool {
	var bad *intake.DetectBadLocationError
	var failed *intake.DetectFailedError
	return errors.As(err, &bad) || errors.As(err, &failed)
}

// ── 引擎分发包（`web/app.py` 的 `v1_remote_bundle`；P2 第十九块接线）────────────────

// remoteBundle `GET /api/v1/remote/bundle`：引擎分发包在哪（界面「首次推送引擎」预填）。
//
// 参考实现只有三行：`from deployfix.packaging import find_engine_bundle; return find_engine_bundle()`
// —— **没有异常分支**（"找不到"是 `found=false` 这条正常返回，不是错误码）。
// 响应体走保序序列化器（键序 = 那个 dict 字面量）。
func (s *Server) remoteBundle(w http.ResponseWriter, _ *http.Request) {
	payload, err := s.deps.Bundle()
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if payload == nil {
		payload = map[string]any{}
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// fastapiValidation 复刻 FastAPI（pydantic v2）的 422 body 形状。
//
// 键序无关（金标走 `CanonicalString`），但**字段名与文案**是契约。
func fastapiValidation(input any, kind, message string) map[string]any {
	return map[string]any{"detail": []any{map[string]any{
		"input": input,
		"loc":   []any{"body", "location"},
		"msg":   message,
		"type":  kind,
	}}}
}

// notFound FastAPI 的 404 形状（**不是** Go 默认的纯文本）。
func (s *Server) notFound(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotFound, map[string]any{"detail": "Not Found"})
}

// ── 小工具 ───────────────────────────────────────────────────────────────────

func (s *Server) token() string {
	if s.deps.Token == nil {
		return ""
	}
	return s.deps.Token()
}

func writeError(w http.ResponseWriter, status, code int, message string) {
	writeJSON(w, status, map[string]any{"error": map[string]any{"code": code,
		"message": message}})
}

// writeJSON 与 Starlette 的 `JSONResponse` 同形：紧凑分隔符 + `ensure_ascii=False`。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	text, err := compactJSON(payload)
	if err != nil {
		text = "{}"
	}
	_, _ = w.Write([]byte(text))
}

// writeJSONOrdered 与 `writeJSON` 同形，但**保持键序 + 紧凑分隔符**：先交给保序序列化器
// （`pyjson.SerializeCompact`，与协议帧同一个写法的紧凑版），它认不出来的类型再回落到
// `writeJSON`。
//
// 为什么需要它：`encoding/json` 只认 Go 的 map（序列化时**按键排序**），而能力表的键序是
// 参考实现 dict 字面量的顺序（`protocol / engine / host / container / …`，§10.4 第 49 条）——
// 那是客户端壳与诊断包直接读的文本，不该因为迁移而换个顺序。
func writeJSONOrdered(w http.ResponseWriter, status int, payload any) {
	text, err := pyjson.SerializeCompact(payload)
	if err != nil {
		writeJSON(w, status, payload)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}

func compactJSON(payload any) (string, error) {
	buffer := &bytes.Buffer{}
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(convert(payload)); err != nil {
		return "", err
	}
	return strings.TrimRight(buffer.String(), "\n"), nil
}

// convert 把保序对象折成编码器认识的形状（**保序**：`*pyjson.Object` 直接交给编码器会丢字段）。
func convert(value any) any {
	switch item := value.(type) {
	case *pyjson.Object:
		out := map[string]any{}
		for _, field := range item.Fields() {
			out[field.Key] = convert(field.Value)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, entry := range item {
			out[key] = convert(entry)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, convert(entry))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, convert(entry))
		}
		return out
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return number
		}
		if number, err := item.Float64(); err == nil {
			return number
		}
		return item.String()
	}
	return value
}

func truthy(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != "" && item != "0" && !strings.EqualFold(item, "false")
	case float64:
		return item != 0
	case json.Number:
		number, err := strconv.ParseFloat(item.String(), 64)
		return err == nil && number != 0
	}
	return true
}

// fastapiBool 复刻 FastAPI（pydantic）对 `bool` 查询参数的解析：`1/true/yes/on` → true、
// `0/false/no/off` → false（大小写不敏感），其余一律 false。
//
// 为什么单独写：`strconv.ParseBool` 只认 `1/t/T/TRUE/true/True` 这一族，`yes`/`on` 会直接报错，
// 而参考实现这两种都当真（金标里没有这两条边界用例，但客户端壳会带 `?refresh=1`）。
func fastapiBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// AuthError 便于调用方判类型（本包不导出自定义错误，只用它做文档）。
var AuthError = errors.New("缺少或错误的 X-DeployFix-Token")
