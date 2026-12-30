package agent

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/kb"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/models"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// ── 闸门（默认全关；命名沿用既有家族 `DEPLOYFIX_*_ALLOW_*`）──────────────────
//
// 这一层自己碰机器的三件事（用户明令，违反 = 这一轮白干）：
//
//   - **真出网**（LLM 对话 —— 这台机器的 WSL 网络模式见 `DECISIONS` D51：2026-09-19 那次事故当时是
//     mirrored，真出网把宿主应用打断网；**2026-09-22 用户已切 NAT**，但闸门仍按**政策**默认关，
//     docs §10.4 第 55 条）；
//   - **真起子进程**（回滚的 `docker compose down`）；
//   - **真写盘**（`transcript.jsonl` 追加 —— 轨迹落盘是"失败复盘的第一手材料"）。
//
// 前两道**沿用**既有的那一个环境变量名（这三处原语分别属于 llm / 回滚，重命名只会让
// 用户开一道闸门却漏掉另一处）；**写盘是本层新增的同类命名**。
const (
	// EnvAllowNetwork 闸门：LLM 出网。**与 `internal/llm` 逐字节相同**
	// （装配守卫有相等断言）—— 原语是 `llm.Gateway.Chat` 的 HTTP 交换。
	EnvAllowNetwork = llm.EnvAllowNetwork
	// EnvAllowSubprocess 闸门：回滚的 compose down 子进程。**与 intake / compose /
	// reuse / envfingerprint / sandbox / tools / verify / k8senv / selfcheck / deps /
	// engine 逐字节相同** —— 子进程那道闸门全树只有这一个名字。
	EnvAllowSubprocess = "DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS"
	// EnvAllowWrite 闸门：写会话目录（`transcript.jsonl`）。**本层新增的同类命名**
	// （与 deps / selfcheck / packaging / engine / install 的写闸门都不同名）。
	EnvAllowWrite = "DEPLOYFIX_AGENT_ALLOW_WRITE"
)

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
func GateNote(env string) string {
	return "未执行（闸门未开：" + env + "=1）"
}

// GatesClosedError 是业务层进门第一步交回的 error：把这一条动作需要的、**关着的**
// 每一道闸门逐条点名。
//
// 为什么要有它（§10.4 第 55 / 72 / 108 条）：闸门关着时**不许**落进参考实现里
// "试过了但失败"的形状 —— 那会让用户以为机器上真的试过了（去查 `ss -tlnp`、
// 去看 provider 到底哪个挂了）。这里是"一次都没试"。
type GatesClosedError struct {
	What string
	Envs []string
}

func (e GatesClosedError) Error() string {
	parts := make([]string, 0, len(e.Envs))
	for _, env := range e.Envs {
		parts = append(parts, env+"=1")
	}
	return e.What + "未执行（闸门未开：" + strings.Join(parts, "、") + "）"
}

// ClosedGates 逐条如实回答"这三道闸门里哪几道关着"（顺序固定：出网 / 子进程 / 写盘）。
func (d Deps) ClosedGates() []string {
	out := []string{}
	if GateClosedNetwork(d.GateEnv) {
		out = append(out, EnvAllowNetwork)
	}
	if GateClosedSubprocess(d.GateEnv) {
		out = append(out, EnvAllowSubprocess)
	}
	if GateClosedWrite(d.GateEnv) {
		out = append(out, EnvAllowWrite)
	}
	return out
}

// requireGates 进门第一步：需要的那几道闸门有一道关着 → **如实回"这一步没做"**。
func (d Deps) requireGates(what string, needs ...string) error {
	closed := d.ClosedGates()
	missing := []string{}
	for _, env := range closed {
		for _, need := range needs {
			if env == need {
				missing = append(missing, env)
			}
		}
	}
	if len(missing) > 0 {
		return GatesClosedError{What: what, Envs: missing}
	}
	return nil
}

