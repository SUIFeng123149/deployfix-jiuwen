package verify

import "strings"

const (
	// DegradedNoTool 工具缺失时的结论片段（`k8s.go` 三处）。
	DegradedNoTool = "仅检测，不执行"
	// DegradedCluster 集群不可达时的结论片段（`k8s.go` 三处）。
	DegradedCluster = "本地降级"
)

func Degraded(output string) (string, bool) {
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.Contains(line, DegradedNoTool) || strings.Contains(line, DegradedCluster) {
			return line, true
		}
	}
	return "", false
}
