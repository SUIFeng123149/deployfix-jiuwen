package config

import (
	"fmt"
	"strings"
)

// 本文件是 M6 · N5「无 LLM 的确定性部署档」的**配置档解析**（docs/dev/deploy-coverage-plan.md §4.7）。
//
// # 为什么不是命令行开关
//
// 命令树是冻结契约（根 32 subs / 214 参数 / testdata/command_tree.json）：加 `--no-llm` 会
// 打红四个金标。所以这个开关只能是**配置 + 环境变量**：
//
//	[deploy].executor = "agent" | "direct"      （缺键 = agent；不写进默认模板，见下）
//	DEPLOYFIX_EXECUTOR=direct                    （临时覆盖，优先级最高）
//
// # 为什么不把默认值写进 default_config.toml
//
// 默认模板的**逐字节 sha256** 是 `config` 金标域冻着的（`default_toml_sha256`），金标本轮
// 不许动。缺键即默认（"没有这一行 = agent"）在语义上与写上完全等价，而默认路径（不配置）
// 的行为因此逐字节不变 —— 这是本卡"默认 agent、行为逐字节不变"的落地方式。
//
// # 为什么解析放在 config 包
//
// 「读配置的那一层」就是这里：`internal/cli` 只拿结论，不自己解释 `[deploy]` 段（它连
// `os` 都不许 import，环境变量只能经 `Deps.EnvValue` 进来 —— 那个值传进来当参数）。

// 执行器取值（`[deploy].executor` 的合法值）。
const (
	// ExecutorAgent 是默认执行器：Agent 循环（今天的行为，逐字节不变）。
	ExecutorAgent = "agent"
	// ExecutorDirect 是无 LLM 的确定性执行器（只覆盖 compose / local / script 三形态）。
	ExecutorDirect = "direct"
)

// EnvExecutor 是临时覆盖执行器的环境变量（`DEPLOYFIX_EXECUTOR=direct`）。
const EnvExecutor = "DEPLOYFIX_EXECUTOR"

// ExecutorSource* 说明这个结论**是从哪来的**（诊断/文案用；不是契约）。
const (
	ExecutorSourceDefault = "默认（agent）"
	ExecutorSourceConfig  = "配置 [deploy].executor"
	ExecutorSourceEnv     = "环境变量 " + EnvExecutor
)

// DeployExecutor 解析"这次用哪个执行器"，返回 (归一后的取值, 来源, error)。
//
// 优先级：环境变量（非空）> `[deploy].executor`（非空）> 默认 `agent`。
//
// 取到认不出的值 **响亮报错**（不静默回落 agent）：一个拼错的 `executor = "direkt"` 如果
// 被折成 agent，用户会以为自己在跑"无 LLM 档"，实际在花钱调模型 —— 那是最坏的一种假象。
//
// getenv 传 nil 时按"没有环境变量"处理（测试/无环境装配用它钉默认档）。
func DeployExecutor(cfg map[string]any, getenv func(string) string) (string, string, error) {
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(EnvExecutor)); raw != "" {
			value, err := normalizeExecutor(raw, EnvExecutor)
			if err != nil {
				return "", "", err
			}
			return value, ExecutorSourceEnv, nil
		}
	}
	if section, ok := cfg["deploy"].(map[string]any); ok {
		if raw, present := section["executor"]; present && raw != nil {
			text, isText := raw.(string)
			if !isText {
				return "", "", &ConfigError{Msg: "[deploy].executor 只能是字符串 \"agent\" 或 \"direct\"（收到 " +
					reprOf(raw) + "）"}
			}
			if strings.TrimSpace(text) != "" {
				value, err := normalizeExecutor(text, "[deploy].executor")
				if err != nil {
					return "", "", err
				}
				return value, ExecutorSourceConfig, nil
			}
		}
	}
	return ExecutorAgent, ExecutorSourceDefault, nil
}

// normalizeExecutor 归一大小写并校验取值（认不出 ⇒ 报错，不猜）。
func normalizeExecutor(raw string, origin string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ExecutorAgent:
		return ExecutorAgent, nil
	case ExecutorDirect:
		return ExecutorDirect, nil
	}
	return "", &ConfigError{Msg: origin + " 只能是 \"agent\" 或 \"direct\"（收到 \"" +
		strings.TrimSpace(raw) + "\"）—— agent = Agent 循环（默认）；direct = 无 LLM 的确定性部署档"}
}

// reprOf 把任意值折成一小段人话（只用于报错文案）。
func reprOf(value any) string {
	switch item := value.(type) {
	case string:
		return "\"" + item + "\""
	case nil:
		return "空值"
	default:
		return strings.Join(strings.Fields(fmt.Sprint(item)), " ")
	}
}