// GateClosedNetwork 如实回答"LLM 出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowNetwork) }

// GateClosedSubprocess 如实回答"子进程闸门是不是关着"。
func GateClosedSubprocess(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowSubprocess)
}

// GateClosedWrite 如实回答"写盘闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool { return !gateenv.On(getenv, EnvAllowWrite) }

// ── 落痕哨兵（生产原语真的碰了几次机器；闸门关着时恒 0）────────────────────────
//
// 哨兵在**真出网 / 真起进程 / 真写盘之前** +1 —— 于是"闸门被绕开"在任何平台上都能被
// 断言（不会真的把机器碰一遍才发现）。
var (
	externalCalls atomic.Int64
	networkCalls  atomic.Int64
	writeCalls    atomic.Int64
)

// ExternalCalls 生产子进程原语真的起了几次进程（回滚的 compose down）。
func ExternalCalls() int64 { return externalCalls.Load() }

// NetworkCalls 生产出网原语真的发了几次 LLM 请求。
func NetworkCalls() int64 { return networkCalls.Load() }

// WriteCalls 生产写盘原语真的写了几次（transcript.jsonl 的 open 算一次）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把三个落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
func ResetSentinels() {
	externalCalls.Store(0)
	networkCalls.Store(0)
	writeCalls.Store(0)
}

// AddWriteSentinel 给生产写盘原语用（`ProbeWriteSentinels` 之外唯一 +1 的地方）。
func addSentinel(counter *atomic.Int64) { counter.Add(1) }

// ── 会话输入（对应参考实现 `Agent(gateway, registry, ctx, store, events)`）──────

// ChatFunc 是一次 LLM 对话（`gateway.chat(messages, schemas[, stream=True, on_delta=…])`）。
//
// `ErrStreamUnsupported` 是"网关不接受流式参数"的显式对位（参考实现捕 `TypeError`
// 之后关掉流式重试一次）。
type ChatFunc func(messages []any, schemas []any, stream bool, onDelta func(string)) (llm.Result, error)

// ErrStreamUnsupported 对应参考实现里 `chat(..., stream=True)` 抛出的 `TypeError`。
var ErrStreamUnsupported = errors.New("llm: 网关不接受流式参数")

// Registry 是工具注册中心的两面（`ToolRegistry.schemas()` / `.execute(name, args, ctx)`）。
type Registry interface {
	// Schemas 按注册顺序给全部 schema（喂给 LLM 的函数表）。
	Schemas() []any
	// Execute 执行一个工具（未知工具 / 工具异常都折成 `ok=false`，**不打断循环**）。
	Execute(name string, args *pyjson.Object, ctx *Context) tools.ToolResult
}

// Store 是会话落库（`SessionStore` 里 Agent 用到的七个方法）。
//
// **为什么方法不返回 error**：参考实现里 `store.*` 抛异常会直接打断会话；Go 侧把
// "落库失败"折在**装配层**（生产适配器转成 `state_warning` 事件，见 `system.go`），
// 于是"库坏了"不会让一次已经跑完的修复丢掉结论（有意差异，登记在 §13.7 ④）。
type Store interface {
	Create(sessionID string, projectRoot string, deployMethod string, payload *pyjson.Object)
	SetState(sessionID string, state string, iteration *int)
	SetSummary(sessionID string, summary string)
	SetTokens(sessionID string, usage *pyjson.Object)
	SetProjectFacts(sessionID string, facts *pyjson.Object)
	Commands(sessionID string) []*pyjson.Object
	Patches(sessionID string) []*pyjson.Object
}

// EmitFunc 是一条事件总线（Agent 自己的 / `ctx.events`）。
type EmitFunc func(kind string, payload *pyjson.Object)

// File 是一次追加写的句柄（`Path.open("a", encoding="utf-8")` 的返回值）。
type File interface {
	// Write `fh.write(text)`。
	Write(text string) error
	// Close 出 `with` 块（参考实现靠上下文管理器关闭）。
	Close() error
}

