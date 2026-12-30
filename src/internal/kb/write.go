package kb

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pytext"
)

// 知识库的**写面**（G1）：参考实现 `kb/db.py` 的 `KBStore` 写一半
// （`set_case_status` / `add_vote`）+ `kb/search.py::KnowledgeBase.drop_docs` /
// `index_docs`（`rag/bm25.py::add` 那三条语句）。
//
// 落案例（`upsert_case`）那一条链 P3 第十四块已经迁进 `harvest.go`（`upsertCase` +
// 建表 + `addDoc`）；本文件把**其余写面**补齐，并把 `upsert_case` 的**公开入口**
// （`WriteStore.UpsertCase`）交出来，让 `deployfix kb` 那几条命令体有一条统一的路。
//
// # 三条照抄（都不是"顺手改好"）
//
//  1. **案例落库那一份是打码的、返回那一份不打码**：`upsert_case` 里
//     `case = case.model_copy(update={…mask_patterns…})` 改的是**局部变量**，
//     调用方拿到的仍是原文（`harvest.go` 文件头第 1 条，金标 `kbharvest` 已逐条冻过）。
//     本层的 `UpsertCase` 与 `HarvestSession` **共用同一份** `upsertCase`/`maskCase`。
//  2. **`cur.rowcount` = SQLite 的 `changes()`**：`set_case_status` 回 `rowcount > 0`、
//     `add_vote` 回 `None`（本期 Go 形状 = `found=false`）当 `rowcount == 0`。
//     Go 的 `SQLiteCursor` 接口（P0 冻住）**只有** `fetchone`/`fetchall`，没有 `rowcount` ——
//     所以这里用 `SELECT changes()` 取同一个值：CPython 的 `sqlite3` 就是拿
//     `sqlite3_changes()` 填 `rowcount` 的，**同一个函数、同一个数**。
//     它是**驱动形态**（参考实现不产生这条语句）⇒ 不进金标 `calls`。
//  3. **`drop_docs` 的 `IN (...)` 占位符是动态拼的**（`",".join("?" * len(ids))`）：语句文本
//     随命中条数变，所以它是**逐用例**冻住的（金标 `calls` 里逐字比对整条 SQL）。
//     向量那一半在启用 API embedding 时同步删除 `kb_vectors`；未启用时保持 BM25-only。
//
// # 建表 / `commit()` 不进契约（如实登记）
//
// 参考实现的 `KBStore.__init__` 会 `parent.mkdir` + `executescript`（建 cases / idx /
// error_sigs），`BM25Index.__init__` 会建 FTS5 虚表 + `kb_chunks` + 老索引搬迁，
// 每条写语句后面还有 `commit()`。Go 侧：建目录在**写原语**里
// （`systemSQLiteWrite.Open`，与闸门同一处），建表走 `CaseSchemaScript` /
// `ensureFTSSchema`，`commit` 由 SQLite 的 autocommit 承担。
// 这三件都是**驱动形态**不是行为 ⇒ 不进金标；"建表是不是真能建出来"由
// `write_test.go` 的**真 sqlite 临时库**单测与真机验收 `acceptance/59` 钉。
//
// # 写闸门
//
// 一道都不新增：写连接一律经 `HarvestDeps.SQLiteWrite`（生产实现
// `systemSQLiteWrite`，挂着既有的 `DEPLOYFIX_KB_ALLOW_WRITE`，第八批就挂上了）。
// 关着时**一个目录都不建、一个文件都不开**，落痕哨兵 `WriteCalls()` 恒 0。

// ── 写语句（逐字照抄；进金标 `calls`）───────────────────────────────────────

