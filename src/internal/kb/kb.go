package kb

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"

	"deployfix/src/internal/capabilities"
	"deployfix/src/internal/gateenv"
	"deployfix/src/internal/pyjson"
)

const (
	// PathDefault 知识库默认目录（`kb_cfg.get("path", "~/deployfix-data/kb")`，逐字）。
	PathDefault = "~/deployfix-data/kb"
	// DBFileName `kb.db`（`self.root / "kb.db"`）。
	DBFileName = "kb.db"
	// ChromaDirName 向量库目录名（`self.root / "chroma"`）。
	ChromaDirName = "chroma"
	// CollectionName 向量集合名（`rag/store.py` 的 `get_or_create_collection("kb_docs")`）。
	CollectionName = "kb_docs"
	// HNSWSpace 余弦空间（`metadata={"hnsw:space": "cosine"}`）。
	HNSWSpace = "cosine"
	// EmbeddingModelDefault 本地模式的默认模型；API 模式使用 EmbeddingAPIModelDefault。
	EmbeddingModelDefault = "sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2"
	EmbedCacheEnv         = "DEPLOYFIX_EMBED_CACHE"
	// TokenEnv GitHub Search API 的令牌环境变量（`os.environ.get("GITHUB_TOKEN", "")`）。
	TokenEnv = "GITHUB_TOKEN"
	// IssueURLPrefix GitHub Search API 的地址前缀（逐字）。
	IssueURLPrefix = "https://api.github.com/search/issues?q="
	// IssueAccept / IssueUserAgent 两个固定请求头（逐字）。
	IssueAccept    = "application/vnd.github+json"
	IssueUserAgent = "deployfix"
	// IssueTimeoutSeconds `urlopen(..., timeout=12)`（逐字）。
	IssueTimeoutSeconds = 12.0
	// IssueTitleChars / IssueBodyChars 结果裁剪（`title[:120]` / `(body or "")[:400]`）。
	IssueTitleChars = 120
	IssueBodyChars  = 400
	// IssueWordsLimit / IssueWordMin / IssueWordMax 查询词的门槛（`[:4]` 与 `3 <= len <= 24`）。
	IssueWordsLimit = 4
	IssueWordMin    = 3
	IssueWordMax    = 24
	// SearchTopKDefault `KnowledgeBase.search` 的默认 top_k 与"取 2×top_k"的倍数。
	SearchTopKDefault    = 5
	SearchTopKMultiplier = 2
	// SearchWordsLimit 送给 BM25 的词上限（`" ".join(query.split()[:30])`）。
	SearchWordsLimit = 30
	// SignatureNormalizedChars 返回体里 `normalized` 的截断长度（`[:200]`）。
	SignatureNormalizedChars = 200
	// RawErrorFallbackChars 归一化文本为空时的兜底长度（`raw_error[:300]`）。
	RawErrorFallbackChars = 300
	// BM25MinWordLen / BM25MaxWords `_escape` 的过滤门槛（trigram 最小匹配长度 3）。
	BM25MinWordLen = 3
	BM25MaxWords   = 12
	// BM25NoMatchQuery 一个词都没有时用的假查询串（保证 FTS5 MATCH 不报语法错）。
	BM25NoMatchQuery = "zznope"
	// BM25TextChars / BM25ScoreDigits 命中文档正文与分数的形状（`text[:400]` / `round(score, 4)`）。
	BM25TextChars   = 400
	BM25ScoreDigits = 4
	// HybridScoreDigits RRF 融合分数的舍入位数（`round(score, 6)`）。
	HybridScoreDigits = 6
	// RRFK RRF 的 K（`RRF_K = 60.0`）。
	RRFK = 60.0
	// WeightDense / WeightBM25 RRF 的两路权重（0.6 / 0.4）。
	WeightDense = 0.6
	WeightBM25  = 0.4
	// ChunkSizeDefault / ChunkOverlapDefault 分块窗口（500 / 50 重叠）。
	ChunkSizeDefault    = 500
	ChunkOverlapDefault = 50
)

const CountCasesSQL = capabilities.KBCountSQL

const BM25SearchSQL = "SELECT doc_id, title, url, text, bm25(kb_fts) AS score" +
	" FROM kb_fts WHERE kb_fts MATCH ? ORDER BY score LIMIT ?"

// CaseBySignatureSQL / CaseByIDSQL / ListCasesSQL / ListCasesByStatusSQL / SignatureHitsSQL
// 是只读查询面的五条 SQL（逐字照抄 `kb/db.py`）。
const (
	CaseBySignatureSQL   = "SELECT * FROM cases WHERE sig_hash=?"
	CaseByIDSQL          = "SELECT * FROM cases WHERE id=?"
	ListCasesSQL         = "SELECT * FROM cases ORDER BY created_at DESC LIMIT ?"
	ListCasesByStatusSQL = "SELECT * FROM cases WHERE status=? ORDER BY created_at DESC LIMIT ?"
	SignatureHitsSQL     = "SELECT hit_count FROM error_sigs WHERE sig_hash=?"
)

