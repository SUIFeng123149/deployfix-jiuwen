package kb

import "strings"

// 分块（参考实现 `rag/chunker.py` 21 行）：按**字符**滑动窗口，500 / 50 重叠，中英文通用。
//
// 窗口按**码点**算（Python 的 `text[start:start+size]` 是码点切片，不是字节）——
// 用 `len(s)` 会让中文语料的分块边界整体前移（每个汉字 3 字节 = 差 3 倍）。

// ChunkText 复刻 `rag/chunker.py::chunk_text`。
//
// 三处照抄（都进金标）：
//   - 空串 → `[]`；**只有空白**的串 → strip 完是空串 → `[""]`（不是 `[]`，那个分支在 strip 之前）；
//   - 长度 ≤ size → 原样一段；
//   - 步长 `max(1, size - overlap)`（overlap ≥ size 时退化成逐字符滑窗，不会死循环）。
func ChunkText(text string, size int, overlap int) []string {
	if text == "" {
		return []string{}
	}
	trimmed := strings.TrimSpace(text)
	runes := []rune(trimmed)
	if len(runes) <= size {
		return []string{trimmed}
	}
	step := size - overlap
	if step < 1 {
		step = 1
	}
	out := []string{}
	for start := 0; start < len(runes); start += step {
		end := start + size
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, string(runes[start:end]))
	}
	return out
}
