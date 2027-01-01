package tools

import (
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/proc"
	"deployfix/src/internal/pytext"
)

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

func decodeOutput(data []byte) string { return proc.DecodeOutput(data) }

// splitLines 是 `str.splitlines()`。
func splitLines(text string) []string { return pytext.SplitLines(text) }
