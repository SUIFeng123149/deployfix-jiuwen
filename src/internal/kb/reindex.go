package kb

import "errors"

// `kb reindex` 的**降级分支**（G3）：参考实现 `kb/search.py::KnowledgeBase.reindex`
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
// 生产 Go **永远**走这一支 —— `NewVectorStore` 生产实现永远回 `VectorDepsMissing`
// （`kb.go` 文件头：缺 chromadb/fastembed 时降级 BM25 是**契约**，不是妥协）。
//
// **真有 chromadb/fastembed 的那一路不迁**（如实登记）：`vector.rebuild()` +
// 真嵌入需要那两个库，Go 侧没有、也不会有（`prompt.md` §4.1 把向量路径列在 P5 可选）。
// 谁注入了假向量库再调 `Reindex()`，会拿到一个**响亮的"未迁移"** ——
// 绝不静默回 0（那会让 `deployfix kb reindex` 看起来"重建成功、0 条"）。

// ReindexSelectSQL 是参考实现 `reindex()` 里读全部块的语句 ——
// 它属于**未迁移**的那一支（`vector is not None`），列在这里是为了让"没迁的是哪一句"
// 有唯一一处落点（`docs_section.md` 与 `NotMigratedModules` 都指它）。
const ReindexSelectSQL = "SELECT doc_id, title, url, text FROM kb_fts ORDER BY doc_id"

// ReindexSource 是未迁移那一支回填向量库时写死的 `source`（`"kb"`，与 `add` 的其它调用点不同）。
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

// ErrVectorReindexNotMigrated 是"真的有向量库、要重建索引"那一支的响亮登记。
//
// 生产装配下**不可达**（`Vector` 永远是 nil）；只有人为注入假向量库才会走到。
var ErrVectorReindexNotMigrated = errors.New(
	"kb: 向量索引重建（chromadb / fastembed）未迁移 —— 纯 BM25 模式不需要 reindex，" +
		"案例/文档入库即被检索到")

// Reindex 复刻 `KnowledgeBase.reindex() -> int` 的**降级那一支**。
//
// 返回 `(count, error)`：`Vector == nil` → `(0, nil)`（照抄参考实现）；
// `Vector != nil` → `(0, ErrVectorReindexNotMigrated)`（未迁移，响亮）。
func (kb *KnowledgeBase) Reindex() (int, error) {
	if kb == nil || kb.Vector == nil {
		return 0, nil
	}
	return 0, ErrVectorReindexNotMigrated
}
