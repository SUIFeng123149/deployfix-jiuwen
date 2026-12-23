package connections

import (
	"encoding/json"
	"sort"
)

// ResumeResult 一次"断线后接着看"的结果。
type ResumeResult struct {
	SessionID  string
	Events     []map[string]any
	LastSeq    int
	Replayable bool // 远端有缓冲 → true；false 时须退回 transcript 回放
	Note       string
	Attempts   int
}

// ToDict 外部视图（键名与参考实现的 `to_dict()` 一致）。
func (r ResumeResult) ToDict() map[string]any {
	return map[string]any{"session_id": r.SessionID, "event_count": len(r.Events),
		"last_seq": r.LastSeq, "replayable": r.Replayable, "note": r.Note,
		"attempts": r.Attempts}
}

// DedupeEvents 按 `seq` 去重并保序（补发可能跨两次重连重叠，重复事件会让 UI 把同一动作画两遍）。
//
// 类型语义与参考实现逐条对齐：**没有 `seq`/`seq` 不是整数**的事件原样保留（不丢）；
// `bool` 是 `int` 的子类但被显式排除（`isinstance(seq, bool)` → 也当"无 seq"保留）。
// 混合类型（int 与 str 一起）在参考实现里会**直接崩**（TypeError）—— Go 侧按"类型分组再比"
// 给一个确定顺序（有意差异，登记在 §10.4）。
func DedupeEvents(events []map[string]any, sinceSeq int) []map[string]any {
	seen := map[int]bool{}
	out := []map[string]any{}
	for _, item := range events {
		seq, ok := intSeq(item["seq"])
		if !ok {
			out = append(out, item) // 无 seq 的事件保持原样（不丢）
			continue
		}
		if seq <= sinceSeq || seen[seq] {
			continue
		}
		seen[seq] = true
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return floatSeq(out[i]["seq"]) < floatSeq(out[j]["seq"])
	})
	return out
}

// floatSeq 排序用的数值键（**按数值比，不截断** —— `1.5` 要排在 `1` 后面，与 Python 一致）。
// 金标装载给的是 `json.Number`（保字面量）→ 必须认它，否则所有键都退化成 0、排序静默失效。
func floatSeq(value any) float64 {
	switch item := value.(type) {
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case float64:
		return item
	case json.Number:
		parsed, err := item.Float64()
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

// intSeq 判断一个 `seq` 是不是"整数序号"（`bool` 不算 —— 与参考实现的显式排除一致）。
func intSeq(value any) (int, bool) {
	switch item := value.(type) {
	case bool:
		return 0, false
	case int:
		return item, true
	case int64:
		return int(item), true
	case float64:
		return int(item), true
	case json.Number:
		if parsed, err := item.Int64(); err == nil {
			return int(parsed), true
		}
		return 0, false
	default:
		return 0, false
	}
}
