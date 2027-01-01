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
	}
	return ToolResult{OK: true, Output: strings.Join(lines, "\n")}
}

func kbNotReady(err error) string {
	return "知识库未就绪: " + kbExcName(err) + ": " + err.Error() + "（请先运行 deployfix kb sync）"
}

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

func hitValue(hit *pyjson.Object, key string) any {
	if hit == nil {
		return nil
	}
	value, _ := hit.Get(key)
	return value
}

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
