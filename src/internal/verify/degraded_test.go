package verify

import (
	"strings"
	"testing"
)

func TestDegradedRecognisesTheDegradedConclusions(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
		hit    string
	}{
		{
			name:   "kubectl 没装",
			output: "k8s 部署：工作负载 Pod 状态（kubectl get pods）\n环境未安装 kubectl：仅检测，不执行排障。",
			want:   true,
			hit:    "环境未安装 kubectl",
		},
		{
			name:   "helm 没装",
			output: "helm 部署：release 状态（helm list -A）\n环境未安装 helm：仅检测，不执行排障。",
			want:   true,
			hit:    "环境未安装 helm",
		},
		{
			name:   "集群不可达（带 app@ns 前缀）",
			output: "app@prod: 集群不可达/未配置——以目标集群为准（本地降级）",
			want:   true,
			hit:    "集群不可达",
		},
		{name: "真答了 Pod Ready", output: "Pod web-1: Ready（重启 0）✓", want: false},
		{name: "空输出", output: "", want: false},
		{name: "只有空行", output: "\n \n\t\n", want: false},
	}
	for _, c := range cases {
		got, hit := Degraded(c.output)
		if hit != c.want {
			t.Errorf("%s：期望命中=%v，实得 %v（%q）", c.name, c.want, hit, got)
			continue
		}
		if c.want && !strings.Contains(got, c.hit) {
			t.Errorf("%s：回执要原样带出那一行，实得 %q", c.name, got)
		}
	}
}
