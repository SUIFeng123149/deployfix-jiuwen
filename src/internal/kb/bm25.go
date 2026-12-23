package kb

import (
	"crypto/sha1"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// BM25 关键词索引（参考实现 `rag/bm25.py` 82 行）的**只读面**。
//
// 索引本体就是 SQLite 的 **FTS5 虚表**（`tokenize='trigram'`，中文按 3 字滑窗切分，
// 所以"端口 冲突"能命中"端口冲突"）—— Go 侧**不重造打分公式**，而是把**同一条 SQL**
// 交给同一个 SQLite 引擎（`modernc.org/sqlite` 纯 Go 驱动，FTS5 + trigram 已 spike 验证：
// `_scratch/spike_fts5*.sh` 在**真 kb.db** 上与 Python 的 `bm25()` 命中与排序逐行一致）。
//
// 为什么必须这样：`bm25()` 的打分口径是 SQLite 的（k1=1.2 / b=0.75 / 负数分数），
// 手写一个"差不多"的 BM25 会让"排序"这一维与参考实现分叉 —— 而排序**是用户可见的**
// （LLM 拿到的前 5 条来源顺序就是它）。金标把**读的那条 SQL 与参数**逐字冻住，
// 于是"换表 / 换排序 / 改打分"这一步在 Go 侧当场红。
//
// 写面（`__init__` 建表 / `_migrate_legacy_fts` / `add`）**不迁**：那是往 `kb.db` 写。

// BM25Index 是 `rag/bm25.py::BM25Index` 的只读对位（连接同样"打开一次、复用"）。
type BM25Index struct {
	deps   Deps
	dbPath string
	conn   SQLiteConn
}

// NewBM25Index 打开一个连接（`sqlite3.connect(db_path)`；**生产实现给只读连接**）。
func NewBM25Index(deps Deps, dbPath string) (*BM25Index, error) {
	conn, err := deps.SQLite.Open(dbPath)
	if err != nil {
		return nil, err
	}
	return &BM25Index{deps: deps, dbPath: dbPath, conn: conn}, nil
}

// Close 关掉这条连接。
func (b *BM25Index) Close() {
	if b != nil && b.conn != nil {
		b.conn.Close()
		b.conn = nil
	}
}

// Search 复刻 `BM25Index.search(query, top_k=10)`：返回
// `[{doc_id, title, url, text, score}]`，`text` 截到 400 字、`score` 是 `round(bm25(), 4)`。
//
// 两处照抄：
//   - **查询失败如实回空**（参考实现 `except sqlite3.OperationalError: return []`）——
//     Go 侧把该接口的**任何** error 都按"读不出来"折成空表（与 `internal/capabilities`
//     的同一条登记同口径：Go 的 error 没有"只有 OperationalError 才吞"这种形状）；
//   - **行与列数对不上就响亮报错**（参考实现是元组解包 `ValueError`，**不在** try 里，
//     会一路冒到调用方）—— 静默跳过会让"库坏了"看起来像"没命中"。
func (b *BM25Index) Search(query string, topK int) ([]*pyjson.Object, error) {
	escaped := EscapeQuery(query)
	cursor, err := b.conn.Execute(BM25SearchSQL, escaped, topK)
	if err != nil {
		return []*pyjson.Object{}, nil
	}
	rows, err := cursor.FetchAll()
	if err != nil {
		return []*pyjson.Object{}, nil
	}
	out := make([]*pyjson.Object, 0, len(rows))
	for _, row := range rows {
		if len(row) != 5 {
			return nil, ErrRowShape
		}
		out = append(out, pyjson.NewObjectFrom(
			pyjson.F("doc_id", rowText(row[0])),
			pyjson.F("title", rowValue(row[1])),
			pyjson.F("url", rowValue(row[2])),
			pyjson.F("text", pytext.TruncateRunes(rowText(row[3]), BM25TextChars)),
			pyjson.F("score", pyRound(rowFloat(row[4]), BM25ScoreDigits)),
		))
	}
	return out, nil
}

// EscapeQuery 复刻 `BM25Index._escape`：把查询串折成 FTS5 的 `"词1" AND "词2"`。
//
// 三条口径（**都是判据**）：
//   - 只留 `[\w\u4e00-\u9fff]+` 的连续段（带标点的 token，如 `0.0.0.0:8080` / `bind:`，
//     在 trigram 分词后无法作为短语匹配，会让整条 AND 查询落空 —— 必须过滤）；
//   - 长度按**码点**算，`>= 3`（trigram 最小匹配长度），上限 **12** 个词；
//   - 一个词都不剩时给 `zznope`（保证 MATCH 不报语法错）。
func EscapeQuery(query string) string {
	words := []string{}
	current := []rune{}
	flush := func() {
		if len(current) >= BM25MinWordLen {
			words = append(words, string(current))
		}
		current = nil
	}
	for _, char := range query {
		if isWordRune(char) {
			current = append(current, char)
			continue
		}
		flush()
	}
	flush()
	if len(words) > BM25MaxWords {
		words = words[:BM25MaxWords]
	}
	if len(words) == 0 {
		return BM25NoMatchQuery
	}
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, "\""+word+"\"")
	}
	return strings.Join(quoted, " AND ")
}

// isWordRune 是 Python `[\w\u4e00-\u9fff]` 的 Go 对位。
//
// Python 的 `\w` 是 Unicode 语义（字母 / 数字 / 下划线），Go 的 `\w` 只有 ASCII ——
// 所以这里显式用 `unicode.IsLetter || unicode.IsDigit || '_'`（CJK 由 IsLetter 覆盖）。
// **登记在案**：Python 的 `\w` 还包含 `Nl`/`No` 类字符（如 `²`），Go 的这两个谓词不含；
// 那种字符在报错文本里出现得极少，且落到"被当分隔符"那一侧（与参考实现同向：都会被丢）。
func isWordRune(char rune) bool {
	if char == '_' {
		return true
	}
	return unicode.IsLetter(char) || unicode.IsDigit(char)
}

// DocIDFor 复刻 `rag/bm25.py::doc_id_for`：`sha1(f"{source}|{url}|{chunk_index}")[:16]`。
func DocIDFor(source string, url string, chunkIndex int) string {
	sum := sha1.Sum([]byte(source + "|" + url + "|" + strconv.Itoa(chunkIndex)))
	return hex.EncodeToString(sum[:])[:16]
}

// ── 行取值小工具（Python 的 duck typing：值可能是 None / str / int / float）────────

func rowText(value any) string {
	if value == nil {
		return ""
	}
	return pyStr(value)
}

func rowValue(value any) any { return value }

func rowFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	default:
		if number, ok := value.(interface{ String() string }); ok {
			if parsed, err := strconv.ParseFloat(number.String(), 64); err == nil {
				return parsed
			}
		}
	}
	return 0
}
