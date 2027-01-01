package kb

import (
	"errors"
	"strconv"
	"strings"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/pytext"
)

const (
	// SetCaseStatusSQL `kb/db.py::set_case_status` 的那条 UPDATE（参数序：status, id）。
	SetCaseStatusSQL = "UPDATE cases SET status=? WHERE id=?"
	// AddVoteSQL `kb/db.py::add_vote` 的那条 UPDATE（参数序：delta, id）。
	AddVoteSQL     = "UPDATE cases SET votes=votes+? WHERE id=?"
	SelectVotesSQL = "SELECT votes FROM cases WHERE id=?"
	// DropSelectSQL `kb/search.py::drop_docs` 的探测（`url LIKE ?`）。
	DropSelectSQL       = "SELECT doc_id FROM kb_fts WHERE url LIKE ?"
	DropFTSDeleteSQL    = "DELETE FROM kb_fts WHERE doc_id IN (%s)"
	DropChunksDeleteSQL = "DELETE FROM kb_chunks WHERE doc_id IN (%s)"
	// IssueURLDocCountSQL counts the URL's rows inside a replacement transaction.
	IssueURLDocCountSQL = "SELECT count(*) FROM kb_fts WHERE url=?"
	// IssueVectorCountSQL fails closed when a selected URL already has vectors.
	IssueVectorCountSQL = "SELECT count(*) FROM kb_vectors WHERE url=?"
	ChangesSQL          = "SELECT changes()"
)

type WriteStore struct {
	deps   HarvestDeps
	conn   SQLiteConn
	DBPath string
	config map[string]any
}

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

func WriteStoreFor(deps HarvestDeps, config map[string]any) (*WriteStore, error) {
	deps = deps.Require()
	return OpenWriteStoreWithConfig(deps, pytext.PosixPathJoin(RootOf(deps.Deps, config), DBFileName), config)
}

func (s *WriteStore) Close() {
	if s != nil && s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
}

func (s *WriteStore) UpsertCase(c *FixCase) error {
	if c == nil {
		return ErrRowShape
	}
	return upsertCase(s.conn, c)
}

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
		return 0, false, ErrRowShape
	}
	votes, err := asInt(row[0])
	if err != nil {
		return 0, false, err
	}
	return votes, true, nil
}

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

func (s *WriteStore) ensureFTS() error {
	return ensureFTSSchema(s.conn)
}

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

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func UpsertCase(deps HarvestDeps, config map[string]any, c *FixCase) error {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return err
	}
	defer store.Close()
	return store.UpsertCase(c)
}

func SetCaseStatus(deps HarvestDeps, config map[string]any, caseID string, status string) (bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return false, err
	}
	defer store.Close()
	return store.SetCaseStatus(caseID, status)
}

func AddVote(deps HarvestDeps, config map[string]any, caseID string, delta int) (int, bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, false, err
	}
	defer store.Close()
	return store.AddVote(caseID, delta)
}

func DropDocs(deps HarvestDeps, config map[string]any, urlPattern string) (int, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	return store.DropDocs(urlPattern)
}

func IndexDocs(deps HarvestDeps, config map[string]any, docs []KBDoc) (int, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, err
	}
	defer store.Close()
	return store.IndexDocs(docs)
}

func CountCases(deps HarvestDeps, config map[string]any) (int, bool, error) {
	store, err := WriteStoreFor(deps, config)
	if err != nil {
		return 0, false, err
	}
	defer store.Close()
	return store.CountCases()
}
