// Package intake 是「组件模板 / 部署工程生成」那一层
// （**行为等价**迁移自 src/deployfix/intake/scaffold.py，678 行）。
//
// 一句话：把"我要一个 redis / mysql / flink"变成一份可以直接 `docker compose up -d`
// 的工程（`~/deployfix-workspace/<组件>/`），并附带 `.deployfix-scaffold.json`
// （镜像/端口/内存/磁盘/健康地址），供部署前自检与验证引擎复用 —— 避免"生成时知道、
// 部署时又猜"。它是 `/api/meta` 的 `templates` 段、`/api/templates`、
// `/api/templates/{key}/preview` 与 CLI `deployfix templates` 的共同底座。
//
// # 参考实现的三条设计原则（照抄）
//
//   - **模板优先**：16 个内置模板（`templates/*.toml`）确定性渲染，参数化 + 可回归测试；
//     模板里写死踩过的坑（FLINK_PROPERTIES、KRaft 单节点、强制 LF 换行、checkpoint 卷）。
//   - **LLM 兜底**：模板覆盖不到的组件才交给 LLM 生成 compose，生成后必须人工过目。
//   - **密值不进工程**：模板参数里的密码类值只写 `~/.deployfix/secrets/`，工程里只留
//     `${ENV}` 引用（v0.49.0，用户明令）。
//
// # 本包搬了什么、没搬什么（诚实登记）
//
// **搬完了**（`scaffold.py` 的模板面 + 生成面）：`Param` / `RenderedProject` / `Template`
// 三个数据类、`validate_templates`、`_declarative_builder`、`template_from_toml`、
// `load_templates`、`find_template` / `match_templates` / `_exact_hit`、`template_keys` /
// `template_catalog` / `get_template`、`default_params` / `validate_params` / `split_params`、
// `default_workspace`、`generate_project` / `_start_script` / `_compose_cmd_text`、
// `read_meta`、`generate_with_llm` / `_extract_yaml` / `_facts_from_compose`（含那个 Flink 钩子）。
//
// **两处"响亮登记的未迁移"都已经接上真实现**（登记更新在 §12.17）：
//
//   - `Gateway`（`deployfix.llm.gateway.LLMGateway`）→ **已接上真实现**（`internal/llm`，
//     P2 第十五块）：`LLMGateway(retries_per_provider=1, timeout=60.0).chat(...).content or ""`。
//     那一层**自己还有一道出网闸门**（`DEPLOYFIX_LLM_ALLOW_NETWORK`），与本层的
//     `DEPLOYFIX_INTAKE_ALLOW_LLM` 是两道独立的闸门（**默认都关着**）。
//   - `YAML`（PyYAML 的 `yaml.safe_load`）→ **已接上真实现**（`internal/pyyaml`，P2 第十八块）：
//     结构与 v3 借 `gopkg.in/yaml.v3`，**类型解析按 PyYAML 的表自己算**（`yes`/`no` 是布尔、
//     `1e3` 是字符串、`1:30` 是 90 —— 与 v3 自己的 YAML 1.2 结论不同）。它**不读机器**
//     （纯文本 → 值），所以既不挂闸门、也不进落痕哨兵。
//   - `ComposeCmd`（`services.compose.resolve_compose`）→ **已接上真实现**
//     （`internal/compose`，P2 第十八块）：它会真跑 `docker compose version` 之类的**探测子进程**，
//     闸门在**生产原语**上（`DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS`，默认关着）；关着时探测
//     一律"没探到" → 调用方（`_compose_cmd_text`）**照参考实现**回落到 `docker compose`
//     （参考实现在"机器上没有 compose"时给的就是这个结果）。
//
// **没搬的**（同一包的兄弟模块）：`refresh_facts`（`discover.py` 的刷新面，下一轮）。
// `scaffold.py` **不依赖** `reuse.py`，所以它们不在本轮的契约域里（各自有自己的域）。
//
// **没搬的一处死代码**：`_SafeDict`（`format_map` 的兜底字典）在参考实现里**从来没被用过**
// （渲染走的是 `services.render_placeholders`）→ 忠实起见不搬，登记在 docs。
//
// # 安全铁律（用户明令，违反 = 这一轮白干）
//
// 这台机器的 WSL 网络模式见 `DECISIONS` D51（2026-09-19 那次事故当时是 mirrored；2026-09-22 用户已切 NAT）：真出网 / 真起子进程这类动作把宿主应用打断过网
// （docs §10.4 第 55 条，代价是重启电脑）。所以本层会碰外部世界的两条路都挂**显式闸门**，
// 默认关着：
//
//	DEPLOYFIX_INTAKE_ALLOW_LLM=1          真调用大模型生成 compose
//	DEPLOYFIX_INTAKE_ALLOW_CLONE=1        真 `git clone`（出网）
//	DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS=1   真起子进程（`git rev-parse` / compose 探测）
//
// **第二道闸门在下一层**（P2 第十五块接上 `internal/llm` 之后）：
// `DEPLOYFIX_LLM_ALLOW_NETWORK=1` 才真出网。两道闸门**默认都关着**，各管各的：
// 本层这道管"要不要发起 LLM 兜底"，`internal/llm` 那道管"要不要真发 HTTP"。
//
// 闸门关着时 `GenerateWithLLM` **进门第一步**就返回 `ErrLLMGateClosed`（点名闸门 +
// 第 55 条）：**不碰 gateway、不解析 YAML、不写盘**，也**不返回**参考实现里
// "LLM 兜底失败 → None（调用方回退到手动给路径）"那个**看起来像失败过**的形状
// —— 我们压根没试过。只**读**仓库数据文件（16 个模板 TOML）不挂闸门。
//
// # 生产装配
//
// `System(SystemOptions)` 一处集中装配（照 `internal/capabilities` / `internal/toolchain`
// 的模式），8 个注入点由 `Deps.Require()` **逐个点名**：缺哪个 panic 哪个。
package intake