const EnvAllowNetwork = "DEPLOYFIX_KB_ALLOW_NETWORK"

const EnvAllowWrite = "DEPLOYFIX_KB_ALLOW_WRITE"

func GateNote(env string) string {
	return "（未执行：闸门未开：" + env + "=1）"
}

// GateClosedError 生产原语在闸门关着时交回的 error。
type GateClosedError struct {
	Env  string
	What string
}

func (e GateClosedError) Error() string {
	return e.What + "未执行（闸门未开：" + e.Env + "=1）"
}

func (e GateClosedError) Is(target error) bool {
	switch other := target.(type) {
	case GateClosedError:
		return other.Env == e.Env
	case *GateClosedError:
		return other != nil && other.Env == e.Env
	}
	return false
}

// ErrNetworkGateClosed 出网闸门关着（`errors.Is` 判等用）。
var ErrNetworkGateClosed = GateClosedError{Env: EnvAllowNetwork, What: "GitHub Search API 检索"}

var ErrWriteGateClosed = GateClosedError{Env: EnvAllowWrite, What: "写知识库（kb.db）"}

// GateClosedNetwork 如实回答"出网闸门是不是关着"。
func GateClosedNetwork(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowNetwork)
}

// GateClosedWrite 如实回答"写闸门是不是关着"。
func GateClosedWrite(getenv func(string) string) bool {
	return !gateenv.On(getenv, EnvAllowWrite)
}

// ── 注入面 ──────────────────────────────────────────────────────────────────

// Row 是一行查询结果（列序，与 Python 的 tuple 同形）。
type Row []any

// SQLiteCursor 对应 `conn.execute(...)` 拿到的 cursor（`fetchone` / `fetchall`）。
type SQLiteCursor interface {
	FetchOne() (Row, bool, error)
	FetchAll() ([]Row, error)
}

type SQLiteConn interface {
	Execute(sql string, args ...any) (SQLiteCursor, error)
	Close()
}

// SQLiteExecer 是写面需要的最小 DML 原语。生产连接额外实现它，用来把多语句
// （尤其向量表建立与逐块写入）钉在同一连接上；只读连接不实现。
type SQLiteExecer interface {
	Exec(sql string, args ...any) (int64, error)
}

// SQLiteTx is the optional transaction surface used when several FTS/chunk
// writes must commit or roll back together. It deliberately embeds the normal
// connection contract so existing query helpers work unchanged.
type SQLiteTx interface {
	SQLiteConn
	Commit() error
	Rollback() error
}

// SQLiteTransactor is implemented by the pinned production write connection.
// Read-only connections and legacy fakes remain valid because they do not
// implement it.
type SQLiteTransactor interface {
	Begin() (SQLiteTx, error)
}

type SQLiteDB interface {
	Open(dsn string) (SQLiteConn, error)
}

type FS interface {
	IsFile(path string) bool
	IsDir(path string) bool
}

type HTTPGet struct {
	URL            string
	Headers        [][2]string
	TimeoutSeconds float64
}

type HTTPFunc func(req HTTPGet) ([]byte, error)

// VectorStore 是向量库的接缝（`rag/store.py::VectorStore` 的检索面）。
type VectorStore interface {
	Search(query string, topK int) ([]*pyjson.Object, error)
}

type Embedder struct {
	Cfg       map[string]any
	ModelName string
}

func NewEmbedder(cfg map[string]any) *Embedder {
	name := EmbeddingModelDefault
	if value, ok := cfg["model"]; ok && truthy(value) {
		name = pyStr(value)
	}
	return &Embedder{Cfg: cfg, ModelName: name}
}

// VectorDepsMissing 是"可选向量依赖没装"（`rag/store.py::VectorDepsMissing` 的对位）。
//
// 文案会原样展示给用户，因此必须点明实际需要的 API embedding 配置。
type VectorDepsMissing struct {
	Missing string
	Cause   error
}

func (e VectorDepsMissing) Error() string {
	return "向量检索需要可用的 embedding 配置（缺少 " + e.Missing + "）：" +
		"设置 [embedding].mode=\"api\"、api_base、api_model，并把 [kb].vector 设为 true；" +
		"远程服务另需 api_key 或 DEPLOYFIX_EMBED_KEY（回环地址可省略）。" +
		"未配置时仍可使用纯 BM25 关键词检索（中文可命中），只是没有语义召回。"
}

func (e VectorDepsMissing) Unwrap() error { return e.Cause }

type Deps struct {
	// FS 只读探路（`Path.is_file` / `Path.is_dir`）。
	FS     FS
	SQLite SQLiteDB
	// ExpandUser `os.path.expanduser`（HOME 是机器状态）。
	ExpandUser func(path string) string
	HTTP       HTTPFunc
	// Env `os.environ`（`GITHUB_TOKEN`）。
	Env     func(name string) string
	GateEnv func(string) string
	// NewVectorStore `rag.store.VectorStore(path, embedder)`（未配置/缺 key 时返回降级原因）。
	NewVectorStore func(root string, embedder *Embedder) (VectorStore, error)
}

