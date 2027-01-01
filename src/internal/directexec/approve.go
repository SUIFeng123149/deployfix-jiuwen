package directexec

import (
	"deployfix/src/internal/sandbox"
)

type Analysis struct {
	// Tier 风险级（0–3）。
	Tier int
	// Danger 危险模式命中。
	Danger bool
	Reason string
	// Family 命令族（`docker compose` / `npm run`）。空 = 认不出。
	Family string
}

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
		return false, nil
	}
	return ask(request)
}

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
