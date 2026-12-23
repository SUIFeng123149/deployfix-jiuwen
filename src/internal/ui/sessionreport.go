package ui

import (
	"encoding/json"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/tools"
)

// ── F2：`deployfix report` 的会话报告文档（Markdown）──────────────────────────
//
// 参考实现 `src/deployfix/cli/main.py::report`（1013–1070）+ 它用的两个纯函数
// `_patch_diff_summary`（57–61）与 `_tokens_text`（64–75）。
//
// **为什么在 `internal/ui`**：这一层的判据是"**交给 Console 的那段文本**"，
// 与 `render.go` 的面板/回放同一条口径（`ui` 是"终端用户看到的那些字"的家）。
// `report` 命令在参考实现里就是"拼一段 Markdown 然后 `console.print(md)`"。
//
// **本层一道闸门都不新增**（先数原语、再定闸门数，§10.4 第 176 / 193 条）：
//
//	| 参考实现里的动作 | 本层的处置 |
//	|---|---|
//	| `store.get` / `store.commands` / `store.patches` | **不进本层**：数据由调用方（`internal/store` 的读面）读好传进来 |
//	| `subprocess.run(["git", "-C", root, "diff", "--stat"])` | **不进本层**：这是**子进程原语**。本层收 `DiffStat` 文本（调用方跑完传进来）—— 在 `ui` 里再挂一道子进程闸门就是"与 `internal/cli` 那道同名不同义"的假账 |
//	| `KBStore(base/"kb.db").list_cases(100)` | **不进本层**：同一个道理（KB 的读面在 `internal/kb`），本层收 `Case` |
//	| `out.write_text(md, encoding="utf-8")` | **不进本层**：`--out` 的落盘是命令体的接线（见 `docs_section.md` 的接线点表） |
//
// ⇒ 本层是**纯函数**：同样的输入永远给同样的 Markdown，一个字节都不碰机器。

