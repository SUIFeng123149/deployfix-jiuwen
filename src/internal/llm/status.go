package llm

import (
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
)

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

func (d Deps) Status() *pyjson.Object {
	cfg, err := d.LoadConfig()
	if err != nil {
		cfg = map[string]any{}
	}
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

type InvalidKeyError struct{ Message string }

func (e *InvalidKeyError) Error() string { return e.Message }

const KeySavedNote = "已保存。**新会话**即生效（正在跑的会话仍用旧配置）。"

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

func pyStrOrEmpty(value any) string {
	if !truthy(value) {
		return ""
	}
	return pyStr(value)
}
