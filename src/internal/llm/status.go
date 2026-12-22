package llm

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 这一族复刻 `web/app.py` 里那三个 LLM 配置端点的**用户可见**部分
// （`GET /api/v1/llm`、`POST /api/v1/llm/key` 的校验与回写；`POST /api/v1/llm/verify`
// 仍是未接线 —— 它要真连 provider，见包注释）。
//
// 三条纪律（v0.31.0，逐字照抄）：
//
//  ① **永不回显完整 key** —— 只回掩码（首 4 + 末 3）；
//  ② 写入走 `config.set_llm_api_key`（行级替换 + 自动备份），不自己拼 TOML；
//  ③ 校验与错误信息说人话（空 / 太短 / 带空白字符 = 常见粘贴错误）。

// MaskKey 复刻 `_mask_key`：首 4 + `…` + 末 3；长度 <= 8 一律 `****`；空串回空串。
//
// 按**字符**切（Python 的 `len`/切片都是字符）—— 中文 key 不会切出半个字。
func MaskKey(value string) string {
	runes := []rune(value)
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= 8 {
		return "****"
	}
	return string(runes[:4]) + "…" + string(runes[len(runes)-3:])
}

// Status 复刻 `web/app.py` 的 `_llm_status()`（`GET /api/v1/llm`）。
//
// **永不回显完整 key**：每行只回 `key_hint` 掩码与 `has_key` / `kind`；
// 已配置时额外把主 provider 的 `model` / `base_url` / `key_hint` 摊平到顶层
// （键序照抄 `payload.update({...})`：新键**追加在末尾**，响应体的键序是契约）。
//
// 读配置失败不抛（参考实现是 `except Exception` → 回一个带 `error` 字段的载荷）。
func (d Deps) Status() *pyjson.Object {
	cfg, err := d.LoadConfig()
	if err != nil {
		cfg = map[string]any{}
	}
	// `_providers_from_config(app_cfg)`：`{}` 是假值 → 回去读一次 load_config
	// （配置坏了时就是在这里第二次炸，于是落到下面的 error 载荷）。
	if len(cfg) == 0 {
		cfg = nil
	}
	providers, err := d.ProvidersFromConfig(cfg)
	if err != nil {
		return pyjson.NewObjectFrom(
			pyjson.F("configured", false),
			pyjson.F("providers", []any{}),
			pyjson.F("error", ExcText(err)),
			pyjson.F("config_path", d.ConfigPath()),
		)
	}
	envKey := d.Environ(APIKeyEnv)
	rows := []any{}
	primary := ""
	source := "none"
	for _, provider := range providers {
		key := provider.APIKey
		placeholder := IsPlaceholderKey(key) || key == ""
		fromConfig := !placeholder
		fromEnv := placeholder && envKey != ""
		if fromConfig || fromEnv {
			kind := "config"
			shown := key
			if !fromConfig {
				kind = "env"
				shown = envKey
			}
			rows = append(rows, pyjson.NewObjectFrom(
				pyjson.F("name", provider.Name),
				pyjson.F("model", provider.Model),
				pyjson.F("base_url", provider.BaseURL),
				pyjson.F("has_key", true),
				pyjson.F("kind", kind),
				pyjson.F("key_hint", MaskKey(shown)),
			))
			if primary == "" {
				primary = provider.Name
				source = kind
			}
			continue
		}
		rows = append(rows, pyjson.NewObjectFrom(
			pyjson.F("name", provider.Name),
			pyjson.F("model", provider.Model),
			pyjson.F("base_url", provider.BaseURL),
			pyjson.F("has_key", false),
			pyjson.F("kind", "none"),
			pyjson.F("key_hint", ""),
		))
	}
	configured := primary != ""
	hint := ""
	if !configured {
		hint = "还没有可用的 LLM key：填一个（DeepSeek 控制台可申请），" +
			"或改用本机 Ollama。密钥只写进本机配置文件，不会上报。"
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("configured", configured),
		pyjson.F("provider", primary),
		pyjson.F("key_source", source),
		pyjson.F("config_path", d.ConfigPath()),
		pyjson.F("providers", rows),
		pyjson.F("env_var", APIKeyEnv),
		pyjson.F("hint", hint),
	)
	for _, raw := range rows {
		row, _ := mapOf(raw)
		if name, _ := row["name"].(string); name == primary {
			payload.Set("model", row["model"])
			payload.Set("base_url", row["base_url"])
			payload.Set("key_hint", row["key_hint"])
		}
	}
	return payload
}

// InvalidKeyError 是"key 本身不合法"（→ HTTP 400 + **原样文案**）。
type InvalidKeyError struct{ Message string }

func (e *InvalidKeyError) Error() string { return e.Message }

// KeySavedNote 是写 key 成功后的提示（**新会话才生效**，逐字）。
const KeySavedNote = "已保存。**新会话**即生效（正在跑的会话仍用旧配置）。"

// SetKey 复刻 `POST /api/v1/llm/key`：校验 → 写 `config.toml` → 回状态 + `saved` 三件套。
//
// `apiKeyValue` / `providerValue` 是请求体里那两个字段的**原值**（`any`）——参考实现走的是
// `str((body or {}).get("api_key") or "")`，所以非字符串（数字）也会被折成字符串。
// 校验失败回 `*InvalidKeyError`（→ 400）；写盘失败回其它 error（→ 500 + 原样文案）。
func (d Deps) SetKey(apiKeyValue, providerValue any) (*pyjson.Object, error) {
	raw := pyStrOrEmpty(apiKeyValue)
	key := strings.TrimSpace(raw)
	provider := pyStrOrEmpty(providerValue)
	if key == "" {
		return nil, &InvalidKeyError{Message: "key 不能为空"}
	}
	if strings.ContainsAny(raw, "\n\r") ||
		strings.ContainsAny(key, " \t") {
		return nil, &InvalidKeyError{
			Message: "key 里不该有空格或换行（像是粘贴时多带了字符，请重新复制）"}
	}
	if len([]rune(key)) < 16 {
		return nil, &InvalidKeyError{Message: "key 太短（" +
			strconv.Itoa(len([]rune(key))) + " 位）：像是没复制全，请重新复制"}
	}
	path, err := d.SetAPIKey(key, d.ConfigPath(), provider)
	if err != nil {
		return nil, err
	}
	payload := d.Status()
	payload.Set("saved", true)
	payload.Set("saved_to", path)
	payload.Set("note", KeySavedNote)
	return payload, nil
}

// pyStrOrEmpty 复刻 `str(x or "")` 的标量子集（容器类型给空串，与 `internal/intake` 同口径）。
func pyStrOrEmpty(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}
