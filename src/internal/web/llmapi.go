package web

import (
	"strings"

	"deployfix/src/internal/doctor"
	"deployfix/src/internal/llm"
	"deployfix/src/internal/pyjson"
)

// LLMPresets 是 `GET /api/v1/llm/presets` 的判据层（键序是这一层自己的契约）。
func LLMPresets() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("presets", llm.PresetsPayload()),
		pyjson.F("default", "deepseek"),
	)
}

// LLMModelsDeps 是取模型清单要用到的几样东西（都能在装配层一次给全）。
type LLMModelsDeps struct {
	LoadConfig func() (map[string]any, error)
	// ProvidersFromConfig 取 provider 链（复用 `internal/llm`）。
	ProvidersFromConfig func(config map[string]any) ([]llm.ProviderConfig, error)
	// Environ 环境变量（`DEPLOYFIX_API_KEY` 兜底）。
	Environ    func(string) string
	NewGateway func(provider llm.ProviderConfig) *llm.Gateway
}

func LLMModels(deps LLMModelsDeps, provider string, baseURL string, apiKey string) (*pyjson.Object, error) {
	preset, hasPreset := llm.PresetByID(strings.TrimSpace(provider))
	configured := []llm.ProviderConfig{}
	configAvailable := false
	if deps.LoadConfig != nil && deps.ProvidersFromConfig != nil {
		if cfg, err := deps.LoadConfig(); err == nil {
			if rows, err := deps.ProvidersFromConfig(cfg); err == nil {
				configAvailable = len(cfg) > 0
				if rows != nil {
					configured = rows
				}
			}
		}
	}
	row := llm.ProviderConfig{Name: strings.TrimSpace(provider), BaseURL: strings.TrimSpace(baseURL)}
	explicitBaseURL := row.BaseURL != ""
	if hasPreset {
		row.BaseURL = preset.BaseURL
		row.Model = preset.Model
	}
	if row.Name == "" && hasPreset {
		row.Name = preset.ID
	}
	presetName := row.Name
	typedKey := strings.TrimSpace(apiKey) != ""
	if deps.Environ != nil && !typedKey {
		typedKey = strings.TrimSpace(deps.Environ(llm.APIKeyEnv)) != ""
	}
	ownerIsConfigured := false
	for _, item := range configured {
		if item.Name == presetName {
			ownerIsConfigured = true
			break
		}
	}
	if configAvailable && len(configured) > 0 &&
		!typedKey && hasPreset && !ownerIsConfigured {
		return pyjson.NewObjectFrom(
			pyjson.F("ok", false),
			pyjson.F("provider", presetName),
			pyjson.F("base_url", preset.BaseURL),
			pyjson.F("models", []any{}),
			pyjson.F("count", 0),
			pyjson.F("gate_closed", false),
			pyjson.F("detail",
				"这个供应商没有单独填写密钥；为避免把已保存的密钥发送给另一个地址，"+
					"没有发起联网请求。请填写该供应商的密钥，或继续使用已配置的供应商。"),
		), nil
	}
	keyOwner := ""
	keyFromConfig := false
	if row.BaseURL == "" || apiKey == "" {
		for _, item := range configured {
			if item.Name == row.Name {
				if row.BaseURL == "" {
					row.BaseURL = item.BaseURL
				}
				if row.Model == "" {
					row.Model = item.Model
				}
				if apiKey == "" {
					apiKey = item.APIKey
					keyFromConfig = item.APIKey != ""
					keyOwner = item.Name
				}
				break
			}
		}
	}
	if row.BaseURL == "" && len(configured) > 0 {
		row.BaseURL = configured[0].BaseURL
		if row.Model == "" {
			row.Model = configured[0].Model
		}
		if row.Name == "" {
			row.Name = configured[0].Name
		}
		if apiKey == "" {
			apiKey = configured[0].APIKey
			keyFromConfig = configured[0].APIKey != ""
			keyOwner = configured[0].Name
		}
	}
	if configAvailable && !typedKey && hasPreset && presetName != keyOwner {
		// The form intentionally leaves saved keys blank. Selecting another
		// provider must not silently pair the old credential with this preset.
		return pyjson.NewObjectFrom(
			pyjson.F("ok", false),
			pyjson.F("provider", presetName),
			pyjson.F("base_url", preset.BaseURL),
			pyjson.F("models", []any{}),
			pyjson.F("count", 0),
			pyjson.F("gate_closed", false),
			pyjson.F("detail",
				"这个供应商没有单独填写密钥；为避免把已保存的密钥发送给另一个地址，"+
					"没有发起联网请求。请填写该供应商的密钥，或继续使用已配置的供应商。"),
		), nil
	}
	if keyOwner != "" && keyFromConfig && !explicitBaseURL &&
		strings.TrimSpace(presetName) == keyOwner {
		// A successful stored-key lookup with the same name means the caller
		// selected the already-configured provider; use its URL unchanged.
		for _, item := range configured {
			if item.Name == keyOwner {
				row.BaseURL = item.BaseURL
				break
			}
		}
		row.Name = keyOwner
	}
	if strings.TrimSpace(presetName) != "" && keyOwner != "" &&
		!explicitBaseURL && presetName != keyOwner {
		row.Name = presetName
		if hasPreset {
			row.BaseURL = preset.BaseURL
		}
		// Never borrow the first provider's credential for a different preset.
		// The only stored-key reuse allowed is when names match exactly.
		apiKey = ""
	}
	if !typedKey && presetName != "" && !explicitBaseURL &&
		presetName != keyOwner && !hasPreset {
		name := presetName
		endpoint := row.BaseURL
		if hasPreset {
			name = preset.ID
			endpoint = preset.BaseURL
		}
		if name == "" {
			name = configured[0].Name
			endpoint = configured[0].BaseURL
		}
		return pyjson.NewObjectFrom(
			pyjson.F("ok", false),
			pyjson.F("provider", name),
			pyjson.F("base_url", endpoint),
			pyjson.F("models", []any{}),
			pyjson.F("count", 0),
			pyjson.F("gate_closed", false),
			pyjson.F("detail",
				"这个供应商没有单独填写密钥；为避免把已保存的密钥发送给另一个地址，"+
					"没有发起联网请求。请填写该供应商的密钥，或继续使用已配置的供应商。"),
		), nil
	}
	if keyOwner != "" && !explicitBaseURL && presetName == keyOwner {
		// The provider entry may have been renamed in the configuration. Use
		// the endpoint the stored key belongs to, not the mutable preset URL.
		row.Name = keyOwner
		for _, item := range configured {
			if item.Name == keyOwner {
				row.BaseURL = item.BaseURL
				break
			}
		}
	}
	if llm.IsPlaceholderKey(apiKey) {
		apiKey = ""
	}
	if apiKey == "" && deps.Environ != nil {
		apiKey = deps.Environ(llm.APIKeyEnv)
	}
	row.APIKey = apiKey
	if row.BaseURL == "" {
		return pyjson.NewObjectFrom(
			pyjson.F("ok", false),
			pyjson.F("provider", row.Name),
			pyjson.F("base_url", ""),
			pyjson.F("models", []any{}),
			pyjson.F("count", 0),
			pyjson.F("gate_closed", false),
			pyjson.F("detail", "还没有接口地址：先在「供应商」里选一家预设，或手填一个 OpenAI 兼容的地址"),
		), nil
	}
	modelRows := []any{}
	detail := ""
	ok := false
	gateClosed := false
	result, err := deps.NewGateway(row).ListModels(row)
	switch {
	case err == nil:
		ok = true
		for _, name := range result.Models {
			modelRows = append(modelRows, name)
		}
		detail = "已从 " + row.BaseURL + " 取到 " + itoa(len(result.Models)) +
			" 个模型（" + result.Shape + " 形状）"
	case err == llm.ErrNetworkGateClosed || strings.Contains(err.Error(), llm.EnvAllowNetwork):
		gateClosed = true
		detail = "取不到模型清单：" + err.Error()
	default:
		detail = "取不到模型清单（原因）：" + err.Error() + " —— 可以**手填**模型名继续用"
	}
	return pyjson.NewObjectFrom(
		pyjson.F("ok", ok),
		pyjson.F("provider", row.Name),
		pyjson.F("base_url", row.BaseURL),
		pyjson.F("models", modelRows),
		pyjson.F("count", len(modelRows)),
		pyjson.F("gate_closed", gateClosed),
		pyjson.F("detail", detail),
	), nil
}

