// Package kb 是**知识库检索面**（参考实现 `kb/{search,db,models}.py` + `rag/{bm25,chunker,hybrid,store}.py`
// 里**不出网、不依赖向量后端**的那一半，共 772 行里的本地面）。
//
// 它回答的是 **`internal/tools` 的 `kb_search` 工具真正要问的事**：
// 「这条报错以前修过吗 / 在别人的仓库里被报过吗」——
//
//	extract_signature(报错文本)                 签名（**复用 `internal/errs`**，那是唯一一份）
//	KBStore.GetCaseBySignature(sig_hash)       签名 fast-path：**先查自建案例**
//	BM25Index.Search(words, top_k*2)           SQLite **FTS5 trigram** 的关键词检索
//	MergeScores(dense, bm25, …)                RRF 融合（K=60，权重 0.6/0.4）
//	SearchProjectIssues(repo, 报错)            GitHub Search API（**真出网**，见下面的闸门）
//
// # ⚠ 两条不可让步的纪律
//
//  1. **检索面只读**：`Deps.SQLite` 拿到的永远是 `file:<db>?mode=ro`。
//     参考实现的 `KBStore.__init__` / `BM25Index.__init__` 会建表 + `_migrate_legacy_fts` +
//     写回，`kb/db.py` 还有 `upsert_case` / `set_case_status` / `add_vote` / `record_signature`，
//     `rag/bm25.py` 还有 `add` —— 那些是**写面**，走**另一条**注入面
//     （`HarvestDeps`（`harvest.go`）/ `IngestDeps`（`ingest.go`）），它们打开的是
//     `file:<db>?mode=rwc` 且**闸门挂在写原语上**（`DEPLOYFIX_KB_ALLOW_WRITE`）。
//     检索面注入点 `SQLite.Open` 拿到的是**裸路径**（与 `sqlite3.connect(db_path)` 逐字同形），
//     由**生产实现**把它翻成只读 DSN；写成可写会在
//     `TestReadOnlyDSNAndWritesRejected` 当场红。
//  2. **出网默认关着**：`SearchProjectIssues` / `GithubFetchSync` 打的都是 GitHub API。
//     生产 HTTP 原语挂 `DEPLOYFIX_KB_ALLOW_NETWORK`（默认关），关着时**进门第一步**
//     就如实回"这一步没做（闸门未开：…=1）" —— **不返回**参考实现里
//     "试过了但没结果"那个形状（那会让用户以为机器上真的查过了）。
//     落痕哨兵 `NetworkCalls()` 关着时恒 0。
//
// # 三条注入面（各一张表，互不掩盖）
//
//	Deps（7）          检索面：只读连接 / 只读探路 / 出网 / 降级向量后端
//	HarvestDeps（10）  落案例 + 知识库写面（`write.go`：upsert / set_case_status /
//	                   add_vote / drop_docs / index_docs / count_cases）
//	IngestDeps（10）   摄取面（`ingest.go`：状态库写连接 + 时钟 + 限流 sleep）
//
// 三张表**各自** `Require()` 逐项点名，各有 `InjectionPointCount()` 与装配守卫；
// 后两张**嵌入**第一张（同一个 `kb.db`、同一个 `~` 展开、同一道写闸门 —— 分开写必然漂移）。
//
// # 向量后端：可选 API embeddings + 本地 SQLite 向量表
//
// `[kb].vector=true` 且 `[embedding].mode="api"`、`api_base`、`api_model` 与 key
// 齐全时，生产装配使用 OpenAI-compatible `/embeddings` 生成向量，并存入同一个
// `kb.db` 的 `kb_vectors`；检索时为 dense + sparse RRF。默认纯 BM25；缺配置/key
// 时仍由 `VectorDepsMissing` 降级并记录原因，不因可选能力缺失而崩。
//
// # 注入面（`Deps` 的 7 个注入点，`Require()` 逐项点名，docs §10.4 第 69 条）
//
//	FS              `Path.is_file` / `Path.is_dir`（只读探路；本层不 mkdir、不写）
//	SQLite          `sqlite3.connect`（**生产实现翻成只读 DSN**）
//	ExpandUser      `os.path.expanduser`（HOME 是跑测试这台机器的状态）
//	HTTP            `urllib.request.urlopen`（**生产实现挂出网闸门**）
//	Env             `os.environ`（`GITHUB_TOKEN`）
//	GateEnv         读闸门环境（单测/验收传"全空"以只跑关着的那条路）
//	NewVectorStore  `rag.store.VectorStore(...)`（生产：API embeddings + `kb_vectors`）
//
// # 复用谁（不重造判据）
//
//	internal/errs      `ExtractSignature`（`errors/signature.py` 的签名口径只有那一份）
//	internal/pytext    `PosixPathNormalize` / `PosixPathJoin` / `TruncateRunes` / `Quote`
//	internal/pyjson    `*pyjson.Object`（用户可见的返回体必须**保序**，docs §10.4 第 77 条）
//	internal/capabilities `KBCountSQL`（"有多少条案例"这条计数语句的**单一事实来源**；
//	                   能力表的 `kb.cases` 与本层用的是同一条，别抄第二份）
//	internal/hostpath  宿主路径词法（**别写第四份**，docs §10.4 第 122 条）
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

