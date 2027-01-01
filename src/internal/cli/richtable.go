package cli

import (
	"math"
	"strings"
)

// RichColumn 一列。
type RichColumn struct {
	Header   string
	NoWrap   bool
	Width    int // 固定内容宽度（0 = 按内容量）
	Ratio    int
	Overflow string // "" = rich 默认（ellipsis）| "fold" | "crop" | "ignore"
	Justify  string // "" = left | "center" | "right"
}

type RichTable struct {
	Columns    []RichColumn
	Rows       [][]string
	Expand     bool
	Box        string // "" = 无框（grid）| "HEAVY_HEAD"
	Padding    [2]int
	PadEdge    bool
	Title      string
	Caption    string
	MinWidth   int
	Leading    int
	ShowHeader bool
}

// RenderTable 渲染成物理行（每行 = 表格宽度；`title` / `caption` 居中并补到表格宽度）。
func RenderTable(table RichTable, maxWidth int) []string {
	if len(table.Columns) == 0 {
		return []string{}
	}
	if table.Expand || hasRatio(table.Columns) {
		panic("cli: RenderTable 不实现 expand/ratio 的弹性列（那是 help 面板的形状，" +
			"由 help.go 自己排）—— 用到这里说明调用方选错了路径")
	}
	extra := 0
	if table.Box != "" {
		extra = 2 + len(table.Columns) - 1
	}
	inner := maxWidth - extra
	if inner < 1 {
		inner = 1
	}
	widths := calculateColumnWidths(table, inner)
	tableWidth := sumInts(widths) + extra

	showHeader := table.ShowHeader
	out := []string{}
	if table.Title != "" {
		out = append(out, alignLine(StripMarkup(table.Title), tableWidth, "center"))
	}
	if table.Box != "" {
		out = append(out, boxLine("┏", "┳", "┓", "━", table, widths))
	}
	if showHeader {
		headers := make([]string, len(table.Columns))
		for index, column := range table.Columns {
			headers[index] = column.Header
		}
		out = append(out, tableRow(table, widths, headers, true)...)
		out = append(out, boxLine("┡", "╇", "┩", "━", table, widths))
	}
	for _, row := range table.Rows {
		out = append(out, tableRow(table, widths, row, false)...)
	}
	if table.Box != "" {
		out = append(out, boxLine("└", "┴", "┘", "─", table, widths))
	}
	if table.Caption != "" {
		out = append(out, alignLine(StripMarkup(table.Caption), tableWidth, "center"))
	}
	return out
}

func hasRatio(columns []RichColumn) bool {
	for _, column := range columns {
		if column.Ratio != 0 {
			return true
		}
	}
	return false
}

func anyHeader(columns []RichColumn) bool {
	for _, column := range columns {
		if column.Header != "" {
			return true
		}
	}
	return false
}

func sumInts(values []int) int {
	total := 0
	for _, value := range values {
		total += value
	}
	return total
}

func columnPadding(table RichTable, index int) (int, int) {
	left, right := table.Padding[0], table.Padding[1]
	if !table.PadEdge {
		if index == 0 {
			left = 0
		}
		if index == len(table.Columns)-1 {
			right = 0
		}
	}
	return left, right
}

type measurement struct {
	min, max int
}

func measureColumn(table RichTable, index, maxWidth int) measurement {
	if maxWidth < 1 {
		return measurement{0, 0}
	}
	padLeft, padRight := columnPadding(table, index)
	column := table.Columns[index]
	if column.Width > 0 {
		size := column.Width + padLeft + padRight
		if size > maxWidth {
			size = maxWidth
		}
		return measurement{size, size}
	}
	minWidth, maxWidthSeen := 0, 0
	cells := columnCells(table, index)
	if len(cells) == 0 {
		return measurement{1, maxWidth}
	}
	for _, cell := range cells {
		longestLine, longestWord := 0, 0
		for _, line := range strings.Split(cell, "\n") {
			if size := CellLen(line); size > longestLine {
				longestLine = size
			}
			for _, word := range splitWords([]rune(line)) {
				if size := CellLen(rstrip(string(word.text))); size > longestWord {
					longestWord = size
				}
			}
			if longestWord == 0 && line != "" {
				longestWord = 1
			}
		}
		if longestLine > maxWidthSeen {
			maxWidthSeen = longestLine
		}
		if longestWord > minWidth {
			minWidth = longestWord
		}
	}
	if minWidth == 0 {
		minWidth = 1
	}
	minimum := minWidth + padLeft + padRight
	maximum := maxWidthSeen + padLeft + padRight
	if maximum > maxWidth {
		maximum = maxWidth
	}
	if minimum > maximum {
		minimum = maximum
	}
	return measurement{minimum, maximum}
}

// columnCells 一列的单元格（表头 + 数据行）。
func columnCells(table RichTable, index int) []string {
	out := []string{}
	if table.ShowHeader || anyHeader(table.Columns) {
		out = append(out, table.Columns[index].Header)
	}
	for _, row := range table.Rows {
		if index < len(row) {
			out = append(out, row[index])
		} else {
			out = append(out, "")
		}
	}
	return out
}

func calculateColumnWidths(table RichTable, maxWidth int) []int {
	count := len(table.Columns)
	ranges := make([]measurement, count)
	widths := make([]int, count)
	for index := 0; index < count; index++ {
		ranges[index] = measureColumn(table, index, maxWidth)
		width := ranges[index].max
		if width == 0 {
			width = 1
		}
		widths[index] = width
	}
	total := sumInts(widths)
	if total > maxWidth {
		wrapable := make([]bool, count)
		for index, column := range table.Columns {
			wrapable[index] = column.Width == 0 && !column.NoWrap
		}
		widths = collapseWidths(widths, wrapable, maxWidth)
		total = sumInts(widths)
		if total > maxWidth {
			excess := total - maxWidth
			ones := make([]int, count)
			for index := range ones {
				ones[index] = 1
			}
			widths = ratioReduce(excess, ones, widths, widths)
		}
		for index := 0; index < count; index++ {
			ranges[index] = measureColumn(table, index, widths[index])
			widths[index] = ranges[index].max
		}
	}
	return widths
}

