package kb

// 知识库存取（参考实现 `kb/db.py` 116 行）的**只读面**。
//
// 参考实现那 116 行里有一半是**写面**（建表 / `upsert_case` / `set_case_status` /
// `add_vote` / `record_signature`）—— 那些要**写** `kb.db`，Go 版一条都不做
// （`NotMigratedModules` 里响亮登记）。这里迁的是检索链真正读到的那四条查询：
//
//	get_case_by_signature(sig_hash)   签名 fast-path（**先查自建案例**）
//	get_case(case_id)                 按 id 取一条
//	list_cases(limit, status)         列表（带排序）
//	signature_hits(sig_hash)          这个签名历史上命中过几次
//
// **连接是"打开一次、复用"**（与参考实现一致：`__init__` 里 connect，之后所有查询共用）——
// 所以调用方要负责 `Close()`（参考实现靠 GC，Go 侧显式关；"关闭时机不是判据"见 regen 文件头）。

// KBStore 是 `kb/db.py::KBStore` 的只读对位。
type KBStore struct {
	deps   Deps
	dbPath string
	conn   SQLiteConn
}

// NewKBStore 打开一个连接（`sqlite3.connect(db_path)`）。
//
// **生产实现拿到的是只读连接**（`file:<db>?mode=ro`，见 `ReadOnlyDSN`）：
// 参考实现这里还会 `parent.mkdir` + 建表 + commit —— 那三件都是写面，本层不做。
func NewKBStore(deps Deps, dbPath string) (*KBStore, error) {
	conn, err := deps.SQLite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	return &KBStore{deps: deps, dbPath: dbPath, conn: conn}, nil
}

// Close 关掉这条连接（参考实现不做；Go 侧必须做，否则每次工具调用泄漏一个只读句柄）。
func (s *KBStore) Close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

// GetCaseBySignature 复刻 `get_case_by_signature`：
// `SELECT * FROM cases WHERE sig_hash=?` → fetchone → `_row_to_case`（没有就是 nil）。
func (s *KBStore) GetCaseBySignature(sigHash string) (*FixCase, error) {
	cursor, err := s.conn.Execute(CaseBySignatureSQL, sigHash)
	if err != nil {
		return nil, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return nil, err
	}
	if !hasRow {
		return nil, nil
	}
	return RowToCase(row)
}

// GetCase 复刻 `get_case`：`SELECT * FROM cases WHERE id=?`。
func (s *KBStore) GetCase(caseID string) (*FixCase, error) {
	cursor, err := s.conn.Execute(CaseByIDSQL, caseID)
	if err != nil {
		return nil, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return nil, err
	}
	if !hasRow {
		return nil, nil
	}
	return RowToCase(row)
}

// ListCases 复刻 `list_cases(limit=20, status=None)`：**两条不同的 SQL**（有 status 时多一个 WHERE）。
func (s *KBStore) ListCases(limit int, status *string) ([]*FixCase, error) {
	var (
		cursor SQLiteCursor
		err    error
	)
	if status != nil {
		cursor, err = s.conn.Execute(ListCasesByStatusSQL, *status, limit)
	} else {
		cursor, err = s.conn.Execute(ListCasesSQL, limit)
	}
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	out := make([]*FixCase, 0, len(rows))
	for _, row := range rows {
		item, err := RowToCase(row)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

// SignatureHits 复刻 `signature_hits`：`SELECT hit_count FROM error_sigs WHERE sig_hash=?`
// → `int(row[0]) if row else 0`（行在但值是 NULL → `int(None)` 报错，照抄）。
func (s *KBStore) SignatureHits(sigHash string) (int, error) {
	cursor, err := s.conn.Execute(SignatureHitsSQL, sigHash)
	if err != nil {
		return 0, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return 0, err
	}
	if !hasRow || len(row) == 0 {
		return 0, nil
	}
	return asInt(row[0])
}
