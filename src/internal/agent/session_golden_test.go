package agent_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"deployfix/src/internal/agent"
	"deployfix/src/internal/gc"
	"deployfix/src/internal/golden"
	"deployfix/src/internal/intake"
	"deployfix/src/internal/pyjson"
)

const wantSessionCases = 25

func TestGoldenSession(t *testing.T) {
	cases, expected, err := golden.Load("session")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	home := golden.Str(cases, "home")
	rows := golden.Arr(cases, "cases")
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil {
		t.Fatal("金标里没有 cases 这一格")
	}
	for _, raw := range rows {
		item := expandSessionCase(golden.Obj(raw), home)
		id := golden.Str(item, "id")
		want := golden.Obj(golden.Value(bucket, id))
		if want == nil {
			t.Fatalf("用例 %s 在金标里没有期望值", id)
		}
		t.Run(id, func(t *testing.T) {
			assertSessionEvidence(t, id, golden.Str(item, "fn"), golden.Arr(want, "calls"))
			got := runSessionCase(t, item)
			wantResult := golden.Value(want, "result")
			gotText := pyjson.CanonicalString(sessionMaskPaths(got))
			wantText := pyjson.CanonicalString(sessionMaskPaths(wantResult))
			if gotText != wantText {
				t.Errorf("%s 不一致\n  参考: %s\n  Go  : %s", id,
					shortenSession(wantText, 900), shortenSession(gotText, 900))
			}
		})
	}
}

func TestGoldenSessionCaseCounts(t *testing.T) {
	cases, expected, err := golden.Load("session")
	if err != nil {
		t.Fatalf("装载金标失败：%v", err)
	}
	rows := golden.Arr(cases, "cases")
	if len(rows) != wantSessionCases {
		t.Errorf("cases.json 有 %d 条、期望 %d 条", len(rows), wantSessionCases)
	}
	bucket := golden.Obj(golden.Value(expected, "cases"))
	if bucket == nil || bucket.Len() != len(rows) {
		t.Errorf("expected.json 的条数与 cases.json 不一致：%d",
			func() int {
				if bucket == nil {
					return -1
				}
				return bucket.Len()
			}())
	}
	seen := map[string]bool{}
	for _, raw := range rows {
		id := golden.Str(golden.Obj(raw), "id")
		if seen[id] {
			t.Errorf("用例 id 重名：%s", id)
		}
		seen[id] = true
	}
}

func assertSessionEvidence(t *testing.T, id string, fn string, calls []any) {
	t.Helper()
	has := func(op string) bool {
		for _, raw := range calls {
			if obj := golden.Obj(raw); obj != nil && golden.Has(obj, op) {
				return true
			}
		}
		return false
	}
	if fn == "constants" {
		return
	}
	if len(calls) == 0 {
		t.Fatalf("%s：参考侧的 calls 是空的（这一条根本没走到参考实现）", id)
	}
	switch fn {
	case "session_id":
		if !has("expression") {
			t.Errorf("%s：证据里没有那句会话 id 表达式", id)
		}
	case "replay_entry":
		if !has("exists") {
			t.Errorf("%s：证据里应当有 exists（那一句预检）", id)
		}
		if !has("print") && !has("replay_transcript") {
			t.Errorf("%s：既没打红字也没交给回放本体 —— 这一条没走到任何一条路", id)
		}
	case "resume":
		if !has("print") {
			t.Errorf("%s：证据里应当有 print", id)
		}
		if has("run_diagnose") && !has("print") {
			t.Errorf("%s：续诊必须先打那一行再起会话", id)
		}
	case "ask":
		if !has("print") {
			t.Errorf("%s：证据里应当有 print", id)
		}
	case "diagnose":
		for _, op := range []string{"mkdir", "write_bg_pids", "prune_sessions", "render_report"} {
			if !has(op) {
				t.Errorf("%s：装配/收尾证据里少了一条 %s", id, op)
			}
		}
		if indexOfCall(calls, "write_bg_pids") > indexOfCall(calls, "render_report") {
			t.Errorf("%s：收尾（写清单）必须在渲染报告之前", id)
		}
	}
}

func indexOfCall(calls []any, op string) int {
	for index, raw := range calls {
		if obj := golden.Obj(raw); obj != nil && golden.Has(obj, op) {
			return index
		}
	}
	return -1
}

