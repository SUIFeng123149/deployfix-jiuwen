package intake

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

// 本文件是 `intake/intent.py`（177 行）的**行为等价**迁移：自然语言入口的意图判定。
//
// 四个意图（`INTENTS` 的声明序也是契约）：
//
//	deploy    用户想部署项目 → 部署托底流程（mission=bringup）
//	preflight 诊断"部署该项目的机器需要提前准备什么环境/组件"（jdk 1.8 / node 22…）
//	debug     部署过程中卡住/无法推进 / 修改后启动失败 → 诊断修复流程（mission=""）
//	other     说清了但与部署无关（闲聊/问天气/"你会什么"），或压根没说清要干什么
//	          → **不硬塞进 deploy**，由调用方反问澄清（v0.41.0 实测：原来一律落到 deploy）
//
// 实现：轻量 LLM 单次调用（temperature=0、`retries_per_provider=1`、JSON 输出）判定；
// LLM 不可用时降级为规则兜底（关键词四向 + 路径/URL 正则提取）—— 保证入口永远可用，
// 但**降级必须可见**（`DegradeReason` 一路传到 UI，不再静默）。
//
// # 注入面
//
// 这一层唯一的"读机器"输入是 LLM 网关（`intent.gateway_for_config` 构造 + `gateway.chat`）：
//
//	ClassifyGateway  = `gateway_for_config(config, retries_per_provider=1)`
//	Gateway          = 已迁的那一层（`internal/llm`；**它自己也有一道出网闸门**）
//
// 其余全是纯函数（正则 + 关键词 + `locations` 的归一化）—— 不读文件、不起子进程、不看时钟。
// **不新增闸门**：本层没有新的"碰外部世界"的原语可挂（docs §10.4 第 176 / 193 条）——
// 出网那道闸门在 `internal/llm` 的生产原语上（`DEPLOYFIX_LLM_ALLOW_NETWORK`，默认关着）。
//
// # 异常正文的口径
//
// 参考实现把 `{type(exc).__name__}: {str(exc)[:160]}` 拼进 `degrade_reason`。Go 侧没有
// "异常类名" ⇒ 一律用 `<EXC>` 占位（docs §10.2 的掩码口径），正文按**字符**截 160
// （不是字节 —— Python 的 `[:160]` 是码位切片）。金标两侧都把那段掩码成 `<EXC>`，
// **正文本身由 `TestDegradeReasonKeepsTheErrorDetail` 钉住**。

// IntentDeploy / IntentPreflight / IntentDebug / IntentOther 四个意图（`INTENTS`）。
const (
	IntentDeploy    = "deploy"
	IntentPreflight = "preflight"
	IntentDebug     = "debug"
	IntentOther     = "other"
)

// ConfidenceLLM / ConfidenceRules 判定来源（`confidence` 字段的两档）。
const (
	ConfidenceLLM   = "llm"
	ConfidenceRules = "rules"
)

// ExcMask 是异常类名的掩码（与 `internal/llm.ExcMask` 同一个字面量）。
const ExcMask = "<EXC>"

// Intents 允许的意图集合（**声明序也是契约**，`INTENTS` 是元组）。
var Intents = []string{IntentDeploy, IntentPreflight, IntentDebug, IntentOther}

// IntentLabels `label` 属性那张表（用户可见文案逐字）。
var IntentLabels = map[string]string{
	IntentDeploy:    "部署项目",
	IntentPreflight: "部署前环境体检",
	IntentDebug:     "部署卡点诊断",
	IntentOther:     "与部署无关/没说清",
}

// Nullish 是 LLM 常写的"没有值"占位词（`_NULLISH`，全小写比对）。
//
// 参考实现的注释：LLM 常把"没有路径"写成字符串而不是 JSON null（`"location": "null"`）——
// 统一归零，否则 `"null"`/`"None"` 会被当成目录名传下去
// （v0.9.4 实测踩到：项目接入失败: null 不是有效目录）。
var Nullish = []string{
	"", "null", "none", "nil", "n/a", "na", "undefined", "unknown", "-", "—",
	"无", "没有", "未提及", "未提供", "空",
}

