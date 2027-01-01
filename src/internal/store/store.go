package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	_ "modernc.org/sqlite"
)

// InitialState 是新建会话的初始状态（对应 Python 的 `State.DIAGNOSE.value`）。
const InitialState = "DIAGNOSE"

const summaryLimit = 2000

const baseDDL = `
CREATE TABLE IF NOT EXISTS sessions (
    id TEXT PRIMARY KEY,
    state TEXT NOT NULL,
    project_root TEXT NOT NULL,
    deploy_method TEXT,
    iteration INTEGER DEFAULT 0,
    summary TEXT,
    payload TEXT,
    created_at TEXT,
    updated_at TEXT
);
CREATE TABLE IF NOT EXISTS commands (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT,
    argv TEXT,
    tier INTEGER,
    approval TEXT,
    exit_code INTEGER,
    ts TEXT
);
CREATE TABLE IF NOT EXISTS patches (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id TEXT,
    path TEXT,
    approved INTEGER,
    ts TEXT
);
`

// Store 是一个会话库连接（对应 Python 的 `SessionStore`）。
type Store struct {
	path string
	db   *sql.DB
}

func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		return nil, errors.New("store: dbPath 不能为空")
	}
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{path: dbPath, db: db}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Path 返回库文件路径。
func (s *Store) Path() string { return s.path }

// Close 关闭连接（WAL 会在最后一个连接关闭时收尾）。
func (s *Store) Close() error { return s.db.Close() }

// DB 暴露底层连接（迁移/诊断用；业务代码别直接用它）。
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) initSchema() error {
	if _, err := s.db.Exec(baseDDL); err != nil {
		return fmt.Errorf("建表失败: %w", err)
	}
	cols, err := s.columnNames("sessions")
	if err != nil {
		return err
	}
	if !cols["tokens"] {
		if _, err := s.db.Exec("ALTER TABLE sessions ADD COLUMN tokens TEXT"); err != nil {
			return err
		}
	}
	// P9 迁移：patch diff 列（案例沉淀需要"改了什么"）
	pcols, err := s.columnNames("patches")
	if err != nil {
		return err
	}
	if !pcols["diff"] {
		if _, err := s.db.Exec("ALTER TABLE patches ADD COLUMN diff TEXT"); err != nil {
			return err
		}
	}
	ccols, err := s.columnNames("commands")
	if err != nil {
		return err
	}
	if !ccols["end_reason"] {
		if _, err := s.db.Exec("ALTER TABLE commands ADD COLUMN end_reason TEXT"); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) columnNames(table string) (map[string]bool, error) {
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// ── 时间戳 ────────────────────────────────────────────────────────────────

func nowISO() string {
	return time.Now().UTC().Truncate(time.Second).Format("2006-01-02T15:04:05+00:00")
}

// ParseISO 解析时间戳：兼容 Python `datetime.fromisoformat` 的常见形态
// （带/不带时区、小数秒、仅日期；`Z` 结尾按 UTC 处理）。解析失败返回 (zero,false)。
func ParseISO(text string) (time.Time, bool) {
	value := strings.TrimSpace(text)
	if value == "" {
		return time.Time{}, false
	}
	if strings.HasSuffix(value, "Z") || strings.HasSuffix(value, "z") {
		value = value[:len(value)-1] + "+00:00"
	}
	layouts := []string{
		"2006-01-02T15:04:05.999999999-07:00",
		"2006-01-02T15:04:05-07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, value); err == nil {
			return ts, true
		}
	}
	return time.Time{}, false
}

// DurationText 会话耗时（友好格式；缺时间戳/解析不了返回 "—"）。
func DurationText(createdAt, updatedAt any) string {
	created, ok1 := ParseISO(asText(createdAt))
	updated, ok2 := ParseISO(asText(updatedAt))
	if !ok1 || !ok2 {
		return "—"
	}
	seconds := int(updated.Sub(created).Seconds()) // Python 是 int(total_seconds())：向零截断
	if seconds < 0 {
		seconds = 0
	}
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm%02ds", seconds/60, seconds%60)
	default:
		return fmt.Sprintf("%dh%02dm", seconds/3600, (seconds%3600)/60)
	}
}

