// Package doctor 是**连通性体检**（参考实现 `src/deployfix/doctor.py`，**90 行**）：
// 逐个 LLM provider 实测一次最简请求，把"网络 / 配置"问题在启动前暴露出来。
//
//	deployfix doctor    非交互、可脚本化；每个 provider **单独构造网关**（`retries=1`），
//	                    一个 provider 失败**不阻塞**其余 provider 的检测。
//
// # 判据（参考实现的模块 docstring + `cli/main.py::doctor`，逐字照抄）
//
//	① 每个 provider 一行 `{name, model, ok, ms, detail}`；**顺序 = provider 链的顺序**
//	   （`_providers_from_config` 按 `priority` 稳定排序）；
//	② `Ollama` 类型的 provider **先做本地就绪度前置检查**（`GET /api/tags`，秒级）：
//	   "服务未运行 / 模型未拉取"与"网络、认证问题"必须分得开，所以**不发无意义的 chat ping**；
//	③ `ms` 是 `time.monotonic()` 的前后差（**整数毫秒**）；前置检查那一档 `ms` 恒 0；
//	④ 聚合结论 `any_ok` = 任意一个 provider 通 ⇒ 通过；全不通 ⇒ 命令体回退出码 1。
//
// # ⚠ 闸门（默认关，挂在**生产原语**上；`docs/dev/go-architecture.md` §10.4 第 55 / 108 条）
//
// 这一层唯一的机器原语是**出网**（向 provider 发一次 `chat/completions`，或向本地
// Ollama 发 `GET /api/tags`）：
//
//	出网   DEPLOYFIX_DOCTOR_ALLOW_NETWORK   构造 provider 网关 / Ollama 就绪度探测
//
// **与既有每一道都不同名**（`llm` 那一层另有一道 `DEPLOYFIX_LLM_ALLOW_NETWORK`，
// 它是"网关内部发请求"那一道；这一道是"体检命令决定去探"那一道，两层各管各的，
// **不联动**）。`internal/llm` 的闸门仍然在里层生效 —— 这里是"进门第一步"。
//
// 关着时**绝不返回**"试过了但连不上"那个形状（那会被用户当成真实体检结论）：
// 那一行如实写「连通性体检未执行（闸门未开：DEPLOYFIX_DOCTOR_ALLOW_NETWORK=1）」、
// `ms` 恒 0，落痕哨兵 `NetworkCalls()` 恒 0。
//
// # 注入面
//
// `Deps` 的 14 个注入点把"出网 / 读时钟 / 读环境 / 读配置 / 读目录"全部换成可替换件；
// **复用**已迁的层而不是重造判据：
//
//	internal/llm         `ProvidersFromConfig` / `IsOllamaProvider` / `NewGateway` /
//	                     `Gateway.OllamaModelStatus` / `Gateway.Chat`（闸门在那一层）
//	internal/toolchain   `ListInstalled` / `ToolsDir` / 进程级工具链表（命令体的表格）
//	internal/config      `LoadConfig` + `ConfigError`（命令体的第一件事）
//	internal/pyjson      保序对象（`ToObject()` 的键序是契约）
//	internal/pytext      `TruncateRunes`（Python 的字符切片）/ `Repr`（`!r`）
//	internal/hostpath    `Path.home()/"deployfix-data"/"models"` 的纯拼接语义
package doctor

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/toolchain"
)

