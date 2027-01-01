package kb

import "strings"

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
