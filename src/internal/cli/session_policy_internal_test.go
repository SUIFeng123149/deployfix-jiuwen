package cli

import (
	"io"
	"testing"

	"deployfix/src/internal/tools"
	"deployfix/src/internal/ui"
)

// policyProbePrinter 是一个只记"问过几次"的宿主 Console 替身。
type policyProbePrinter struct {
	asked   int
	printed int
}

func (p *policyProbePrinter) Print(string) error         { p.printed++; return nil }
func (p *policyProbePrinter) PrintNoMarkup(string) error { p.printed++; return nil }
func (p *policyProbePrinter) PrintPanel(ui.Panel) error  { p.printed++; return nil }
func (p *policyProbePrinter) PrintJSON(string) error     { p.printed++; return nil }
func (p *policyProbePrinter) Input(string) (string, error) {
	p.asked++
	return "", ui.ErrEOF
}

func policyTestConsole(printer *policyProbePrinter) *ui.SafeConsole {
	return ui.MakeConsole(ui.System(ui.SystemOptions{Stdout: io.Discard}), printer)
}

func TestSessionPolicyAutoFollowsYes(t *testing.T) {
	printer := &policyProbePrinter{}
	console := policyTestConsole(printer)
	policy := sessionPolicy(console, func(string, []string, string) (string, error) {
		printer.asked++
		return "", ui.ErrEOF
	}, AgentSessionRunOptions{Yes: true})
	ok, err := policy.Approver(tools.ApprovalRequest{Command: "npm install", Kind: "command"})
	if err != nil || !ok {
		t.Fatalf("`--yes` 对非危险操作必须放行：ok=%v err=%v", ok, err)
	}
	if printer.asked != 0 {
		t.Errorf("`--yes` **不许**去问（问答通道被调了 %d 次）—— "+
			"`Auto: opts.Yes` 那一格没接上？", printer.asked)
	}
	ok, err = policy.Approver(tools.ApprovalRequest{Command: "rm -rf /", Kind: "command",
		Danger: true})
	if err != nil {
		t.Fatalf("T3 那一档不该回 error（它回 false + 留痕）：%v", err)
	}
	if ok {
		t.Error("`--yes` **绝不许**自动放行危险操作（T3）")
	}

	printer = &policyProbePrinter{}
	console = policyTestConsole(printer)
	interactive := sessionPolicy(console, func(string, []string, string) (string, error) {
		printer.asked++
		return "", ui.ErrEOF
	}, AgentSessionRunOptions{Yes: false})
	ok, err = interactive.Approver(tools.ApprovalRequest{Command: "npm install", Kind: "command"})
	if err != nil {
		t.Fatalf("EOF 那一档应当按**拒绝**处理（不是回 error）：%v", err)
	}
	if ok {
		t.Error("交互档在 EOF 上**绝不许**放行（fail-closed）")
	}
	if printer.asked == 0 {
		t.Error("交互档必须真的问一次（不问 = 悄悄放行/悄悄拒绝）")
	}
}

func TestSessionAskFoldsEOFIntoErrEOF(t *testing.T) {
	deps := Deps{SetupPrompt: func(string, io.Writer) string { return "" }}
	ask := sessionAsk(deps)
	if _, err := ask("允许执行？[y/n]", []string{"y", "n"}, "y"); err != ui.ErrEOF {
		t.Fatalf("空输入必须折成 ui.ErrEOF（管道/CI 里不许无限重问）：%v", err)
	}
	// 有输入时原样交回（附带 choices / 默认值由提示语表达）。
	deps = Deps{SetupPrompt: func(prompt string, _ io.Writer) string {
		if prompt == "" {
			t.Error("提示语不能是空的（choices / def 要附进去）")
		}
		return "  y  "
	}}
	if answer, err := sessionAsk(deps)("允许执行？", []string{"y", "n"}, "y"); err != nil || answer != "y" {
		t.Fatalf("有输入时应当 trim 后原样交回：%q %v", answer, err)
	}
	if _, err := sessionAsk(Deps{})("允许执行？", nil, ""); err != ui.ErrEOF {
		t.Fatalf("没有 SetupPrompt 时必须回 ui.ErrEOF：%v", err)
	}
}
