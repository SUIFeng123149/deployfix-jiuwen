package agent

import (
	"os"
	"strings"
	"testing"
)

// v0.56.141（`CURRENT.md` 产品能力审查 P2）：验证**降级**时的结论判据。
//
// 这一组钉两件事：① 那句话本身必须说清「没验证」，而且**不许**出现「验证通过」；
// ② `onMarkDone` 里那三处接线真的在（源码守卫）—— 金标覆盖不到降级这一档，
// 少了守卫就是「代码写了、没人走」。
func TestUnverifiedPrefixNamesTheUnknown(t *testing.T) {
	got := unverifiedPrefix("环境未安装 kubectl：仅检测，不执行排障。")
	for _, want := range []string{"部署动作已完成", "没有验证", "环境未安装 kubectl",
		"已交付、未验证", "kubectl / helm"} {
		if !strings.Contains(got, want) {
			t.Errorf("结论里必须有 %q，实得：%s", want, got)
		}
	}
	if strings.Contains(got, "验证通过") {
		t.Errorf("降级结论里绝不许出现「验证通过」：%s", got)
	}
}

// TestMarkDoneCarriesTheDegradedVerdict 是**接线判据**（同 D87 的源码守卫形状）：
// 三处缺一处，这个功能就是死的 —— 金标里没有任何一例走降级分支。
func TestMarkDoneCarriesTheDegradedVerdict(t *testing.T) {
	data, err := os.ReadFile("actions.go")
	if err != nil {
		t.Fatalf("读不到 actions.go：%v", err)
	}
	source := string(data)
	for _, want := range []string{
		"unverifiedNote, unverified := verify.Degraded(probe.Output)",
		"done = unverifiedPrefix(unverifiedNote) + done",
		"report.Summary = unverifiedPrefix(unverifiedNote) + report.Summary",
		"done = \"部署动作已完成\"",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("actions.go 少了这句接线：%s", want)
		}
	}
}
