package cli

import (
	"regexp"
	"strings"
	"unicode"
)

func CellWidth(r rune) int {
	lo, hi := 0, len(cellWidthRanges)-1
	for lo <= hi {
		mid := (lo + hi) / 2
		segment := cellWidthRanges[mid]
		switch {
		case int(r) < segment.lo:
			hi = mid - 1
		case int(r) > segment.hi:
			lo = mid + 1
		default:
			return segment.width
		}
	}
	return 1
}

func CellLen(text string) int {
	total := 0
	for _, r := range text {
		total += CellWidth(r)
	}
	return total
}

func setCellSize(text string, size int) string {
	if size <= 0 {
		return ""
	}
	length := CellLen(text)
	if length == size {
		return text
	}
	if length < size {
		return text + strings.Repeat(" ", size-length)
	}
	var builder strings.Builder
	used := 0
	for _, r := range text {
		width := CellWidth(r)
		if used+width > size {
			builder.WriteString(strings.Repeat(" ", size-used))
			return builder.String()
		}
		builder.WriteRune(r)
		used += width
		if used == size {
			break
		}
	}
	if used < size {
		builder.WriteString(strings.Repeat(" ", size-used))
	}
	return builder.String()
}

func TruncateCells(text string, width int, overflow string) string {
	if overflow == "ignore" {
		return text
	}
	if CellLen(text) <= width {
		return text
	}
	if overflow == "ellipsis" {
		return setCellSize(text, width-1) + "…"
	}
	return setCellSize(text, width)
}

func rstripEnd(text string, width int) string {
	chars := []rune(text)
	if len(chars) <= width {
		return text
	}
	trailing := 0
	for index := len(chars) - 1; index >= 0 && unicode.IsSpace(chars[index]); index-- {
		trailing++
	}
	cut := trailing
	if excess := len(chars) - width; excess < cut {
		cut = excess
	}
	if cut == 0 {
		return text
	}
	return string(chars[:len(chars)-cut])
}

func cellLines(text string, width int, overflow string) []string {
	if width < 0 {
		width = 0
	}
	fold := overflow == "fold"
	out := []string{}
	for _, logical := range strings.Split(text, "\n") {
		runes := []rune(logical)
		breaks := divideLine(runes, width, fold)
		segments := []string{}
		previous := 0
		for _, position := range breaks {
			if position < previous || position > len(runes) {
				continue
			}
			segments = append(segments, string(runes[previous:position]))
			previous = position
		}
		segments = append(segments, string(runes[previous:]))
		for _, segment := range segments {
			out = append(out, TruncateCells(rstripEnd(segment, width), width, overflow))
		}
	}
	if len(out) == 0 {
		out = append(out, "")
	}
	return out
}

var markupTagRe = regexp.MustCompile(`(\\*)\[([a-z#/@][^[]*?)]`)

func stripMarkup(text string) string {
	if !strings.Contains(text, "[") {
		return text
	}
	matches := markupTagRe.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var builder strings.Builder
	position := 0
	for _, match := range matches {
		start, end := match[0], match[1]
		if start > position {
			builder.WriteString(text[position:start])
		}
		escapes := text[match[2]:match[3]]
		if escapes != "" {
			backslashes := len(escapes) / 2
			escaped := len(escapes) % 2
			if backslashes > 0 {
				builder.WriteString(strings.Repeat("\\", backslashes))
			}
			if escaped == 1 {
				builder.WriteString(text[start+len(escapes) : end])
				position = end
				continue
			}
		}
		position = end
	}
	if position < len(text) {
		builder.WriteString(text[position:])
	}
	return builder.String()
}

// StripMarkup 去掉 rich 富文本标签（无颜色时"去掉标签"就是全部语义）。
func StripMarkup(text string) string { return stripMarkup(text) }

// ── 折行（rich._wrap.divide_line）────────────────────────────────────────────

type wrapWord struct {
	start int
	text  []rune
}

func isSpaceRune(r rune) bool { return unicode.IsSpace(r) }

func splitWords(runes []rune) []wrapWord {
	out := []wrapWord{}
	index := 0
	for index < len(runes) {
		start := index
		for index < len(runes) && isSpaceRune(runes[index]) {
			index++
		}
		if index >= len(runes) {
			break
		}
		for index < len(runes) && !isSpaceRune(runes[index]) {
			index++
		}
		for index < len(runes) && isSpaceRune(runes[index]) {
			index++
		}
		out = append(out, wrapWord{start: start, text: runes[start:index]})
	}
	return out
}

func rstrip(text string) string { return strings.TrimRightFunc(text, unicode.IsSpace) }

func chopCells(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}
	lines := []string{}
	var builder strings.Builder
	total := 0
	for _, r := range text {
		size := CellWidth(r)
		if total+size > width && builder.Len() > 0 {
			lines = append(lines, builder.String())
			builder.Reset()
			total = 0
		}
		builder.WriteRune(r)
		total += size
	}
	if builder.Len() > 0 {
		lines = append(lines, builder.String())
	}
	if len(lines) == 0 {
		lines = append(lines, "")
	}
	return lines
}