// ── 常量（进金标 `constants` 组）─────────────────────────────────────────────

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
	// EmbedCacheEnv `rag/store.py::model_cache_dir` 认的缓存目录环境变量（只登记，不迁）。
	EmbedCacheEnv = "DEPLOYFIX_EMBED_CACHE"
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

// CountCasesSQL 是"这台机器上有多少条案例"的计数语句 —— **就是 `internal/capabilities` 那一条**
// （单一事实来源：能力表的 `kb.cases` 与本层用的是同一条语句，抄第二份必然漂移）。
const CountCasesSQL = capabilities.KBCountSQL

// BM25SearchSQL 是 BM25 检索读的那条 SQL（**逐字照抄** `rag/bm25.py::BM25Index.search`）。
//
// 它进金标 `calls`：**"读了哪张表、排序口径是什么"就是契约**（换个表就是另一个结果，
// 换个排序就是"打分/排序口径被改"）。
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

// ── 闸门（默认关着；挂在**生产原语**上，docs §10.4 第 108 条）─────────────────

// EnvAllowNetwork 闸门：真发起 GitHub Search API 请求。
//
// 命名沿用既有家族（`DEPLOYFIX_<层>_ALLOW_NETWORK`），但**这是一个新的环境变量** ——
// 它与 `internal/tools` 的 `DEPLOYFIX_TOOLS_ALLOW_NETWORK`、`internal/verify` 的
// `DEPLOYFIX_VERIFY_ALLOW_NETWORK` 是三道**不同的**闸门（探测目标不同：
// 工具层的 http_probe 探用户给的地址、verify 探本机端口、本层打 GitHub）。
const EnvAllowNetwork = "DEPLOYFIX_KB_ALLOW_NETWORK"

// EnvAllowWrite 闸门：**写知识库**（`kb.db` 建表 / 落案例 / 写 FTS 索引）。
//
// P3 第十四块新增（落案例那条链）：命名沿用家族（`DEPLOYFIX_<层>_ALLOW_WRITE`），
// 与既有的每一道写闸门（deps / selfcheck / packaging / engine / install / agent /
// winservice）**都不同名** —— 撞名 = 用户开一道连带开了另一道。
// 它挂在**生产写原语**上（`systemSQLiteWrite.Open`）：关着时连父目录都不建、文件都不开。
const EnvAllowWrite = "DEPLOYFIX_KB_ALLOW_WRITE"

// GateNote 是"这一步没做，因为闸门关着"的如实措辞（**点名环境变量**）。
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

// Is 让 `errors.Is(err, ErrNetworkGateClosed)` 按**闸门名**判等（值类型）。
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

// ErrWriteGateClosed 写闸门关着（`errors.Is` 判等用）：**一个目录都不建、一个文件都不开**。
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

