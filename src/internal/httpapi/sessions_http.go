package httpapi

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

var ErrSessionNotFound = errors.New("会话不存在")

var ErrNoTranscript = errors.New("无回放轨迹")

// ErrNoToolOutput 是"这条工具调用没留下完整输出"的原样文案（面板直接显示它）。
var ErrNoToolOutput = errors.New("这条工具调用没有留下完整输出（只有命令类工具会落盘全文；" +
	"read_file / search / logs_fetch 这类只回传摘要）——面板下方「尾部输出」仍是这次调用的真实返回。")

func (s *Server) sessionLive(sessionID string) (any, bool) {
	if s.deps.LiveSession == nil {
		return nil, false
	}
	return s.deps.LiveSession(sessionID)
}

func (s *Server) sessionDetail(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	if live, ok := s.sessionLive(sessionID); ok {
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

func (s *Server) sessionPending(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("session_id")
	payload, ok := s.deps.SessionPending(sessionID)
	if !ok || payload == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"detail": ErrSessionNotFound.Error()})
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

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