// 常量 —— 全都是**用户看得见**的口径（进 `Constants()`，缺一个就是一个漂移入口）。
const (
	// PingMessage 是 `chat` 的那一条最简消息（逐字）。
	PingMessage = "ping：请只回复 OK"
	// DefaultTimeout 是 `run(config, timeout_s=20.0)` 的缺省超时（秒）。
	DefaultTimeout = 20.0
	// GatewayRetries 是每个 provider 网关的重试次数（`retries_per_provider=1`）。
	GatewayRetries = 1
	// DetailLimit / OtherDetailLimit / ReplyLimit 是三处 Python 字符切片（`[:180]` / `[:160]` / `[:40]`）。
	DetailLimit      = 180
	OtherDetailLimit = 160
	ReplyLimit       = 40
	// NoProviderName 是"一个 provider 都没配"时那一行的 name（`"(无)"`）。
	NoProviderName = "(无)"
	// NoProvidersDetail 是"一个 provider 都没配"时那一行的说明。
	NoProvidersDetail = "未配置任何 provider（运行 deployfix init 生成配置）"
	// OllamaPrecheckPrefix 是前置检查那一档的说明前缀（`"前置检查: "`）。
	OllamaPrecheckPrefix = "前置检查: "
	// ReplyPrefix 是成功那一档的说明前缀（`"回复: "`）。
	ReplyPrefix = "回复: "
	// DefaultEmbedModel 是 `embedding.model` 的缺省值。
	DefaultEmbedModel = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	// EmbedCacheEnv 是模型缓存目录的环境变量（`rag/store.py::model_cache_dir`）。
	EmbedCacheEnv = "DEPLOYFIX_EMBED_CACHE"
	// EmbedCacheHome 是缓存目录的默认落点（`~/deployfix-data/models` 的后半截）。
	EmbedCacheHome = "deployfix-data"
	// EmbedCacheLeaf 是缓存目录的最后一段。
	EmbedCacheLeaf = "models"
	// EmbedAPIDetail 是 embedding `api` 模式的说明（逐字）。
	EmbedAPIDetail = "API 模式（运行时需网络与 DEPLOYFIX_EMBED_KEY）"
	// EmbedMissingDetail 是 embedding `local` 模式但模型未缓存时的说明（逐字）。
	EmbedMissingDetail = "模型未下载（首次检索时经 hf-mirror 自动下载，约百 MB）"
	// EmbedModelDirPrefix 是 fastembed 缓存目录的前缀（`models--ORG--NAME`）。
	EmbedModelDirPrefix = "models--"
)

// ── 闸门（默认关；名字与既有每一道都不同）────────────────────────────────────

// EnvAllowNetwork 闸门：真发起 HTTP 请求（本层新增的同类闸门 —— 体检要探 provider）。
const EnvAllowNetwork = "DEPLOYFIX_DOCTOR_ALLOW_NETWORK"

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

// ErrNetworkGateClosed 是出网闸门关着的单例。
var ErrNetworkGateClosed = GateClosedError{Env: EnvAllowNetwork, What: "连通性体检"}

// GateNote 是那一行的**如实措辞**（点名环境变量；`what` 空则用默认的"连通性体检"）。
func GateNote(env string) string {
	return ErrNetworkGateClosed.What + "未执行（闸门未开：" + env + "=1）"
}

