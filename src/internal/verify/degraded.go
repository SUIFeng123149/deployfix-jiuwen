package verify

import "strings"

// v0.56.141（`handoff/CURRENT.md` 产品能力审查 P2）：把「确认不了」从「通过」里摘出来。
//
// # 要解决的问题
//
// k8s / helm 的验证在 `kubectl` / `helm` 没装、集群连不上时会**降级**：只记一行
// 「环境未安装 kubectl：仅检测，不执行排障」/「集群不可达…（本地降级）」，然后
// `VerifyK8s` / `VerifyHelm` 仍然返回 **true**（D15 口径：环境限制不算部署失败）。
//
// 问题不在「不判失败」，在**下游只看这一个布尔值** —— `agent.onMarkDone` 见 true 就
// 走 SUCCESS，会话收成「已成功部署」。于是一次**集群证据为零**的部署，与一次真的验过
// Pod 的部署，在用户眼里是同一句话。验收面早就立过「灰和红都不是结论」（D74 / D78），
// 这一层把同一条纪律补到验证面：**降级照旧放行，但必须能说出「这次没验证」**。
//
// # 判据为什么是这两个片段
//
// 它们就是验证器自己写下的结论行（`k8s.go` 六处），不是新造的词：
//
//	仅检测，不执行  —— 工具没装（kubectl / helm / 事件查询三条）
//	本地降级        —— 集群不可达（VerifyK8s / VerifyHelm / 单 release 深度验证三条）
//
// 认整行会在行首前缀（`app@ns: `）或标点变化时失效；认片段才稳，而且改文案的人
// 一眼能看出「这一行也是判据」。
const (
	// DegradedNoTool 工具缺失时的结论片段（`k8s.go` 三处）。
	DegradedNoTool = "仅检测，不执行"
	// DegradedCluster 集群不可达时的结论片段（`k8s.go` 三处）。
	DegradedCluster = "本地降级"
)

// Degraded 从验证输出里认出「这次是降级跑的」。
//
// 返回第一条命中的**整行**（首尾空白去掉）与是否命中 —— 调用方把它原样写进结论，
// 这一层不做二次翻译（谁写下的观察谁负责，D81 口径）。
//
// 空输出 / 只有空行 ⇒ 未降级。**不猜**：没有那两个片段就是没降级，宁可漏报也不过报
// （过报会把每一次不支持 k8s 的环境都说成「未验证」，那是另一种假话）。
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