func runSessionCase(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	switch fn := golden.Str(c, "fn"); fn {
	case "constants":
		return agent.SessionConstants()

	case "session_id":
		return pyjson.NewObjectFrom(pyjson.F("id", agent.NewSessionID(golden.Str(c, "uuid_hex"))))

	case "replay_entry":
		return sessionReplayEntry(t, c)

	case "resume":
		return sessionResume(t, c)

	case "ask":
		return sessionAsk(t, c)

	case "diagnose":
		return sessionDiagnose(t, c)

	default:
		t.Fatalf("未知 fn：%s（regen.py 的 DISPATCH 里没有它）", fn)
		return nil
	}
}

func appDirOf(c *pyjson.Object, home string) string {
	if value := golden.Str(c, "app_dir"); value != "" {
		return value
	}
	return home
}

func sessionReplayEntry(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	sessionID := golden.Str(c, "session_id")
	present := golden.Bool(c, "transcript")
	deps := agent.SessionDeps{
		Stat: func(string) (bool, bool) { return present, false },
	}
	dir := agent.SessionDirOf(appDirOf(c, sessionHome(c)), sessionID)
	out := pyjson.NewObject()
	lines := []any{}
	var replay any
	var exit any
	if agent.TranscriptMissing(deps, dir) {
		lines = append(lines, agent.MissingTranscriptLine(sessionID))
		exit = 1
	} else {
		replay = pyjson.NewObjectFrom(
			pyjson.F("session_dir", dir), pyjson.F("fast", true))
	}
	out.Set("lines", lines)
	out.Set("exit", exit)
	out.Set("replay", replay)
	out.Set("transcript_path", agent.TranscriptPath(dir))
	return out
}

func sessionHome(c *pyjson.Object) string {
	// `home` 在 regen 里已经折成 `<HOME>`（掩码），Go 侧也只认这个形态。
	return "<HOME>"
}

func sessionResume(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	sessionID := golden.Str(c, "session_id")
	row := golden.Obj(golden.Value(c, "row"))
	out := pyjson.NewObject()
	lines := []any{}
	var diagnose any
	var exit any
	if row == nil {
		store := &fakeSessionStore{}
		if _, err := agent.LoadSession(store, sessionID); err != agent.ErrSessionMissing {
			t.Fatalf("库里没有这条会话时 LoadSession 应当回 ErrSessionMissing，实测 %v", err)
		}
		lines = append(lines, agent.MissingSessionLine(sessionID))
		exit = 1
	} else {
		store := &fakeSessionStore{record: row}
		record, err := agent.LoadSession(store, sessionID)
		if err != nil {
			t.Fatalf("LoadSession 失败：%v", err)
		}
		line, err := agent.ResumeLine(sessionID, record)
		if err != nil {
			t.Fatalf("ResumeLine 失败：%v", err)
		}
		lines = append(lines, line)
		diagnose = pyjson.NewObjectFrom(
			pyjson.F("location", golden.Str(row, "project_root")),
			pyjson.F("yes", golden.Bool(c, "yes")),
			pyjson.F("mission", ""),
			pyjson.F("resume_of_id", golden.Str(row, "id")),
			pyjson.F("resume_of_state", golden.Str(row, "state")),
		)
	}
	out.Set("lines", lines)
	out.Set("exit", exit)
	out.Set("diagnose", diagnose)
	return out
}

func sessionAsk(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	location := golden.Str(c, "location")
	decision := intake.IntentDecision{
		Intent:        golden.Str(c, "intent"),
		Note:          golden.Str(c, "note"),
		Confidence:    golden.Str(c, "confidence"),
		DegradeReason: golden.Str(c, "degrade_reason"),
	}
	if location != "" {
		decision.Location = &location
	}
	looksLike := func(string) bool { return golden.Bool(c, "looks_like") }
	entry := agent.AskEntryLines(decision, golden.Str(c, "project"), looksLike,
		golden.Str(c, "scaffold"), golden.Str(c, "prompt"))
	lines := make([]any, 0, len(entry.Lines))
	for _, line := range entry.Lines {
		lines = append(lines, line)
	}
	var exit any
	if entry.Stop {
		exit = 1
	}
	return pyjson.NewObjectFrom(
		pyjson.F("lines", lines),
		pyjson.F("stop", entry.Stop),
		pyjson.F("exit", exit),
		pyjson.F("location", entry.Location),
		pyjson.F("branch", entry.Branch),
		pyjson.F("mission", entry.Mission),
	)
}