func asText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return pyStr(v)
}

// ── sessions ──────────────────────────────────────────────────────────────

// Create 新建会话（状态固定为 InitialState）。
func (s *Store) Create(sessionID, projectRoot, deployMethod string, payload any) error {
	now := nowISO()
	text, err := marshalPayload(payload)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		"INSERT INTO sessions (id, state, project_root, deploy_method, payload, created_at, updated_at)"+
			" VALUES (?,?,?,?,?,?,?)",
		sessionID, InitialState, projectRoot, deployMethod, text, now, now)
	return err
}

func (s *Store) EnsureCreated(sessionID, projectRoot, deployMethod string, payload any) error {
	now := nowISO()
	text, err := marshalPayload(payload)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(
		"INSERT INTO sessions (id, state, project_root, deploy_method, payload, created_at, updated_at)"+
			" VALUES (?,?,?,?,?,?,?)"+
			" ON CONFLICT(id) DO UPDATE SET project_root=excluded.project_root,"+
			" deploy_method=excluded.deploy_method, payload=excluded.payload, updated_at=excluded.updated_at",
		sessionID, InitialState, projectRoot, deployMethod, text, now, now)
	return err
}

// SetState 推进状态（iteration 为 nil 时不动那一列）。
func (s *Store) SetState(sessionID, state string, iteration *int) error {
	if iteration != nil {
		_, err := s.db.Exec("UPDATE sessions SET state=?, iteration=?, updated_at=? WHERE id=?",
			state, *iteration, nowISO(), sessionID)
		return err
	}
	_, err := s.db.Exec("UPDATE sessions SET state=?, updated_at=? WHERE id=?",
		state, nowISO(), sessionID)
	return err
}

func (s *Store) SetSummary(sessionID, summary string) error {
	_, err := s.db.Exec("UPDATE sessions SET summary=?, updated_at=? WHERE id=?",
		pytext.TruncateRunes(summary, summaryLimit), nowISO(), sessionID)
	return err
}

// SetTokens 沉淀 LLM token 用量（`usage` 建议传 `*pyjson.Object` 以保持键序）。
func (s *Store) SetTokens(sessionID string, usage any) error {
	text, err := marshalPayload(usage)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE sessions SET tokens=?, updated_at=? WHERE id=?",
		text, nowISO(), sessionID)
	return err
}

// SetProjectFacts 把项目事实并进 payload（丢 nil/空串；追加 facts_updated_at）。
func (s *Store) SetProjectFacts(sessionID string, facts any) error {
	obj, err := s.payloadObject(sessionID)
	if err != nil {
		return err
	}
	for _, field := range objectFields(facts) {
		if field.Value == nil || field.Value == "" {
			continue
		}
		obj.Set(field.Key, field.Value)
	}
	obj.Set("facts_updated_at", nowISO())
	text, err := pyjson.Serialize(obj)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE sessions SET payload=?, updated_at=? WHERE id=?",
		text, nowISO(), sessionID)
	return err
}

func (s *Store) ProjectFacts(sessionID string) (*pyjson.Object, error) {
	return s.payloadObject(sessionID)
}

func (s *Store) payloadObject(sessionID string) (*pyjson.Object, error) {
	var raw sql.NullString
	err := s.db.QueryRow("SELECT payload FROM sessions WHERE id=?", sessionID).Scan(&raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return pyjson.NewObject(), nil
		}
		return nil, err
	}
	if !raw.Valid {
		return pyjson.NewObject(), nil
	}
	return parsePayloadObject(raw.String), nil
}