// isGateClosed 认出"闸门关着"（本层的、以及 `internal/llm` 里层那一道）。
func isGateClosed(err error) bool {
	var target GateClosedError
	if errors.As(err, &target) {
		return true
	}
	return errors.Is(err, llm.ErrNetworkGateClosed)
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Provider 是一次体检用的**单个 provider 网关**（参考实现 `LLMGateway(providers=[p], …)`）。
//
// 只抽出这一层真正用到的那一半（`chat`）：`temperature` 是**整数**
// （参考实现的调用点写的是 `temperature=0`）。
type Provider interface {
	// Chat 复刻 `gateway.chat(messages, temperature=0)`，返回 `reply.content or ""`。
	Chat(messages []any, temperature int) (string, error)
}

// NewProviderFunc 是"按单个 provider 构造网关"的原语（**生产实现挂 `EnvAllowNetwork`**）。
type NewProviderFunc func(provider llm.ProviderConfig, timeoutSeconds float64,
	retriesPerProvider int) (Provider, error)

// OllamaStatusFunc 是 `ollama_model_status(provider)` 的接缝（**生产实现挂 `EnvAllowNetwork`**）。
type OllamaStatusFunc func(provider llm.ProviderConfig) (string, error)

// Deps 是这一层的注入面（**13 个注入点**）。
type Deps struct {
	// ProvidersFromConfig `_providers_from_config(cfg)`（复用 `internal/llm`）。
	ProvidersFromConfig func(config map[string]any) ([]llm.ProviderConfig, error)
	// IsOllamaProvider `is_ollama_provider(provider)`（复用 `internal/llm`）。
	IsOllamaProvider func(provider llm.ProviderConfig) bool
	// OllamaStatus `ollama_model_status(provider)`（**生产实现挂 `EnvAllowNetwork`**）。
	OllamaStatus OllamaStatusFunc
	// NewProvider 构造单 provider 网关（**生产实现挂 `EnvAllowNetwork`**）。
	NewProvider NewProviderFunc
	// Now `time.monotonic`（假时钟：延迟那一列由此进契约）。
	Now func() float64
	// ModelCacheDir `rag/store.py::model_cache_dir()`：`DEPLOYFIX_EMBED_CACHE` →
	// 否则 `~/deployfix-data/models`（**两级回落**；生产实现读环境变量与 home）。
	ModelCacheDir func() string
	// IsDir `Path.is_dir`（模型缓存目录在不在）。
	IsDir func(path string) bool
	// ListDir `Path.iterdir` 的**名字**那一半（只读面，不挂闸门）。
	ListDir func(path string) []string
	// LoadConfig `config.load_config()`（命令体的第一件事；失败回 `*config.ConfigError`）。
	LoadConfig func() (map[string]any, error)
	// ListInstalled `toolchain.list_installed(config)`（命令体的工具链表格）。
	ListInstalled func(config map[string]any) ([]any, error)
	// ToolsDir `toolchain.tools_dir(config)`（表格标题里的用户级目录）。
	ToolsDir func(config map[string]any) string
	// SpecByKey `specs().get(key)`（表格最后一列"容器兜底"的来源）。
	SpecByKey func(key string) *toolchain.Spec
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以**只跑闸门关着的那条路**）。
	GateEnv func(string) string
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.ProvidersFromConfig == nil, "ProvidersFromConfig")
	add(d.IsOllamaProvider == nil, "IsOllamaProvider")
	add(d.OllamaStatus == nil, "OllamaStatus")
	add(d.NewProvider == nil, "NewProvider")
	add(d.Now == nil, "Now")
	add(d.ModelCacheDir == nil, "ModelCacheDir")
	add(d.IsDir == nil, "IsDir")
	add(d.ListDir == nil, "ListDir")
	add(d.LoadConfig == nil, "LoadConfig")
	add(d.ListInstalled == nil, "ListInstalled")
	add(d.ToolsDir == nil, "ToolsDir")
	add(d.SpecByKey == nil, "SpecByKey")
	add(d.GateEnv == nil, "GateEnv")
	if len(missing) > 0 {
		panic("doctor: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 NewProvider 体检会假装「没有 provider 可达」、缺 ProvidersFromConfig 会把" +
			"「配置坏了」判成「没配」、缺 GateEnv 闸门判定失效、缺 Now 延迟那一列恒 0 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 13 }

// ── 常量表（进金标 `constants`）──────────────────────────────────────────────

// Constants 把这一层"会被用户看见 / 被调用方依赖"的口径折成保序对象。
func Constants() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("ping_message", PingMessage),
		pyjson.F("default_timeout_s", DefaultTimeout),
		pyjson.F("gateway_retries", GatewayRetries),
		pyjson.F("detail_limit", DetailLimit),
		pyjson.F("other_detail_limit", OtherDetailLimit),
		pyjson.F("reply_limit", ReplyLimit),
		pyjson.F("no_provider_name", NoProviderName),
		pyjson.F("no_providers_detail", NoProvidersDetail),
		pyjson.F("ollama_precheck_prefix", OllamaPrecheckPrefix),
		pyjson.F("reply_prefix", ReplyPrefix),
		pyjson.F("default_embed_model", DefaultEmbedModel),
		pyjson.F("embed_cache_env", EmbedCacheEnv),
		pyjson.F("embed_api_detail", EmbedAPIDetail),
		pyjson.F("embed_missing_detail", EmbedMissingDetail),
		pyjson.F("embed_model_dir_prefix", EmbedModelDirPrefix),
		pyjson.F("gates", pyjson.NewObjectFrom(pyjson.F("network", EnvAllowNetwork))),
	)
}

// ── ① 逐 provider 体检（`run`）──────────────────────────────────────────────

// Row 是一个 provider 的体检结论（字段名与顺序 = 参考实现那个 dict 的插入序）。
type Row struct {
	Name   string
	Model  string
	OK     bool
	MS     int
	Detail string
}

// ToObject 折成**保序**对象（CLI 表格 / HTTP 响应体都读它）。
func (r Row) ToObject() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("name", r.Name), pyjson.F("model", r.Model), pyjson.F("ok", r.OK),
		pyjson.F("ms", r.MS), pyjson.F("detail", r.Detail),
	)
}

