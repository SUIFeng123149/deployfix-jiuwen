package kb

import "errors"

// `kb reindex`：参考实现 `kb/search.py::KnowledgeBase.reindex`
// + `cli/main.py::kb_reindex` 的命令体。
//
// # 参考实现怎么写的
//
//	class KnowledgeBase:
//	    def reindex(self) -> int:
//	        if self.vector is None:
//	            return 0                      # ← **降级**：bm25 模式没有向量库可重建
//	        self.vector.rebuild()
//	        rows = self.bm25.conn.execute(
//	            "SELECT doc_id, title, url, text FROM kb_fts ORDER BY doc_id").fetchall()
//	        …
//
//	# cli/main.py::kb_reindex
//	    if kb.vector is None:
//	        console.print("当前未启用向量检索（默认纯 BM25，不需要向量索引）")
//	        if kb.vector_error:
//	            console.print(kb.vector_error)      # ← VectorDepsMissing 的**逐字**文案
//	        console.print("纯 BM25 无需 reindex：案例/文档入库即被检索到")
//	        return
//
// # Go 侧落哪一半
//
// `vector is None` 那一支**照抄**：返回 0、不报错；原因是 `VectorError`
// （`VectorDepsMissing`，文案在 `system.go` 里逐字照抄 `rag/store.py`）。
// 配置了 API embedding 时，原生 SQLiteVectorStore 会从 kb_fts 重嵌入全部块并替换
// 当前模型的旧向量；未配置时仍走降级分支（纯 BM25）。其它未知后端响亮报"未迁移"，
// 避免把"不知道怎么写"伪装成"重建成功、0 条"。

// ReindexSelectSQL 是向量重建读取全部块的语句。
const ReindexSelectSQL = "SELECT doc_id, title, url, text FROM kb_fts ORDER BY doc_id"

// ReindexSource 是重建向量时逻辑上的来源标签（`"kb"`）。
const ReindexSource = "kb"

// ReindexDisabledMessage / ReindexNoNeedMessage 是 `deployfix kb reindex` **降级分支**
// 的逐字文案（参考实现 `cli/main.py::kb_reindex`）。
//
// 命令体由 H 轨接线：`if kb.Vector == nil` 时按顺序打这两句 + `kb.VectorError`，
// **不要**在 CLI 里另抄一份字面量（抄第二份必然漂移）。
const (
	ReindexDisabledMessage = "当前未启用向量检索（默认纯 BM25，不需要向量索引）"
	ReindexNoNeedMessage   = "纯 BM25 无需 reindex：案例/文档入库即被检索到"
)

// ErrVectorReindexNotMigrated 是"有个不认识的向量后端、但不是 SQLiteVectorStore"的响亮登记。
var ErrVectorReindexNotMigrated = errors.New(
	"kb: 注入的向量后端不支持 Rebuild —— 请使用 SQLiteVectorStore，" +
		"纯 BM25 模式不需要 reindex")

// Reindex 复刻 `KnowledgeBase.reindex() -> int` 的**降级那一支**。
//
// 返回 `(count, error)`：`Vector == nil` → `(0, nil)`；
// 原生 SQLiteVectorStore 真重建；其它后端 → 响亮错误。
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