// SQLiteConn 对应一条 `sqlite3.Connection`（本层只用 `execute` 与 `close`）。
//
// **只读**：生产实现拿到的是 `file:<db>?mode=ro` 的连接，任何写语句都会被 SQLite 拒绝。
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

// SQLiteDB 对应 `sqlite3.connect(db_path)` —— 拿一个连接（或错误）。
//
// 参数是**裸路径**（与参考实现逐字同形）；把它翻成只读 DSN 是**生产实现**的责任
// （`ReadOnlyDSN`），于是金标里 `opens` 记的仍是参考实现那个路径。
type SQLiteDB interface {
	Open(dsn string) (SQLiteConn, error)
}

// FS 是本层用到的文件系统原语（**只有读面**）：`Path.is_file` / `Path.is_dir`。
type FS interface {
	IsFile(path string) bool
	IsDir(path string) bool
}

// HTTPGet 是一次出网请求的入参（对应参考实现拼出来的 `Request` + `urlopen(..., timeout=12)`）。
type HTTPGet struct {
	URL            string
	Headers        [][2]string
	TimeoutSeconds float64
}

// HTTPFunc 是"发一次 HTTP 请求并拿到 body"的生产原语（**闸门挂在它的生产实现上**）。
type HTTPFunc func(req HTTPGet) ([]byte, error)

// VectorStore 是向量库的接缝（`rag/store.py::VectorStore` 的检索面）。
type VectorStore interface {
	Search(query string, topK int) ([]*pyjson.Object, error)
}

// Embedder 是 `rag/store.py::Embedder` 的配置面（模型名 + 原始配置）。
// Go 生产后端只实现 OpenAI-compatible HTTP embeddings；本地 ONNX 模式明确降级 BM25。
type Embedder struct {
	Cfg       map[string]any
	ModelName string
}

// NewEmbedder 复刻 `Embedder.__init__`（默认模型与 `DEFAULT_CONFIG_TOML` 对齐）。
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

// Unwrap 让 `errors.Is/As` 能回到根因（对应 Python 的 `__cause__`）。
func (e VectorDepsMissing) Unwrap() error { return e.Cause }

// Deps 是本层的注入面（7 个注入点，全部必填 —— 零值 = 装配缺口）。
type Deps struct {
	// FS 只读探路（`Path.is_file` / `Path.is_dir`）。
	FS FS
	// SQLite `sqlite3.connect`（**生产实现翻成只读 DSN**）。
	SQLite SQLiteDB
	// ExpandUser `os.path.expanduser`（HOME 是机器状态）。
	ExpandUser func(path string) string
	// HTTP 出网原语（**生产实现挂闸门**）。
	HTTP HTTPFunc
	// Env `os.environ`（`GITHUB_TOKEN`）。
	Env func(name string) string
	// GateEnv 读闸门环境（生产 = `os.Getenv`；单测/验收传"全空"以只跑关着的那条路）。
	GateEnv func(string) string
	// NewVectorStore `rag.store.VectorStore(path, embedder)`（未配置/缺 key 时返回降级原因）。
	NewVectorStore func(root string, embedder *Embedder) (VectorStore, error)
}

// Require 断言每一个注入点都接上了 —— 缺哪个就点哪个的名。
//
// **必须逐项写 `== nil`**，不能装进 `any` 再判空（docs §10.4 第 69 条：
// 值类型装箱进 `any` 之后永远不等于 nil）。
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

// ── 小工具（config 取值：map 与保序对象两种口径都要认）──────────────────────

// asTable 把 `map[string]any` / `*pyjson.Object` 都当成映射看（缺 → 空表）。
//
// 为什么两种都要认：`config` 在 CLI 里是 `map[string]any`（toml 解出来），
// 在 HTTP 那条路上是 `pyjson.Decode` 出来的**保序对象** —— 两条路的类型不同、语义相同。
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

// truthy 复刻 Python 的真值判定：空容器/空串/0/false/None 为假。
//
// **容器与 `json.Number` 两档必须有**：配置是从 TOML / JSON 解出来的
// （`vector = 0` 与 `vector = false` 在 Python 里同样是假），而真解码器给的数字是
// `json.Number`（docs §10.4 第 158 条：漏了它 `"0"` 会被当成"有个值"）。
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

