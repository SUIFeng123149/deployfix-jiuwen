package kb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"deployfix/src/internal/hostpath"
	"deployfix/src/internal/pyjson"

	_ "modernc.org/sqlite" // 纯 Go 驱动（与 internal/store / internal/capabilities 同一份）
)

// 生产装配 —— 把 `Deps` 的 7 个注入点接上**真实现**（照 `internal/intake` / `internal/sandbox` /
// `internal/tools` / `internal/deps` 的模式：装配集中在一处 + `Require()` 逐项点名 + 守卫单测）。
//
// **闸门挂在生产原语上**（docs §10.4 第 108 条）：
//
//	HTTP                     → DEPLOYFIX_KB_ALLOW_NETWORK（关着时**一个请求都不发**）
//	SQLite（只读 DSN）        → 不加闸门：**只读本身就是功能**（写面根本没迁）
//
// 落痕哨兵 `NetworkCalls()` / `VectorBackendCalls()` 是"闸门被绕开 / 降级分支被换掉"的观测点。

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	// GateEnv 读闸门环境（nil → `os.Getenv`）。单测/验收传"全空"以**只跑闸门关着的那条路**。
	GateEnv func(string) string
}

// System 是**生产用**的 `Deps`（7 个注入点全部接上真实现）。
func System(opts SystemOptions) Deps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	return Deps{
		FS:             systemFS{},
		SQLite:         systemSQLite{},
		ExpandUser:     expandUser,
		HTTP:           gatedHTTP(getenv),
		Env:            os.Getenv,
		GateEnv:        getenv,
		NewVectorStore: NewVectorStore,
	}.Require()
}

// HarvestSystem 是**写面**的生产装配：检索面 7 项 + 写面 3 项（`HarvestDeps`）。
//
// 落案例那条链（`agent.System` 的 `HarvestCase` / `HarvestIndex`）用的是这一份：
// 写连接挂写闸门，`UUID` / `NowUTCISO` 接真实现（案例 id 与 `created_at` 是可复现的
// 两个不确定源，单测/金标用假件顶）。
//
// **不碰机器**：这里只建结构体（写连接是**惰性**的，第一次 `HarvestSession` 才开），
// 所以 `agent.System()` 依然"一次机器读都没有"。
func HarvestSystem(opts SystemOptions) HarvestDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	return HarvestDeps{
		Deps:        System(opts),
		SQLiteWrite: systemSQLiteWrite{getenv: getenv},
		UUID:        randomHex32,
		NowUTCISO:   nowUTCISO,
	}.Require()
}

// randomHex32 是 `Deps.UUID` 的生产实现（`uuid.uuid4().hex` 的等价物：32 hex；
// 案例 id 取前 10 位）。随机源坏了**绝不**回可预测值（那会让两条案例撞 id）。
func randomHex32() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic("kb: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

// nowUTCISO 是 `datetime.now(timezone.utc).isoformat(timespec="seconds")` 的等价物：
// `2026-09-21T21:33:00+00:00`（**UTC 偏移写法**，不是 `Z` 那条口径）。
func nowUTCISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05-07:00")
}

// IngestSystem 是**摄取面**的生产装配：检索面 7 项 + 摄取面自己的 3 项（`IngestDeps`）。
//
// `deployfix kb sync` 用的就是这一份：状态库（`fetch_state.db`）的写连接挂**同一道写闸门**
// （`systemSQLiteWrite`，与落案例那条链共用一个原语），`Sleep` 接真 `time.Sleep`
// （参考实现的仓库间 6s 限流），`NowUTCISO` 接真时钟（`kb_seen.ts` 与 `KBDoc.created_at`）。
func IngestSystem(opts SystemOptions) IngestDeps {
	getenv := opts.GateEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	return IngestDeps{
		Deps:        System(opts),
		SQLiteWrite: systemSQLiteWrite{getenv: getenv},
		NowUTCISO:   nowUTCISO,
		Sleep:       sleepSeconds,
	}.Require()
}

// sleepSeconds 是 `time.sleep(delay_s)` 的生产实现（限流用；注入点在 `IngestDeps.Sleep`）。
func sleepSeconds(seconds float64) {
	if seconds <= 0 {
		return
	}
	time.Sleep(time.Duration(seconds * float64(time.Second)))
}

// ── 可写 SQLite（**闸门挂在这里**）───────────────────────────────────────────