func (d Deps) Require() Deps {
	missing := []string{}
	add := func(absent bool, name string) {
		if absent {
			missing = append(missing, name)
		}
	}
	add(d.FS == nil, "FS")
	add(d.SQLite == nil, "SQLite")
	add(d.ExpandUser == nil, "ExpandUser")
	add(d.HTTP == nil, "HTTP")
	add(d.Env == nil, "Env")
	add(d.GateEnv == nil, "GateEnv")
	add(d.NewVectorStore == nil, "NewVectorStore")
	if len(missing) > 0 {
		panic("kb: Deps 装配不全，缺：" + strings.Join(missing, "、") +
			"（缺 SQLite 检索恒为空、缺 GateEnv 出网闸门判定失效、" +
			"缺 NewVectorStore 向量降级分支永远走不到 —— 全是假结论）")
	}
	return d
}

// InjectionPointCount 是 `Deps` 的注入点个数（装配守卫用它钉"别悄悄少一个"）。
func InjectionPointCount() int { return 7 }

func asTable(value any) map[string]any {
	out := map[string]any{}
	switch typed := value.(type) {
	case nil:
		return out
	case map[string]any:
		for key, item := range typed {
			out[key] = item
		}
	case *pyjson.Object:
		if typed == nil {
			return out
		}
		for _, field := range typed.Fields() {
			out[field.Key] = field.Value
		}
	}
	return out
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case string:
		return typed != ""
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) != 0
	case map[string]any:
		return len(typed) != 0
	case *pyjson.Object:
		return typed != nil && typed.Len() != 0
	default:
		if number, ok := value.(json.Number); ok {
			parsed, err := strconv.ParseFloat(number.String(), 64)
			return err != nil || parsed != 0
		}
		return true
	}
}

func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return pyjson.FormatFloat(typed)
	default:
		if number, ok := value.(interface{ String() string }); ok {
			return number.String()
		}
		return ""
	}
}

func pyRound(value float64, digits int) float64 {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	out, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return out
}

var NotMigratedModules = []struct {
	Module string
	Reason string
}{
	{"`kb/db.py::KBStore.record_signature`",
		"报错签名计数（`INSERT INTO error_sigs … ON CONFLICT DO UPDATE SET hit_count + 1`）" +
			"**还没有写面入口** —— 参考实现里它**一个调用方都没有**（全仓库 grep 零命中），" +
			"所以判据面也是零：谁要给 `deployfix kb` 加一条'签名热度'命令，照 `write.go` 的" +
			"形状补一条即可（SQL 与参数在 `kb/db.py` 里逐字可抄）"},
	{"`kb/search.py` 的 `_rerank`（fastembed `TextRerank` 重排）",
		"重排属'锦上添花'：参考实现**缺 fastembed 时本来就 `return hits`**（原样返回）。" +
			"Go 版没有 fastembed → 永远走那条既有分支。**装机差异**：装了 fastembed 的机器上" +
			"Python 版会重排、Go 版不会（登记在 docs §12.23）"},
	{"`rag/store.py` 的本地向量后端（chromadb / fastembed / `model_cache_dir`）",
		"Go 版不打包本地 ONNX 推理；已迁的是 OpenAI-compatible `/embeddings` + `kb.db` 内的 " +
			"`kb_vectors` 后端。缺 embedding API 配置/key 时仍按参考实现抛 `VectorDepsMissing` " +
			"并降级 BM25（`prompt.md` §3.13 / §4.1 P5 行：'缺依赖时降级 BM25（与现状一致），不许因此崩'）"},
}

func NotMigratedNames() []string {
	out := make([]string, 0, len(NotMigratedModules))
	for _, item := range NotMigratedModules {
		out = append(out, item.Module)
	}
	return out
}

// ── 落痕哨兵（各层自证，互不掩盖）───────────────────────────────────────────

var (
	networkCalls      atomic.Int64
	vectorBackendSeen atomic.Int64
	writeCalls        atomic.Int64
)

// NetworkCalls 生产出网原语真的发了几次请求（闸门被绕开的唯一观测点）。
func NetworkCalls() int64 { return networkCalls.Load() }

func VectorBackendCalls() int64 { return vectorBackendSeen.Load() }

// WriteCalls 生产写原语真的碰了几次机器（建目录 + 开写连接）。
func WriteCalls() int64 { return writeCalls.Load() }

func ResetSentinels() {
	networkCalls.Store(0)
	vectorBackendSeen.Store(0)
	writeCalls.Store(0)
}

// errNetworkGateClosed 供内部 `errors.Is` 判断（导出单例的别名）。
var errNetworkGateClosed = ErrNetworkGateClosed

// isNetworkGateClosed 如实回答"这个 error 是不是出网闸门关着"。
func isNetworkGateClosed(err error) bool {
	if err == nil {
		return false
	}
	var closed GateClosedError
	if errors.As(err, &closed) {
		return closed.Env == EnvAllowNetwork
	}
	return false
}
