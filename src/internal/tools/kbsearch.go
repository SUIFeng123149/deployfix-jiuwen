package tools

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/kb"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// `kb_search` 工具（参考实现 `tools/builtin.py::_kb_search`，`internal/tools` 里**最后一个**
// 未迁移的工具；P2 第二十四块接上 `internal/kb` 的真实现）。
//
// 它把三样东西拼成给 LLM 看的一段文本，**逐字照抄参考实现**：
//
//	错误签名: <sig_hash>（<kind>）
//	[自建案例 <id>] 根因: … / 修复步骤: … → … / 状态: … | 会话: …
//	参考来源:
//	- <title> | <url> | score=<score>
//	  <text 压成一行，前 180 字>
//	项目自身 Issue（<owner/repo>，实时检索）:
//	- [#<number>] <title> | <url> | <state> | 评论 <comments>
//	  <text 前 160 字>
//
// 三处容易看漏的细节（都在金标 `tools` 域里冻着）：
//
//   - **`修复步骤` 那一行的运算符优先级**：参考实现是
//     `"  修复步骤: " + " → ".join(case.steps) if case.steps else "  （无步骤记录）"` ——
//     没有步骤时**连前缀都没有**（那是 Python 三元的写法，不是笔误）；
//   - `score=` 后面跟的是 **`str(float)`**（Python 的 repr），不是 JSON 数字；
//   - GitHub Issues 那一段整体包在 `suppress(Exception)` 里（网络/限流不影响主流程）——
//     **唯一的例外是闸门关着**：那时如实说"未执行（闸门未开：…）"，
//     而不是照参考实现那个形状**静默跳过**（静默会让用户以为机器上真查过了）。
func KBSearch(deps Deps, args *pyjson.Object, ctx *ToolContext) ToolResult {
	query := argString(args, "query")
	if query == "" {
		return ToolResult{OK: false, Output: "query 不能为空"}
	}

	engine, err := deps.GetKB(ctx.Config)
	if err != nil {
		return ToolResult{OK: false, Output: kbNotReady(err)}
	}
	defer engine.Close()
	result, err := engine.Search(query, kb.SearchTopKDefault)
	if err != nil {
		return ToolResult{OK: false, Output: kbNotReady(err)}
	}

	lines := []string{"错误签名: " + result.Signature.SigHash + "（" + result.Signature.Kind + "）"}
	if caseRow := result.Case; caseRow != nil {
		lines = append(lines, "")
		lines = append(lines, "[自建案例 "+caseRow.ID+"] 根因: "+
			pytext.TruncateRunes(caseRow.RootCause, 180))
		if len(caseRow.Steps) > 0 {
			lines = append(lines, "  修复步骤: "+strings.Join(caseRow.Steps, " → "))
		} else {
			lines = append(lines, "  （无步骤记录）")
		}
		lines = append(lines, "  状态: "+caseRow.Status+" | 会话: "+caseRow.SessionID)
	}
	if len(result.Hits) > 0 {
		lines = append(lines, "")
		lines = append(lines, "参考来源:")
		for _, hit := range result.Hits {
			// `h.get("url", "")` **没有** `or ""` —— 键在但值是 None 时 Python 会打印 "None"
			// （`title` / `text` 那两处有 `or ""`，这一处没有：§10.4 第 127 条同族，
			// 一个 `or` 的有无就是两档不同的输出）。
			lines = append(lines, "- "+pytext.TruncateRunes(hitText(hit, "title"), 90)+
				" | "+pyIssueText(hitValue(hit, "url"))+
				" | score="+pyScoreText(hitValue(hit, "score")))
			snippet := strings.ReplaceAll(hitText(hit, "text"), "\n", " ")
			lines = append(lines, "  "+pytext.TruncateRunes(snippet, 180))
		}
	} else {
		lines = append(lines, "（知识库无命中：可运行 deployfix kb sync 补充，或依靠现场证据推理）")
	}

	// 项目自身 GitHub Issues（实时）：报错很可能是该仓库已提过的 issue。
	gitURL := ""
	if ctx.Project.GitURL != nil {
		gitURL = *ctx.Project.GitURL
	}
	if repo := kb.ParseGitHubRepo(gitURL); repo != nil {
		issues, issueErr := deps.ProjectIssues(*repo, query, 3)
		switch {
		case errors.Is(issueErr, kb.ErrNetworkGateClosed):
			// **如实说"这一步没做"**（点名闸门）—— 不是参考实现里"试过了但没结果"那个形状。
			lines = append(lines, "")
			lines = append(lines, "项目自身 Issue（"+*repo+"，实时检索）: 未执行（闸门未开："+
				kb.EnvAllowNetwork+"=1）")
		case issueErr == nil && len(issues) > 0:
			lines = append(lines, "")
			lines = append(lines, "项目自身 Issue（"+*repo+"，实时检索）:")
			for _, issue := range issues {
				lines = append(lines, "- [#"+pyIssueText(issue.Number)+"] "+issue.Title+
					" | "+issue.URL+" | "+issue.State+" | 评论 "+pyIssueText(issue.Comments))
				snippet := strings.ReplaceAll(issue.Text, "\n", " ")
				if snippet != "" {
					lines = append(lines, "  "+pytext.TruncateRunes(snippet, 160))
				}
			}
		}
		// 其余错误（网络/限流/畸形响应）：照参考实现吞掉，只跳过这一段。
	}
	return ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

// kbNotReady 复刻 `f"知识库未就绪: {type(exc).__name__}: {exc}（请先运行 deployfix kb sync）"`。
func kbNotReady(err error) string {
	return "知识库未就绪: " + kbExcName(err) + ": " + err.Error() + "（请先运行 deployfix kb sync）"
}

// kbExcName 取"给用户看的异常类名"（对应 `type(exc).__name__`）。
//
// 这一层的 `PyError`（`registry.go`）就是为这件事存在的：**类名会进用户可见文本**
// （`OperationalError: no such table: kb_fts`），Go 的 error 没有类名，所以由原语显式带上。
// `internal/kb` 自己的几个错误类型在这里映射；其余回落到 "Error"
// （**登记在案**：生产路径上的**正文**本来就与 CPython 不同 —— Go 的 SQLite 报错文本
// 与 `sqlite3` 的不一样，逐字对齐没有意义；金标用注入的 `PyError` 冻住**形状**）。
func kbExcName(err error) string {
	if err == nil {
		return "None"
	}
	var py PyError
	if errors.As(err, &py) {
		return py.Name
	}
	var missing kb.VectorDepsMissing
	if errors.As(err, &missing) {
		return "VectorDepsMissing"
	}
	var gate kb.GateClosedError
	if errors.As(err, &gate) {
		return "GateClosedError"
	}
	if errors.Is(err, kb.ErrRowShape) {
		return "KeyError"
	}
	return "Error"
}

// hitValue 取命中项的原始值（缺失 → nil）。
func hitValue(hit *pyjson.Object, key string) any {
	if hit == nil {
		return nil
	}
	value, _ := hit.Get(key)
	return value
}

// hitText 复刻 `(h.get(key) or "")`（缺失 / None / 空串都成空串）。
func hitText(hit *pyjson.Object, key string) string {
	value := hitValue(hit, key)
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return pyIssueText(value)
}

// pyScoreText 复刻 `f"{score}"`（Python 的 `str()`：float 用 repr、int 用十进制）。
//
// 为什么不能直接 `%v`：`str(0.006557)` 是 `0.006557`，而 Go 的 `%v` 对 float64 也是
// `0.006557`（`%v` 走 `strconv.FormatFloat('g', -1)`）—— 两者在这批取值上一致，
// 但 `str(1e+21)` 与 `%v` 的差异、以及 json.Number 的整数/浮点之分必须显式处理
// （JSON 进来的数字是 `json.Number`，混过去就会把 `5` 打成 `5` 或 `5.0` 其中之一，
// 而参考实现那边 `5` 是 int、`5.0` 是 float —— 这是**两档不同的输出**）。
func pyScoreText(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case float64:
		return pyjson.FormatFloat(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case string:
		return typed
	case json.Number:
		literal := typed.String()
		if pyjson.IntLiteral(literal) != nil {
			return literal
		}
		parsed, err := typed.Float64()
		if err != nil {
			return literal
		}
		return pyjson.FormatFloat(parsed)
	default:
		return pyIssueText(value)
	}
}

// pyIssueText 复刻 `f"{value}"`（`None` → `None`、整数 → 十进制、其余 `%v`）。
func pyIssueText(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return pyjson.FormatFloat(typed)
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case json.Number:
		return typed.String()
	default:
		return ""
	}
}