// WriteDSN 把**裸路径**翻成可写 DSN（`file:<db>?mode=rwc&_pragma=busy_timeout(5000)`）。
//
// 参考实现 `sqlite3.connect(db_path)` 就是"没有就建 + 等 5 秒"：
// `mode=rwc` 对位"没有就建"（`mode=rw` 会在文件不存在时**响亮报错** —— 那是另一条语义），
// `busy_timeout(5000)` 对位 Python 的 `timeout=5.0`（**毫秒**）。少了那道等待，
// "另一个连接正在读"就变成当场 `SQLITE_BUSY`，而参考实现会等一会儿再决定失败。
// Windows 上同样把 `\` 换成 `/`（SQLite 的 URI 解析按 `/` 走）。
//
// **读面的 `ReadOnlyDSN` 刻意不动**：它的形状有真机验收钉着（`acceptance/p224` ④.4
// 断言 `?mode=ro` 结尾），而写面这一条是 P3 第十四块新加的。
func WriteDSN(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path // 已经是 DSN（调用方自己给的）→ 原样透传
	}
	return "file:" + filepath.ToSlash(path) + "?mode=rwc&_pragma=busy_timeout(5000)"
}

// systemSQLiteWrite 是**写面**的生产原语（`sqlite3.connect` 的那一半）。
//
// **闸门挂在它身上**（docs §10.4 第 108 条）：`DEPLOYFIX_KB_ALLOW_WRITE` 关着时
// **一个目录都不建、一个文件都不开**，进门第一步就回 `ErrWriteGateClosed`；
// 落痕哨兵在"真碰机器之前"+1，所以"闸门被绕开"能被断言（不用真写一次盘才发现）。
type systemSQLiteWrite struct {
	getenv func(string) string
}

// Open 建父目录 + 打开一条**可写**连接（参考实现 `KBStore.__init__` 的第一件事就是
// `db_path.parent.mkdir(parents=True, exist_ok=True)`；Go 侧把它收在写原语里 ——
// 只做一次，且与闸门/哨兵同一个地方）。
func (w systemSQLiteWrite) Open(path string) (SQLiteConn, error) {
	if GateClosedWrite(w.getenv) {
		return nil, ErrWriteGateClosed
	}
	writeCalls.Add(1)
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", WriteDSN(path))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	// **钉住一条连接**：`sqlite3.connect` 是单连接语义，而 `database/sql` 是**连接池**。
	// 写面必须与参考实现同形，否则 `SELECT changes()`（= Python 的 `cursor.rowcount`）
	// 可能被分配到**另一条**连接上、读到 0 —— 那是"案例明明改到了却回'不存在'"的假结论。
	pinned, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &systemConn{db: db, pin: pinned}, nil
}

// ── 只读 SQLite ────────────────────────────────────────────────────────────

// ReadOnlyDSN 把**裸路径**翻成只读 DSN（`file:<db>?mode=ro`）。
//
// 这是本层的**只读底线**：参考实现的 `kb/db.py` / `rag/bm25.py` 用的是**可写**连接
// （它们要建表、要落案例），而 Go 版这一层只读 —— 写面根本没迁
// （`NotMigratedModules` 里点名登记）。写成可写会在
// `TestReadOnlyDSNAndWritesRejected` 当场红（真 sqlite 上 `CREATE TABLE` 必须被拒）。
//
// Windows 上把 `\` 换成 `/`：SQLite 的 URI 解析按 `/` 走，反斜杠会被当成普通字符
// （真机验收 `acceptance/p224` 在 Windows 原生上跑过这条）。
func ReadOnlyDSN(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path // 已经是 DSN（调用方自己给的）→ 原样透传
	}
	return "file:" + filepath.ToSlash(path) + "?mode=ro"
}

// systemSQLite 是 `sqlite3.connect` 的生产实现（**只读**）。
type systemSQLite struct{}

// Open 打开一条**只读**连接。
//
// `connect` 是**立即**发生的（与 Python 同形）：库里不存在 / 不可读时当场报错，
// 而不是等到第一次查询 —— 参考实现 `KBStore.__init__` 就是这么炸的（金标
// `case_connect_error` 冻住了"构造期就响亮报错"）。
func (systemSQLite) Open(dsn string) (SQLiteConn, error) {
	db, err := sql.Open("sqlite", ReadOnlyDSN(dsn))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &systemConn{db: db}, nil
}

// systemConn 是一条生产连接（`execute` + `close`）。
//
// `pin` 只在**写面**被用上（见 `systemSQLiteWrite.Open`）：那条路径必须与
// `sqlite3.connect` 的单连接语义同形；只读路径保持 nil（`db` 上的池化查询，
// 读面从不依赖"上一条语句"的状态）。
type systemConn struct {
	db  *sql.DB
	pin *sql.Conn
}