// TokensText 复刻 `cli/main.py::_tokens_text(raw)`（64–75）：会话库 `tokens` 列
// （**JSON 文本**）→ 展示文本。
//
//	raw 假值（None / ""）        → `{}` → total 0 → `—`
//	坏 JSON / 不是对象 / 值转不动 → `except Exception` → `—`
//	total <= 0                    → `—`（**注意与 `UsageText` 的分界不同**：那条是 `not total`，
//	                                只把 0 当空；`_tokens_text` 连**负数**也吞成 `—`）
//	total >= 1000                 → `{total/1000:.1f}k`（一位小数，与 `_usage_text` 同一档）
//	否则                          → 十进制原样
//
// **它永远不报错**：参考实现把一切都捕成 `—`（"没数据"与"数据坏了"在这一层是同一种展示）。
func TokensText(raw any) string {
	text, ok := raw.(string)
	if !ok || text == "" {
		return "—" // 非字符串（含 None）与空串在 Python 里同样折 `{}`/抛 TypeError ⇒ `—`
	}
	value, err := pyjson.Decode([]byte(text))
	if err != nil {
		return "—"
	}
	usage, ok := value.(*pyjson.Object)
	if !ok {
		return "—" // `json.loads` 成功但不是 dict ⇒ `.get` 抛 AttributeError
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

// PatchDiffSummary 复刻 `cli/main.py::_patch_diff_summary(diff)`（57–61）：
// patch diff 的可读摘要 = **前三条**"真正的增删行"（排除 `+++` / `---` 两个文件头），
// 每行按**码点**截到 80，用 ` ... ` 连起来；一条都没有 → `—`。
//
// 三个容易写错的地方（金标 `uireport` 逐档喂真值）：
//  1. `str.splitlines()` 的分隔符集合比 `\n` 宽（`pytext.SplitLines`）——
//     只按 `\n` 切会把 `\r` / `\v` / `\x1c` 那一族吃掉，判据当场分叉；
//  2. 排除的是**行首**的 `+++` / `---`（`l.startswith(("+++", "---"))`），
//     正文里以 `+` 开头的内容行要保留；
//  3. 截断按**码点**（`l[:80]`）—— 按字节切会把一个汉字劈成半个。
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
	// v0.56.173（CURRENT.md 下一轮候选 ④）：参考实现只给前三行，读者看不出这次改动多大
	// ——「改了一行」和「改了两百行」在报告里长得一样。先写 `+A / -R`，再贴前三行。
	head := "+" + strconv.Itoa(added) + " / -" + strconv.Itoa(removed) + " · "
	return head + strings.Join(parts, " ... ")
}

// ExitCodeUnknownText 是「命令结束了，但没拿到退出码」在报告里的说法（v0.56.170）。
//
// 账本里那个值仍是 -1（`tools.ExitCodeUnknown`，`DECISIONS` D119）；这里只决定**给人看**
// 的那一格怎么写 —— 见 `exitCodeText`。
const ExitCodeUnknownText = "未拿到退出码（超时 / 中止 / 没起来）"

// exitCodeText 渲染「退出码」那一格：`tools.ExitCodeUnknown` 说成人话，其余原样 `pyStr`。
//
// 为什么只改 -1：NULL 在 v0.56.167 之后**唯一**表示「会话结束时它还在跑」（`DECISIONS` D119），
// 那一格仍打 `None`（参考实现的原样，金标 `session_report_command_missing_exit_code` 冻着）；
// 而 -1 是「结束了却没有退出状态」—— 我们那四条路径（超时 / 空闲切断 / 用户中止 / 起不来）
// **或**被信号杀死都会留下它，光秃秃一个 -1 在报告里既不像人话也解释不了。
func exitCodeText(value any) string {
	if isUnknownExitCode(value) {
		return ExitCodeUnknownText
	}
	return pyStr(value)
}

// exitCodeTextWithReason 在 exitCodeText 之上多看一眼账本里的 `end_reason`（v0.56.172）。
//
// 起因（`CURRENT.md` 下一轮候选 ③）：v0.56.171 起四条「结束了但拿不到退出码」的路各自
// 把原因写进了 `commands.end_reason`（timeout / idle / cancelled / start-failed），
// 可报告那一格还是笼统一句「未拿到退出码（超时 / 中止 / 没起来）」—— 四条路下一步完全不同
// （超时调 timeout_s、空闲切断改 background、用户中止新建会话、起不来换命令），
// 笼统一句话等于让看报告的人从头猜。
//
// 只在「退出码是 -1」时按原因说话：正常结束有真退出码，`end_reason` 恒为空；
// 没有原因（老库、被信号杀死、调用方只给五键）时退回笼统那句 —— 宁缺勿编。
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

// isUnknownExitCode 判「这一个值就是 ExitCodeUnknown」。
//
// 类型面照 `pyStr` 认的那几档来（`int` / `int64` / `float64` / `json.Number`）：库读面给
// `int64`、`pyjson.Decode` 给 `json.Number`、标准 `encoding/json` 给 `float64` —— 三处都会
// 走到这张表上，少认一档就有一种输入被漏掉（`go-lessons.md` 第 178 条同族：值 → 文本的档位）。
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

// ReportCase 是报告里"关联到的沉淀案例"那一段（`KBStore.list_cases` 的读面结果）。
//
// 参考实现是 `next((c for c in KBStore(...).list_cases(100) if c.session_id == session_id), None)`
// —— **第一条**匹配的案例；找不到就整段不输出。
type ReportCase struct {
	// ID 案例 id（`case.id`）。
	ID string
	// Status 案例状态（`case.status`）。
	Status string
	// RootCause 根因（`case.root_cause[:120]`，**按码点**截断）。
	RootCause string
}

// SessionReportInput 是报告文档的全部输入（**读机器的那几件事都在外面完成**）。
type SessionReportInput struct {
	// SessionID 会话 id（来自命令行的位置参数）。
	SessionID string
	// Record `store.get(session_id)` 的结果（**键是硬取的**，缺键 → error）。
	Record *pyjson.Object
	// Commands `store.commands(session_id)`（argv 是**库里的 JSON 文本**，不在这里解析）。
	Commands []*pyjson.Object
	// Patches `store.patches(session_id)`。
	Patches []*pyjson.Object
	// DiffStat `git -C <root> diff --stat` 的 stdout（**已经 strip**；空 = 不输出那一段）。
	// 参考实现的另外两档（非 git 仓库 / 命令失败 / 超时）同样折成空串 ⇒ 一个字段就够。
	DiffStat string
	// Case 关联到的沉淀案例（nil = 没关联上 ⇒ 不输出那一段）。
	Case *ReportCase
}

// SessionReport 复刻 `cli/main.py::report` 的那段 Markdown 拼接（1026–1065）。
//
// **逐字对齐**（金标 `uireport` 的 `session_report` 用例把整篇文本当返回值比对）：
//
//	# 妙手（DeployFix）会话报告 — {session_id}
//
//	- 项目: `{record['project_root']}`
//	- 部署方式: {record['deploy_method']} | 状态: {record['state']} | 迭代: {record['iteration']} | tokens: {_tokens_text(record.get('tokens'))}
//	- 摘要: {record.get('summary') or '—'}
//
//	## 执行命令
//	| 命令 | 级别 | 审批 | 退出码 | 时间 |
//	|---|---|---|---|---|
//	| `{' '.join(c['argv'])}` | T{c['tier']} | {c['approval']} | {c['exit_code']} | {c['ts']} |
//
//	## 文件修改
//	| 文件 | 摘要 | 时间 |
//	|---|---|---|
//	| `{p['path']}` | {_patch_diff_summary(p.get('diff') or '')} | {p['ts']} |
//
//	## 改动摘要（git diff --stat）     ← 只有 DiffStat 非空时才出现
//	```
//	{diff_text}
//	```
//	*注：仅统计已跟踪文件的修改；未跟踪/未提交文件请 `git status` 确认。*
//
//	## 沉淀案例                        ← 只有关联到案例时才出现
//	- {case.id}（{case.status}）: {case.root_cause[:120]}
//
// 两条**有意照抄**的既有行为（不是本层的解释，是参考实现的事实；金标冻住它们）：
//
//  1. `c['argv']` 在库里是 **JSON 文本**（`sqlite3` 的 TEXT 原样返回，`SessionStore.commands`
//     不解析）⇒ `' '.join(c['argv'])` 把**每个字符**用空格连起来
//     （`['git', 'status']` 的文本会渲染成 `[ " g i t " , …`）。这是参考实现的既有形状，
//     照抄；**不许**在迁移里"顺手修好"（那会让报告与参考实现分叉）。
//  2. `{c['exit_code']}` 与 `- 摘要:` 之外，`rec['deploy_method']` / `rec['state']` /
//     `rec['iteration']` 是**硬取**（`rec[...]`）⇒ 缺键抛 `KeyError`。Go 侧如实回 error。
//
// 一处分歧（v0.56.170，`DECISIONS` D122）：退出码那一格不直接打 `{c['exit_code']}`，而是经
// `exitCodeText` —— `-1`（`tools.ExitCodeUnknown`，`DECISIONS` D119 的记账值）写成
// 「未拿到退出码（超时 / 中止 / 没起来）」，其余值仍逐字 `pyStr`（含 NULL → `None`）。
// 账本不动，只改给人看的这一格；`uireport` 金标里没有一条 `exit_code == -1`，故对金标中性。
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

// reportField 复刻 `row['key']`（**硬取**：缺键 = 参考实现的 `KeyError`）。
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

// pyJoinSpace 复刻 `" ".join(value)`（Python 的 `str.join` 接受**任意字符串可迭代**）。
//
// 库里那一格是 **JSON 文本**（`'["git", "status"]'`）⇒ 走的是"逐字符连接"那一档；
// 也接受已经解开的 `[]any`（未来 `internal/store` 若改成解析后再交回，判据不变）。
// 其它类型在 Python 里抛 `TypeError` ⇒ 如实回 error，不静默折空串。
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

// splitRunes 把字符串拆成"逐码点"的一片（`' '.join("汉字")` 是**按码点**连接的）。
func splitRunes(text string) []string {
	out := make([]string, 0, len(text))
	for _, char := range text {
		out = append(out, string(char))
	}
	return out
}

// errMissingReportKey 是本层"参考实现会抛"的那一类（金标里一律掩码成 `<EXC>`）。
func errMissingReportKey(key string) error {
	return errUI("会话报告缺 " + key + "（参考实现在这里抛 KeyError/TypeError）")
}