// nullishSet 是 `Nullish` 的查表形态（判据仍只有一份：都从 `Nullish` 建）。
var nullishSet = func() map[string]bool {
	out := make(map[string]bool, len(Nullish))
	for _, item := range Nullish {
		out[item] = true
	}
	return out
}()

// DebugKeys 关键词四向里的"卡住"那一向（**最具体，优先级最高**）。
var DebugKeys = []string{"卡住", "无法推进", "部署不了", "启动不了", "启动失败", "不起来", "不成功",
	"失败", "报错", "一直", "卡在", "无法继续", "部署不上", "跑不起来"}

// PreflightKeys "环境体检"那一向。
var PreflightKeys = []string{"需要什么环境", "需要什么组件", "需要哪些环境", "提前准备", "预检",
	"环境要求", "依赖", "jdk", "jre", "node", "python", "java 版本",
	"版本要求", "准备哪些", "安装什么", "条件", "检查环境",
	// v0.51.0：用户嘴上说的是"环境自检/自检/体检"（真机上这三个词更常用）
	"环境自检", "自检", "体检"}

// DeployKeys "部署"那一向（其中 `把.*部署` 含 `.*` ⇒ 按**正则**匹配，纯子串永远匹配不上）。
var DeployKeys = []string{"部署", "安装", "跑起来", "上线", "运行起来", "启动这个", "把.*部署", "搭建",
	"起一个", "起个", "拉起来", "搞起来", "搞一个", "装一个", "装个", "装一下",
	"来一个", "来个", "开一个", "跑一个"}

// intentPathRE 路径/URL 提取（Windows 盘符 / Linux 绝对路径 / 相对路径 / git URL）。
//
// 逐字翻译参考实现（含**分支先后**），只换一处：Python str 正则的 `\s` 是 **Unicode**
// 语义（含 U+00A0 / U+3000 等）⇒ 显式展开成 `pySpaceClass`（与 `locations.go` 同一份常量）。
// URL 分支的终止字符集与 `intake/locations.py` 共用（全角标点/引号/空白即止）。
var intentPathRE = regexp.MustCompile(`(?i)(?:[A-Za-z]:[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|[A-Za-z0-9_.-]+[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|https?://[^` + pySpaceClass + urlPunctClass + `]+` +
	`|git@[^` + pySpaceClass + urlPunctClass + `]+)`)

// intentJSONRE 从模型输出里抠出 JSON 对象（`re.search(r"\{.*\}", raw, re.DOTALL)`）。
var intentJSONRE = regexp.MustCompile(`(?s)\{.*\}`)

// LLMPrompt 意图判定的提示词（**逐字**；模型可见行为，进金标 `constants`）。
const LLMPrompt = "你是妙手（DeployFix）的意图识别器。用户用自然语言描述要对一个开源项目做什么。" +
	"请从四个意图中选一个：\n" +
	"1) deploy：用户想把项目部署并运行起来（含「装一个 redis/nginx」这类要新建并跑起组件）；\n" +
	"2) preflight：用户想知道部署这个项目需要在机器上提前准备哪些环境/组件" +
	"（如 jdk 1.8、node 22），要对比并给出说明；\n" +
	"3) debug：用户部署过程中卡住/失败/无法推进，或修改后启动失败，需要诊断辅助；\n" +
	"4) other：与部署无关（闲聊、问天气、问你是谁、纯感谢），或**信息不足、看不出想干什么**" +
	"（如就一句「你好」「帮个忙」）。判断没把握时选 other，不要硬判成 deploy。\n" +
	"并提取用户提到的项目路径或 git URL（没有则为 null）。\n" +
	"location 只填路径或 URL 本身，不要带任何说明文字或标点。\n" +
	"只输出 JSON：{\"intent\": \"deploy|preflight|debug|other\", \"location\": \"...或null\", " +
	"\"note\": \"一句话概括用户诉求\"}\n" +
	"用户输入："

// IntentDecision 一次意图判定的结果（对应参考实现的 `@dataclass IntentDecision`）。
type IntentDecision struct {
	// Intent `deploy` | `preflight` | `debug` | `other`。
	Intent string
	// Location 项目路径/URL（未提及 = nil → 调用方询问）。
	Location *string
	// Note 用户描述（注入后续上下文）。
	Note string
	// Confidence `llm` | `rules`（判定来源）。
	Confidence string
	// DegradeReason `confidence=rules` 时的原因（LLM 不可用 / 输出不可解析）。
	DegradeReason string
}

