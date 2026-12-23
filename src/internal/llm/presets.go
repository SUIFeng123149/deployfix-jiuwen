package llm

import "deployfix/src/internal/pyjson"

// 供应商预设（用户第 3 条：「改进选择供应商的功能，做成那种预设多种真实供应商并且能动态
// 联网获取该供应商当前提供的模型，做成下拉框形式选择并填充」）。
//
// # 为什么是**一张 Go 表**而不是写进配置模板 / 设置 spec
//
// ① 配置模板 `internal/config/default_config.toml` 的 sha256 被金标冻着（`internal/config`），
// 设置 spec `internal/settings/catalog.json` 同样有守卫 —— 预设是**界面知识**，塞进那两处
// 等于为了让下拉框好看去动冻结的契约；
// ② 用户拍板「**不一键写配置**」：预设只是**填充**（填充完还要用户点保存），所以它不该
// 出现在配置写面上；
// ③ 单一事实来源：界面**不给第二份**，它运行时打 `GET /api/v1/llm/presets` 取这张表
// （这是"两处各写一份迟早漂"那条教训的正面做法：不是对账两份，而是只有一份）。
//
// # 字段口径
//
//   - `BaseURL` 一律是 **OpenAI 兼容**的地址（`…/v1` 或 `…/v4`），因为网关只有
//     "OpenAI 兼容 + Ollama"两条路；非 OpenAI 兼容的供应商（Anthropic 原生等）**本批不支持**。
//   - `NeedsKey=false` 只有本地 Ollama（它的 `api_key` 可以留空）。
//   - `ModelsPath` 是"取模型清单"的路径（缺省 `/models`）；Ollama 走它自己的 `/api/tags`
//     （由 `IsOllamaProvider` 分流，见 `models.go`）。
type Preset struct {
	// ID 稳定标识（界面 value；**不要**拿 Label 当键）。
	ID string
	// Label 界面显示名（中文，用户认得的那个牌子）。
	Label string
	// BaseURL 默认接口地址（OpenAI 兼容）。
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

// Presets 返回那份预设表（**副本**：调用方改不到全局）。
func Presets() []Preset {
	out := make([]Preset, len(presets))
	copy(out, presets)
	return out
}

// PresetByID 按 ID 取一条（认不出 → false）。
func PresetByID(id string) (Preset, bool) {
	for _, item := range presets {
		if item.ID == id {
			return item, true
		}
	}
	return Preset{}, false
}

// PresetByBaseURL 按接口地址反查一条（认得出 → 界面下拉能"回填"到那一家；认不出 → false）。
//
// 用途：用户从老配置打开设置页时，界面上那条 provider 该选中哪个预设 —— 按 `base_url`
// 反查（比按 name 准：name 是用户随手起的标识符）。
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

// PresetsPayload 折成**保序**对象数组（`GET /api/v1/llm/presets` 的响应体）。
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