func parsePayloadObject(raw string) *pyjson.Object {
	if strings.TrimSpace(raw) == "" {
		return pyjson.NewObject()
	}
	value, err := pyjson.Decode([]byte(raw))
	if err != nil {
		return pyjson.NewObject()
	}
	if obj, ok := value.(*pyjson.Object); ok {
		return obj
	}
	return pyjson.NewObject()
}

// Delete 删除会话及其审计记录（gc 回收用）。
func (s *Store) Delete(sessionID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{
		"DELETE FROM sessions WHERE id=?",
		"DELETE FROM commands WHERE session_id=?",
		"DELETE FROM patches WHERE session_id=?",
	} {
		if _, err := tx.Exec(stmt, sessionID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Get(sessionID string) (*pyjson.Object, error) {
	row := s.db.QueryRow(
		"SELECT id, state, project_root, deploy_method, iteration, summary, tokens,"+
			" created_at, updated_at, payload FROM sessions WHERE id=?", sessionID)
	var id, state, projectRoot string
	var deployMethod, summary, tokens, createdAt, updatedAt, payload sql.NullString
	var iteration sql.NullInt64
	err := row.Scan(&id, &state, &projectRoot, &deployMethod, &iteration, &summary,
		&tokens, &createdAt, &updatedAt, &payload)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	rec := pyjson.NewObjectFrom(
		pyjson.F("id", id),
		pyjson.F("state", state),
		pyjson.F("project_root", projectRoot),
		pyjson.F("deploy_method", nullString(deployMethod)),
		pyjson.F("iteration", nullInt(iteration)),
		pyjson.F("summary", nullString(summary)),
		pyjson.F("tokens", nullString(tokens)),
		pyjson.F("created_at", nullString(createdAt)),
		pyjson.F("updated_at", nullString(updatedAt)),
	)
	raw := ""
	if payload.Valid {
		raw = payload.String
	}
	if obj, ok := payloadAsObject(raw); ok {
		rec.Set("facts", obj)
		rec.Set("stack", stackText(objectGet(obj, "stack")))
	}
	return rec, nil
}

func stackText(value any) string {
	if isFalsy(value) {
		return ""
	}
	return pyStr(value)
}

// isFalsy 判断 Python 意义上的"假值"。
func isFalsy(value any) bool {
	switch x := value.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case int:
		return x == 0
	case int64:
		return x == 0
	case float64:
		return x == 0
	case json.Number:
		asFloat, err := x.Float64()
		return err == nil && asFloat == 0
	case []any:
		return len(x) == 0
	case *pyjson.Object:
		return x == nil || x.Len() == 0
	case map[string]any:
		return len(x) == 0
	default:
		return false
	}
}

// payloadAsObject 与 parsePayloadObject 的区别：这里要区分"坏 JSON"（false）与"空对象"。
func payloadAsObject(raw string) (*pyjson.Object, bool) {
	if strings.TrimSpace(raw) == "" {
		return nil, false
	}
	value, err := pyjson.Decode([]byte(raw))
	if err != nil {
		return nil, false
	}
	obj, ok := value.(*pyjson.Object)
	return obj, ok
}

func objectGet(obj *pyjson.Object, key string) any {
	value, _ := obj.Get(key)
	return value
}

// List 列会话（created_at DESC，最多 limit 条）；payload 只摊出 `stack`。
func (s *Store) List(limit int) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT id, state, project_root, deploy_method, iteration, tokens, created_at,"+
			" updated_at, payload FROM sessions ORDER BY created_at DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*pyjson.Object{}
	for rows.Next() {
		var id, state, projectRoot string
		var deployMethod, tokens, createdAt, updatedAt, payload sql.NullString
		var iteration sql.NullInt64
		if err := rows.Scan(&id, &state, &projectRoot, &deployMethod, &iteration, &tokens,
			&createdAt, &updatedAt, &payload); err != nil {
			return nil, err
		}
		rec := pyjson.NewObjectFrom(
			pyjson.F("id", id),
			pyjson.F("state", state),
			pyjson.F("project_root", projectRoot),
			pyjson.F("deploy_method", nullString(deployMethod)),
			pyjson.F("iteration", nullInt(iteration)),
			pyjson.F("tokens", nullString(tokens)),
			pyjson.F("created_at", nullString(createdAt)),
			pyjson.F("updated_at", nullString(updatedAt)),
		)
		stack := ""
		if obj, ok := payloadAsObject(payload.String); ok {
			stack = stackText(objectGet(obj, "stack"))
		}
		rec.Set("stack", stack)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ── commands / patches（审计） ─────────────────────────────────────────────

// AddCommand 记一条命令审计（argv 序列化成 JSON 文本存 TEXT）。
func (s *Store) AddCommand(sessionID string, argv any, tier int, approval string, exitCode *int) error {
	text, err := pyjson.Serialize(argv)
	if err != nil {
		return err
	}
	var code any
	if exitCode != nil {
		code = *exitCode
	}
	_, err = s.db.Exec(
		"INSERT INTO commands (session_id, argv, tier, approval, exit_code, ts) VALUES (?,?,?,?,?,?)",
		sessionID, text, tier, approval, code, nowISO())
	return err
}

func (s *Store) StartCommand(sessionID string, argv any, tier int, approval string) (int64, error) {
	text, err := pyjson.Serialize(argv)
	if err != nil {
		return 0, err
	}
	res, err := s.db.Exec(
		"INSERT INTO commands (session_id, argv, tier, approval, exit_code, ts) VALUES (?,?,?,?,?,?)",
		sessionID, text, tier, approval, nil, nowISO())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) FinishCommand(id int64, exitCode *int, endReason string) error {
	if endReason != "" {
		_, err := s.db.Exec("UPDATE commands SET exit_code=NULL, end_reason=? WHERE id=?", endReason, id)
		return err
	}
	if exitCode == nil {
		return nil
	}
	_, err := s.db.Exec("UPDATE commands SET exit_code=?, end_reason=NULL WHERE id=?", *exitCode, id)
	return err
}

// DiscardCommand 撤掉预落的那一行（命令根本没起来：闸门关着之类）。
func (s *Store) DiscardCommand(id int64) error {
	_, err := s.db.Exec("DELETE FROM commands WHERE id=?", id)
	return err
}

// AddPatch 记一条补丁审计（approved 存 0/1）。
func (s *Store) AddPatch(sessionID, path string, approved bool, diff string) error {
	flag := 0
	if approved {
		flag = 1
	}
	_, err := s.db.Exec(
		"INSERT INTO patches (session_id, path, approved, diff, ts) VALUES (?,?,?,?,?)",
		sessionID, path, flag, diff, nowISO())
	return err
}

func (s *Store) Commands(sessionID string) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT argv, tier, approval, exit_code, ts FROM commands WHERE session_id=?", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCommandRows(rows)
}

func (s *Store) OpenCommands(sessionID string) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT argv, tier, approval, exit_code, ts FROM commands "+
			"WHERE session_id=? AND exit_code IS NULL AND end_reason IS NULL", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCommandRows(rows)
}

func (s *Store) CommandsWithReasons(sessionID string) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT argv, tier, approval, exit_code, ts, end_reason FROM commands WHERE session_id=?", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*pyjson.Object{}
	for rows.Next() {
		var argv, approval, ts, reason sql.NullString
		var tier, exitCode sql.NullInt64
		if err := rows.Scan(&argv, &tier, &approval, &exitCode, &ts, &reason); err != nil {
			return nil, err
		}
		out = append(out, commandRow(argv, tier, approval, exitCode, ts, &reason))
	}
	return out, rows.Err()
}

