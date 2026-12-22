package capabilities

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

// LLM 探测面 —— `src/deployfix/capabilities.py` 的第四批（前半）：
// `_provider_configured` / `_ollama_url` / `_llm`。
//
// 这一层回答"这台机器此刻有没有可用的 LLM"：配置里每个 provider 有没有**真** api_key
// （占位符 `""` / `"sk-..."` 时回落到环境变量 `DEPLOYFIX_API_KEY`，`name == "ollama"` 恒可用），
// 以及本机有没有在跑 Ollama。上游 `Missing` 的 `llm` 缺口（没有可用 provider = **block**）与
// `Advisories` 的"只有 Ollama 兜底"都吃这里的结果。
//
// **密钥值绝不进能力表**：`configured` 只是布尔，`_provider_configured` 的原始理由
// （与 `llm/gateway.py` 的密钥回退规则一致）。
//
// **为什么 `ProbeOllama` 是注入点**：参考实现的 `_probe_ollama` 是**真网络调用**
// （`httpx.get("http://localhost:11434/v1/models")`，timeout 1s，`trust_env=False`）——
// 金标里绝不许出现真连接（跑金标那台机器上有没有 Ollama 会直接改变契约，而"探测本机服务"
// 还会踩代理/防火墙那堆坑）。生产装配时接真实现，金标里换成"按用例给答案"的假件。

// OllamaDefaultURL 本地 Ollama 的默认地址（`OLLAMA_DEFAULT_URL`，逐字）。
const OllamaDefaultURL = "http://localhost:11434/v1"

// OllamaTimeoutS 本地探测超时（`OLLAMA_TIMEOUT_S`）：1s 不上就按"不可用"（P0 不许卡 UI）。
const OllamaTimeoutS = 1.0

// placeholderKeys 与 `llm/gateway.py` 同一占位符集合（`_PLACEHOLDER_KEYS`）：
// 占位符时回退环境变量 `DEPLOYFIX_API_KEY`。
var placeholderKeys = map[string]bool{"": true, "sk-...": true}

// ProbeOllama 是"本地 Ollama 是否在跑"的注入点，与 Python
// `_probe_ollama(base_url, timeout=OLLAMA_TIMEOUT_S) -> bool` 同形。
//
// 参考实现里它只探 `localhost`（`trust_env=False`，**绝不走代理、绝不联网**），
// 任何失败（连不上 / 超时 / 依赖缺失）一律降级成 `false`。
type ProbeOllama func(baseURL string, timeoutSeconds float64) bool

// LLMDeps 是 LLM 探测面的注入点。
//
// `ProbeOllama` **必填**：本批只做探测面，真实现（httpx 探 11434）随引擎装配一起接；
// 没接时**直接 panic**（§10.4 第 43 条：兜底桩不许静默降级成"没有本地 Ollama"这种假结论）。
type LLMDeps struct {
	ProbeOllama ProbeOllama
}

func (d LLMDeps) require() LLMDeps {
	if d.ProbeOllama == nil {
		panic("capabilities: LLMDeps 缺 ProbeOllama（LLM 探测面必须注入，不许回落到真网络）")
	}
	return d
}

// ProviderConfigured provider 是否可用（`_provider_configured`）：真实 api_key，或
// （占位符时）环境变量 `DEPLOYFIX_API_KEY`；`name == "ollama"` **恒 true**。
//
// 三条分支的顺序与判据逐字照抄：
//  1. `key` 非空且不在占位符集合里 → true；
//  2. `key` 在占位符集合里且环境变量非空 → true；
//  3. 否则只有 `name == "ollama"` 为 true（**大小写敏感**：`"Ollama"` 不算）。
//
// `key = str(provider.get("api_key") or "")`：`None` / `false` / `0` / 空串都归一到 `""`
// （金标 `provider_configured_key_false_is_placeholder` 钉住），数字会被 `str()` 成文本
// （`12345` → `"12345"`，因此算"真 key"）。
func ProviderConfigured(provider any, environ map[string]string, name string) bool {
	table, _ := dictTable(provider)
	key := strOrEmpty(table.get("api_key"))
	if key != "" && !placeholderKeys[key] {
		return true
	}
	if placeholderKeys[key] && environ["DEPLOYFIX_API_KEY"] != "" {
		return true
	}
	return name == "ollama"
}

