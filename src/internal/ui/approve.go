package ui

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

type AskFunc func(prompt string, choices []string, def string) (string, error)

type Approver func(request tools.ApprovalRequest) (bool, error)

// InteractiveApprover 对应 `approve.interactive_approver(console)`。
func InteractiveApprover(deps Deps, console *SafeConsole, ask AskFunc) Approver {
	if ask == nil {
		ask = func(string, []string, string) (string, error) { return "", ErrEOF }
	}
	return func(request tools.ApprovalRequest) (bool, error) {
		if request.Kind == "plan" {
			body := "（空计划）"
			if len(request.PlanSteps) > 0 {
				lines := make([]string, 0, len(request.PlanSteps))
				for index, step := range request.PlanSteps {
					lines = append(lines, "  "+strconv.Itoa(index+1)+". "+step)
				}
				body = strings.Join(lines, "\n")
			}
			if request.PlanVerification != "" {
				body += "\n\n验证方式：" + request.PlanVerification
			}
			if err := console.Print(Panel{Body: body, Title: "修复计划审批",
				BorderStyle: "cyan"}); err != nil {
				return false, err
			}
			answer, err := ask("批准该计划？[y/n]", []string{"y", "n"}, "y")
			if err != nil {
				return false, err
			}
			return answer == "y", nil
		}

		if err := console.Print(Panel{
			Body:        approvalBody(request),
			Title:       "操作审批",
			BorderStyle: approvalBorder(request.Danger),
		}); err != nil {
			return false, err
		}

		prompt := "允许执行？[y/n]"
		if request.Danger {
			prompt += "（危险命令需输入 danger）"
		}
		for {
			if request.Danger {
				answer, err := ask(prompt, nil, "")
				if err != nil {
					return rejectOnEOF(console, err)
				}
				if answer == DangerConfirmText {
					return true, nil
				}
				if answer == "y" || answer == "d" {
					if err := console.Print("危险命令必须输入完整单词 danger 才可放行"); err != nil {
						return false, err
					}
					continue
				}
				if answer == "n" {
					return false, nil
				}
				continue
			}
			answer, err := ask(prompt, []string{"y", "n", "d"}, "y")
			if err != nil {
				return rejectOnEOF(console, err)
			}
			if answer == "y" {
				return true, nil
			}
			if answer == "n" {
				return false, nil
			}
			detail := request.Command
			if detail == "" {
				detail = request.Diff
			}
			if detail == "" {
				detail = request.Description
			}
			if err := console.Print(detail); err != nil {
				return false, err
			}
		}
	}
}

func YesApprover(console *SafeConsole) Approver {
	return func(request tools.ApprovalRequest) (bool, error) {
		if !request.Danger {
			return true, nil
		}
		detail := request.Command
		if detail == "" {
			detail = request.Description
		}
		if err := console.Print("[yellow]--yes 不自动放行危险操作（T3）: " + detail + "[/yellow]"); err != nil {
			return false, err
		}
		return false, nil
	}
}

func DiffBlock(diff string) string { return diff }

func approvalBorder(danger bool) string {
	if danger {
		return "red"
	}
	return "yellow"
}

func approvalBody(request tools.ApprovalRequest) string {
	badge := "T" + strconv.Itoa(request.Tier)
	for _, item := range TierBadge {
		if item.Tier == request.Tier {
			badge = item.Badge
			break
		}
	}
	body := "级别: " + badge
	if request.Danger {
		body += "  [bold red]⚠ 危险操作[/bold red]"
	}
	body += "\n说明: " + request.Description
	if request.Command != "" {
		body += "\n\n[bold]命令:[/bold] " + request.Command
	}
	if request.Diff != "" {
		body += "\n\n" + DiffBlock(request.Diff)
	}
	return body
}

func rejectOnEOF(console *SafeConsole, err error) (bool, error) {
	if !errors.Is(err, ErrEOF) {
		return false, err
	}
	if printErr := console.Print("[dim]输入流已关闭，按拒绝处理[/dim]"); printErr != nil {
		return false, printErr
	}
	return false, nil
}

// BudgetChooser 是预算点选回调的 Go 形状（`continue` / `close` / `stop`，或 error）。
type BudgetChooser func(info *pyjson.Object) (string, error)

func BudgetLine(info *pyjson.Object) string {
	percent := orZero(pyGet(info, "used_pct"))
	used := orZero(pyGet(info, "used_tokens"))
	limit := orZero(pyGet(info, "budget_tokens"))
	stage := "探索段"
	if pyGet(info, "stage") == "closure" {
		stage = "收口段"
	}
	text := "预算检查点：" + pyStr(orEmpty(pyGet(info, "message"))) + "\n" +
		"  tokens " + pyStr(used)
	if pyTruthy(limit) {
		text += " / " + pyStr(limit) + "（" + pyStr(percent) + "%）"
	}
	text += " · 轮次 " + pyStr(pyGet(info, "iterations")) + "/" + pyStr(pyGet(info, "max_iterations")) +
		" · 已续期 " + pyStr(pyGet(info, "continuations_used")) + "/" +
		pyStr(pyGet(info, "max_continuations")) +
		" · " + stage
	if pyTruthy(pyGet(info, "located_root_cause")) {
		text += "（已定位根因：" + pyStr(pyGet(info, "located_by")) + "）"
	}
	return text
}

func InteractiveBudget(console *SafeConsole, info *pyjson.Object) (string, error) {
	if err := console.Print("[yellow]" + BudgetLine(info) + "[/yellow]"); err != nil {
		return "", err
	}
	for {
		answer, err := console.Input(
			"  [c]继续（同会话续期，证据保留） / [e]收口出结论 / [s]停止 > ")
		if err != nil {
			return "", err
		}
		switch pyLower(pyTrimSpace(answer)) {
		case "", "c", "continue", "y":
			return "continue", nil
		case "e", "close":
			return "close", nil
		case "s", "stop", "n":
			return "stop", nil
		}
	}
}

func YesBudget(console *SafeConsole, info *pyjson.Object) (string, error) {
	if err := console.Print("[dim]" + BudgetLine(info) + " → --yes 自动继续[/dim]"); err != nil {
		return "", err
	}
	return "continue", nil
}
