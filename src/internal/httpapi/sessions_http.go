package httpapi

// 会话详情 / 诊断包 / 已部署详情（P3 第一块接线）。
//
// 四个会话端点在参考实现里的分工是**同一个三分支**：
//
//	活会话（`_WORKERS[id]`，Agent 循环）→ 内存里的实时状态
//	历史会话（`sessions.db`）        → `internal/store`（P0 已迁）
//	都没有                           → 404「会话不存在」（**不是**空对象、不是 500）
//
// 所以 Go 侧把三条缝显式列出来：`LiveSession`（Agent 循环未迁 → 生产装配暂时查不到活的，
// 这是**如实**的，不是桩）、`Sessions`（`*store.Store`）、`SessionFiles`（会话目录布局）。
// 缺 `Sessions` / `SessionFiles` → 端点不注册（404「Not Found」）——规矩不变。

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/diag"
	"deployfix/src/internal/proc"
	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// ── 会话：详情 / 待决询问 / 回放轨迹 / 工具输出 ────────────────────────────────

// ErrSessionNotFound 对应参考实现的 `HTTPException(404, "会话不存在")`。
var ErrSessionNotFound = errors.New("会话不存在")

// ErrNoTranscript 对应参考实现的 `HTTPException(404, "无回放轨迹")`。
var ErrNoTranscript = errors.New("无回放轨迹")

// ErrNoToolOutput 是"这条工具调用没留下完整输出"的原样文案（面板直接显示它）。
var ErrNoToolOutput = errors.New("这条工具调用没有留下完整输出（只有命令类工具会落盘全文；" +
	"read_file / search / logs_fetch 这类只回传摘要）——面板下方「尾部输出」仍是这次调用的真实返回。")

// sessionLive 取活会话（`_WORKERS[id]`）。**没填 = 如实表示"这个进程里没有活会话"**：
// Agent 循环是 P3 后续的大件，Go 引擎现在不可能有活会话 —— 所以这里不是桩，
// 而是"没有"这件事的事实。填上钩子就自动长出活会话分支。
func (s *Server) sessionLive(sessionID string) (any, bool) {
	if s.deps.LiveSession == nil {
		return nil, false
	}
	return s.deps.LiveSession(sessionID)
}

// sessionDetail `GET /api/sessions/{session_id}`：活会话 → 实时状态；否则历史会话（库）。
//
// 历史会话还要带上**项目事实**（部署方式/技术栈/端口/目录）—— 库里没有就现场重识别一次
// （`refresh_facts(prepare_project(root))`，走已迁的 `internal/intake`）；
// 拿不到就如实留空，**不编**。
func (s *Server) sessionDetail(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	if live, ok := s.sessionLive(sessionID); ok {
		// **键序是契约**（`{session_id, done, result}`）：活会话分支直接回实时状态对象。
		writeJSONOrdered(w, http.StatusOK, live)
		return
	}
	if s.deps.Sessions == nil {
		// 没有会话库 = 只能看活会话；查不到就是"没有这个会话"（不假装查过）。
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrSessionNotFound.Error()})
		return
	}
	record, err := s.deps.Sessions.Get(sessionID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if record == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrSessionNotFound.Error()})
		return
	}
	facts := pyjson.NewObject()
	if stored, ok := record.Get("facts"); ok {
		if object, ok := stored.(*pyjson.Object); ok && object != nil {
			facts = object
		}
	}
	stack, _ := facts.Get("stack")
	if text, ok := stack.(string); !ok || text == "" || text == "unknown" {
		root := pyStrOr(mustGet(record, "project_root"))
		if root != "" && isDirPath(root) && s.deps.SessionFacts != nil {
			// 参考实现是 `with contextlib.suppress(Exception)`：拿不到就保持库里那份。
			if refreshed, ok := s.deps.SessionFacts(root); ok {
				merged := pyjson.NewObject()
				for _, field := range facts.Fields() {
					merged.Set(field.Key, field.Value)
				}
				if object, ok := refreshed.(*pyjson.Object); ok && object != nil {
					for _, field := range object.Fields() {
						merged.Set(field.Key, field.Value)
					}
				}
				facts = merged
			}
		}
	}
	summary := pyStrOr(mustGet(record, "summary"))
	var project any
	if len(facts.Fields()) > 0 {
		project = facts
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session_id": sessionID, "done": true,
		"result": map[string]any{
			"state":      pyStrOr(mustGet(record, "state")),
			"summary":    summary,
			"iterations": mustGet(record, "iteration"),
			"tool_calls": nil,
			"project":    project,
		},
	})
}

// sessionPending `GET /api/sessions/{session_id}/pending`：未决询问（审批 + 预算）。
//
// 只有**活会话**才有未决询问 —— 没有活会话就是 404「会话不存在」（与参考实现同一条分支）。
// 载荷（`{session_id, approvals, budgets, count, done}`）来自 `SessionPending`，
// 与 `GET /api/sessions/{id}` 的实时状态**不是一个对象**（键序也是契约）。
func (s *Server) sessionPending(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	payload, ok := s.deps.SessionPending(sessionID)
	if !ok || payload == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrSessionNotFound.Error()})
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

// sessionTranscript `GET /api/sessions/{session_id}/transcript`：`transcript.jsonl` 全量。
//
// 逐行解析，**空行与坏行都跳过**（参考实现的 `continue`）—— 半截写入的行不该让整份回放 404。
func (s *Server) sessionTranscript(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	path := filepath.Join(s.deps.SessionFiles(sessionID), "transcript.jsonl")
	if !isFilePath(path) {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrNoTranscript.Error()})
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrNoTranscript.Error()})
		return
	}
	items := []any{}
	for _, line := range pytext.SplitLines(proc.DecodeUTF8Replace(raw)) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		decoded, err := pyjson.Decode([]byte(line))
		if err != nil {
			continue
		}
		items = append(items, decoded)
	}
	writeJSON(w, http.StatusOK, map[string]any{"session_id": sessionID, "items": items})
}

