package cli

import (
	"os"
	"strings"
	"testing"
)

// 这一条守的是**接线**，不是行为：`eval.NewAgentRunner` 自己做对了，但没人把它
// 塞进 `eval.SystemOptions` 的话，评测照样每个场景都回 `ErrRunAgentNotWired`
// —— 金标跑不到那条分支（密闭档不许真连网），所以只能按源码钉住。
func TestSystemEvalWiresTheRealAgentRunner(t *testing.T) {
	source, err := os.ReadFile("run_eval.go")
	if err != nil {
		t.Fatalf("读 run_eval.go 失败：%v", err)
	}
	text := string(source)
	start := strings.Index(text, "func systemEval(")
	if start < 0 {
		t.Fatal("run_eval.go 里找不到 systemEval —— 守卫失效")
	}
	section := text[start:]
	if end := strings.Index(section, "\nfunc "); end >= 0 {
		section = section[:end]
	}
	if !strings.Contains(section, "RunAgent:") {
		t.Fatal("systemEval 没给 eval.SystemOptions 注入 RunAgent —— 评测会退回「未装配」，每个场景都 ERROR")
	}
	if !strings.Contains(section, "eval.NewAgentRunner(") {
		t.Fatal("systemEval 里没看到 eval.NewAgentRunner( —— RunAgent 那一格可能是别的什么")
	}
}
