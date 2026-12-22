package ui

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/tools"
)

// ── `approve.py`（审批交互，CLI 版）──────────────────────────────────────────
//
// 这一层是**安全面的一部分**：`--yes` 不许静默绕过 T3（`danger` 魔法词是**刻意保留的二道闸**），
// 而"问答通道不可用"绝不能变成"默认放行"。参考实现的三条降级路都逐字照抄：
//
//	① **EOF / 非 TTY**（stdin 关闭、管道、CI）：操作审批 → 打"输入流已关闭，按拒绝处理"、回 false；
//	② **危险命令的非法输入**（`req.danger` 那一支**不带 choices**，校验在本层）：
//	   `y` / `d` → 打"危险命令必须输入完整单词 danger 才可放行"、继续问；其它 → 继续问；
//	③ **`d`**（非危险档）→ 重新展示一次详情（命令 → diff → 说明）、继续问。
//
// **两处与 ① 不一样**（参考实现没捕 `EOFError`，Go 侧不许"顺手统一"）：
// plan 审批那一支、以及 `interactive_budget` 的 `console.input` —— 它们把错误交回调用方。

// AskFunc 是审批问答的提问通道（对应 rich 的 `Prompt.ask`）。
//
//   - `choices == nil` = 参考实现那次**不带 choices** 的调用（危险命令分支：校验在本层）；
//   - `def` 是默认值（用户直接回车时用；"" = 没有默认值）；
//   - 输入流关闭 ⇒ **必须**回 `ErrEOF`（本层靠它走"按拒绝处理"那一档）。
type AskFunc func(prompt string, choices []string, def string) (string, error)

// Approver 是审批回调的 Go 形状：`(放行?, error)`。
//
// `error` 非 nil = **这一步没做成**（参考实现会抛异常那几条路：plan 审批时输入流关闭、
// 打印失败）。`tools.RequestApproval` 的签名是 `func(ApprovalRequest) bool` —— 适配由接线方
// 决定（见 `docs_section.md` 的接线点表：**不许静默折成 false/true**）。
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
			// v0.56.108（P1-⑩）：模型声明了"怎么验证"就摆进审批卡（没声明时不占行）。
			if request.PlanVerification != "" {
				body += "\n\n验证方式：" + request.PlanVerification
			}
			if err := console.Print(Panel{Body: body, Title: "修复计划审批",
				BorderStyle: "cyan"}); err != nil {
				return false, err
			}
			// ⚠ 这一支**没有** EOF 处理：参考实现里 `EOFError` 直接冒出去（有意的不对称）。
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
			// `d`：重新展示一次详情后继续询问（命令 → diff → 说明，逐条 `or`）。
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

// YesApprover 对应 `approve.yes_approver(console)`：`--yes` 全自动审批，
// **仅 T3 危险操作除外**（danger 魔法词是刻意保留的二道闸，不可被 `--yes` 静默绕过；
// 按拒绝处理并在终端明示）。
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

// DiffBlock 对应 `approve.diff_block(diff)`（参考实现就是恒等 —— 留着它是为了**一个调用点**：
// `interactive_approver` 的面板正文，改口径时不会漏）。
func DiffBlock(diff string) string { return diff }

// approvalBorder 是面板边框色（危险 → 红、其余 → 黄）。
func approvalBorder(danger bool) string {
	if danger {
		return "red"
	}
	return "yellow"
}

// approvalBody 拼操作审批面板的正文（**逐字**照抄参考实现的 f-string 拼接次序）。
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

// rejectOnEOF 是操作审批那条降级路：EOF ⇒ 打一行说明、**按拒绝处理**；
// 其它错误**原样交回**（打印失败不是"用户拒绝了"，两者绝不许混）。
func rejectOnEOF(console *SafeConsole, err error) (bool, error) {
	if !errors.Is(err, ErrEOF) {
		return false, err
	}
	if printErr := console.Print("[dim]输入流已关闭，按拒绝处理[/dim]"); printErr != nil {
		return false, printErr
	}
	return false, nil
}

// ── 预算检查点（v0.47.0）：把"继续/收口/停止"交给用户，而不是到点硬停 ──────────

// BudgetChooser 是预算点选回调的 Go 形状（`continue` / `close` / `stop`，或 error）。
type BudgetChooser func(info *pyjson.Object) (string, error)

// BudgetLine 对应 `approve._budget_line(info)`：检查点那一行文本。
//
// 这一格**不做任何 int() 转换**（全都是 f-string 的 `str()`）⇒ 不可能失败，不带 error。
// 三处 `or` 的假值语义（`0` / `pythonNone` / 缺键）与 `{limit}` 那一段的**条件拼接**是判据；
// `located_by` 缺键时打出的是 `None`（不是空串）—— 那是 Python 的 `str(None)`。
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

// InteractiveBudget 对应 `approve.interactive_budget(console)`：
// `[c]` 继续（同会话续期，现场保留）/ `[e]` 收口出结论 / `[s]` 停止。
//
// **空白与大小写归一在本层**（`.strip().lower()`），非法输入**继续问**（参考实现没有 else 分支）。
// `console.input` 的 EOF **没有**被捕获 ⇒ 原样交回调用方（金标 `budget_eof` 钉这一条）。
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

// YesBudget 对应 `approve.yes_budget(console)`：`--yes` 全自动**继续**
// （到续期用尽为止），只在终端留痕 —— 不因无人应答而掐掉会话。
func YesBudget(console *SafeConsole, info *pyjson.Object) (string, error) {
	if err := console.Print("[dim]" + BudgetLine(info) + " → --yes 自动继续[/dim]"); err != nil {
		return "", err
	}
	return "continue", nil
}
