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
	Replayable bool
	Note       string
	Attempts   int
}

func (r ResumeResult) ToDict() map[string]any {
	return map[string]any{"session_id": r.SessionID, "event_count": len(r.Events),
		"last_seq": r.LastSeq, "replayable": r.Replayable, "note": r.Note,
		"attempts": r.Attempts}
}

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