// RowsToAny 把结论折成 JSON 数组（空表也给 `[]`）。
func RowsToAny(rows []Row) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ToObject())
	}
	return out
}

// Run 复刻 `run(config, timeout_s=20.0)`：返回逐 provider 的结论；未配置 provider 时给出说明项。
func Run(d Deps, config map[string]any, timeoutSeconds float64) ([]Row, error) {
	d.Require()
	providers, err := d.ProvidersFromConfig(config)
	if err != nil {
		return nil, err
	}
	if len(providers) == 0 {
		return []Row{{Name: NoProviderName, Model: "", OK: false, MS: 0, Detail: NoProvidersDetail}}, nil
	}
	rows := []Row{}
	for _, provider := range providers {
		// 本地模型前置检查（v0.8.12）：Ollama 就绪度秒级探测 —— "服务未运行 / 模型未拉取"
		// 与"网络、认证问题"区分开，**不发无意义的 chat ping**。
		if d.IsOllamaProvider(provider) {
			status, err := d.OllamaStatus(provider)
			if err != nil {
				if !isGateClosed(err) {
					return nil, err
				}
				rows = append(rows, Row{Name: provider.Name, Model: provider.Model, OK: false,
					MS: 0, Detail: GateNote(EnvAllowNetwork)})
				continue
			}
			if status != "" {
				rows = append(rows, Row{Name: provider.Name, Model: provider.Model, OK: false,
					MS: 0, Detail: OllamaPrecheckPrefix + status})
				continue
			}
		}
		gateway, err := d.NewProvider(provider, timeoutSeconds, GatewayRetries)
		if err != nil {
			if !isGateClosed(err) {
				return nil, err
			}
			rows = append(rows, Row{Name: provider.Name, Model: provider.Model, OK: false,
				MS: 0, Detail: GateNote(EnvAllowNetwork)})
			continue
		}
		start := d.Now()
		reply, err := gateway.Chat([]any{pyjson.NewObjectFrom(
			pyjson.F("role", "user"), pyjson.F("content", PingMessage))}, 0)
		if err == nil {
			rows = append(rows, Row{
				Name: provider.Name, Model: provider.Model, OK: true,
				MS:     int((d.Now() - start) * 1000),
				Detail: ReplyPrefix + pytext.Repr(pytext.TruncateRunes(reply, ReplyLimit)),
			})
			continue
		}
		if isGateClosed(err) {
			rows = append(rows, Row{Name: provider.Name, Model: provider.Model, OK: false,
				MS: 0, Detail: GateNote(EnvAllowNetwork)})
			continue
		}
		// `except LLMError` 与 `except Exception` 两档的**文案形状不同**（参考实现逐字）。
		var llmError *llm.Error
		detail := ""
		if errors.As(err, &llmError) {
			detail = pytext.TruncateRunes(err.Error(), DetailLimit)
		} else {
			detail = pyTypeName(err) + ": " + pytext.TruncateRunes(err.Error(), OtherDetailLimit)
		}
		rows = append(rows, Row{Name: provider.Name, Model: provider.Model, OK: false,
			MS: int((d.Now() - start) * 1000), Detail: detail})
	}
	return rows, nil
}

