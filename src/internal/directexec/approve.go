package directexec

import (
	"deployfix/src/internal/sandbox"
)

// 本文件是审批面的**生产装配**：与 Agent 路径用同一套 T 级判据（`sandbox.AnalyzeCommand`）
// 与同一张策略表（`sandbox.DecideApproval`）。
//
// # 为什么不能"直接放行"
//
// 卡上写的是"每步走既有 `proc` 与审批"。这条路上没有模型，但**危险动作仍然是危险动作**：
// `up --yes` 在 Agent 路径下也**不**自动放行 T3（`ui.YesApprover` 的二道闸）。本档如果
// 因为"命令是我们自己推导的"就跳过审批，等于给用户装了一条**没有闸门**的旁路 —— 那比
// "多问一次"糟得多。
//
// # 谁来问
//
// `ask` 由调用方给（`internal/cli` 接 `ui.YesApprover` / `ui.InteractiveApprover` 那一份，
// 与本卡"与 Agent 路径同一套判据"的要求一致）。本文件只做两件事：
//
//	① 把 argv 翻成 T 级（同一个 `sandbox.AnalyzeCommand`，见 `Analysis` / `AnalysisFunc`）；
//	② 把 `DecideApproval` 的三种动作（auto / user / deny）翻成"问不问 / 拒了没有"。
//
// 本档**没有会话快照**（不建会话），所以 T3 的 `hasSnapshot=false` 必然落到
// `DecideApproval` 的"无快照直接拒绝"那一条 —— 这正是如实的：确定性档不给 T3 开绿灯。

// Analysis 是一条命令的审批分析（`sandbox.CommandAnalysis` 的**本层投影**）。
//
// 只留审批真正要读的四格；`Family` 留着是因为 `DecideApproval` 的"同类命令已批准"那条路
// 读它（本档不记忆族 —— `approvedFamilies` 恒空 —— 但把字段传对，将来接记忆时不必改两层）。
type Analysis struct {
	// Tier 风险级（0–3）。
	Tier int
	// Danger 危险模式命中。
	Danger bool
	// Reason 为什么是这个级别（`--yes` 拒 T3 时那句文案带它）。
	Reason string
	// Family 命令族（`docker compose` / `npm run`）。空 = 认不出。
	Family string
}

// Approved 报告"这条命令在**不建会话**的前提下能不能自动放行"。
//
// 三种动作各归各位：`auto` → 放行；`deny` → 拒绝；`user` → 交给 `ask` 问。
func Approved(analysis *Analysis, approvalCfg map[string]any, ask Approver,
	request ApprovalRequest) (bool, error) {
	if analysis == nil {
		return false, nil
	}
	decision := sandbox.DecideApproval(&sandbox.CommandAnalysis{
		Tier:   analysis.Tier,
		Danger: analysis.Danger,
		Reason: analysis.Reason,
		Family: analysis.Family,
	}, approvalCfg, nil, false, nil)
	switch decision.Action {
	case sandbox.Auto:
		return true, nil
	case "deny":
		return false, nil
	}
	if ask == nil {
		// 没有问答通道 = 问不了 = **拒绝**（fail-closed，与 `ui.InteractiveApprover` 的 EOF 同档）。
		return false, nil
	}
	return ask(request)
}

// AnalysisFunc 是 `Deps.Analyze` 的生产实现：`sandbox.AnalyzeCommand` 的薄封装。
//
// 与 Agent 路径**同一个函数**（`internal/tools/exec.go` 的 `exec_command` 也调它）——
// 审批级别只有一份判据。`cwd` 作为项目根传进去（"根之外的绝对路径 → 至少 T2"那条判据
// 在确定性档同样成立：命令虽然是我们推导的，但参数里的路径仍然可能在项目外）。
func AnalysisFunc(split func(string) ([]string, error)) func(argv []string,
	cwd string) (*Analysis, error) {
	return func(argv []string, cwd string) (*Analysis, error) {
		deps := sandbox.AnalyzerDeps{Split: split}
		var root *string
		if cwd != "" {
			root = &cwd
		}
		analysis, err := sandbox.AnalyzeCommand(deps, argv, root)
		if err != nil {
			return nil, err
		}
		return &Analysis{Tier: analysis.Tier, Danger: analysis.Danger,
			Reason: analysis.Reason, Family: analysis.Family}, nil
	}
}