// Degraded 是否走了关键词规则兜底（UI 需要显式告诉用户"这轮判定不是模型给的"）。
func (d IntentDecision) Degraded() bool { return d.Confidence == ConfidenceRules }

// Label 意图的中文名（用户可见文案）。
func (d IntentDecision) Label() string {
	if label, ok := IntentLabels[d.Intent]; ok {
		return label
	}
	return d.Intent
}

// ClassifyOptions 是 `ClassifyIntent` 的可选输入。
type ClassifyOptions struct {
	// Config 引擎配置（`[llm]` 段用于构造网关：provider 链 + `timeout_s`）。
	Config map[string]any
	// Gateway 直接注入的网关（参考实现的 `gateway=…` 形参；非 nil 时**不**走构造函数）。
	Gateway Gateway
}

// CleanLocation 归一化 LLM 返回的 location/note：非字符串、或占位词（`"null"`/`"无"`…）→ nil。
//
// URL 尾随说明文字的切分**不在这里做**（note 以 URL 开头时不该被截断），
// 由 `NormalizeLLMLocation` 在 location 字段上单独处理。
func CleanLocation(value any) *string {
	text, ok := value.(string)
	if !ok {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	trimmed = strings.Trim(trimmed, "`\"'")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" || nullishSet[strings.ToLower(trimmed)] {
		return nil
	}
	return &trimmed
}

// NormalizeLLMLocation LLM 返回的 location：先归零占位词，再切掉 URL 后面的说明文字。
//
// v0.11.8 实测：输入 `https://github.com/YunaiV/ruoyi-vue-pro 帮我给这个项目部署下来`，
// LLM 把「URL + 中文」整段当 location → git clone 收到带空格的 URL。
func NormalizeLLMLocation(value any) *string {
	cleaned := CleanLocation(value)
	if cleaned == nil {
		return nil
	}
	return NormalizeLocation(*cleaned)
}

// ExtractLocation 从自由文本里提取第一个路径/URL（没有 → nil）。
func ExtractLocation(text string) *string {
	match := intentPathRE.FindString(text)
	if match == "" {
		return nil
	}
	loc := strings.TrimRight(strings.TrimSpace(match), ".,;，。")
	// 相对路径形式（含反斜杠但像单词组合，如 "部署 my-app"）过滤太短词。
	// `len()` 在 Python 里是**码位**数 ⇒ 这里按 rune 数（匹配正文可能含中文）。
	if utf8.RuneCountInString(loc) < 3 {
		return nil
	}
	return &loc
}

// HitKeys 关键词命中：含 `.*` 的条目按**正则**（`DeployKeys` 里有 `把.*部署`，纯子串永远匹配不上）。
func HitKeys(low string, keys []string) bool {
	for _, key := range keys {
		if strings.Contains(key, ".*") {
			if matched, err := regexp.MatchString(key, low); err == nil && matched {
				return true
			}
			continue
		}
		if strings.Contains(low, key) {
			return true
		}
	}
	return false
}

// RuleFallback 关键词兜底（四向）。**没有任何部署语义线索时给 other，不硬判成 deploy**。
func RuleFallback(text string, reason string) IntentDecision {
	low := strings.ToLower(text)
	location := ExtractLocation(text)
	intent := ""
	switch {
	case HitKeys(low, DebugKeys):
		intent = IntentDebug
	case HitKeys(low, PreflightKeys):
		intent = IntentPreflight
	case HitKeys(low, DeployKeys) || location != nil:
		intent = IntentDeploy
	default:
		intent = IntentOther // 与部署无关 / 没说清 → 反问澄清（v0.41.0）
	}
	return IntentDecision{Intent: intent, Location: location,
		Note: pySlice(text, 300), Confidence: ConfidenceRules, DegradeReason: reason}
}

