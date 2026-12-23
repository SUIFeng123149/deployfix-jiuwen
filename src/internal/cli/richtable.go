package cli

import (
	"math"
	"strings"
)

// ── Table（rich.table.Table 的数据表形状）────────────────────────────────────
//
// 实现的是**数据表**那一支：`padding=(1,1)`、`pad_edge=true`、`expand=false`、
// `show_header=true`、`box=HEAVY_HEAD`（或空 = grid）、`overflow="fold"|"ellipsis"`。
// `expand=true` + `ratio` 的弹性列**不在这里**（`help.go` 自己排那种面板）——
// 传进来就 panic，绝不静默给一个"看起来对"的结果。

// RichColumn 一列。
type RichColumn struct {
	Header   string
	NoWrap   bool
	Width    int    // 固定内容宽度（0 = 按内容量）
	Ratio    int    // **未实现**（弹性列走 help.go）
	Overflow string // "" = rich 默认（ellipsis）| "fold" | "crop" | "ignore"
	Justify  string // "" = left | "center" | "right"
}

// RichTable 一张表。`Padding` 是 `(left, right)`；单元格是**纯文本**（可含 `\n`）。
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
		// 标题按**表格宽度**居中（`alignLine` 会先按 rich 的 `fold` 口径硬裁）——
		// 这一处是**照 rich 源码定的**，不是猜的：`rich/table.py::Table.__rich_console__`
		// 里 `render_options = options.update(width=table_width, …)`，
		// 标题（与 caption）都走这条**已经收窄到 table_width** 的通道。
		//
		// ⚠ 第十一批 H 轨实测记一笔：本轨一度把它改成"按控制台宽度居中"（看着更像 rich
		// 的 annotation），`TestGoldenCli` 的 `config_list` 当场从 2 行不一致变成 6 行 ⇒
		// **金标把这次"改进"判成退化**，遂改回。窄表的标题被硬裁是**参考实现的形状**。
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

// columnPadding 复刻 `Table.get_padding`（collapse_padding=false）：
// 每列左右各 1；`pad_edge=false` 时**首列没有左 padding、末列没有右 padding**。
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

// measureColumn 复刻 `Table._measure_column`（返回**含 padding** 的 min/max）。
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

// calculateColumnWidths 复刻 `Table._calculate_column_widths` 的**非弹性**分支。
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
		// rich 在这里**按收缩后的宽度重新量一次**，且空列取 0（`or 0`）。
		for index := 0; index < count; index++ {
			ranges[index] = measureColumn(table, index, widths[index])
			widths[index] = ranges[index].max
		}
	}
	return widths
}

// collapseWidths 复刻 `Table._collapse_widths`。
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

// ratioReduce 复刻 `rich._ratio.ratio_reduce`（注意 Python 的 `round` 是**四舍六入五成双**）。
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

// pyRound 复刻 Python 的 `round()`（半值向偶数舍入）。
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

// tableRow 渲染一行（按需要多行高度；**顶对齐**）。
//
// `header` 为真时竖直框线用 HEAVY_HEAD 的 `┃`（rich 的 `head_left` / `head_vertical`），
// 数据行用 `│`。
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

// boxLine 一行边框（`┏━┳━┓` / `┡━╇━┩` / `└─┴─┘`）。
//
// `widths[index]` **已含 padding**（`_measure_column` 量的就是 Padding 渲染件），
// 所以每段就是 `widths[index]` 个横线。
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

// writeConsole 复刻 `rich Console.print(str)`：**按终端宽度折行**。
//
// 这一条是实测抓到的：`config set` 的第二行
//
//	配置：<home>/config.toml｜备份：<home>/config.toml.bak
//
// 在未掩码时是 **82 格**，rich 在 80 格处折行（长"词"没有空格 → `fold` 按格切开），
// 金标 `config_set_ok` 里那一行真的断在 `config.toml.b` / `ak`。
// 短行不受影响（`DivideLines` 原样返回）。
//
// ⚠ 与 `print_json(data=…)` **不同**：那条走 `soft_wrap=True`（**不折行**），
// 所以四处 JSON 输出仍然用 `writeText`（见 `run.go` 的四个 `writeText(deps.Stdout, text+"\n")`）。
func writeConsole(deps Deps, text string) {
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		// rich 的 `Console.print(str)` 链路：`Text.wrap(overflow=fold)` =
		// `divide_line(fold=True)` → `rstrip_end(width)` → justify → truncate(fold = 硬裁)。
		for _, divided := range divideLogical(line, deps.width(), true) {
			writeText(deps.Stdout, TruncateCells(rstripEnd(divided, deps.width()), deps.width(), "fold")+"\n")
		}
	}
}
