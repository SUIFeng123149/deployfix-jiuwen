package kb

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"

	_ "modernc.org/sqlite"
)

var ErrVectorIndexMissing = errors.New(
	"向量索引不存在：请先运行 deployfix kb reindex（并设置 DEPLOYFIX_KB_ALLOW_WRITE=1）")

const (
	EmbeddingModeAPI         = "api"
	EmbeddingAPIBaseDefault  = "https://dashscope.aliyuncs.com/compatible-mode/v1"
	EmbeddingAPIModelDefault = "text-embedding-v3"
	EmbeddingKeyEnv          = "DEPLOYFIX_EMBED_KEY"
	VectorTable              = "kb_vectors"
	VectorTableScript        = `CREATE TABLE IF NOT EXISTS kb_vectors (
    doc_id TEXT NOT NULL,
    model TEXT NOT NULL,
    vector BLOB NOT NULL,
    title TEXT,
    url TEXT,
    text TEXT,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (doc_id, model)
);
CREATE INDEX IF NOT EXISTS idx_kb_vectors_model ON kb_vectors(model);
CREATE INDEX IF NOT EXISTS idx_kb_vectors_url ON kb_vectors(url);`
	embeddingBatchSize = 32
	embeddingKeyConfig = "api_key"
)

// EmbeddingClient 是向量索引依赖的最小嵌入接口。
type EmbeddingClient interface {
	Embed(texts []string) ([][]float64, error)
}

// APIEmbeddingClient 通过 OpenAI-compatible `/embeddings` 生成向量。
type APIEmbeddingClient struct {
	BaseURL    string
	Model      string
	APIKey     string
	HTTPClient *http.Client
}

type embeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embeddingResponse struct {
	Data []struct {
		Embedding []float64 `json:"embedding"`
		Index     *int      `json:"index"`
	} `json:"data"`
}