// AnyOK 复刻 `any_ok(results)`：任意一个 provider 通 ⇒ 通过。
func AnyOK(rows []Row) bool {
	for _, row := range rows {
		if row.OK {
			return true
		}
	}
	return false
}

// PyTypeNamer 让注入的假异常也能给出 Python 的 `type(exc).__name__`
// （参考实现把类名写进用户可见的说明里；Go 的 error 类型名不是那个东西）。
type PyTypeNamer interface {
	PyTypeName() string
}

// pyTypeName 取 Python 异常类名（认不出来就回 Go 的类型名 —— 只在测试替身上出现）。
func pyTypeName(err error) string {
	var named PyTypeNamer
	if errors.As(err, &named) {
		return named.PyTypeName()
	}
	return "Exception"
}

// ── ② embedding 就绪度（`embedding_status`）────────────────────────────────

// EmbeddingStatus 复刻 `embedding_status(config)`：`local` 模式检查模型缓存是否已下载
// （**不加载模型**，秒级）。
//
// 缓存布局：fastembed 的 `models--ORG--NAME` 目录（`model_cache_dir` 持久目录）。
func EmbeddingStatus(d Deps, config map[string]any) *pyjson.Object {
	d.Require()
	section := tableOf(config, "embedding")
	mode := "local"
	if raw, has := section["mode"]; has {
		mode = pyStr(raw)
	}
	model := DefaultEmbedModel
	if raw, has := section["model"]; has {
		// 参考实现写的是 `str(emb_cfg.get("model", 默认))` —— 显式给了 `None` 就是 `"None"`。
		model = pyStr(raw)
	}
	if mode == "api" {
		return pyjson.NewObjectFrom(
			pyjson.F("mode", "api"), pyjson.F("ok", true),
			pyjson.F("model", model), pyjson.F("detail", EmbedAPIDetail))
	}
	cache := d.ModelCacheDir()
	needle := strings.ReplaceAll(model, "/", "--")
	found := d.IsDir(cache)
	if found {
		found = false
		for _, name := range d.ListDir(cache) {
			if strings.Contains(name, EmbedModelDirPrefix) && strings.Contains(name, needle) {
				found = true
				break
			}
		}
	}
	detail := EmbedMissingDetail
	if found {
		detail = "模型已缓存（" + cache + "）"
	}
	return pyjson.NewObjectFrom(
		pyjson.F("mode", "local"), pyjson.F("ok", found),
		pyjson.F("model", model), pyjson.F("detail", detail))
}

// ── Python 值语义小工具 ─────────────────────────────────────────────────────

// tableOf 取一个"必须是表"的段（缺失/假值 → 空表）。
func tableOf(source map[string]any, key string) map[string]any {
	if source == nil {
		return map[string]any{}
	}
	value, has := source[key]
	if !has {
		return map[string]any{}
	}
	if table, ok := value.(map[string]any); ok {
		return table
	}
	if object, ok := value.(*pyjson.Object); ok {
		out := map[string]any{}
		for _, field := range object.Fields() {
			out[field.Key] = field.Value
		}
		return out
	}
	return map[string]any{}
}

// pyStr 是 Python `str()` 的标量子集（与其余层同一条口径）。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case float64:
		return pyjson.FormatRepr(item)
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	}
	if number, ok := value.(interface{ String() string }); ok {
		return number.String()
	}
	return ""
}