func divideLine(runes []rune, width int, fold bool) []int {
	breaks := []int{}
	cellOffset := 0
	for _, word := range splitWords(runes) {
		wordLength := CellLen(rstrip(string(word.text)))
		remaining := width - cellOffset
		if remaining >= wordLength {
			cellOffset += CellLen(string(word.text))
			continue
		}
		if wordLength > width {
			if fold {
				folded := chopCells(string(word.text), width)
				start := word.start
				for index, line := range folded {
					if start != 0 {
						breaks = append(breaks, start)
					}
					if index == len(folded)-1 {
						cellOffset = CellLen(line)
					} else {
						start += len([]rune(line))
					}
				}
			} else {
				if word.start != 0 {
					breaks = append(breaks, word.start)
				}
				cellOffset = CellLen(string(word.text))
			}
			continue
		}
		if cellOffset != 0 && word.start != 0 {
			breaks = append(breaks, word.start)
			// 同上：rich 用 `_cell_len(word)`（含行尾空白）。
			cellOffset = CellLen(string(word.text))
		}
	}
	return breaks
}

func DivideLines(text string, width int, fold bool) []string {
	out := []string{}
	for _, logical := range strings.Split(text, "\n") {
		out = append(out, divideLogical(logical, width, fold)...)
	}
	return out
}

// WrapCells 是 `DivideLines(..., fold=true)` 的薄封装（help 段落用）。
func WrapCells(text string, width int, fold bool) []string { return DivideLines(text, width, fold) }

func divideLogical(text string, width int, fold bool) []string {
	runes := []rune(text)
	breaks := divideLine(runes, width, fold)
	if len(breaks) == 0 {
		return []string{rstrip(text)}
	}
	out := []string{}
	previous := 0
	for _, position := range breaks {
		if position < previous || position > len(runes) {
			continue
		}
		out = append(out, rstrip(string(runes[previous:position])))
		previous = position
	}
	out = append(out, rstrip(string(runes[previous:])))
	return out
}

// ── 面板（rich.panel.Panel，box=ROUNDED、title 左对齐、padding=(0,1)）──────────

type RichPanel struct {
	Title      string
	TitleAlign string
	Body       []string
	Padding    [2]int
}

// RenderPanel 渲染成物理行（每行 `maxWidth` 格）。
func RenderPanel(panel RichPanel, maxWidth int) []string {
	inner := maxWidth - 4
	if inner < 1 {
		inner = 1
	}
	top := "╭" + strings.Repeat("─", maxWidth-2) + "╮"
	if panel.Title != "" {
		title := StripMarkup(panel.Title)
		dashes := maxWidth - 5 - CellLen(title)
		if dashes < 1 {
			dashes = 1
			title = TruncateCells(title, maxWidth-7, "fold")
		}
		top = "╭─ " + title + " " + strings.Repeat("─", dashes) + "╮"
	}
	out := []string{top}
	for _, line := range panel.Body {
		out = append(out, "│ "+setCellSize(TruncateCells(line, inner, "fold"), inner)+" │")
	}
	out = append(out, "╰"+strings.Repeat("─", maxWidth-2)+"╯")
	return out
}

// ── Columns（rich.columns.Columns；一行多项）────────────────────────────────

func RenderColumns(items []string, maxWidth int) []string {
	if len(items) == 0 {
		return []string{""}
	}
	layout := func(count int) ([]int, [][]string, bool) {
		if count < 1 {
			count = 1
		}
		widths := make([]int, count)
		slots := make([][]string, count)
		for index, item := range items {
			column := index % count
			slots[column] = append(slots[column], item)
			if size := CellLen(item); size > widths[column] {
				widths[column] = size
			}
		}
		total := 0
		for index, width := range widths {
			total += width
			if index < count-1 {
				total++ // collapse_padding：列间只留前一项的右 padding
			}
		}
		return widths, slots, total <= maxWidth
	}
	for count := len(items); count >= 1; count-- {
		widths, slots, fits := layout(count)
		if !fits && count > 1 {
			continue
		}
		out := []string{}
		rows := (len(items) + count - 1) / count
		for row := 0; row < rows; row++ {
			perColumn := make([][]string, count)
			height := 1
			for column := 0; column < count; column++ {
				text := ""
				if row < len(slots[column]) {
					text = slots[column][row]
				}
				width := widths[column]
				if width > maxWidth {
					width = maxWidth
				}
				if width < 1 {
					width = 1
				}
				lines := cellLines(text, width, "ellipsis")
				if len(lines) > height {
					height = len(lines)
				}
				perColumn[column] = lines
			}
			for line := 0; line < height; line++ {
				var builder strings.Builder
				for column := 0; column < count; column++ {
					text := ""
					if line < len(perColumn[column]) {
						text = perColumn[column][line]
					}
					builder.WriteString(setCellSize(text, widths[column]))
					if column < count-1 {
						builder.WriteString(" ")
					}
				}
				out = append(out, builder.String())
			}
		}
		return out
	}
	return []string{strings.Join(items, " ")}
}