// sessionToolOutput `GET /api/sessions/{session_id}/tool-output/{index}`：按**工具调用序号**
// 返回该次调用的完整输出（`logs/NNN-*-run.out`）。
//
// 三条判据逐字照抄（v0.56.48 用户报的「很多工具点详情显示无输出」）：
// ① 按**前缀精确匹配**工具调用序号；② 老会话（编号连续 1..N）仍按顺序退回；
// ③ 真的没有 → 404 且**说清为什么**。
func (s *Server) sessionToolOutput(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"detail": []any{
			map[string]any{"input": r.PathValue("index"), "loc": []any{"path", "index"},
				"msg": "Input should be a valid integer", "type": "int_parsing"}}})
		return
	}
	logsDir := filepath.Join(s.deps.SessionFiles(sessionID), "logs")
	runFiles := runOutFiles(logsDir)
	found := ""
	for _, path := range runFiles {
		if runFilePrefix(path) == index {
			found = path
			break
		}
	}
	if found == "" {
		prefixes := []int{}
		for _, path := range runFiles {
			if prefix := runFilePrefix(path); prefix != 0 {
				prefixes = append(prefixes, prefix)
			}
		}
		sequential := len(prefixes) > 0
		for i, prefix := range prefixes {
			if prefix != i+1 {
				sequential = false
				break
			}
		}
		if sequential && index >= 1 && index <= len(runFiles) {
			found = runFiles[index-1]
		}
	}
	if found == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrNoToolOutput.Error()})
		return
	}
	out, err := os.ReadFile(found)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode, err.Error())
		return
	}
	errPath := strings.TrimSuffix(found, ".out") + ".err"
	errText := ""
	if raw, err := os.ReadFile(errPath); err == nil {
		errText = string(raw)
	}
	text := string(out) + "\n" + errText
	writeJSON(w, http.StatusOK, map[string]any{
		"index": index, "file": filepath.Base(found),
		"text": pytext.TailRunes(text, 20000),
	})
}

// runOutFiles 复刻 `sorted(logs_dir.glob("*-run.out"))`（**排序在契约里**，第 53 / 137 条）。
func runOutFiles(logsDir string) []string {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil
	}
	out := []string{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "-run.out") {
			continue
		}
		out = append(out, filepath.Join(logsDir, entry.Name()))
	}
	sort.Strings(out)
	return out
}

// runFilePrefix 对应 `int(item.name.split("-", 1)[0])`（不是数字 → 0）。
func runFilePrefix(path string) int {
	head := strings.SplitN(filepath.Base(path), "-", 2)[0]
	value, err := strconv.Atoi(head)
	if err != nil {
		return 0
	}
	return value
}

func isDirPath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFilePath(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// ── 诊断包（`GET /api/v1/diagnostics`）─────────────────────────────────────────

// diagnostics 诊断包内容（JSON，供客户端壳"一键导出/发送"用；**不含密钥**）。
//
// 响应体的组装在这一层（参考实现就这么写的）：`files` 按**文件名字典序**输出，
// 值一律是 `utf-8` 文本（`errors="replace"`）。`with_selfcheck` 默认关 —— 打开它会真跑自检
// （docker / 端口 / 资源探测），所以**只有显式 `?selfcheck=true` 才跑**。
func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	withSelfcheck := false
	sessions := 20
	anonymize := false
	if raw := query.Get("selfcheck"); raw != "" {
		withSelfcheck = fastapiBool(raw)
	}
	if raw := query.Get("sessions"); raw != "" {
		if parsed, ok := parseIntText(raw); ok {
			sessions = parsed
		}
	}
	if raw := query.Get("anonymize"); raw != "" {
		anonymize = fastapiBool(raw)
	}
	bundle, err := s.deps.Diagnostics(withSelfcheck, sessions, anonymize)
	if err != nil {
		writeError(w, http.StatusInternalServerError, InternalErrorCode,
			fmt.Sprintf("%T: %v", err, err))
		return
	}
	if bundle == nil {
		bundle = diag.NewBundle()
	}
	names := make([]string, 0, len(bundle.Files))
	for name := range bundle.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	files := pyjson.NewObject()
	for _, name := range names {
		files.Set(name, string(bundle.Files[name]))
	}
	missing := bundle.Missing
	if missing == nil {
		missing = []map[string]string{}
	}
	writeJSONOrdered(w, http.StatusOK, pyjson.NewObjectFrom(
		pyjson.F("meta", bundle.Meta),
		pyjson.F("missing", mapList(missing)),
		pyjson.F("files", files),
	))
}

func mapList(rows []map[string]string) []any {
	out := make([]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, row)
	}
	return out
}

// ── 已部署详情（`GET /api/v1/deployed/{item_id}`）──────────────────────────────

// deployedDetail 一条登记的详情：登记信息 + **现算状态** + 端口冲突。
//
// 没有这条登记 → 404 `{"message":"没有这个项目：<id>"}`（**路由自己拼的 message 形状**，
// 不是 FastAPI 的 detail）。
func (s *Server) deployedDetail(w http.ResponseWriter, r *http.Request) {
	itemID := r.PathValue("item_id")
	payload, found := s.deps.DeployedDetail(itemID)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"message": "没有这个项目：" + itemID})
		return
	}
	writeJSON(w, http.StatusOK, payload)
}