// Begin starts a transaction on the pinned write connection. The read-only
// implementation leaves pin nil, so it intentionally does not implement this
// optional write surface.
func (c *systemConn) Begin() (SQLiteTx, error) {
	if c.pin == nil {
		return nil, errors.New("kb: 当前连接不支持事务写入")
	}
	tx, err := c.pin.BeginTx(context.Background(), nil)
	if err != nil {
		return nil, err
	}
	return &systemTx{tx: tx}, nil
}

type systemTx struct {
	tx *sql.Tx
}

func (t *systemTx) Execute(query string, args ...any) (SQLiteCursor, error) {
	if t.tx == nil {
		return nil, errors.New("kb: 事务已结束")
	}
	rows, err := t.tx.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, err
	}
	return &systemCursor{rows: rows}, nil
}

func (t *systemTx) Commit() error {
	if t.tx == nil {
		return errors.New("kb: 事务已结束")
	}
	err := t.tx.Commit()
	t.tx = nil
	return err
}

func (t *systemTx) Rollback() error {
	if t.tx == nil {
		return nil
	}
	err := t.tx.Rollback()
	t.tx = nil
	return err
}

func (t *systemTx) Close() {
	_ = t.Rollback()
}

// Execute 对应 `conn.execute(sql, params)`（一次查询一条语句）。
func (c *systemConn) Execute(query string, args ...any) (SQLiteCursor, error) {
	if c.db == nil && c.pin == nil {
		return nil, errors.New("kb: 连接已关闭")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if c.pin != nil {
		rows, err = c.pin.QueryContext(context.Background(), query, args...)
	} else {
		rows, err = c.db.Query(query, args...)
	}
	if err != nil {
		return nil, err
	}
	return &systemCursor{rows: rows}, nil
}

// Exec 是写面额外需要的 DML 原语；只读连接没有写闸门，因此这里也不暴露队列式
// 批处理，只执行调用方已经明确选中的单条语句。
func (c *systemConn) Exec(query string, args ...any) (int64, error) {
	if c.db == nil && c.pin == nil {
		return 0, errors.New("kb: 连接已关闭")
	}
	var (
		result sql.Result
		err    error
	)
	if c.pin != nil {
		result, err = c.pin.ExecContext(context.Background(), query, args...)
	} else {
		result, err = c.db.Exec(query, args...)
	}
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Close 对应 `conn.close()`（Go 侧显式关：调用方负责）。
func (c *systemConn) Close() {
	if c.pin != nil {
		_ = c.pin.Close()
		c.pin = nil
	}
	if c.db != nil {
		_ = c.db.Close()
		c.db = nil
	}
}

// systemCursor 是一条生产游标（`fetchone` / `fetchall` 都从同一个结果集取）。
type systemCursor struct {
	rows   *sql.Rows
	closed bool
}

// FetchOne 对应 `cursor.fetchone()`（取完了 → `(nil, false, nil)`，也就是 Python 的 `None`）。
//
// **Go 侧读完一行就收尾**：`database/sql` 的结果集不关就一直占着那条连接（连接池不会回收
// 它），同一个 `kb.db` 上的下一个**写**语句于是会被分配到第二条连接上、撞 `SQLITE_BUSY`
// —— 真机验收 `acceptance/48` 与写面单测都实测到过（"案例沉淀失败"的新形态）。
// 参考实现的 `fetchone()` 之后游标仍可用（`sqlite3` 没有连接池），而 Go 侧**没有**调用方会
// 二次 `fetchone`（`internal/kb` 里三处 + 写面的老索引探测），所以这里收尾是纯 Go 侧的
// **连接管理**，不是契约：kb 域金标记的是 `fetchone` 这一次调用本身。
func (c *systemCursor) FetchOne() (Row, bool, error) {
	if c.closed || c.rows == nil {
		return nil, false, nil
	}
	if !c.rows.Next() {
		return nil, false, c.finish()
	}
	row, err := scanRow(c.rows)
	if err != nil {
		_ = c.finish()
		return nil, false, err
	}
	if err := c.finish(); err != nil {
		return nil, false, err
	}
	return row, true, nil
}

// FetchAll 对应 `cursor.fetchall()`（把剩下的全取走）。
func (c *systemCursor) FetchAll() ([]Row, error) {
	out := []Row{}
	if c.closed || c.rows == nil {
		return out, nil
	}
	for c.rows.Next() {
		row, err := scanRow(c.rows)
		if err != nil {
			_ = c.finish()
			return nil, err
		}
		out = append(out, row)
	}
	return out, c.finish()
}

// finish 收尾（`rows.Err()` 是"读一半失败"的唯一观测点，不能吞）。
func (c *systemCursor) finish() error {
	c.closed = true
	err := c.rows.Err()
	_ = c.rows.Close()
	return err
}

// scanRow 把一行扫成 `Row`（列序；NULL → nil，TEXT 的 []byte → string）。
func scanRow(rows *sql.Rows) (Row, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(columns))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := rows.Scan(pointers...); err != nil {
		return nil, err
	}
	out := make(Row, len(values))
	for index, value := range values {
		if data, ok := value.([]byte); ok {
			out[index] = string(data)
			continue
		}
		out[index] = value
	}
	return out, nil
}

// ── 出网（默认关着）───────────────────────────────────────────────────────

// gatedHTTP 生产出网原语：**闸门挂在它身上**（关着时一个请求都不发）。
//
// 与 `internal/tools` 的 `gatedHTTP` 同一个取舍：**忽略宿主代理**（`Proxy: nil`）。
// **登记在案的有意差异**：参考实现走 `urllib.request.urlopen`，它**认** `http_proxy` 环境变量；
// Go 侧不认 —— 这台机器的 shell 里 `http_proxy` 指向一个未启动的 Clash，
// "照着环境变量走"会把一个本来通得过的请求变成失败（`internal/tools` 早就统一到这条口径）。
func gatedHTTP(getenv func(string) string) HTTPFunc {
	return func(req HTTPGet) ([]byte, error) {
		if GateClosedNetwork(getenv) {
			return nil, ErrNetworkGateClosed
		}
		networkCalls.Add(1)
		client := &http.Client{
			Timeout:   time.Duration(req.TimeoutSeconds * float64(time.Second)),
			Transport: &http.Transport{Proxy: nil},
		}
		request, err := http.NewRequest(http.MethodGet, req.URL, nil)
		if err != nil {
			return nil, err
		}
		for _, header := range req.Headers {
			request.Header.Set(header[0], header[1])
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode >= 400 {
			// 参考实现是 urllib 抛 `HTTPError`（被 `except (OSError, ValueError, HTTPError)` 吞掉）
			// → 上层静默降级成空表。这里用同一个"错误"形状，语义一致。
			body, _ := io.ReadAll(response.Body)
			return nil, httpResponseError(response, body)
		}
		return io.ReadAll(response.Body)
	}
}

// PyHTTPError 是"HTTP 4xx/5xx"（对位 `urllib.error.HTTPError` 被吞掉那条路）。
// RetryAfter / Kind 保留 GitHub 对限流的可操作说明；缺省时仍是普通的 HTTP 失败。
type PyHTTPError struct {
	Status     int
	RetryAfter string
	Kind       string
}

func (e *PyHTTPError) Error() string {
	return "HTTPError: HTTP " + http.StatusText(e.Status)
}

func httpResponseError(response *http.Response, body []byte) *PyHTTPError {
	out := &PyHTTPError{Status: response.StatusCode}
	message := ""
	if parsed, err := pyjson.Decode(body); err == nil {
		if data, ok := parsed.(*pyjson.Object); ok {
			value, _ := data.Get("message")
			message, _ = value.(string)
		}
	}
	if response.StatusCode == http.StatusForbidden &&
		strings.Contains(strings.ToLower(message), "secondary rate limit") {
		out.Kind = "secondary_rate_limit"
		out.RetryAfter = response.Header.Get("Retry-After")
		if out.RetryAfter == "" {
			if seconds := response.Header.Get("X-RateLimit-Reset"); seconds != "" {
				if reset, err := strconv.ParseInt(seconds, 10, 64); err == nil {
					wait := time.Until(time.Unix(reset, 0)).Seconds()
					if wait > 0 {
						out.RetryAfter = strconv.FormatInt(int64(wait+0.999), 10)
					}
				}
			}
		}
	}
	return out
}

// ── 文件系统 / 家目录 ──────────────────────────────────────────────────────

// systemFS 是只读探路（`Path.is_file` / `Path.is_dir`）。
type systemFS struct{}

func (systemFS) IsFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func (systemFS) IsDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// expandUser 对应 `os.path.expanduser`（拿不到 home 就让 `~` 原样留着，与 Python 同）。
func expandUser(path string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return hostpath.Str(path)
	}
	return hostpath.ExpandUser(path, home)
}
