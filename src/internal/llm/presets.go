package llm

import "deployfix/src/internal/pyjson"

type Preset struct {
	ID string
	// Label 界面显示名（中文，用户认得的那个牌子）。
	Label   string
	BaseURL string
	// Model 默认模型（"能立刻跑起来"的那个，不追新）。
	Model string
	// NeedsKey 是否必须有密钥（本地 Ollama = false）。
	NeedsKey bool
	// DocURL 去哪拿 key / 看模型清单。
	DocURL string
	// ModelsPath 取模型清单的路径（缺省 `/models`）。
	ModelsPath string
	// Note 界面上那句人话（一句话说清这家是什么 / 注意什么）。
	Note string
}

// presets 是那张表（顺序 = 界面下拉的顺序：国产常用在前，本地最后，自定义收尾）。
var presets = []Preset{
	{
		ID: "deepseek", Label: "DeepSeek（深度求索）",
		BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat",
		NeedsKey: true, DocURL: "https://platform.deepseek.com/api_keys",
		ModelsPath: "/models", Note: "默认推荐",
	},
	{
		ID: "dashscope", Label: "阿里云百炼（通义千问）",
		BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", Model: "qwen-plus",
		NeedsKey: true, DocURL: "https://bailian.console.aliyun.com/",
		ModelsPath: "/models", Note: "OpenAI 兼容模式",
	},
	{
		ID: "moonshot", Label: "月之暗面（Kimi）",
		BaseURL: "https://api.moonshot.cn/v1", Model: "moonshot-v1-8k",
		NeedsKey: true, DocURL: "https://platform.moonshot.cn/console/api-keys",
		ModelsPath: "/models", Note: "长上下文",
	},
	{
		ID: "zhipu", Label: "智谱 GLM",
		BaseURL: "https://open.bigmodel.cn/api/paas/v4", Model: "glm-4-flash",
		NeedsKey: true, DocURL: "https://open.bigmodel.cn/usercenter/apikeys",
		ModelsPath: "/models", Note: "接口路径是 /api/paas/v4",
	},
	{
		ID: "openai", Label: "OpenAI",
		BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini",
		NeedsKey: true, DocURL: "https://platform.openai.com/api-keys",
		ModelsPath: "/models", Note: "国内通常需代理",
	},
	{
		ID: "siliconflow", Label: "硅基流动 SiliconFlow",
		BaseURL: "https://api.siliconflow.cn/v1", Model: "deepseek-ai/DeepSeek-V3",
		NeedsKey: true, DocURL: "https://cloud.siliconflow.cn/account/ak",
		ModelsPath: "/models", Note: "模型名带组织前缀",
	},
	{
		ID: "openrouter", Label: "OpenRouter",
		BaseURL: "https://openrouter.ai/api/v1", Model: "deepseek/deepseek-chat",
		NeedsKey: true, DocURL: "https://openrouter.ai/keys",
		ModelsPath: "/models", Note: "模型名形如 vendor/model",
	},
	{
		ID: "ollama", Label: "本机 Ollama（本地模型）",
		BaseURL: "http://localhost:11434/v1", Model: "qwen2.5:7b",
		NeedsKey: false, DocURL: "https://ollama.com/library",
		ModelsPath: "/api/tags", Note: "不用密钥；先 ollama pull",
	},
	{
		ID: "custom", Label: "自定义（手填）",
		BaseURL: "", Model: "",
		NeedsKey: true, DocURL: "", ModelsPath: "/models",
		Note: "任何 OpenAI 兼容服务",
	},
}

func Presets() []Preset {
	out := make([]Preset, len(presets))
	copy(out, presets)
	return out
}

func PresetByID(id string) (Preset, bool) {
	for _, item := range presets {
		if item.ID == id {
			return item, true
		}
	}
	return Preset{}, false
}

func PresetByBaseURL(baseURL string) (Preset, bool) {
	normalized := trimSlash(baseURL)
	if normalized == "" {
		return Preset{}, false
	}
	for _, item := range presets {
		if item.BaseURL != "" && trimSlash(item.BaseURL) == normalized {
			return item, true
		}
	}
	return Preset{}, false
}

func PresetsPayload() []any {
	out := make([]any, 0, len(presets))
	for _, item := range presets {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("id", item.ID),
			pyjson.F("label", item.Label),
			pyjson.F("base_url", item.BaseURL),
			pyjson.F("model", item.Model),
			pyjson.F("needs_key", item.NeedsKey),
			pyjson.F("doc_url", item.DocURL),
			pyjson.F("models_path", item.ModelsPath),
			pyjson.F("note", item.Note),
		))
	}
	return out
}

// trimSlash 去掉末尾的 `/`（比较接口地址时的唯一归一）。
func trimSlash(text string) string {
	for len(text) > 0 && text[len(text)-1] == '/' {
		text = text[:len(text)-1]
	}
	return text
}
