package kb

import "errors"

// ReindexSelectSQL 是向量重建读取全部块的语句。
const ReindexSelectSQL = "SELECT doc_id, title, url, text FROM kb_fts ORDER BY doc_id"

// ReindexSource 是重建向量时逻辑上的来源标签（`"kb"`）。
const ReindexSource = "kb"

const (
	ReindexDisabledMessage = "当前未启用向量检索（默认纯 BM25，不需要向量索引）"
	ReindexNoNeedMessage   = "纯 BM25 无需 reindex：案例/文档入库即被检索到"
)

var ErrVectorReindexNotMigrated = errors.New(
	"kb: 注入的向量后端不支持 Rebuild —— 请使用 SQLiteVectorStore，" +
		"纯 BM25 模式不需要 reindex")

func (kb *KnowledgeBase) Reindex() (int, error) {
	if kb == nil || kb.Vector == nil {
		return 0, nil
	}
	if GateClosedWrite(kb.deps.GateEnv) {
		return 0, ErrWriteGateClosed
	}
	if kb.VectorIndex != nil {
		return kb.VectorIndex.Rebuild()
	}
	return 0, ErrVectorReindexNotMigrated
}
