package intake

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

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

var Intents = []string{IntentDeploy, IntentPreflight, IntentDebug, IntentOther}

// IntentLabels `label` 属性那张表（用户可见文案逐字）。
var IntentLabels = map[string]string{
	IntentDeploy:    "部署项目",
	IntentPreflight: "部署前环境体检",
	IntentDebug:     "部署卡点诊断",
	IntentOther:     "与部署无关/没说清",
}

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

var DebugKeys = []string{"卡住", "无法推进", "部署不了", "启动不了", "启动失败", "不起来", "不成功",
	"失败", "报错", "一直", "卡在", "无法继续", "部署不上", "跑不起来"}

// PreflightKeys "环境体检"那一向。
var PreflightKeys = []string{"需要什么环境", "需要什么组件", "需要哪些环境", "提前准备", "预检",
	"环境要求", "依赖", "jdk", "jre", "node", "python", "java 版本",
	"版本要求", "准备哪些", "安装什么", "条件", "检查环境",
	"环境自检", "自检", "体检"}

var DeployKeys = []string{"部署", "安装", "跑起来", "上线", "运行起来", "启动这个", "把.*部署", "搭建",
	"起一个", "起个", "拉起来", "搞起来", "搞一个", "装一个", "装个", "装一下",
	"来一个", "来个", "开一个", "跑一个"}

var intentPathRE = regexp.MustCompile(`(?i)(?:[A-Za-z]:[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|[A-Za-z0-9_.-]+[\\/][^` + pySpaceClass + `\"'，。]+` +
	`|https?://[^` + pySpaceClass + urlPunctClass + `]+` +
	`|git@[^` + pySpaceClass + urlPunctClass + `]+)`)

// intentJSONRE 从模型输出里抠出 JSON 对象（`re.search(r"\{.*\}", raw, re.DOTALL)`）。
var intentJSONRE = regexp.MustCompile(`(?s)\{.*\}`)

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

type IntentDecision struct {
	// Intent `deploy` | `preflight` | `debug` | `other`。
	Intent   string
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
	Config  map[string]any
	Gateway Gateway
}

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

func NormalizeLLMLocation(value any) *string {
	cleaned := CleanLocation(value)
	if cleaned == nil {
		return nil
	}
	return NormalizeLocation(*cleaned)
}

func ExtractLocation(text string) *string {
	match := intentPathRE.FindString(text)
	if match == "" {
		return nil
	}
	loc := strings.TrimRight(strings.TrimSpace(match), ".,;，。")
	if utf8.RuneCountInString(loc) < 3 {
		return nil
	}
	return &loc
}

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
		intent = IntentOther
	}
	return IntentDecision{Intent: intent, Location: location,
		Note: pySlice(text, 300), Confidence: ConfidenceRules, DegradeReason: reason}
}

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

func excDetail(err error) string {
	if err == nil {
		return ExcMask + ": "
	}
	return ExcMask + ": " + pySlice(err.Error(), 160)
}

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

func MaskDegradeReason(reason string) string {
	for _, prefix := range []string{"LLM 网关不可用（", "模型调用失败（"} {
		if strings.HasPrefix(reason, prefix) {
			return prefix + ExcMask + "）"
		}
	}
	return reason
}
