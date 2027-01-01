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

type Provider interface {
	Chat(messages []any, temperature int) (string, error)
}

type NewProviderFunc func(provider llm.ProviderConfig, timeoutSeconds float64,
	retriesPerProvider int) (Provider, error)

type OllamaStatusFunc func(provider llm.ProviderConfig) (string, error)

type Deps struct {
	// ProvidersFromConfig `_providers_from_config(cfg)`（复用 `internal/llm`）。
	ProvidersFromConfig func(config map[string]any) ([]llm.ProviderConfig, error)
	// IsOllamaProvider `is_ollama_provider(provider)`（复用 `internal/llm`）。
	IsOllamaProvider func(provider llm.ProviderConfig) bool
	OllamaStatus     OllamaStatusFunc
	NewProvider      NewProviderFunc
	// Now `time.monotonic`（假时钟：延迟那一列由此进契约）。
	Now           func() float64
	ModelCacheDir func() string
	// IsDir `Path.is_dir`（模型缓存目录在不在）。
	IsDir      func(path string) bool
	ListDir    func(path string) []string
	LoadConfig func() (map[string]any, error)
	// ListInstalled `toolchain.list_installed(config)`（命令体的工具链表格）。
	ListInstalled func(config map[string]any) ([]any, error)
	// ToolsDir `toolchain.tools_dir(config)`（表格标题里的用户级目录）。
	ToolsDir func(config map[string]any) string
	// SpecByKey `specs().get(key)`（表格最后一列"容器兜底"的来源）。
	SpecByKey func(key string) *toolchain.Spec
	GateEnv   func(string) string
}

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

type Row struct {
	Name   string
	Model  string
	OK     bool
	MS     int
	Detail string
}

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

func AnyOK(rows []Row) bool {
	for _, row := range rows {
		if row.OK {
			return true
		}
	}
	return false
}

type PyTypeNamer interface {
	PyTypeName() string
}

func pyTypeName(err error) string {
	var named PyTypeNamer
	if errors.As(err, &named) {
		return named.PyTypeName()
	}
	return "Exception"
}

func EmbeddingStatus(d Deps, config map[string]any) *pyjson.Object {
	d.Require()
	section := tableOf(config, "embedding")
	mode := "local"
	if raw, has := section["mode"]; has {
		mode = pyStr(raw)
	}
	model := DefaultEmbedModel
	if raw, has := section["model"]; has {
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