// pyStr 复刻 `str(value)`（本层只遇到这几种：字符串/布尔/整数/浮点/JSON 数字）。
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

// pyRound 复刻 Python 的 `round(x, ndigits)`（十进制半偶舍入），返回 `float`。
//
// 为什么不能直接用 `math.Round`：那是"半远离零"，`round(-1.23455, 4)` 的边界会差一档；
// `strconv.FormatFloat(x, 'f', n, 64)` 走的是**正确舍入（半偶）**，与 CPython 的 `round` 同口径。
func pyRound(value float64, digits int) float64 {
	text := strconv.FormatFloat(value, 'f', digits, 64)
	out, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return value
	}
	return out
}

// ── 未迁移的响亮登记（点名模块；**绝不静默返回成功值**）─────────────────────

// NotMigratedModules 是本层**如实的缺口清单**（每条：模块 + 为什么 + 用户会看到什么）。
//
// 判据来自工作纪律"接不上就响亮登记'未迁移'（点名模块、用户可见）"：
// `kb_search` 这一条链上**跑得到**的部分全都迁完了，没有替身桩；
// 下面这些是**还没接的**与**可选依赖那一档**，参考实现自己在缺依赖时也走降级分支。
//
// **P3 第十四块销账两条（订正、不删历史）**：
//   - 「`kb/db.py` 的写面（建表 / upsert_case / …）」：建表 + `upsert_case`（含打码）
//     已迁进 `internal/kb/harvest.go`（`CaseSchemaScript` / `upsertCase`）；
//   - 「`rag/bm25.py` 的写面（`__init__` 建表 / `_migrate_legacy_fts` / `add`）」：**整条已迁**
//     （`ensureFTSSchema` / `migrateLegacyFTS` / `addDoc`），登记**删掉**。
//
// **第十一批 G 轨销账两条（订正、不删历史）**：
//   - 「`kb/db.py` 的其余写面（`set_case_status` / `add_vote` / `record_signature`）」：
//     前两条已迁进 `internal/kb/write.go`（`WriteStore.SetCaseStatus` / `AddVote` +
//     命令体入口 `SetCaseStatus` / `AddVote`）；**`record_signature` 单独留档**（见下一条）；
//   - 「`kb/ingest.py`（GitHub Issues 摄取）」：**整条已迁**（`internal/kb/ingest.go`：
//     `BuildSearchQueries` / `GithubFetchSync` / `QualityGate` / `IngestGithub`），
//     出网闸门 `DEPLOYFIX_KB_ALLOW_NETWORK` + 写闸门 `DEPLOYFIX_KB_ALLOW_WRITE`，登记**删掉**；
//   - 「`kb/search.py::KnowledgeBase.drop_docs` / `index_docs`」：已迁
//     （`write.go::WriteStore.DropDocs` / `IndexDocs`）；
//   - 「`kb/search.py::KnowledgeBase.reindex`」：**整条已迁**（`reindex.go::Reindex`；
//     原生 SQLite 向量后端从 `kb_fts` 重嵌入，仍然受写闸门保护）。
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

// NotMigratedNames 是缺口清单的模块名（装配守卫 / 真机验收按它逐条对账）。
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
	// writeCalls 生产**写**原语真的碰了几次机器（建目录 + 开写连接算一次；闸门关着时恒 0）。
	writeCalls atomic.Int64
)

// NetworkCalls 生产出网原语真的发了几次请求（闸门被绕开的唯一观测点）。
func NetworkCalls() int64 { return networkCalls.Load() }

// VectorBackendCalls 生产向量后端原语真的被问了几次"装没装"
// （`NewVectorStore` 每次调用 +1；它**绝不** import chromadb/fastembed）。
func VectorBackendCalls() int64 { return vectorBackendSeen.Load() }

// WriteCalls 生产写原语真的碰了几次机器（建目录 + 开写连接）。
func WriteCalls() int64 { return writeCalls.Load() }

// ResetSentinels 把落痕哨兵清零（单测 / 验收分段测量用；生产代码不调）。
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