// FS 是这一层"写机器"的原语（写面生产实现挂写闸门 + 落痕哨兵）。
type FS interface {
	// OpenAppend `Path(p).open("a", encoding="utf-8")`。
	OpenAppend(path string) (File, error)
}

// Clock 是三件"读时钟"的事（假时钟让金标可复现）。
type Clock struct {
	// Monotonic `time.monotonic`（transcript 的 `t_ms` 基线）。
	Monotonic func() float64
	// Sleep `time.sleep`（LLM 故障退避）。
	Sleep func(seconds float64)
	// NowUTCISO `time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())`。
	NowUTCISO func() string
	// SleepUnless 是**可中断的** Sleep（v0.56.109，架构审查 P0-①）：返回 false = 等待
	// 期间被取消（调用方该立刻走取消出口）。
	//
	// ⚠ **nil-tolerant**（等价于"只调 `Sleep`、永不中断"）：金标与验收的假时钟不设这个
	// 字段 ⇒ 它们记录的 `sleep` 调用形状逐字节不变；只有生产装配（`agent.System`）装它。
	// 这是一处刻意的取舍 —— 让"取消响应性"这个用户可感知的行为**不付出金标代价**。
	SleepUnless func(seconds float64, cancelled func() bool) bool
}

// HarvestInput 是案例沉淀的入参（`harvest_session(...)` 的逐项对位）。
//
// **类型别名**（不是又一个同名结构）：写面（`kb.HarvestSession`）与这个注入点收的是
// 同一份入参，两份结构迟早漂出字段差异；`internal/kb` 是最底那一层（它不 import 本包，
// 不构成环），所以真相那一份放在 `kb.HarvestInput`，这里只留一个名字。
type HarvestInput = kb.HarvestInput

