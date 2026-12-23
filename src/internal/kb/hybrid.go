package kb

import (
	"sort"

	"deployfix/src/internal/pyjson"
)

// 混合检索（参考实现 `rag/hybrid.py` 37 行）：**RRF**（rank-based fusion），双路照常加权。
//
//	score = Σ weight / (K + rank)        K = 60，weight_dense = 0.6，weight_bm25 = 0.4
//
// 为什么用名次而不是分数：两路的分数尺度完全不同（BM25 是**负数**、向量是余弦距离），
// RRF 对尺度不敏感，而且"双路都命中"的文档自然获得更高权重。
//
// 三条判据（金标 `merge_scores` 组逐条冻住）：
//   - `doc_id` 缺失/为空 → **跳过**（`if not doc_id: continue`，注意 Python 的假值语义：
//     `""` / `0` / `None` 都算假）；
//   - 元数据取**第一次出现**那一份（`meta.setdefault`：dense 先遍历，所以 dense 的 title/url 胜）；
//   - **稳定排序**：分数相同时保持"先被插入 scores 的顺序"（Python 的 `sorted(reverse=True)`
//     对相等元素**仍然是稳定的**，Go 侧用 `sort.SliceStable` 对齐）。

// MergeScores 复刻 `rag/hybrid.py::merge_scores`。
func MergeScores(dense []*pyjson.Object, bm25 []*pyjson.Object, weightDense float64,
	weightBM25 float64, topK int) []*pyjson.Object {
	scores := map[string]float64{}
	order := []string{}
	meta := map[string]*pyjson.Object{}

	for _, group := range []struct {
		items  []*pyjson.Object
		weight float64
	}{
		{dense, weightDense},
		{bm25, weightBM25},
	} {
		for index, item := range group.items {
			if item == nil {
				continue
			}
			raw, _ := item.Get("doc_id")
			docID, _ := raw.(string)
			if docID == "" { // `if not doc_id: continue`（空串 / 缺失都跳过）
				continue
			}
			rank := index + 1
			if _, seen := scores[docID]; !seen {
				order = append(order, docID)
			}
			scores[docID] += group.weight / (RRFK + float64(rank))
			if _, present := meta[docID]; !present {
				meta[docID] = item
			}
		}
	}

	sort.SliceStable(order, func(left int, right int) bool {
		return scores[order[left]] > scores[order[right]]
	})
	if topK >= 0 && len(order) > topK {
		order = order[:topK]
	}
	out := make([]*pyjson.Object, 0, len(order))
	for _, docID := range order {
		item := copyObject(meta[docID])
		item.Set("score", pyRound(scores[docID], HybridScoreDigits))
		out = append(out, item)
	}
	return out
}

// copyObject 复制一个保序对象（对应 Python 的 `item = dict(meta[doc_id])`）。
func copyObject(source *pyjson.Object) *pyjson.Object {
	out := pyjson.NewObject()
	if source == nil {
		return out
	}
	for _, field := range source.Fields() {
		out.Set(field.Key, field.Value)
	}
	return out
}
