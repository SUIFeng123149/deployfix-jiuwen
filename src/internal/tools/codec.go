package tools

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
)

// 本文件是这一层的**文本解码**接缝：参考实现里有三种解码口径，**不许混用**。
//
//	`data.decode("utf-8", errors="replace")`   `_read_file`（每个非法字节一个 U+FFFD）
//	`proc.decode_output(...)`                  `_logs_fetch` 的 file 分支（UTF-8 → GBK 回退）
//	`pytext.SplitLines` / `SplitLinesKeepEnds` 行切分（Python 的十个行边界）

// decodeUTF8Replace 复刻 `bytes.decode("utf-8", errors="replace")`。
//
// **为什么不用 `strings.ToValidUTF8`**：后者把一整段连续非法字节换成**一个** U+FFFD，
// 而 CPython 的 replace 是**每个非法字节**一个（`b"\xff\xff"` → 两个替换符）。
// 逐字节走一遍 `utf8.DecodeRune`，长度 1 且是 RuneError 的就是非法字节。
// （§12.19 登记的差异：CPython 对"截断的多字节序列"也是逐字节替换。）
func decodeUTF8Replace(data []byte) string {
	var builder strings.Builder
	builder.Grow(len(data))
	for len(data) > 0 {
		runeValue, size := utf8.DecodeRune(data)
		if runeValue == utf8.RuneError && size <= 1 {
			builder.WriteRune(utf8.RuneError)
			data = data[1:]
			continue
		}
		builder.Write(data[:size])
		data = data[size:]
	}
	return builder.String()
}

// decodeOutput 复刻 `proc.decode_output`（UTF-8 → GBK 系 → locale → replace，永不抛）。
func decodeOutput(data []byte) string { return proc.DecodeOutput(data) }

// splitLines 是 `str.splitlines()`。
func splitLines(text string) []string { return pytext.SplitLines(text) }