// Context 是 Agent 读的会话上下文（对应参考实现的 `ToolContext` 视图）。
//
// **为什么不直接嵌 `tools.ToolContext`**：`deploy_options` 与 `env` 在参考实现里是
// **字典**（`model_dump()` 的顺序进首条用户消息，§10.4 第 49 条），而
// `tools.ToolContext` 用的是 Go map（无插入序）。这里让顺序敏感的输入保持
// `*pyjson.Object`，同时把 `ToolContext` 原样带着（工具执行要用它）。
type Context struct {
	// ToolContext 传给工具执行（`registry.execute(name, args, ctx)`）。
	ToolContext *tools.ToolContext
	// Project 项目画像。
	Project models.ProjectProfile
	// EnvDict `ctx.env.model_dump()`（保序）。
	EnvDict *pyjson.Object
	// Config `ctx.config`（`[agent]` 段的来源）。
	Config map[string]any
	// Events `ctx.events`（会话创建 / 计划获批两条事件走它）。
	Events EmitFunc
	// SessionDir 会话目录。
	SessionDir string
	// Mission ""=排障 | "bringup"=部署托底。
	Mission string
	// DeployOptions 用户确认的部署要求（保序）。
	DeployOptions *pyjson.Object
	// DeployMode 部署方式偏好：auto|container|local。
	DeployMode string
	// DepsReady 依赖栈就绪描述。
	DepsReady []string
	// ResumeInfo 续诊种子上下文。
	ResumeInfo string
	// SessionID 会话 id（`Run` 开始时注入；供工具审计落库）。
	SessionID string
	// ToolOutputChars 回传 LLM 的工具输出上限。
	ToolOutputChars int
	// RequestApproval 审批应答器（计划审批；命令审批在工具层）。
	RequestApproval func(tools.ApprovalRequest) bool
	// AskUser 是 `ask_user` 的应答器（v0.56.190）：**阻塞**等用户回答一句话。
	//
	// 返回 `(answer, answered)` 两格：`answered=false` 表示"没问到"（这个装配里没有
	// 提问通道 / 用户超时 / 用户点了跳过）—— 与"用户答了空串"必须分开，
	// 否则模型会把"没人答"当成"用户说要空"。
	//
	// nil = 这个环境里问不了用户（CLI / agentstdio / 金标假件）⇒ `onAskUser` 回一句
	// "这个环境里问不到用户"并让模型自己定，**不伪造答案**。
	AskUser func(question string, options []string) (string, bool)
	// RequestBudget 预算询问（**非阻塞**：推卡片即返回，见 D16）。
	RequestBudget func(info *pyjson.Object) string
	// TakeBudgetChoice 取用户"迟到"的预算选择（不阻塞）。
	TakeBudgetChoice func() string
	// Cancelled 会话是否被用户取消。
	Cancelled func() bool
	// IO 命令输出落盘句柄（可为 nil）。
	IO *tools.RunIO
	// Components 本会话的**组件清单**（v0.56.60，用户第 2 条：前后端分离两仓）——
	// 主项目之外用户又接入的仓库（角色 / 地址 / 根目录 / 端口），**保序**（接入顺序）。
	// 空 = 老行为：`contextObject` 里那一格是空数组 ⇒ 首条用户消息逐字节不变。
	Components []any
	// SiblingRepos **探测到的兄弟仓库**（v0.56.76：交付面被切走）。
	//
	// 与 `Components`（用户**已经接入**的）**不是一回事**：这一格是"**还没接入、但证据显示
	// 存在**"的候选 —— 子目录文档里的仓库地址 / `.gitmodules` / compose 的 `build.context`
	// 指向仓库内不存在的目录（真实现见 `intake.Deps.SiblingRepos`）。
	//
	// 为什么要有它（用户原话）：「我给 deployfix 一个地址，其中包含前端和后端，但是是分离的
	// 仓库，正常来讲应该询问用户需要部署哪些吧，而不是自己闷头干只弄出来一个后端，然后直接把
	// 前端丢了」。真实事故里 agent **手里已经有全部证据**却没升级成结论，范围被静默缩成一个
	// 后端。这一格就是喂给提示词的原料 —— 让模型在 `submit_plan` 的**首项**必须先把交付范围
	// 摆到用户面前。
	//
	// 空 = 老行为：`contextObject` 里那一格是空数组 ⇒ 首条用户消息逐字节不变。
	SiblingRepos []any
	// RequiredServices **待交付的外部服务**（v0.56.103，P0-①：交付面第二等交付单元）。
	//
	// 与上面两格**并列而不是复用**：
	//
	//	Components      用户**已经接入**的仓库（有根目录）
	//	SiblingRepos    **探测到、还没接入**的兄弟仓库（键是 label/kind/source/missing_path）
	//	这一格           **本工程还依赖哪些外部服务**：数据库 / 缓存 / 消息队列，以及
	//	                「本仓库假定后端在 http://host:port」这条被切走的后端
	//
	// 为什么不塞进 `SiblingRepos`：那一格的语义是"**另一个仓库**"（键 `label` / `source` /
	// `missing_path` 全是仓库的坐标），而 mysql/redis 不是仓库、没有 `missing_path`、也不该
	// 被当成"要 clone 的东西"。两件事搅成一件，用户看到的勾选框就会既列仓库又列中间件。
	//
	// 为什么要有它（真实事故，两次：会话 `se10b382021` 与 `s9a53d4386f`）：用户要求"前后端
	// 全量部署"，引擎把前端起了起来、`http_probe` 回 200，就宣判成功 —— 而**后端与 MySQL /
	// Redis 一个都没配**（`D:\LabSystem` 现场：`vite.config.js` 写着"后端接口
	// http://localhost:8080"，`README.md:15` 写着"配套后端代码仓库地址"，一条都没进过任何
	// 交付单元的台账）。这一格就是那本台账。
	//
	// 每条的形状：`{kind, port?, database?, source, evidence, note?}`（`evidence` 必须能回溯到
	// 盘上某个文件；**没有证据的一条都不许进** —— 认不出就不猜，与 `SiblingRepos` 同一口径）。
	// 合成器与那两条纪律见同包 `RequiredServices`（`required_services.go`）。
	//
	// 空 = 老行为：`contextObject` 里那一格是空数组 ⇒ 首条用户消息逐字节不变。
	RequiredServices []any
	// ServiceUnits **同一个仓库里挂着的多个交付单元**（v0.56.197，用户 m00535 第 0 条）。
	//
	// 与上面三格都不同：这是**本仓库内部**、根目录之下、各自带部署形态的子目录
	// （真实现见 `intake.Deps.FindServiceUnits`）。
	//
	//	Components       用户**已经接入**的仓库（在根目录之外）
	//	SiblingRepos     **探测到、还没接入**的兄弟仓库（在根目录之外）
	//	RequiredServices 本工程依赖的外部服务（数据库/缓存）
	//	这一格           本仓库**自己**根下并列的多个可部署单元
	//
	// 为什么要有它（真机仓库 `gitee.com/YuYangIos/docker-deployment`）：根目录下没有
	// compose、没有 Dockerfile、没有标准名脚本，而 `services/` 下并列着 10 个互不相干的
	// compose 工程。`FindCompose` 只看根 + 7 个白名单目录名 ⇒ 看不见 `services/*`；
	// `FindScript` 的候选表里没有 `start-jmx.sh`；`nestedProjectRoot` 只在**恰好一个**
	// 子目录时下移 ⇒ 三条全不命中 ⇒ 落 `local`/`unknown` ⇒ 登记成 `form=local` +
	// `entry=start-jmx.sh` ⇒ 界面上「一键启动」**点下去什么都起不来**。
	//
	// 这一格就是那本台账：让模型知道"这个仓库不是一个工程，是 N 个"，并逐个登记。
	// 每条形状：`{root, name, method, compose_file?}`。
	//
	// 空 = 老行为：`contextObject` 里那一格是空数组 ⇒ 首条用户消息逐字节不变。
	ServiceUnits []any
	// ExtraMessages 会话**进行中**追加的用户消息（同一批：`POST /api/sessions/{id}/attach`）。
	// 每轮开工前抽干一次；**nil = 没这条通道**（CLI / 金标 / 单测）⇒ 一次都不调用，
	// 既有行为逐字不变。
	ExtraMessages func() []string
}