// Embed 分批请求向量并保持输入顺序。
func (c *APIEmbeddingClient) Embed(texts []string) ([][]float64, error) {
	if len(texts) == 0 {
		return [][]float64{}, nil
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return nil, errors.New("embedding api_base 不能为空")
	}
	if strings.TrimSpace(c.Model) == "" {
		return nil, errors.New("embedding model 不能为空")
	}
	out := make([][]float64, 0, len(texts))
	for start := 0; start < len(texts); start += embeddingBatchSize {
		end := start + embeddingBatchSize
		if end > len(texts) {
			end = len(texts)
		}
		batch, err := c.embedBatch(texts[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c *APIEmbeddingClient) embedBatch(texts []string) ([][]float64, error) {
	body, err := json.Marshal(embeddingRequest{Model: c.Model, Input: texts})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		strings.TrimRight(c.BaseURL, "/")+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if c.APIKey != "" {
		request.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("请求 embedding 服务：%w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("embedding 服务返回 HTTP %d", response.StatusCode)
	}
	var payload embeddingResponse
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析 embedding 响应：%w", err)
	}
	if len(payload.Data) != len(texts) {
		return nil, fmt.Errorf("embedding 响应条数不匹配：请求 %d、返回 %d", len(texts), len(payload.Data))
	}
	ordered := make([][]float64, len(texts))
	dimension := -1
	for position, item := range payload.Data {
		index := position
		if item.Index != nil {
			index = *item.Index
		}
		if index < 0 || index >= len(texts) || ordered[index] != nil {
			return nil, errors.New("embedding 响应 index 越界或重复")
		}
		if len(item.Embedding) == 0 {
			return nil, errors.New("embedding 响应包含空向量")
		}
		if dimension == -1 {
			dimension = len(item.Embedding)
		} else if len(item.Embedding) != dimension {
			return nil, errors.New("embedding 批次内向量维度不一致")
		}
		ordered[index] = item.Embedding
	}
	return ordered, nil
}

// SQLiteVectorStore 是 kb.db 内的本地向量后端。
type SQLiteVectorStore struct {
	DBPath string
	Model  string
	Embed  EmbeddingClient
}

// NewVectorStore 从 `<kb-root>/chroma` 推导同目录 kb.db，并按 embedding 配置构造后端。
func NewVectorStore(root string, embedder *Embedder) (VectorStore, error) {
	vectorBackendSeen.Add(1)
	if embedder == nil {
		return nil, VectorDepsMissing{Missing: "embedding config"}
	}
	mode := strings.ToLower(strings.TrimSpace(pyStr(embedder.Cfg["mode"])))
	if mode != EmbeddingModeAPI {
		missing := "embedding.mode=api"
		if mode != "" {
			missing = "embedding API backend (configured mode " + mode + ")"
		}
		return nil, VectorDepsMissing{Missing: missing}
	}
	base := strings.TrimSpace(pyStr(embedder.Cfg["api_base"]))
	if base == "" {
		base = EmbeddingAPIBaseDefault
	}
	model := strings.TrimSpace(pyStr(embedder.Cfg["api_model"]))
	if model == "" && embedder.Cfg["model"] != nil {
		configured := strings.TrimSpace(pyStr(embedder.Cfg["model"]))
		if configured != "" && configured != EmbeddingModelDefault {
			model = configured
		}
	}
	if model == "" {
		model = EmbeddingAPIModelDefault
	}
	key := ""
	if configured, present := embedder.Cfg[embeddingKeyConfig]; present && configured != nil {
		key = strings.TrimSpace(pyStr(configured))
	}
	if key == "" {
		key = strings.TrimSpace(os.Getenv(EmbeddingKeyEnv))
	}
	if key == "" && !isLoopbackEmbeddingURL(base) {
		return nil, VectorDepsMissing{Missing: EmbeddingKeyEnv, Cause: errors.New(embeddingAPIMigrationHint)}
	}
	return NewSQLiteVectorStore(filepath.Join(filepath.Dir(root), DBFileName), model, &APIEmbeddingClient{
		BaseURL: base, Model: model, APIKey: key,
	})
}

const embeddingAPIMigrationHint = "Go 引擎的向量后端使用 OpenAI-compatible /embeddings：" +
	"设置 [embedding].mode=\"api\"、[embedding].api_base、[embedding].api_model，" +
	"并通过 [embedding].api_key 或 DEPLOYFIX_EMBED_KEY 提供密钥"

func isLoopbackEmbeddingURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NewSQLiteVectorStore 显式构造本地向量后端（集成测试可直接注入 fake embeddings）。
func NewSQLiteVectorStore(dbPath string, model string, embedder EmbeddingClient) (*SQLiteVectorStore, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("向量库路径不能为空")
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("向量模型不能为空")
	}
	if embedder == nil {
		return nil, errors.New("向量嵌入客户端不能为空")
	}
	return &SQLiteVectorStore{DBPath: dbPath, Model: model, Embed: embedder}, nil
}

// Search 对查询做一次 embedding，再按 cosine 相似度在当前模型向量中排序。
func (s *SQLiteVectorStore) Search(query string, topK int) ([]*pyjson.Object, error) {
	if topK <= 0 {
		return []*pyjson.Object{}, nil
	}
	vectors, err := s.Embed.Embed([]string{query})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 || len(vectors[0]) == 0 {
		return nil, errors.New("查询 embedding 响应为空")
	}
	rows, err := s.loadRows()
	if err != nil || len(rows) == 0 {
		return []*pyjson.Object{}, err
	}
	queryVector := normalizeVector(vectors[0])
	type scored struct {
		row   vectorRow
		score float64
	}
	matches := make([]scored, 0, len(rows))
	for _, row := range rows {
		if len(row.Vector) != len(queryVector) {
			return nil, fmt.Errorf("查询向量维度 %d 与索引 %s 的维度 %d 不一致；请运行 deployfix kb reindex",
				len(queryVector), s.Model, len(row.Vector))
		}
		matches = append(matches, scored{row: row, score: cosine(queryVector, row.Vector)})
	}
	sort.SliceStable(matches, func(left int, right int) bool {
		return matches[left].score > matches[right].score
	})
	if len(matches) > topK {
		matches = matches[:topK]
	}
	out := make([]*pyjson.Object, 0, len(matches))
	for _, match := range matches {
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("doc_id", match.row.DocID),
			pyjson.F("title", match.row.Title),
			pyjson.F("url", match.row.URL),
			pyjson.F("text", pytext.TruncateRunes(match.row.Text, BM25TextChars)),
			pyjson.F("score", pyRound(match.score, BM25ScoreDigits)),
		))
	}
	return out, nil
}