import (
	"errors"
	"os"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/shellenv"
)

// META_NAME 生成工程随附的元数据文件名（`preflight/selfcheck` 与验证引擎都读它）。
const META_NAME = ".deployfix-scaffold.json"

// DefaultWorkspace 默认工程目录（`[scaffold].workspace` 未配时用它，`~` 由注入点展开）。
const DefaultWorkspace = "~/deployfix-workspace"

// DefaultSecretSaveHint 密值参数的默认提醒（用户可见文案，逐字进契约）。
const DefaultSecretSaveHint = "这份值请自行妥善保存：只写到本机敏感目录，不写进项目、日志与会话记录"

// DefaultCompose 参考实现里 `_compose_cmd_text` 的兜底（compose 探测失败时用它）。
const DefaultCompose = "docker compose"

// ── 安全闸门 ────────────────────────────────────────────────────────────────

// EnvAllowLLM 闸门：真调用大模型生成 compose（`generate_with_llm`）。
const EnvAllowLLM = "DEPLOYFIX_INTAKE_ALLOW_LLM"

// ErrLLMGateClosed 闸门关着时 `GenerateWithLLM` 交回的 error。
//
// 它**不是**"LLM 兜底失败"（参考实现里那条返回 None 的分支）：那是"试过、没成"，
// 而这里**一次都没试**。两者在用户那里必须分得开（docs §10.4 第 55 / 72 条）。
var ErrLLMGateClosed = errors.New(
	"LLM 兜底生成未进行（闸门未开：" + EnvAllowLLM + "=1 —— 真调用大模型会出网，" +
		"见 docs/dev/go-architecture.md §10.4 第 55 条）")

// ErrTemplateNotFound 模板 key 不存在（`/api/templates/{key}/preview` 的 404 用它）。
type ErrTemplateNotFound struct{ Key string }

func (e *ErrTemplateNotFound) Error() string { return "模板不存在：" + e.Key }