const (
	// SetCaseStatusSQL `kb/db.py::set_case_status` 的那条 UPDATE（参数序：status, id）。
	SetCaseStatusSQL = "UPDATE cases SET status=? WHERE id=?"
	// AddVoteSQL `kb/db.py::add_vote` 的那条 UPDATE（参数序：delta, id）。
	AddVoteSQL = "UPDATE cases SET votes=votes+? WHERE id=?"
	// SelectVotesSQL `add_vote` 回读票数（`rowcount == 0` 时**不会**走到）。
	SelectVotesSQL = "SELECT votes FROM cases WHERE id=?"
	// DropSelectSQL `kb/search.py::drop_docs` 的探测（`url LIKE ?`）。
	DropSelectSQL = "SELECT doc_id FROM kb_fts WHERE url LIKE ?"
	// DropFTSDeleteSQL / DropChunksDeleteSQL `drop_docs` 的两条 DELETE：
	// `%s` 处填**动态**占位符（`",".join("?" * len(ids))`）。
	DropFTSDeleteSQL    = "DELETE FROM kb_fts WHERE doc_id IN (%s)"
	DropChunksDeleteSQL = "DELETE FROM kb_chunks WHERE doc_id IN (%s)"
	// IssueURLDocCountSQL counts the URL's rows inside a replacement transaction.
	IssueURLDocCountSQL = "SELECT count(*) FROM kb_fts WHERE url=?"
	// IssueVectorCountSQL fails closed when a selected URL already has vectors.
	IssueVectorCountSQL = "SELECT count(*) FROM kb_vectors WHERE url=?"
	// ChangesSQL 复刻 `cursor.rowcount`（见文件头第 2 条）；**驱动形态，不进契约**。
	ChangesSQL = "SELECT changes()"
)

// ── 写面（生产 + 金标共用的入口）─────────────────────────────────────────────

// WriteStore 是 `kb/db.py::KBStore` 的**写面**对位（连接"打开一次、复用"，调用方负责 `Close`）。
//
// 为什么写面也走 `HarvestDeps`（而不是另起一张注入面）：写的是**同一个** `kb.db`、
// 用的是**同一个** `~` 展开与**同一道**写闸门 —— 分开写就会漂出第二份口径
// （与 `HarvestDeps` 嵌入 `Deps` 是同一条理由）。
type WriteStore struct {
	deps   HarvestDeps
	conn   SQLiteConn
	DBPath string
	config map[string]any
}

// OpenWriteStore 打开一条**可写**连接（`KBStore.__init__` 的第一件事）+ 跑一遍建表。
//
// 闸门在 `SQLiteWrite` 那一层：关着时这里拿到 `ErrWriteGateClosed`，
// **一个目录都不建、一个文件都不开**。
func OpenWriteStore(deps HarvestDeps, dbPath string) (*WriteStore, error) {
	return OpenWriteStoreWithConfig(deps, dbPath, nil)
}