// envObject 安全取 env（nil → 空对象，绝不 panic）。
func (c *Context) envObject() *pyjson.Object {
	if c.EnvDict == nil {
		return pyjson.NewObject()
	}
	return c.EnvDict
}

// toolContext 取工具上下文（nil → 空上下文，绝不让 registry 拿到 nil）。
func (c *Context) toolContext() *tools.ToolContext {
	if c.ToolContext == nil {
		return &tools.ToolContext{}
	}
	return c.ToolContext
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Deps 是这一层的注入面（**19 个注入点**）。
//
// 规矩（与 `internal/deps` / `internal/engine` / `internal/install` 一致）：
// **`Require()` 逐项写 `== nil`**（不许装箱进 `any` 再判空，§10.4 第 69 条）；
// **没填 → 那条判据变成假的 → 当场 panic 点名**。
type Deps struct {
	// Chat LLM 对话原语（**出网**；生产实现挂网络闸门 + 落痕哨兵）。
	Chat ChatFunc
	// Verdict 终局判定的**轻量**LLM 调用（`_run_verdict`：retries=1、超时上限 60s）。
	//
	// 为什么是独立的注入点：参考实现在那里**新建了一个 gateway**（不同的 timeout /
	// retries），与主对话不是同一条原语路径；混用会让"降级判定"这次调用算进主对话的重试口径。
	Verdict ChatFunc
	// UUID `uuid.uuid4().hex`（会话 id 的随机源；金标用假件让它可复现）。
	UUID func() string
	// Registry 工具注册中心（schemas + execute）。
	Registry Registry
	// Store 会话落库。
	Store Store
	// Emit Agent 自己的事件总线（状态变化 / 用量 / 护栏警告 / 里程碑…）。
	Emit EmitFunc
	// EmitCtx `ctx.events`（会话创建 / 计划获批）。
	EmitCtx EmitFunc
	// Clock 时钟三件事。
	Clock *Clock
	// FS 写盘原语（`transcript.jsonl`；生产实现挂写闸门 + 落痕哨兵）。
	FS FS
	// ComposeHint `_compose_command_hint()`：本机**真实可用**的 compose 命令
	// （参考实现里真起子进程探测；生产实现挂子进程闸门，关着 → `""`）。
	ComposeHint func() string
	// RefreshFacts 复刻 `_refresh_project_facts` 里"重新探测"那一步
	// （`intake/discover.py` 的 `refresh_facts(project)` + `facts_of(project)`）。
	//
	// **P3 第十四块已接线**：生产装配接 `intakeDeps.RefreshFacts` + `intake.FactsOf`
	// （判据层早就迁完了，缺的只是这一行）。返回 `(新画像, 事实对象, error)`。
	RefreshFacts func(project models.ProjectProfile) (models.ProjectProfile, *pyjson.Object, error)
	// HarvestCase 成功后沉淀案例（`kb.harvest.harvest_session`）。
	//
	// **P3 第十四块已接线**：生产装配接 `kb.HarvestSession`（真写 `kb.db`，闸门
	// `DEPLOYFIX_KB_ALLOW_WRITE`）；KB 不可用时仍由调用方发一条 `state_warning`
	// （参考实现的 `except Exception` 分支，不变）。
	HarvestCase func(HarvestInput) (*pyjson.Object, error)
	// HarvestIndex write-through 索引（`kb.search.harvest_index_case(config, case)`）——
	// 案例即时进入 bm25+向量检索。
	//
	// 与 `HarvestCase` **分开**的理由：参考实现里 `harvest_index_case` 在
	// `case_harvested` 事件**之后**才调；合成一个注入点，事件次序就永远对不上。
	HarvestIndex func(caseObj *pyjson.Object) error
	// FindCompose `intake.deploy_detect.find_compose(root)`（回滚用）。
	FindCompose func(projectRoot string) *string
	// ResolveCompose `services.compose.resolve_compose()`（回滚用）。
	ResolveCompose func() []string
	// WithFile `services.compose.with_file(base, compose_file)`（回滚用；`nil` = 没有 -f）。
	WithFile func(base []string, composeFile *string) []string
	// RunSubprocess `subprocess.run(argv, cwd=…, capture_output=True, text=True,
	// timeout=300, check=False)`（**回滚的 compose down**；生产实现挂子进程闸门 +
	// 落痕哨兵）。返回 `(returncode, stderr)`（超时是整秒 —— 参考实现写死 `300`）。
	RunSubprocess func(argv []string, cwd string, timeoutSeconds int) (int, string)
	// ReadText `Path(p).read_text(encoding="utf-8")`（回滚读 `bg_pids.json`）。
	ReadText func(path string) (string, error)
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（§10.4 第 69 / 80 / 182 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.Chat == nil, "Chat")
	add(d.Verdict == nil, "Verdict")
	add(d.UUID == nil, "UUID")
	add(d.Registry == nil, "Registry")
	add(d.Store == nil, "Store")
	add(d.Emit == nil, "Emit")
	add(d.EmitCtx == nil, "EmitCtx")
	add(d.Clock == nil, "Clock")
	add(d.FS == nil, "FS")
	add(d.ComposeHint == nil, "ComposeHint")
	add(d.RefreshFacts == nil, "RefreshFacts")
	add(d.HarvestCase == nil, "HarvestCase")
	add(d.HarvestIndex == nil, "HarvestIndex")
	add(d.FindCompose == nil, "FindCompose")
	add(d.ResolveCompose == nil, "ResolveCompose")
	add(d.WithFile == nil, "WithFile")
	add(d.RunSubprocess == nil, "RunSubprocess")
	add(d.ReadText == nil, "ReadText")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("agent: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 Chat 会话一步都走不了、缺 Registry 工具调用静默变成空结果、" +
			"缺 Store 状态与结论不落库、缺 Clock 假时钟失效、缺 FS 轨迹丢失、" +
			"缺 GateEnv 闸门判定失效 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"；
// 改一个要同步改四处：`Require()`、`assembly_test.go` 的两张表、真机验收 `acceptance/34`）。
func InjectionPointCount() int { return 19 }

// ── 小工具 ──────────────────────────────────────────────────────────────────

// isGateClosed 认出"闸门关着"这一类错误。
func isGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var typed GatesClosedError
	return errors.As(err, &typed)
}

// pyIntOr 复刻 `int(x or default)`：假值（None/""/0/False/[]）走 default，其余按
// 参考实现的 `int(...)` 逐档折算（含 `json.Number` 那一档 —— §10.4 第 158 条）。
func pyIntOr(value any, fallback int) int {
	if isFalsy(value) {
		return fallback
	}
	switch typed := value.(type) {
	case string:
		if text, ok := parseIntLiteral(typed); ok {
			return text
		}
		return fallback
	case float64:
		return int(typed)
	case int:
		return typed
	case int64:
		return int(typed)
	}
	if text, ok := parseIntLiteral(pyStr(value)); ok {
		return text
	}
	return fallback
}

// isFalsy 复刻 Python 的真值判定（`0` / `0.0` / `""` / `False` / `None` / `[]` / `{}`）。
//
// **`json.Number` 那一档必须有**（§10.4 第 158 条：真解码器给的就是它 ——
// 漏了它 `"0"` 会被当成"有个值"）。
func isFalsy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case bool:
		return !typed
	case string:
		return typed == ""
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case []any:
		return len(typed) == 0
	case *pyjson.Object:
		return typed == nil || typed.Len() == 0
	case map[string]any:
		return len(typed) == 0
	}
	if number, ok := numberText(value); ok {
		return number == "0" || number == "0.0"
	}
	return false
}