type vectorRow struct {
	DocID  string
	Vector []float64
	Title  string
	URL    string
	Text   string
}

func (s *SQLiteVectorStore) loadRows() ([]vectorRow, error) {
	db, err := sql.Open("sqlite", ReadOnlyDSN(s.DBPath))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var tableCount int
	if err := db.QueryRow(
		"SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", VectorTable,
	).Scan(&tableCount); err != nil {
		return nil, err
	}
	if tableCount == 0 {
		return nil, ErrVectorIndexMissing
	}
	rows, err := db.Query(
		"SELECT doc_id, vector, title, url, text FROM kb_vectors WHERE model=?", s.Model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []vectorRow{}
	for rows.Next() {
		var item vectorRow
		var encoded []byte
		if err := rows.Scan(&item.DocID, &encoded, &item.Title, &item.URL, &item.Text); err != nil {
			return nil, err
		}
		vector, err := decodeVector(encoded)
		if err != nil {
			return nil, err
		}
		item.Vector = vector
		out = append(out, item)
	}
	return out, rows.Err()
}

// Rebuild 从 kb_fts 重嵌入全部块；旧向量全部替换，返回重建条数。
func (s *SQLiteVectorStore) Rebuild() (int, error) {
	db, err := sql.Open("sqlite", WriteDSN(s.DBPath))
	if err != nil {
		return 0, err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(VectorTableScript); err != nil {
		return 0, err
	}
	rows, err := tx.Query(ReindexSelectSQL)
	if err != nil {
		return 0, err
	}
	docs := []vectorDoc{}
	for rows.Next() {
		var doc vectorDoc
		if err := rows.Scan(&doc.DocID, &doc.Title, &doc.URL, &doc.Text); err != nil {
			rows.Close()
			return 0, err
		}
		docs = append(docs, doc)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if _, err := tx.Exec("DELETE FROM kb_vectors WHERE model=?", s.Model); err != nil {
		return 0, err
	}
	if err := insertVectors(&sqlTxAdapter{tx: tx}, s.Embed, s.Model, docs); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(docs), nil
}

// Upsert 将指定块写入当前模型向量表。写面调用方应优先用同一连接上的
// UpsertVectors；这个方法保留给显式构造 SQLiteVectorStore 的独立调用方。
func (s *SQLiteVectorStore) Upsert(docs []KBDoc) error {
	db, err := sql.Open("sqlite", WriteDSN(s.DBPath))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(VectorTableScript); err != nil {
		return err
	}
	if len(docs) == 0 {
		return tx.Commit()
	}
	items := make([]vectorDoc, 0, len(docs))
	for _, doc := range docs {
		items = append(items, vectorDoc{DocID: doc.DocID, Title: doc.Title, URL: doc.URL, Text: doc.Text})
	}
	if err := insertVectors(&sqlTxAdapter{tx: tx}, s.Embed, s.Model, items); err != nil {
		return err
	}
	return tx.Commit()
}

// Delete 从当前模型向量表删除 doc IDs。
func (s *SQLiteVectorStore) Delete(docIDs []string) error {
	db, err := sql.Open("sqlite", WriteDSN(s.DBPath))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(VectorTableScript); err != nil {
		return err
	}
	for _, docID := range docIDs {
		if _, err := tx.Exec("DELETE FROM kb_vectors WHERE model=? AND doc_id=?", s.Model, docID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UpsertVectors 通过调用方已打开的写连接同步向量。向量表与 FTS 写入共用同一连接，
// 避免 WriteStore 钉住连接后又从池里开第二条写连接造成 SQLITE_BUSY。
func UpsertVectors(conn SQLiteExecer, embedder EmbeddingClient, model string, docs []KBDoc) error {
	if len(docs) == 0 {
		return nil
	}
	if embedder == nil || strings.TrimSpace(model) == "" {
		return errors.New("向量写入缺少 embedding 客户端或模型")
	}
	if _, err := conn.Exec(VectorTableScript); err != nil {
		return err
	}
	texts := make([]string, 0, len(docs))
	for _, doc := range docs {
		texts = append(texts, vectorText(doc.Title, doc.Text))
	}
	vectors, err := embedder.Embed(texts)
	if err != nil {
		return err
	}
	if len(vectors) != len(docs) {
		return errors.New("向量写入响应条数与文档数不一致")
	}
	for index, doc := range docs {
		encoded, err := encodeVector(normalizeVector(vectors[index]))
		if err != nil {
			return err
		}
		if _, err := conn.Exec(
			"INSERT OR REPLACE INTO kb_vectors (doc_id, model, vector, title, url, text, updated_at) VALUES (?,?,?,?,?,?,?)",
			doc.DocID, model, encoded, doc.Title, doc.URL, doc.Text,
			time.Now().UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

// DeleteVectors 通过调用方已打开的写连接删除当前模型的向量。
func DeleteVectors(conn SQLiteExecer, model string, docIDs []string) error {
	if strings.TrimSpace(model) == "" {
		return errors.New("向量删除缺少模型")
	}
	if _, err := conn.Exec(VectorTableScript); err != nil {
		return err
	}
	for _, docID := range docIDs {
		if _, err := conn.Exec(
			"DELETE FROM kb_vectors WHERE model=? AND doc_id=?", model, docID); err != nil {
			return err
		}
	}
	return nil
}

type vectorDoc struct {
	DocID string
	Title string
	URL   string
	Text  string
}

type sqlExecutor interface {
	Exec(query string, args ...any) (sql.Result, error)
}

type sqlTxAdapter struct {
	tx *sql.Tx
}

func (a *sqlTxAdapter) Exec(query string, args ...any) (sql.Result, error) {
	return a.tx.Exec(query, args...)
}

func insertVectors(db sqlExecutor, embedder EmbeddingClient, model string, docs []vectorDoc) error {
	for start := 0; start < len(docs); start += embeddingBatchSize {
		end := start + embeddingBatchSize
		if end > len(docs) {
			end = len(docs)
		}
		batch := docs[start:end]
		texts := make([]string, 0, len(batch))
		for _, doc := range batch {
			texts = append(texts, vectorText(doc.Title, doc.Text))
		}
		vectors, err := embedder.Embed(texts)
		if err != nil {
			return err
		}
		if len(vectors) != len(batch) {
			return errors.New("向量重建响应条数与文档数不一致")
		}
		for index, doc := range batch {
			encoded, err := encodeVector(normalizeVector(vectors[index]))
			if err != nil {
				return err
			}
			if _, err := db.Exec(
				"INSERT OR REPLACE INTO kb_vectors (doc_id, model, vector, title, url, text, updated_at) VALUES (?,?,?,?,?,?,?)",
				doc.DocID, model, encoded, doc.Title, doc.URL, doc.Text,
				time.Now().UTC().Format(time.RFC3339)); err != nil {
				return err
			}
		}
	}
	return nil
}

func vectorText(title string, text string) string {
	if title == "" {
		return text
	}
	return title + "\n" + text
}

func encodeVector(vector []float64) ([]byte, error) {
	raw := make([]byte, len(vector)*8)
	for index, value := range vector {
		binary.LittleEndian.PutUint64(raw[index*8:], math.Float64bits(value))
	}
	return raw, nil
}

func decodeVector(raw []byte) ([]float64, error) {
	if len(raw)%8 != 0 {
		return nil, errors.New("kb_vectors.vector 长度不是 8 字节对齐")
	}
	out := make([]float64, len(raw)/8)
	for index := range out {
		out[index] = math.Float64frombits(binary.LittleEndian.Uint64(raw[index*8:]))
	}
	return out, nil
}

func normalizeVector(vector []float64) []float64 {
	out := append([]float64{}, vector...)
	norm := 0.0
	for _, value := range out {
		norm += value * value
	}
	if norm == 0 {
		return out
	}
	norm = math.Sqrt(norm)
	for index := range out {
		out[index] /= norm
	}
	return out
}

func cosine(left []float64, right []float64) float64 {
	if len(left) != len(right) || len(left) == 0 {
		return 0
	}
	score := 0.0
	for index := range left {
		score += left[index] * right[index]
	}
	return score
}