// LLMVerifyDeps 是"测试连接"的三样注入面（判据在 `internal/doctor`，这里只折形状 + 脱敏）。
type LLMVerifyDeps struct {
	// LoadConfig `load_config()`。
	LoadConfig func() (map[string]any, error)
	// Run `doctor.run(cfg)`：逐 provider 真发一次最简请求（那道闸门在 doctor 层）。
	Run      func(config map[string]any) ([]doctor.Row, error)
	RealKeys func(config map[string]any) []string
}

const MaskedDetail = "sk-***"

func LLMVerify(deps LLMVerifyDeps, wantProvider string) (*pyjson.Object, error) {
	cfg, err := deps.LoadConfig()
	if err != nil {
		return nil, err
	}
	rows, err := deps.Run(cfg)
	if err != nil {
		return nil, err
	}
	secrets := []string{}
	if deps.RealKeys != nil {
		secrets = deps.RealKeys(cfg)
	}
	want := strings.TrimSpace(wantProvider)
	picked := make([]doctor.Row, 0, len(rows))
	if want != "" {
		for _, row := range rows {
			if row.Name == want {
				picked = append(picked, row)
			}
		}
	}
	if len(picked) == 0 {
		picked = rows
	}
	out := make([]any, 0, len(picked))
	best := doctor.Row{}
	hasBest := false
	for _, row := range picked {
		masked := row
		masked.Detail = maskSecrets(row.Detail, secrets)
		out = append(out, masked.ToObject())
		if !hasBest || (!best.OK && masked.OK) {
			best, hasBest = masked, true
		}
	}
	payload := pyjson.NewObjectFrom(
		pyjson.F("ok", best.OK),
		pyjson.F("provider", best.Name),
		pyjson.F("model", best.Model),
	)
	if hasBest {
		payload.Set("ms", best.MS)
	} else {
		payload.Set("ms", nil)
	}
	payload.Set("detail", best.Detail)
	payload.Set("results", out)
	return payload, nil
}

func maskSecrets(detail string, secrets []string) string {
	out := detail
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		out = strings.ReplaceAll(out, secret, MaskedDetail)
	}
	return out
}

func RealKeysFromProviders(providers []llm.ProviderConfig, envKey string) []string {
	out := []string{}
	for _, provider := range providers {
		if provider.APIKey != "" && !llm.IsPlaceholderKey(provider.APIKey) {
			out = append(out, provider.APIKey)
		}
	}
	if envKey != "" {
		out = append(out, envKey)
	}
	return out
}
