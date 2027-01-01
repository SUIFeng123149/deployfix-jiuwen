package agent

import (
	"os"
	"strings"
	"testing"
)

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
