package config_test

import (
	"strings"
	"testing"

	"deployfix/src/internal/config"
)

// M6 · N5（docs/dev/deploy-coverage-plan.md §4.7）：`[deploy].executor` 的解析判据。
//
// 四条（每条都必须能反证）：
//
//	① 缺键 ⇒ **agent**（默认路径逐字节不变：默认模板里根本没有这个键，见 executor.go 的说明）；
//	② 显式 agent / direct 各归各位；
//	③ `DEPLOYFIX_EXECUTOR` **压过**配置（"临时覆盖"的唯一含义）；
//	④ 认不出的值 **响亮报错**（静默回落 agent = 用户以为自己没花 token）。
func TestDeployExecutorDefaultsToAgent(t *testing.T) {
	value, source, err := config.DeployExecutor(map[string]any{
		"deploy": map[string]any{"mode": "auto"},
	}, nil)
	if err != nil {
		t.Fatalf("缺键不该报错：%v", err)
	}
	if value != config.ExecutorAgent {
		t.Fatalf("缺键必须回落 agent，实际 %q", value)
	}
	if !strings.Contains(source, "默认") {
		t.Fatalf("来源该说清是默认值，实际 %q", source)
	}

	// 整段 [deploy] 都不在（空配置）也是同一个结论。
	value, _, err = config.DeployExecutor(map[string]any{}, nil)
	if err != nil || value != config.ExecutorAgent {
		t.Fatalf("空配置必须回落 agent（err=%v, value=%q）", err, value)
	}
}

func TestDeployExecutorReadsConfigValues(t *testing.T) {
	cases := map[string]string{
		"agent":  config.ExecutorAgent,
		"direct": config.ExecutorDirect,
		// 大小写与首尾空白归一（不影响语义，但别让用户因为多打一个空格就撞报错）。
		"  DIRECT  ": config.ExecutorDirect,
	}
	for raw, want := range cases {
		value, source, err := config.DeployExecutor(map[string]any{
			"deploy": map[string]any{"executor": raw},
		}, nil)
		if err != nil {
			t.Fatalf("%q 该被接受：%v", raw, err)
		}
		if value != want {
			t.Fatalf("%q 归一后应是 %q，实际 %q", raw, want, value)
		}
		if !strings.Contains(source, "deploy") {
			t.Fatalf("来源该点名配置段，实际 %q", source)
		}
	}
}

func TestDeployExecutorEnvWinsOverConfig(t *testing.T) {
	configTable := map[string]any{"deploy": map[string]any{"executor": "agent"}}
	value, source, err := config.DeployExecutor(configTable, func(name string) string {
		if name == config.EnvExecutor {
			return "direct"
		}
		return ""
	})
	if err != nil {
		t.Fatalf("环境变量覆盖不该报错：%v", err)
	}
	if value != config.ExecutorDirect {
		t.Fatalf("环境变量该压过配置，实际 %q", value)
	}
	if !strings.Contains(source, config.EnvExecutor) {
		t.Fatalf("来源该点名环境变量，实际 %q", source)
	}

	// 环境变量为空串 = "没设"（不是"显式要给空值"）⇒ 回到配置。
	value, _, err = config.DeployExecutor(configTable, func(string) string { return "" })
	if err != nil || value != config.ExecutorAgent {
		t.Fatalf("空环境变量该回到配置（err=%v, value=%q）", err, value)
	}
}

func TestDeployExecutorUnknownValueIsLoud(t *testing.T) {
	// 配置里写错。
	if _, _, err := config.DeployExecutor(map[string]any{
		"deploy": map[string]any{"executor": "direkt"},
	}, nil); err == nil {
		t.Fatal("配置里拼错的 executor 必须报错")
	} else if !strings.Contains(err.Error(), "direkt") {
		t.Fatalf("报错该带原值，实际 %q", err.Error())
	}

	// 环境变量里写错（同一份判据，不是两套）。
	if _, _, err := config.DeployExecutor(map[string]any{}, func(name string) string {
		if name == config.EnvExecutor {
			return "yes"
		}
		return ""
	}); err == nil {
		t.Fatal("环境变量里拼错的 executor 必须报错")
	}

	// 非字符串（`executor = 1`）：也不许"当成没写"。
	if _, _, err := config.DeployExecutor(map[string]any{
		"deploy": map[string]any{"executor": int64(1)},
	}, nil); err == nil {
		t.Fatal("executor 不是字符串时必须报错（静默忽略 = 用户以为生效了）")
	}
}
