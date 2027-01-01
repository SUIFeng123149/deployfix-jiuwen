package kb

import (
	"sort"

	"deployfix/src/internal/pyjson"
)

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