// scanCommandRows 把 commands 的查询结果折成五键行（`Commands` 与 `OpenCommands` 共用）。
func scanCommandRows(rows *sql.Rows) ([]*pyjson.Object, error) {
	out := []*pyjson.Object{}
	for rows.Next() {
		var argv, approval, ts sql.NullString
		var tier, exitCode sql.NullInt64
		if err := rows.Scan(&argv, &tier, &approval, &exitCode, &ts); err != nil {
			return nil, err
		}
		out = append(out, commandRow(argv, tier, approval, exitCode, ts, nil))
	}
	return out, rows.Err()
}

func commandRow(argv sql.NullString, tier sql.NullInt64, approval sql.NullString, exitCode sql.NullInt64, ts sql.NullString, reason *sql.NullString) *pyjson.Object {
	fields := []pyjson.Field{
		pyjson.F("argv", nullString(argv)),
		pyjson.F("tier", nullInt(tier)),
		pyjson.F("approval", nullString(approval)),
		pyjson.F("exit_code", nullInt(exitCode)),
		pyjson.F("ts", nullString(ts)),
	}
	if reason != nil {
		fields = append(fields, pyjson.F("end_reason", nullString(*reason)))
	}
	return pyjson.NewObjectFrom(fields...)
}

// Patches 读会话的补丁审计。
func (s *Store) Patches(sessionID string) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT path, approved, diff, ts FROM patches WHERE session_id=?", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*pyjson.Object{}
	for rows.Next() {
		var path, diff, ts sql.NullString
		var approved sql.NullInt64
		if err := rows.Scan(&path, &approved, &diff, &ts); err != nil {
			return nil, err
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("path", nullString(path)),
			pyjson.F("approved", nullInt(approved)),
			pyjson.F("diff", nullString(diff)),
			pyjson.F("ts", nullString(ts)),
		))
	}
	return out, rows.Err()
}