// TemplateError 模板注册表/模板自身有问题（key 重复 / 别名冲突 / 别名过短 / 缺 files）。
//
// 与参考实现的 `TemplateError(ValueError)` 同名同义：这些是"导入期就该炸"的错误，
// 不允许在用户机器上静默选错组件。
type TemplateError struct{ Message string }

func (e *TemplateError) Error() string { return e.Message }

// ── 落痕哨兵 ────────────────────────────────────────────────────────────────
//
// 生产装配下那三个"会碰外部世界"的原语（gateway / runner / clone）被调用了几次。
// 闸门关着时它必须恒为 0 —— 这是"闸门被绕开"这件事在单测里的**唯一观测点**
// （单测拿不到"真的出网了没有"，但拿得到"碰没碰那个原语"）。
//
// **为什么 YAML 不在这里**：`internal/pyyaml` 是纯文本 → 值，一个机器字节都不读
// （docs §10.4 第 87/105 条：`calls` 是"读了哪些机器"的清单，不是执行流水账）。
// **为什么 compose 探测不在这里**：它有自己的一层与自己的计数器
// （`internal/compose` 的 `ProbeCalls()`，闸门也在那一层）—— 本包的适配器只做转发。
var externalCalls atomic.Int64

// ExternalCalls 返回生产原语被调用的累计次数（落痕哨兵）。
func ExternalCalls() int64 { return externalCalls.Load() }

// ResetExternalCalls 把落痕哨兵清零（单测/验收用；生产代码不调它）。
func ResetExternalCalls() { externalCalls.Store(0) }

// ── 注入点 ──────────────────────────────────────────────────────────────────

// FS 是"读/写这台机器"的文件系统面（工程落盘 + `read_meta`）。
//
// 参考实现用的是 `Path` 的那几个问法，缺一不可：
//
//	Exists   = `Path(p).exists()`            —— 工程目录非空判定
//	IsDir    = `Path(p).is_dir()`            —— 同上（`iterdir` 只对目录有意义）
//	ListDir  = `Path(p).iterdir()`           —— `any(root.iterdir())` 只关心"空不空"
//	MkdirAll = `Path(p).mkdir(parents=True, exist_ok=True)`
//	WriteText= `Path(p).write_text(text, encoding="utf-8", newline="\n")`（**LF 强制**：
//	           CRLF 脚本挂进 Linux 容器会报 no such file or directory）
//	ReadText = `Path(p).read_text(encoding="utf-8")`
//	RemoveAll= `shutil.rmtree(p, ignore_errors=True)`（克隆失败后清半成品；错误一律吞掉）
type FS interface {
	Exists(path string) bool
	IsDir(path string) bool
	ListDir(path string) ([]string, error)
	MkdirAll(path string) error
	WriteText(path, content string) error
	ReadText(path string) (string, error)
	RemoveAll(path string) error
}

// ExpandUser 是 `Path.expanduser()` 的注入点（HOME 属于跑测试/跑验收那台机器）。
type ExpandUser func(path string) string

// Secrets 是敏感数据仓（`deployfix.secrets_store`）的注入点。
//
// `slug_for` **不在**这里：它是纯函数（字符串 → 字符串），不是"读机器"
// （docs §10.4 第 87 条）→ 直接用 `internal/secrets.SlugFor`。
//
// `Config` 由实现自己绑（参考实现把 `config` 一路透传给 `secrets_store.load/save`）。
type Secrets interface {
	Load(slug string) map[string]string
	Save(slug string, values map[string]string) (string, error)
}

// ComposeCmd 是 `services.compose.resolve_compose()` 的注入点（`internal/compose` 的真实现
// **会真跑探测子进程**，闸门在那一层的生产原语上）。
type ComposeCmd func() ([]string, error)

// ChatMessage 是一轮对话消息（`{"role": …, "content": …}`）。
type ChatMessage struct {
	// Role 角色（`user` / `system` / …）。
	Role string
	// Content 正文（`generate_with_llm` 把 600 字之后的输入截掉）。
	Content string
}