// numberText 把 `json.Number` 之类的数字字面量折成文本（非数字 → false）。
func numberText(value any) (string, bool) {
	if text, ok := value.(interface{ String() string }); ok {
		switch value.(type) {
		case *pyjson.Object:
			return "", false
		}
		return text.String(), true
	}
	return "", false
}

// pyStr 复刻 `str(x)` 的标量子集（容器留给调用方 —— §10.4 第 173 / 178 条）。
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case string:
		return typed
	case float64:
		return pyjson.FormatFloat(typed)
	case int:
		return itoa(typed)
	case int64:
		return itoa(int(typed))
	}
	if number, ok := numberText(value); ok {
		return number
	}
	return fmt.Sprintf("%v", value)
}

// parseIntLiteral 复刻 `int("12")`（非法 → false）。
func parseIntLiteral(text string) (int, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, false
	}
	negative := false
	if trimmed[0] == '+' || trimmed[0] == '-' {
		negative = trimmed[0] == '-'
		trimmed = trimmed[1:]
	}
	if trimmed == "" {
		return 0, false
	}
	value := 0
	for _, char := range trimmed {
		if char < '0' || char > '9' {
			return 0, false
		}
		value = value*10 + int(char-'0')
	}
	if negative {
		value = -value
	}
	return value, true
}

// itoa 是 `str(int)`（负号也算一位）。
func itoa(value int) string {
	return fmt.Sprintf("%d", value)
}