func collapseWidths(widths []int, wrapable []bool, maxWidth int) []int {
	out := append([]int(nil), widths...)
	total := sumInts(out)
	excess := total - maxWidth
	anyWrapable := false
	for _, allow := range wrapable {
		if allow {
			anyWrapable = true
		}
	}
	for total > 0 && excess > 0 && anyWrapable {
		maxColumn := -1
		for index, width := range out {
			if wrapable[index] && width > maxColumn {
				maxColumn = width
			}
		}
		secondMax := 0
		for index, width := range out {
			if wrapable[index] && width != maxColumn && width > secondMax {
				secondMax = width
			}
		}
		difference := maxColumn - secondMax
		ratios := make([]int, len(out))
		any := false
		for index, width := range out {
			if wrapable[index] && width == maxColumn {
				ratios[index] = 1
				any = true
			}
		}
		if !any || difference == 0 {
			break
		}
		maximums := make([]int, len(out))
		for index := range maximums {
			if excess < difference {
				maximums[index] = excess
			} else {
				maximums[index] = difference
			}
		}
		out = ratioReduce(excess, ratios, maximums, out)
		total = sumInts(out)
		excess = total - maxWidth
	}
	return out
}

func ratioReduce(total int, ratios, maximums, values []int) []int {
	effective := make([]int, len(ratios))
	totalRatio := 0
	for index, ratio := range ratios {
		if maximums[index] != 0 {
			effective[index] = ratio
			totalRatio += ratio
		}
	}
	if totalRatio == 0 {
		return append([]int(nil), values...)
	}
	remaining := total
	out := make([]int, 0, len(values))
	for index, ratio := range effective {
		if ratio != 0 && totalRatio > 0 {
			distributed := int(pyRound(float64(ratio) * float64(remaining) / float64(totalRatio)))
			if distributed > maximums[index] {
				distributed = maximums[index]
			}
			out = append(out, values[index]-distributed)
			remaining -= distributed
			totalRatio -= ratio
			continue
		}
		out = append(out, values[index])
	}
	return out
}

func pyRound(value float64) float64 {
	floor := math.Floor(value)
	diff := value - floor
	switch {
	case diff < 0.5:
		return floor
	case diff > 0.5:
		return floor + 1
	}
	if math.Mod(floor, 2) == 0 {
		return floor
	}
	return floor + 1
}

func tableRow(table RichTable, widths []int, cells []string, header bool) []string {
	count := len(table.Columns)
	rendered := make([][]string, count)
	height := 1
	for index := 0; index < count; index++ {
		column := table.Columns[index]
		padLeft, padRight := columnPadding(table, index)
		contentWidth := widths[index] - padLeft - padRight
		if contentWidth < 0 {
			contentWidth = 0
		}
		overflow := column.Overflow
		if overflow == "" {
			overflow = "ellipsis"
		}
		cell := ""
		if index < len(cells) {
			cell = cells[index]
		}
		lines := cellLines(cell, contentWidth, overflow)
		if len(lines) == 0 {
			lines = []string{""}
		}
		if len(lines) > height {
			height = len(lines)
		}
		rendered[index] = lines
	}
	out := make([]string, 0, height)
	vertical := "│"
	if header {
		vertical = "┃"
	}
	for line := 0; line < height; line++ {
		var builder strings.Builder
		if table.Box != "" {
			builder.WriteString(vertical)
		}
		for index := 0; index < count; index++ {
			if index > 0 && table.Box != "" {
				builder.WriteString(vertical)
			}
			padLeft, padRight := columnPadding(table, index)
			contentWidth := widths[index] - padLeft - padRight
			text := ""
			if line < len(rendered[index]) {
				text = rendered[index][line]
			}
			builder.WriteString(strings.Repeat(" ", padLeft))
			builder.WriteString(alignLine(text, contentWidth, table.Columns[index].Justify))
			builder.WriteString(strings.Repeat(" ", padRight))
		}
		if table.Box != "" {
			builder.WriteString(vertical)
		}
		out = append(out, builder.String())
	}
	return out
}

func boxLine(left, mid, right, horizontal string, table RichTable, widths []int) string {
	segments := make([]string, 0, len(widths))
	for _, width := range widths {
		segments = append(segments, strings.Repeat(horizontal, width))
	}
	_ = table
	return left + strings.Join(segments, mid) + right
}

// alignLine 按 justify 对齐（`""` = 左对齐；不足宽度补空格；超宽按 ellipsis 截断）。
func alignLine(text string, width int, justify string) string {
	if width <= 0 {
		return ""
	}
	text = rstrip(TruncateCells(text, width, "fold"))
	size := CellLen(text)
	if size > width {
		return text
	}
	space := width - size
	switch justify {
	case "center":
		left := space / 2
		return strings.Repeat(" ", left) + text + strings.Repeat(" ", space-left)
	case "right":
		return strings.Repeat(" ", space) + text
	}
	return text + strings.Repeat(" ", space)
}

func writeConsole(deps Deps, text string) {
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		for _, divided := range divideLogical(line, deps.width(), true) {
			writeText(deps.Stdout, TruncateCells(rstripEnd(divided, deps.width()), deps.width(), "fold")+"\n")
		}
	}
}