// ClassifyIntent Agent 意图判定：轻量单次调用；失败降级规则兜底（入口永不阻塞，但降级可查）。
//
// 逐档照抄参考实现的分支（**一档都不许删**，§10.4 第 158 条同族）：
//
//   - `opts.Gateway` 非 nil → 直接用（参考实现的 `gateway` 形参，测试注入）；
//   - 否则 `deps.ClassifyGateway(config)`；**构造失败** → 规则兜底 + `LLM 网关不可用（…）`；
//   - `chat` 抛错 / 返回的不是 JSON / JSON 顶层不是对象 / 解析失败 → 规则兜底 + `模型调用失败（…）`；
//   - 模型没按要求回 JSON（正则抠不到 `{…}`）→ 规则兜底 + `模型未按要求返回 JSON`；
//   - 意图不在 `INTENTS` 里 → 规则兜底 + `模型给出的意图不在允许集合内（…）`。
func (d Deps) ClassifyIntent(text string, opts ClassifyOptions) IntentDecision {
	gateway := opts.Gateway
	if gateway == nil {
		built, err := d.ClassifyGateway(opts.Config)
		if err != nil {
			return RuleFallback(text, "LLM 网关不可用（"+excDetail(err)+"）")
		}
		gateway = built
	}
	raw, err := gateway.Chat([]ChatMessage{{Role: "user", Content: LLMPrompt + pySlice(text, 800)}}, 0)
	if err != nil {
		return RuleFallback(text, "模型调用失败（"+excDetail(err)+"）")
	}
	raw = strings.TrimSpace(raw)
	match := intentJSONRE.FindString(raw)
	if match == "" {
		return RuleFallback(text, "模型未按要求返回 JSON")
	}
	decoded, err := pyjson.Decode([]byte(match))
	if err != nil {
		return RuleFallback(text, "模型调用失败（"+excDetail(err)+"）")
	}
	obj, ok := decoded.(*pyjson.Object)
	if !ok {
		// 参考实现在这里会 AttributeError（`list` 没有 `.get`）→ 同样落"模型调用失败"。
		return RuleFallback(text, "模型调用失败（"+excDetail(errors.New("JSON 顶层不是对象"))+"）")
	}
	intentValue, _ := obj.Get("intent")
	intent := pyOrStr(intentValue, "")
	for _, allowed := range Intents {
		if intent != allowed {
			continue
		}
		locationValue, _ := obj.Get("location")
		// location 先归零再兜底正则：LLM 写 "null" 时仍能从原句里捞出真实路径。
		location := NormalizeLLMLocation(locationValue)
		if location == nil {
			location = ExtractLocation(text)
		}
		noteValue, _ := obj.Get("note")
		note := CleanLocation(noteValue)
		if note == nil {
			fallback := pySlice(text, 300)
			note = &fallback
		}
		return IntentDecision{Intent: intent, Location: location,
			Note: *note, Confidence: ConfidenceLLM}
	}
	return RuleFallback(text, "模型给出的意图不在允许集合内（"+pySlice(intent, 40)+"）")
}

// excDetail 把一条 error 折成参考实现里 `{type(exc).__name__}: {str(exc)[:160]}` 的形状。
//
// Go 侧没有"异常类名" ⇒ 统一 `<EXC>`（docs §10.2）；正文按**字符**截 160
// （Python 的 `[:160]` 是码位切片，不是字节）。
func excDetail(err error) string {
	if err == nil {
		return ExcMask + ": "
	}
	return ExcMask + ": " + pySlice(err.Error(), 160)
}

// pySlice 复刻 Python 的 `text[:n]`：按**码位**取前 n 个字符（不是字节）。
func pySlice(text string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for index := range text {
		if count == n {
			return text[:index]
		}
		count++
	}
	return text
}

// MaskDegradeReason 把 `degrade_reason` 里"异常类名 + 正文"那段掩码成 `<EXC>`。
//
// **与 `testdata/golden/intent/regen.py` 的 `mask_reason` 同形**（金标两侧一起掩，见文件头）。
// 只掩那两处前缀 —— `模型给出的意图不在允许集合内（…）` 是确定值，不许掩。
func MaskDegradeReason(reason string) string {
	for _, prefix := range []string{"LLM 网关不可用（", "模型调用失败（"} {
		if strings.HasPrefix(reason, prefix) {
			return prefix + ExcMask + "）"
		}
	}
	return reason
}
