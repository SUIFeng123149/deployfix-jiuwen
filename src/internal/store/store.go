// Package store 是会话持久化层（**行为等价**迁移自 src/deployfix/core/session.py）。
//
// 三张表（sessions / commands / patches）是**跨语言合同**：Go 写的库 Python 要能读、反之亦然。
// 所以：DDL 逐字对齐（含两步 ALTER 迁移，列顺序也要一致）、时间戳格式一致、
// `payload` 的 JSON 文本用同一套序列化规则（`internal/pyjson`）。
//
// 会话目录里的 logs/ 全文不在这里 —— 本包只存元数据（与 Python 侧分工一致）。
//
// **给调用方的提醒**：`Get`/`List`/`ProjectFacts` 返回的是 `*pyjson.Object`（保序对象），
// 里面的数字是 `json.Number`（保精度，与 Python 的 int/float 对应），**不是** Go 的 int64/float64；
// 比较值请用 `pyjson.CanonicalString` 或自己转换，别直接 `== int64(…)`。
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

// summaryLimit 对应 Python 的 `summary[:2000]`（**字符**数，不是字节）。
const summaryLimit = 2000

// baseDDL 与 Python 侧 `_init_schema` 的 executescript **逐字对齐**（只差缩进/换行，
// SQLite 会把它规范化后存进 sqlite_master；golden 比 token 序列）。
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

// Open 打开（必要时创建）会话库：建目录 → 打开 → WAL → 建表 + 幂等迁移。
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
	// P2 迁移：tokens 统计列（老库补列，幂等）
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
	// v0.56.171 迁移：命令结束原因列（exit_code 为 NULL 时说明「为什么没拿到退出码」）。
	//
	// 故意**不**写进 baseDDL：上面那段与 Python 的 _init_schema 逐字对齐，凭空多一列会让
	// 「逐字对齐」变成假话；而 SQLite 的 ALTER 会把列写进落盘的 schema 文本，新库老库最后长得一样。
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

// nowISO 对应 Python 的 `datetime.now(timezone.utc).isoformat(timespec="seconds")`
// → `2026-09-18T21:30:45+00:00`（**不是** RFC3339 的 `Z` 结尾；格式是跨语言合同）。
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

// EnsureCreated 建会话行；**已经存在时只改写"这次会话是什么"的那几格**（v0.56.99，审计链）。
//
// 为什么要它：库行以前只由 `agent.Run` 的第一句 `Store.Create` 写，而准备阶段
// （clone / 环境采集 / 依赖编排 / 自检）全在它前面 ⇒ 这段窗口里被硬杀（掉电 / 关 VM /
// 任务管理器结束进程）的会话**一条记录都没有**：目录与日志留在磁盘上，库里却查不到 ——
// 界面上凭空消失、审计链断档（真机 `sa43e93e8af` / `s3da73a8e79` 两条只在
// `sessions.db-wal` 的未提交帧里留下过痕迹，主库里一条都没有）。
//
// 现在准备阶段一开始就写一行；本方法是那条路与 `agent.Run` 的**同一次建行**能撞上而不报错、
// 且后来那份更完整的事实仍然落地的办法：`project_root` / `deploy_method` / `payload` /
// `updated_at` 覆盖，**`state` / `summary` / `iteration` / `created_at` 一律不动** ——
// 提前那一行是"这个会话存在过"的凭据，不该被后来的一次建行抹回初始态。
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

// SetSummary 写摘要（**按字符**截断到 2000，与 Python 的 `summary[:2000]` 一致）。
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

// ProjectFacts 读回会话里的项目事实（缺/坏 JSON → 空对象）。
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

// parsePayloadObject 宽容解析 payload：不是对象/坏 JSON → 空对象（绝不报错）。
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

// Get 读一条会话：payload 摊平成 `facts`（对象）+ `stack`（字符串）；
// 不存在返回 (nil, nil)。payload 坏掉时**不加** facts/stack 两个键（与 Python 一致）。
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

// stackText 复刻 Python 的 `str(parsed.get("stack") or "")`：
// **先做 falsy 归一**（None/""/0/False/空容器都变 ""），再 str()。
// 金标抓到的真差异：payload 是 `{}` 时 Python 给 `""`，而直接 `str(None)` 会给出 `"None"`。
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

// StartCommand 先落一条命令审计、返回行 id（`exit_code` 为 NULL = 还在跑）。
//
// v0.56.164（`CURRENT.md` 下一轮候选 ⑪）：`AddCommand` 只能在命令**结束后**落库，于是卡住 /
// 零输出的命令在库里根本不存在。语义上不需要新列 —— `deployed/lifecycle.go` 本来就把
// `exit_code IS NULL` 读成"会话结束时仍在跑"，预落一行正好对上这个读法。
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

// FinishCommand 给一条命令收尾。三种情形必须分开：
//
//   - `endReason != ""`：知道「为什么结束」但没拿到退出码（超时 / 空闲切断 / 用户中止 / 起不来）
//     —— 写 end_reason，exit_code 保持 NULL；
//   - `exitCode != nil`：正常结束 —— 写退出码，end_reason 留空；
//   - 两者都没有：故意的空操作，与 `AddCommand(..., nil)` 逐字同义（别顺手改成 0）。
//
// v0.56.171（`CURRENT.md` 下一轮候选 ④）：v0.56.167 给那四条路径记 `-1`
// （`tools.ExitCodeUnknown`）之后，「没拿到退出码」与「被信号杀死」在账本里是同一个数字。
// `end_reason` 把前者单列出来，于是 `exit_code IS NULL` 重新只剩一个意思：这条命令**现在还在跑**。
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

// Commands 读会话的命令审计（argv 是**JSON 文本**，与 Python 一致不在这里解析）。
func (s *Store) Commands(sessionID string) ([]*pyjson.Object, error) {
	rows, err := s.db.Query(
		"SELECT argv, tier, approval, exit_code, ts FROM commands WHERE session_id=?", sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanCommandRows(rows)
}

// OpenCommands 读「还开着」的命令（`exit_code IS NULL` 且 `end_reason` 为空）。
//
// v0.56.171（`CURRENT.md` 下一轮候选 ④）：判据必须落在 SQL 里，不能靠调用方纪律 ——
// `deployed.SessionOpenCommands` 的下游是「启动」按钮，多返回一条已结束的命令就会重拉一个死进程。
// 返回的行形状与 `Commands` 一致（五键）；`end_reason` 刻意不往外露：多一键就动了跨语言契约。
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

// CommandsWithReasons 读会话的命令审计，**多带一列 `end_reason`**（六键行，v0.56.172）。
//
// 只给会话报告用：报告要把「为什么没拿到退出码」说清楚（超时 / 空闲切断 / 用户中止 /
// 起不来），而这四个原因一直只落在库里，报告那一格只有笼统的「未拿到退出码」
// （`DECISIONS` D122 的边界）。`Commands` / `OpenCommands` 的五键形状不动 ——
// 多一键就动了与 Python 参考实现的跨语言契约。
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

// commandRow 拼一行命令审计。`reason == nil` ⇒ 五键（`Commands` / `OpenCommands` 的形状）；
// 给值 ⇒ 末尾多一个 `end_reason` 键（`CommandsWithReasons`，只喂会话报告）。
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

// ExecRaw 执行一段原生 SQL（迁移与金标用；业务代码别用）。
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