// OllamaURL 本地 Ollama 地址（`_ollama_url`）：配置里的 ollama / 本机 provider 优先，
// 否则用默认端口。
//
// 命中条件（任一）：`base_url` 含 `11434`、`name.lower() == "ollama"`、`base_url` 含
// `localhost`、含 `127.0.0.1`。命中后 `base_url.rstrip("/")`，**空串才回落到默认地址**
// （所以 `name = "ollama"` 但 `base_url` 为空时给的是默认地址，不是空串）。
// 非 dict 的表项**跳过**（`isinstance(raw, dict)`）。
func OllamaURL(rawProviders []any) string {
	for _, raw := range rawProviders {
		table, ok := dictTable(raw)
		if !ok {
			continue
		}
		base := strOrEmpty(table.get("base_url"))
		name := strings.ToLower(strOrEmpty(table.get("name")))
		if strings.Contains(base, "11434") || name == "ollama" ||
			strings.Contains(base, "localhost") || strings.Contains(base, "127.0.0.1") {
			if trimmed := strings.TrimRight(base, "/"); trimmed != "" {
				return trimmed
			}
			return OllamaDefaultURL
		}
	}
	return OllamaDefaultURL
}

// LLM §2.4 的 `llm` 对象（`_llm`）。
//
// 键序 = 参考实现 dict 字面量的顺序（providers / local_ollama / key_env），每条 provider 也是
// （name / model / configured）—— 它最终原样进 `/api/v1/capabilities` 的 JSON，所以这里用
// 保序对象（docs §10.4 第 49 条：map 一律不许流到"要比字节"的输出上）。
//
// `config` 与 `environ` 都是注入的：**绝不读真 `os.environ`**（`key_env` 与占位符回落都以它为准）。
func LLM(deps LLMDeps, config any, environ map[string]string) *pyjson.Object {
	deps = deps.require()
	root := asTable(config)
	rawProviders := listOf(asTable(root.get("llm")).get("providers"))

	providers := []any{}
	for _, raw := range rawProviders {
		table, ok := dictTable(raw)
		if !ok {
			continue // `isinstance(raw, dict)` 过滤掉非表项
		}
		name := strOrEmpty(table.get("name"))
		providers = append(providers, pyjson.NewObjectFrom(
			pyjson.F("name", name),
			pyjson.F("model", strOrEmpty(table.get("model"))),
			pyjson.F("configured", ProviderConfigured(raw, environ, name)),
		))
	}
	return pyjson.NewObjectFrom(
		pyjson.F("providers", providers),
		pyjson.F("local_ollama", deps.ProbeOllama(OllamaURL(rawProviders), OllamaTimeoutS)),
		pyjson.F("key_env", environ["DEPLOYFIX_API_KEY"] != ""),
	)
}

// strOrEmpty 复刻 Python 的 `str(x or "")`：假值（`None` / `false` / `0` / 空串 / 空容器）
// 先归一到 `""`，再按 `str()` 打。
//
// **登记在案的有意差异**：`pyStr` 只覆盖标量，非空 list / dict 会给出 `""`，而 Python 的
// `str([1])` 是 `"[1]"`。真配置里这些位置永远是字符串（`settings.NormalizeProviders` 保证
// api_key 是字符串、TOML 里 `path`/`base_url`/`name` 也是字符串），故未进金标。
func strOrEmpty(value any) string {
	if !truthy(value) {
		value = ""
	}
	return pyStr(value)
}

// listOf 复刻 Python 的 `x or []` + `for item in x`：**认 TOML 的数组表形状**（`[]map[string]any`），
// 也认 `[]any` / `[]string` / `[]*pyjson.Object`（见 `pyjson.AsList`）；其余一律空表。
//
// 登记在案的有意差异：`providers` 若不是列表，参考实现会去迭代它（字符串按**字符**迭代、
// dict 按**键**迭代，两者都不会命中 `isinstance(raw, dict)` → 结果同样是空表，这一半 Go 侧
// 也对得上）；只有数字 / 布尔这种**不可迭代**的值会让参考实现抛 `TypeError`，Go 侧给空表。
//
// ⚠ "真配置里 `providers` 永远是 TOML 的表数组"这句话正是第十九条轨道那个缺陷的来源：
// 表数组在 Go 侧是 **`[]map[string]any`**，只认 `[]any` 就恒空（教训第 169 条）。
func listOf(value any) []any {
	if items := pyjson.AsList(value); items != nil {
		return items
	}
	return []any{}
}
