package config

import (
	"fmt"
	"strings"
)

// 执行器取值（`[deploy].executor` 的合法值）。
const (
	// ExecutorAgent 是默认执行器：Agent 循环（今天的行为，逐字节不变）。
	ExecutorAgent = "agent"
	// ExecutorDirect 是无 LLM 的确定性执行器（只覆盖 compose / local / script 三形态）。
	ExecutorDirect = "direct"
)

// EnvExecutor 是临时覆盖执行器的环境变量（`DEPLOYFIX_EXECUTOR=direct`）。
const EnvExecutor = "DEPLOYFIX_EXECUTOR"

const (
	ExecutorSourceDefault = "默认（agent）"
	ExecutorSourceConfig  = "配置 [deploy].executor"
	ExecutorSourceEnv     = "环境变量 " + EnvExecutor
)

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