func (s *Store) ExecRaw(sqlText string) error {
	_, err := s.db.Exec(sqlText)
	return err
}

// SchemaDigest 返回三表的列元组与规范化 DDL（跨语言自检用；与 Python 的 schema_digest 对齐）。
func (s *Store) SchemaDigest() (*pyjson.Object, error) {
	names := []string{}
	rows, err := s.db.Query(
		"SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := pyjson.NewObject()
	for _, name := range names {
		cols, err := columnTuples(s.db, name)
		if err != nil {
			return nil, err
		}
		var ddl sql.NullString
		if err := s.db.QueryRow(
			"SELECT sql FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&ddl); err != nil {
			return nil, err
		}
		normalized := strings.Join(strings.Fields(ddl.String), " ")
		out.Set(name, pyjson.NewObjectFrom(
			pyjson.F("columns", cols),
			pyjson.F("ddl", normalized),
		))
	}
	return out, nil
}

func columnTuples(db *sql.DB, table string) ([]any, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []any{}
	for rows.Next() {
		var cid int64
		var name, ctype string
		var notnull, pk int64
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		out = append(out, []any{cid, name, ctype, notnull, nullString(dflt), pk})
	}
	return out, rows.Err()
}

// ── 小工具 ────────────────────────────────────────────────────────────────

func nullString(v sql.NullString) any {
	if v.Valid {
		return v.String
	}
	return nil
}

func nullInt(v sql.NullInt64) any {
	if v.Valid {
		return v.Int64
	}
	return nil
}

// marshalPayload 用与 Python 同一套规则序列化（`ensure_ascii=False` + `", "`/`": "`）。
func marshalPayload(value any) (string, error) {
	if value == nil {
		return "null", nil
	}
	return pyjson.Serialize(value)
}

// objectFields 把 facts 归一成有序字段列表（`*Object` 保序；map 排序）。
func objectFields(value any) []pyjson.Field {
	switch v := value.(type) {
	case *pyjson.Object:
		if v == nil {
			return nil
		}
		return v.Fields()
	case map[string]any:
		obj := pyjson.NewObject()
		for k, val := range v {
			obj.Set(k, val)
		}
		return obj.Fields()
	default:
		return nil
	}
}