// OpenWriteStoreWithConfig 打开写连接，并保留同一份配置供可选向量写入。
func OpenWriteStoreWithConfig(deps HarvestDeps, dbPath string, config map[string]any) (*WriteStore, error) {
	deps = deps.Require()
	conn, err := deps.SQLiteWrite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	store := &WriteStore{deps: deps, conn: conn, DBPath: dbPath, config: config}
	if err := ensureCaseSchema(conn); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

// WriteStoreFor 是**路径口径**那一版：`config["kb"]["path"] / "kb.db"`（与检索面同一个 `RootOf`）。
func WriteStoreFor(deps HarvestDeps, config map[string]any) (*WriteStore, error) {
	deps = deps.Require()
	return OpenWriteStoreWithConfig(deps, pytext.PosixPathJoin(RootOf(deps.Deps, config), DBFileName), config)
}

// Close 关掉这条写连接（参考实现靠 GC；Go 侧调用方必须关）。
func (s *WriteStore) Close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

// UpsertCase 复刻 `KBStore.upsert_case`：**先打码**再 `INSERT OR REPLACE`。
//
// 返回的仍是**没打码**的那一份（参考实现改的是局部变量）—— 所以这个方法**不返回**
// 打过码的案例，调用方手里的 `case` 一个字节没变。
func (s *WriteStore) UpsertCase(c *FixCase) error {
	if c == nil {
		return ErrRowShape
	}
	return upsertCase(s.conn, c)
}

// SetCaseStatus 复刻 `KBStore.set_case_status(case_id, status) -> bool`。
func (s *WriteStore) SetCaseStatus(caseID string, status string) (bool, error) {
	if err := execStatement(s.conn, SetCaseStatusSQL, status, caseID); err != nil {
		return false, err
	}
	affected, err := s.changes()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// AddVote 复刻 `KBStore.add_vote(case_id, delta=1) -> int | None`。
//
// 返回 `(votes, found, error)`：`found=false` 就是参考实现的 `None`（那一条案例不存在）。
// Go 侧用两个返回值表达 `int | None` —— 用一个 0 表示 None 会让"票数正好是 0"与
// "案例不存在"长得一模一样（那正是 docs §10.4 第 82 条那族的假结论）。
func (s *WriteStore) AddVote(caseID string, delta int) (int, bool, error) {
	if err := execStatement(s.conn, AddVoteSQL, delta, caseID); err != nil {
		return 0, false, err
	}
	affected, err := s.changes()
	if err != nil {
		return 0, false, err
	}
	if affected == 0 {
		return 0, false, nil
	}
	cursor, err := s.conn.Execute(SelectVotesSQL, caseID)
	if err != nil {
		return 0, false, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return 0, false, err
	}
	if !hasRow || len(row) == 0 {
		// 参考实现这里是 `int(row[0])` 对 `None` 的 TypeError —— **响亮**报错，
		// 不给一个"看起来正常的 0 票"。
		return 0, false, ErrRowShape
	}
	votes, err := asInt(row[0])
	if err != nil {
		return 0, false, err
	}
	return votes, true, nil
}

// DropDocs 复刻 `KnowledgeBase.drop_docs(url_pattern) -> int`：按 `url LIKE ?` 找出
// 文档块，再从 `kb_fts` 与 `kb_chunks` 各删一遍，回"删掉几条"。
//
// `url_pattern` 是**完整的 LIKE 模式**（命令体那边传的是 `url_prefix + "%"`，
// 与参考实现的 `kb drop` 逐字一致）。
func (s *WriteStore) DropDocs(urlPattern string) (int, error) {
	if err := s.ensureFTS(); err != nil {
		return 0, err
	}
	cursor, err := s.conn.Execute(DropSelectSQL, urlPattern)
	if err != nil {
		return 0, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return 0, err
	}
	ids := make([]any, 0, len(rows))
	for _, row := range rows {
		if len(row) != 1 {
			return 0, ErrRowShape
		}
		ids = append(ids, row[0])
	}
	if len(ids) == 0 {
		if err := s.ensureVectors(); err != nil {
			return 0, err
		}
		return 0, nil
	}
	marks := placeholders(len(ids))
	if err := execStatement(s.conn, strings.Replace(DropFTSDeleteSQL, "%s", marks, 1), ids...); err != nil {
		return 0, err
	}
	if err := execStatement(s.conn, strings.Replace(DropChunksDeleteSQL, "%s", marks, 1), ids...); err != nil {
		return 0, err
	}
	if err := s.ensureVectors(); err != nil {
		return 0, err
	}
	if err := s.deleteVectors(ids); err != nil {
		return 0, err
	}
	return len(ids), nil
}

// IndexDocs 复刻 `KnowledgeBase.index_docs(docs) -> int`：每个块三条写语句
// （`DELETE` → `kb_chunks` → `kb_fts`，次序是契约，见 `addDoc`）。
//
// 返回 `len(docs)`（**不是**真的写成功几条 —— 参考实现就是这么回的）；
// 启用 API embedding 时同时 upsert `kb_vectors`。
func (s *WriteStore) IndexDocs(docs []KBDoc) (int, error) {
	if err := s.ensureFTS(); err != nil {
		return 0, err
	}
	for _, doc := range docs {
		if err := addDoc(s.conn, doc); err != nil {
			return 0, err
		}
	}
	if err := s.ensureVectors(); err != nil {
		return 0, err
	}
	if err := s.upsertVectors(docs); err != nil {
		return 0, err
	}
	return len(docs), nil
}

// ReplaceIssueDocs atomically replaces every FTS/chunk row for one canonical
// Issue URL. It does not touch kb_seen. A vector-bearing URL fails closed so
// lexical and dense indexes cannot silently diverge.
func (s *WriteStore) ReplaceIssueDocs(canonicalURL string, docs []KBDoc) (int, error) {
	canonicalURL = strings.TrimSpace(canonicalURL)
	if canonicalURL == "" {
		return 0, ErrRowShape
	}
	if err := s.ensureFTS(); err != nil {
		return 0, err
	}
	if err := s.ensureVectors(); err != nil {
		return 0, err
	}
	transactor, ok := s.conn.(SQLiteTransactor)
	if !ok {
		return 0, errors.New("kb: 写连接不支持事务替换")
	}
	if err := validateIssueReplacement(canonicalURL, docs); err != nil {
		return 0, err
	}
	tx, err := transactor.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Close()
	if err := ensureFTSSchema(tx); err != nil {
		return 0, err
	}
	if err := ensureNoIssueVectors(tx, canonicalURL); err != nil {
		return 0, err
	}
	oldIDs, err := issueDocIDs(tx, canonicalURL)
	if err != nil {
		return 0, err
	}
	if len(oldIDs) > 0 {
		marks := placeholders(len(oldIDs))
		args := make([]any, len(oldIDs))
		for index, id := range oldIDs {
			args[index] = id
		}
		if err := execStatement(tx, strings.Replace(DropFTSDeleteSQL, "%s", marks, 1), args...); err != nil {
			return 0, err
		}
		if err := execStatement(tx, strings.Replace(DropChunksDeleteSQL, "%s", marks, 1), args...); err != nil {
			return 0, err
		}
	}
	for _, doc := range docs {
		if err := addDoc(tx, doc); err != nil {
			return 0, err
		}
	}
	count, err := countByURL(tx, IssueURLDocCountSQL, canonicalURL)
	if err != nil {
		return 0, err
	}
	if count != len(docs) {
		return 0, errors.New("kb: 替换后的 Issue 片段数不一致")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(docs), nil
}

func validateIssueReplacement(canonicalURL string, docs []KBDoc) error {
	if len(docs) == 0 {
		return ErrRowShape
	}
	seen := map[string]bool{}
	for index, doc := range docs {
		wantID := strings.ReplaceAll(canonicalURL+IngestDocIDSeparator+strconv.Itoa(index), "/", "_")
		if doc.URL != canonicalURL || doc.DocID != wantID || doc.ChunkIndex != index ||
			doc.Source != IngestDocSource || strings.TrimSpace(doc.Text) == "" {
			return ErrRowShape
		}
		if seen[doc.DocID] {
			return ErrRowShape
		}
		seen[doc.DocID] = true
	}
	return nil
}

func ensureNoIssueVectors(conn SQLiteConn, canonicalURL string) error {
	cursor, err := conn.Execute("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='kb_vectors'")
	if err != nil {
		return err
	}
	row, present, err := cursor.FetchOne()
	if err != nil {
		return err
	}
	if !present || len(row) != 1 {
		return ErrRowShape
	}
	tableCount, err := asInt(row[0])
	if err != nil {
		return err
	}
	if tableCount == 0 {
		return nil
	}
	count, err := countByURL(conn, IssueVectorCountSQL, canonicalURL)
	if err != nil {
		return err
	}
	if count != 0 {
		return errors.New("kb: 目标 Issue 已有向量，拒绝只替换词法索引")
	}
	return nil
}

func issueDocIDs(conn SQLiteConn, canonicalURL string) ([]string, error) {
	cursor, err := conn.Execute("SELECT doc_id FROM kb_fts WHERE url=? ORDER BY doc_id", canonicalURL)
	if err != nil {
		return nil, err
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if len(row) != 1 {
			return nil, ErrRowShape
		}
		id, ok := row[0].(string)
		if !ok || id == "" {
			return nil, ErrRowShape
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func countByURL(conn SQLiteConn, query string, canonicalURL string) (int, error) {
	cursor, err := conn.Execute(query, canonicalURL)
	if err != nil {
		return 0, err
	}
	row, present, err := cursor.FetchOne()
	if err != nil {
		return 0, err
	}
	if !present || len(row) != 1 {
		return 0, ErrRowShape
	}
	return asInt(row[0])
}

// vectorConfig 按同一份 [kb]/[embedding] 配置构造可选向量后端。
func (s *WriteStore) vectorConfig() (*SQLiteVectorStore, error) {
	config := s.config
	kbConfig := asTable(config["kb"])
	if !truthy(kbConfig["vector"]) {
		return nil, nil
	}
	vector, err := NewVectorStore(pytext.PosixPathJoin(RootOf(s.deps.Deps, config), ChromaDirName),
		NewEmbedder(asTable(config["embedding"])))
	if err != nil {
		var missing VectorDepsMissing
		if errors.As(err, &missing) {
			return nil, nil
		}
		return nil, err
	}
	store, ok := vector.(*SQLiteVectorStore)
	if !ok {
		return nil, ErrVectorReindexNotMigrated
	}
	return store, nil
}

func (s *WriteStore) ensureVectors() error {
	vector, err := s.vectorConfig()
	if err != nil || vector == nil {
		return err
	}
	execer, ok := s.conn.(SQLiteExecer)
	if !ok {
		return errors.New("kb: 写连接不支持向量表初始化")
	}
	_, err = execer.Exec(VectorTableScript)
	return err
}

func (s *WriteStore) upsertVectors(docs []KBDoc) error {
	vector, err := s.vectorConfig()
	if err != nil || vector == nil {
		return err
	}
	execer, ok := s.conn.(SQLiteExecer)
	if !ok {
		return errors.New("kb: 写连接不支持同连接向量写入")
	}
	return UpsertVectors(execer, vector.Embed, vector.Model, docs)
}

func (s *WriteStore) deleteVectors(ids []any) error {
	vector, err := s.vectorConfig()
	if err != nil || vector == nil {
		return err
	}
	docIDs := make([]string, 0, len(ids))
	for _, raw := range ids {
		docID, ok := raw.(string)
		if !ok {
			return ErrRowShape
		}
		docIDs = append(docIDs, docID)
	}
	execer, ok := s.conn.(SQLiteExecer)
	if !ok {
		return errors.New("kb: 写连接不支持同连接向量删除")
	}
	return DeleteVectors(execer, vector.Model, docIDs)
}

// CountCases 复刻 `internal/capabilities` 那条 `SELECT count(*) FROM cases` 的**读面**入口。
//
// `deployfix kb case` 之类的命令体要"有多少条案例"时用它 —— 语句是
// `capabilities.KBCountSQL`（单一事实来源），不是抄第二份。
func (s *WriteStore) CountCases() (int, bool, error) {
	cursor, err := s.conn.Execute(capabilities.KBCountSQL)
	if err != nil {
		return 0, false, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return 0, false, err
	}
	if !hasRow || len(row) == 0 {
		return 0, false, nil
	}
	value, err := asInt(row[0])
	if err != nil {
		return 0, false, err
	}
	return value, true, nil
}

// ensureFTS 跑一遍 `BM25Index.__init__`（FTS5 虚表 + `kb_chunks` + 老索引搬迁）。
//
// 为什么在 `DropDocs` / `IndexDocs` 里现跑：参考实现这两条是 `KnowledgeBase` 的方法，
// 而 `KnowledgeBase.__init__` 会同时构造 `KBStore` 与 `BM25Index`（两套表都建）。
// 建表是写面形态、不进契约（文件头）。
func (s *WriteStore) ensureFTS() error {
	return ensureFTSSchema(s.conn)
}

// changes 复刻 `cursor.rowcount`（`SELECT changes()`）。
func (s *WriteStore) changes() (int, error) {
	cursor, err := s.conn.Execute(ChangesSQL)
	if err != nil {
		return 0, err
	}
	row, hasRow, err := cursor.FetchOne()
	if err != nil {
		return 0, err
	}
	if !hasRow || len(row) == 0 {
		return 0, ErrRowShape
	}
	return asInt(row[0])
}

// placeholders 复刻 `",".join("?" * n)`：`n=3` → `?,?,?`。
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ── 命令体用的一次性入口（每条自己开/关一条写连接）──────────────────────────
//
// 与 `deployfix kb` 那几条命令体逐条对位：参考实现每条命令都是
// `KBStore(base / "kb.db")`（或 `KnowledgeBase(config)`）**当场建一个对象**，
// 用完丢给 GC。Go 侧对应"开一条写连接 → 做一件事 → 关掉"。

// UpsertCase 复刻 `KBStore(db_path).upsert_case(case)`。
func UpsertCase(deps HarvestDeps, config map[string]any, c *FixCase) error {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.UpsertCase(c)
}

// SetCaseStatus 复刻 `KBStore(db_path).set_case_status(case_id, status)`。
func SetCaseStatus(deps HarvestDeps, config map[string]any, caseID string, status string) (bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return false, err
	}
	defer store.Close()
	return store.SetCaseStatus(caseID, status)
}

// AddVote 复刻 `KBStore(db_path).add_vote(case_id, delta)`。
func AddVote(deps HarvestDeps, config map[string]any, caseID string, delta int) (int, bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, false, err
	}
	defer store.Close()
	return store.AddVote(caseID, delta)
}

// DropDocs 复刻 `KnowledgeBase(config).drop_docs(url_pattern)`。
func DropDocs(deps HarvestDeps, config map[string]any, urlPattern string) (int, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	return store.DropDocs(urlPattern)
}

// IndexDocs 复刻 `KnowledgeBase(config).index_docs(docs)`。
func IndexDocs(deps HarvestDeps, config map[string]any, docs []KBDoc) (int, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	return store.IndexDocs(docs)
}

// CountCases 复刻 `capabilities` 那条计数（`SELECT count(*) FROM cases`）。
func CountCases(deps HarvestDeps, config map[string]any) (int, bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, false, err
	}
	defer store.Close()
	return store.CountCases()
}