func sessionDiagnose(t *testing.T, c *pyjson.Object) any {
	t.Helper()
	row := golden.Obj(golden.Value(c, "row"))
	store := &fakeSessionStore{record: row}
	resumeID := ""
	if row != nil {
		resumeID = golden.Str(row, "id")
	}
	created := []any{}
	wrote := []any{}
	pruned := []any{}
	deps := agent.SessionDeps{
		UUID: func() string { return golden.Str(c, "uuid_hex") },
		MkdirAll: func(path string) error {
			created = append(created, path)
			return nil
		},
		OpenStore: func(string) (agent.SessionStore, error) { return store, nil },
		WriteBGPIDs: func(sessionDir string, pids []int) {
			wrote = append(wrote, []any{sessionDir, intsToAny(pids)})
		},
		PruneSessions: func(_ gc.SessionLister, sessionsDir string, keep, maxAgeDays int,
			_ time.Time) []string {
			pruned = append(pruned, []any{sessionsDir, keep, maxAgeDays})
			return nil
		},
		Stat:    func(string) (bool, bool) { return false, false },
		GateEnv: func(string) string { return "" },
	}
	_ = golden.Str(c, "mission")
	boot, err := agent.StartSession(deps, sessionHome(c), resumeID)
	if err != nil {
		t.Fatalf("StartSession 失败：%v", err)
	}
	pids := intsOfAny(golden.Arr(c, "pids"))
	agent.FinalizeSession(deps, boot, pids, &fakeSessionLister{}, time.Unix(0, 0))
	return pyjson.NewObjectFrom(
		pyjson.F("session_id", boot.ID),
		pyjson.F("session_dir", boot.Dir),
		pyjson.F("db_path", boot.DBPath),
		pyjson.F("mkdir", created),
		pyjson.F("resumed", boot.Resumed),
		pyjson.F("write_bg_pids", wrote),
		pyjson.F("prune_sessions", pruned),
	)
}

func intsOfAny(items []any) []int {
	out := make([]int, 0, len(items))
	for _, item := range items {
		if number, ok := item.(interface{ Int64() (int64, error) }); ok {
			if value, err := number.Int64(); err == nil {
				out = append(out, int(value))
				continue
			}
		}
		if text, ok := item.(string); ok {
			if value, err := strconv.Atoi(text); err == nil {
				out = append(out, value)
			}
		}
	}
	return out
}

// ── 用例字段的展开（`repeat` 约定 + home 占位符的 Go 侧对位）──────────────────

func expandSessionCase(c *pyjson.Object, home string) *pyjson.Object {
	if c == nil {
		return pyjson.NewObject()
	}
	return expandSessionValue(c, home).(*pyjson.Object)
}

func expandSessionValue(value any, home string) any {
	switch item := value.(type) {
	case string:
		return maskSessionText(item, home)
	case *pyjson.Object:
		if text, ok := sessionRepeatText(item); ok {
			return maskSessionText(text, home)
		}
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, expandSessionValue(field.Value, home))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, expandSessionValue(elem, home))
		}
		return out
	default:
		return value
	}
}

func maskSessionText(text string, home string) string {
	out := strings.NewReplacer("<LIVE_HOME>", "<HOME>", "<REAL_HOME>", "<HOME>").Replace(text)
	for _, needle := range []string{home, sessionRealHome()} {
		if needle != "" {
			out = strings.ReplaceAll(out, needle, "<HOME>")
		}
	}
	return out
}

func sessionRealHome() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func sessionRepeatText(obj *pyjson.Object) (string, bool) {
	if !golden.Has(obj, "repeat") {
		return "", false
	}
	unit := golden.Str(obj, "repeat")
	times := 0
	if value := golden.Value(obj, "times"); value != nil {
		switch typed := value.(type) {
		case interface{ Int64() (int64, error) }:
			number, err := typed.Int64()
			if err != nil {
				return "", false
			}
			times = int(number)
		default:
			return "", false
		}
	}
	prefix := ""
	if golden.Has(obj, "prefix") {
		prefix = golden.Str(obj, "prefix")
	}
	suffix := ""
	if golden.Has(obj, "suffix") {
		suffix = golden.Str(obj, "suffix")
	}
	return prefix + strings.Repeat(unit, times) + suffix, true
}

func sessionMaskPaths(value any) any {
	if filepath.Separator == '/' {
		return value
	}
	switch item := value.(type) {
	case string:
		if strings.HasPrefix(item, "<HOME>") {
			return strings.ReplaceAll(item, "/", string(filepath.Separator))
		}
		return item
	case *pyjson.Object:
		out := pyjson.NewObject()
		for _, field := range item.Fields() {
			out.Set(field.Key, sessionMaskPaths(field.Value))
		}
		return out
	case []any:
		out := make([]any, 0, len(item))
		for _, elem := range item {
			out = append(out, sessionMaskPaths(elem))
		}
		return out
	default:
		return value
	}
}

func shortenSession(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…（共 " + strconv.Itoa(len(runes)) + " 字）"
}
