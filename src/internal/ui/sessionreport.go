package ui

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/tools"
)

func TokensText(raw any) string {
	text, ok := raw.(string)
	if !ok || text == "" {
		return "—"
	}
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		return "—"
	}
	usage, ok := value.(*pyjson.Object)
	if !ok {
		return "—"
	}
	prompt, ok := pyIntOr(pyGet(usage, "prompt_tokens"), 0)
	if !ok {
		return "—"
	}
	completion, ok := pyIntOr(pyGet(usage, "completion_tokens"), 0)
	if !ok {
		return "—"
	}
	total := prompt + completion
	if total <= 0 {
		return "—"
	}
	if total >= 1000 {
		return strconv.FormatFloat(float64(total)/1000, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(total)
}

func PatchDiffSummary(diff string) string {
	delta := make([]string, 0, 4)
	for _, line := range pytext.SplitLines(diff) {
		if !strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "-") {
			continue
		}
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		delta = append(delta, line)
	}
	if len(delta) == 0 {
		return "—"
	}
	added, removed := 0, 0
	for _, line := range delta {
		if strings.HasPrefix(line, "+") {
			added++
		} else {
			removed++
		}
	}
	if len(delta) > 3 {
		delta = delta[:3]
	}
	parts := make([]string, 0, len(delta))
	for _, line := range delta {
		parts = append(parts, pySliceHead(line, 80))
	}
	head := "+" + strconv.Itoa(added) + " / -" + strconv.Itoa(removed) + " · "
	return head + strings.Join(parts, " ... ")
}

const ExitCodeUnknownText = "未拿到退出码（超时 / 中止 / 没起来）"

func exitCodeText(value any) string {
	if isUnknownExitCode(value) {
		return ExitCodeUnknownText
	}
	return pyStr(value)
}

func exitCodeTextWithReason(exitCode, reason any) string {
	if isUnknownExitCode(exitCode) {
		switch pyStr(reason) {
		case tools.EndReasonTimeout:
			return "超时（未拿到退出码）"
		case tools.EndReasonIdle:
			return "无输出被终止（未拿到退出码）"
		case tools.EndReasonCancelled:
			return "用户中止（未拿到退出码）"
		case tools.EndReasonStartFailed:
			return "没能启动"
		}
	}
	return exitCodeText(exitCode)
}

func isUnknownExitCode(value any) bool {
	switch item := value.(type) {
	case int:
		return item == tools.ExitCodeUnknown
	case int64:
		return item == tools.ExitCodeUnknown
	case float64:
		return item == tools.ExitCodeUnknown
	case json.Number:
		number, err := item.Int64()
		return err == nil && number == tools.ExitCodeUnknown
	}
	return false
}

type ReportCase struct {
	// ID 案例 id（`case.id`）。
	ID string
	// Status 案例状态（`case.status`）。
	Status    string
	RootCause string
}

type SessionReportInput struct {
	// SessionID 会话 id（来自命令行的位置参数）。
	SessionID string
	Record    *pyjson.Object
	Commands  []*pyjson.Object
	// Patches `store.patches(session_id)`。
	Patches  []*pyjson.Object
	DiffStat string
	Case     *ReportCase
}

func SessionReport(in SessionReportInput) (string, error) {
	if in.Record == nil {
		return "", errMissingReportKey("会话记录（store.get 返回 None）")
	}
	projectRoot, err := reportField(in.Record, "project_root")
	if err != nil {
		return "", err
	}
	deployMethod, err := reportField(in.Record, "deploy_method")
	if err != nil {
		return "", err
	}
	state, err := reportField(in.Record, "state")
	if err != nil {
		return "", err
	}
	iteration, err := reportField(in.Record, "iteration")
	if err != nil {
		return "", err
	}

	summary := pyGet(in.Record, "summary")
	if !pyTruthy(summary) {
		summary = "—"
	}

	lines := []string{
		"# 妙手（DeployFix）会话报告 — " + in.SessionID,
		"",
		"- 项目: `" + pyStr(projectRoot) + "`",
		"- 部署方式: " + pyStr(deployMethod) + " | 状态: " + pyStr(state) +
			" | 迭代: " + pyStr(iteration) +
			" | tokens: " + TokensText(pyGet(in.Record, "tokens")),
		"- 摘要: " + pyStr(summary),
		"",
		"## 执行命令",
		"| 命令 | 级别 | 审批 | 退出码 | 时间 |",
		"|---|---|---|---|---|",
	}
	for _, command := range in.Commands {
		argv, err := reportField(command, "argv")
		if err != nil {
			return "", err
		}
		tier, err := reportField(command, "tier")
		if err != nil {
			return "", err
		}
		approval, err := reportField(command, "approval")
		if err != nil {
			return "", err
		}
		exitCode, err := reportField(command, "exit_code")
		if err != nil {
			return "", err
		}
		ts, err := reportField(command, "ts")
		if err != nil {
			return "", err
		}
		joined, err := pyJoinSpace(argv)
		if err != nil {
			return "", err
		}
		lines = append(lines, "| `"+joined+"` | T"+pyStr(tier)+" | "+pyStr(approval)+
			" | "+exitCodeTextWithReason(exitCode, pyGet(command, "end_reason"))+" | "+pyStr(ts)+" |")
	}

	lines = append(lines, "", "## 文件修改", "| 文件 | 摘要 | 时间 |", "|---|---|---|")
	for _, patch := range in.Patches {
		path, err := reportField(patch, "path")
		if err != nil {
			return "", err
		}
		ts, err := reportField(patch, "ts")
		if err != nil {
			return "", err
		}
		diff := pyGet(patch, "diff") // `p.get('diff') or ''`
		if !pyTruthy(diff) {
			diff = ""
		}
		lines = append(lines, "| `"+pyStr(path)+"` | "+
			PatchDiffSummary(pyStr(diff))+" | "+pyStr(ts)+" |")
	}

	if in.DiffStat != "" {
		lines = append(lines, "", "## 改动摘要（git diff --stat）", "```", in.DiffStat, "```",
			"*注：仅统计已跟踪文件的修改；未跟踪/未提交文件请 `git status` 确认。*")
	}
	if in.Case != nil {
		lines = append(lines, "", "## 沉淀案例",
			"- "+in.Case.ID+"（"+in.Case.Status+"）: "+pySliceHead(in.Case.RootCause, 120))
	}
	return strings.Join(lines, "\n"), nil
}

func reportField(row *pyjson.Object, key string) (any, error) {
	if row == nil {
		return nil, errMissingReportKey(key)
	}
	value, ok := row.Get(key)
	if !ok {
		return nil, errMissingReportKey(key)
	}
	return value, nil
}

func pyJoinSpace(value any) (string, error) {
	if text, ok := value.(string); ok {
		return strings.Join(splitRunes(text), " "), nil
	}
	items, ok := value.([]any)
	if !ok {
		return "", errMissingReportKey("argv（既不是字符串也不是列表，Python 会抛 TypeError）")
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return "", errMissingReportKey("argv 的元素不是字符串（Python 的 str.join 会抛 TypeError）")
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, " "), nil
}

func splitRunes(text string) []string {
	out := make([]string, 0, len(text))
	for _, char := range text {
		out = append(out, string(char))
	}
	return out
}

func errMissingReportKey(key string) error {
	return errUI("会话报告缺 " + key + "（参考实现在这里抛 KeyError/TypeError）")
}