// Gateway 是 LLM 网关的注入点（`LLMGateway.chat(messages, temperature=0)`）。
type Gateway interface {
	Chat(messages []ChatMessage, temperature float64) (string, error)
}

// ClassifyGateway 构造意图判定用的网关（`intent.gateway_for_config(config,
// retries_per_provider=1)`）。
//
// **为什么是"构造函数"而不是一个现成的 `Gateway`**：参考实现在**每次判定时**新建网关 ——
// provider 链与 `[llm].timeout_s` 都来自**当次传入的 config**，而 sticky 顺位/直连记忆
// 不跨调用残留。给它一个固定实例就等于把那两件事弄丢了（`gateway_for_config` 的注释：
// "在此之前的意图判定丢了 config 参数"）。返回 error 的那一档 = "网关都建不起来"
// ⇒ `classify_intent` 直接走关键词兜底。
type ClassifyGateway func(config map[string]any) (Gateway, error)

// PortProbe 是端口占用探测的注入点（`socket` 的 bind 试探，`probe_port_in_use`）。
//
// `true` = 端口已被占用。**本层唯一的机器原语**：金标/真机验收喂假件
// （"哪些端口被占"由用例声明），生产接 `net.Listen` 一下再关掉的真实现。
type PortProbe func(port int) bool

// YAMLLoader 是 `yaml.safe_load` 的注入点（把 compose 文本解析成 dict）。
type YAMLLoader func(text string) (any, error)

// Reuse 是 `intake/reuse.py` 那一层的注入点（**`prepare_project(dest_dir=…)` 的复用判定**）。
//
// 为什么单列一个接口而不是直接在 intake 里实现：那一层的探测面（文件系统 + git 子进程）
// 比本层的 `DetectFS` 宽得多（`os.scandir` / `Path.stat`），而本层只用得到**两个**动作 ——
// 把整层接成接口，金标重放才能用**真实现 + 假原语**（`internal/reuse` 的 `Deps`），
// 而不是在本层再写一份"看起来像"的假复用判定。
type Reuse interface {
	// RemoteOf = `reuse.remote_of(root)`（目录里那个仓库的 origin；不是仓库 → ""）。
	RemoteOf(root string) string
	// SameOrigin = `reuse.same_origin(root, url)`（是不是**同一个仓库**）。
	SameOrigin(root string, url *string) bool
}

