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

// SystemOptions 生产装配里"由调用方决定"的部分。
type SystemOptions struct {
	GateEnv func(string) string
}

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

func randomHex32() string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		panic("kb: 随机源不可用：" + err.Error())
	}
	return hex.EncodeToString(buffer)
}

func nowUTCISO() string {
	return time.Now().UTC().Format("2006-01-02T15:04:05-07:00")
}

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

func WriteDSN(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path
	}
	return "file:" + filepath.ToSlash(path) + "?mode=rwc&_pragma=busy_timeout(5000)"
}

type systemSQLiteWrite struct {
	getenv func(string) string
}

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
	pinned, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &systemConn{db: db, pin: pinned}, nil
}

// ── 只读 SQLite ────────────────────────────────────────────────────────────

func ReadOnlyDSN(path string) string {
	if strings.HasPrefix(path, "file:") {
		return path
	}
	return "file:" + filepath.ToSlash(path) + "?mode=ro"
}

type systemSQLite struct{}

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