// Deps 是这一层的注入面（对应参考实现里那些"读/写机器"的模块级名字）。
type Deps struct {
	// FS 工程落盘 + `read_meta` 的文件系统面。
	FS FS
	// DetectFS 形态识别面的**只读**文件系统面（`intake/locations.py` / `stack_detect.py` /
	// `deploy_detect.py` 里 `Path` 的那些问法）。与 `FS` 故意分开：那一层不写盘。
	DetectFS DetectFS
	// Which `shutil.which`（`shellenv.script_argv` 挑 shell/解释器时问它）。
	Which shellenv.Which
	// ExpandUser `~` 展开（`default_workspace` / `out_dir`）。
	ExpandUser ExpandUser
	// Secrets 敏感数据仓（只存密值；工程里只留 `${ENV}`）。
	Secrets Secrets
	// ComposeCmd compose 命令探测（真实现 `internal/compose`；闸门关着时"没探到" → 回落默认）。
	ComposeCmd ComposeCmd
	// Gateway LLM 网关（**只在闸门开着时才会被调用**）。
	Gateway Gateway
	// YAML YAML 解析（真实现 `internal/pyyaml`；**不读机器**，任何闸门下都能用）。
	YAML YAMLLoader
	// Templates 加载好并**自检过**的模板注册表（参考实现的模块级 `TEMPLATES`）。
	Templates *Registry
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
	// ── P3 第十块：三个补盲模块（`intent` / `deploy_options` / `env_requirements`）──────
	//
	// ClassifyGateway 意图判定用的网关构造（`intent.gateway_for_config`）。
	ClassifyGateway ClassifyGateway
	// PortProbe 端口占用探测（`deploy_options.probe_port_in_use`；**本层唯一的机器原语**）。
	PortProbe PortProbe
	// ── P2 第十七块：`discover` 本机面（`/api/v1/detect`）的三个新注入点 ──────────
	//
	// Runner `subprocess.run`（`git rev-parse HEAD`；**闸门：DEPLOYFIX_INTAKE_ALLOW_SUBPROCESS**）。
	Runner Runner
	// HelmRender 打开「接入期 helm 渲染预检」（v0.56.143，`CURRENT.md` P3）。
	//
	// **不是注入点**（bool，没有 nil 态）：零值 = 老行为 —— 金标假件不设它 ⇒ 一次
	// `Exists` 都不多问，`calls` 序列逐字节不变；生产 `System()` 恒置 true。
	HelmRender bool
	// IISNotes 打开「IIS 托管画像 + 检查单」（v0.56.148，`CURRENT.md` P6）。
	//
	// **不是注入点**（bool，没有 nil 态）：零值 = 老那一句话 —— 金标假件不设它 ⇒ 不会为
	// `web.config` 多读一次文件，`calls` 序列与文案逐字节不变；生产 `System()` 恒置 true。
	IISNotes bool
	// CloneRepo `netproxy.clone(url, dest, say=…)`（**出网**；**闸门：…ALLOW_CLONE**）。
	CloneRepo CloneRepo
	// AppDir `config.APP_DIR`（git URL 没给 dest_dir 时的克隆缓存根；**调用时求值**）。
	AppDir AppDir
	// Reuse `intake/reuse.py` 那一层（`prepare_project(dest_dir=…)` 判"是不是同一个仓库"）。
	Reuse Reuse
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空：Go 里"值为 nil 的函数/接口"
// 装箱进接口后**不等于 nil**（类型有了），那样整张清单会静默失效
// （docs §10.4 第 69 / 80 条，能力表与工具链那两批都踩过）。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.DetectFS == nil, "DetectFS")
	add(d.Which == nil, "Which")
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.Secrets == nil, "Secrets")
	add(d.ComposeCmd == nil, "ComposeCmd")
	add(d.Gateway == nil, "Gateway")
	add(d.YAML == nil, "YAML")
	add(d.Templates == nil, "Templates")
	add(d.GateEnv == nil, "GateEnv")
	add(d.Runner == nil, "Runner")
	add(d.CloneRepo == nil, "CloneRepo")
	add(d.AppDir == nil, "AppDir")
	add(d.Reuse == nil, "Reuse")
	add(d.ClassifyGateway == nil, "ClassifyGateway")
	add(d.PortProbe == nil, "PortProbe")
	if len(missing) > 0 {
		panic("intake: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（这一层没有安全兜底：缺 FS 静默不落盘、缺 DetectFS 形态一律 unknown、" +
			"缺 Which 会把 .ps1/.sh 判成「本机没有」、缺 Secrets 会把密码写进工程目录、" +
			"缺 Templates 整张注册表为空 = 一切结论都塌、缺 GateEnv 闸门判定失效；" +
			"缺 Runner 画像里的 head_commit 永远是空的、缺 CloneRepo 克隆一个字节都拉不到、" +
			"缺 AppDir 克隆会落到当前工作目录、缺 Reuse 同源克隆会被当成「别的仓库」拦下来、" +
			"缺 ClassifyGateway 自然语言入口只能走关键词兜底（模型判定永远不可用）、" +
			"缺 PortProbe 确认卡永远报「端口没被占用」（真被占用时部署才炸）；" +
			"全是假结论）")
	}
	return d
}

// GateClosedLLM 如实回答"LLM 兜底闸门是不是关着"（验收程序 / 诊断用它说明结论来源）。
func GateClosedLLM(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowLLM)
}

// envOrOS 生产用的 GateEnv（`nil` → `os.Getenv`）。
func envOrOS(getenv func(string) string) func(string) string {
	if getenv == nil {
		return os.Getenv
	}
	return getenv
}
