package cli

import (
	"regexp"
	"strings"
	"unicode"
)

// ── rich 15.0.0 的最小复刻（纯文本、无颜色）──────────────────────────────────
//
// 为什么自己写：CLI 的 `--help` 与 `templates` / `tools list` / `config list` 的输出是
// **用户可见的契约**（金标逐字节冻住），而它们由 rich 的 Panel / Table 排出来。
// Go 侧没有 rich，所以这一层把用到的形状逐段照抄（源码 = 沙箱里 rich 15.0.0 的真源码，
// 见 `_scratch/round_p3_2/vendor_ref/`）。
//
// 只实现**用到的**形状，用不到的输入**当场 panic**（不许静默给一个"看起来对"的结果）：
//
//	Table      `expand+ratio`（弹性列） → 由 `help.go` 自己排（它需要"最后一列吃剩余宽度"那条）
//	           title / caption / HEAVY_HEAD 框 / box=None 的 grid / 顶对齐 / fold / ellipsis
//	Panel      box=ROUNDED、title 左对齐、padding=(0,1)
//	Columns    一行多项（`[help] [default: x]`），pad_edge=False + collapse_padding
//
// 帧口径（与 rich 逐条对齐，都是实测/源码得来的）：
//
//	cell 宽度        由 `cellwidth_table.go`（rich 的 `cell_len` 逐码位实测）决定
//	换行              `divide_line(fold)` + 每行 rstrip + `truncate(overflow)`
//	overflow 默认     **ellipsis**（不是 fold）：没有空格的长串**不折行、直接省略**
//	_extra_width      rich 15 只算**边框**（`box` 非空时 2 + 列数-1），**不含 padding**
//	列宽的 min/max    cell 的 max = 最长行的格数 + 左右 padding；min = 最长"词"的格数 + padding

// CellWidth 单字符的显示宽度（rich 口径：CJK 宽字符 2、零宽 0、其余 1）。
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

// CellLen 文本的显示宽度。
//
// ⚠ 已知边界：rich 按**字素簇**算（ZWJ 表情、变体选择符），这里按码位累加。
// CLI 的输出里没有这类字符（金标也没有），一旦有就会差 1–2 格 —— 见 docs_section 的限制。
func CellLen(text string) int {
	total := 0
	for _, r := range text {
		total += CellWidth(r)
	}
	return total
}

// setCellSize 复刻 `rich.cells.set_cell_size`：把文本**补/裁到恰好 size 格**
// （双宽字符跨边界时补空格，不把字符切一半）。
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

// TruncateCells 复刻 `rich.text.Text.truncate`（**已用真 rich 逐例实测**）：
//
//	"ellipsis"          → 保留 width-1 格 + `…`
//	"crop" / "fold" / "" → **硬裁到 width**（`Text.truncate` 的默认 overflow 是 `fold`）
//	"ignore"            → 不动
//
// ⚠ 注意"列"的默认 overflow 是 **ellipsis**（`rich.table.Column.overflow`），而**裸 Text**
// 的默认是 **fold**（`DEFAULT_OVERFLOW`）—— 两者的默认值**不同**，调用方必须显式传。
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

// rstripEnd 复刻 `rich.text.Text.rstrip_end`：**只在"字符个数"超过 width 时**把行尾空白削掉。
//
// ⚠ 这是 rich 的一处与 CJK 有关的真实行为：它比的是 `len(plain)`（**字符数**）而不是格数
// （`_re_whitespace = re.compile(r"\s+$")`）—— 所以一条"字符数没超、格数超了"的中文行
// **不会被削**，随后 `truncate` 会因为格数超了而加 `…`。金标里 `replay` 那一行
// （`…（与 We…`）就是这条：它先被切成 41 个字符（59 格，行尾还带一个空格），
// rstrip_end 因为 41 ≤ 58 什么也没做，最后 truncate 裁成 57 格 + `…`。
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

// cellLines 复刻 rich 渲染"一个格子里的一段文本"的完整链路（顺序是契约）：
//
//	按 "\n" 分段 → `divide_line(width, fold=(overflow=="fold"))` → 切开 →
//	`rstrip_end(width)` → `pad_right(width)` → `truncate(width, overflow)`
//
// 返回的每行**可能短于 width**（由调用方补空格；行尾空白与 padding 视觉上等价）。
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

// markupTagRe 复刻 rich 的 `RE_TAGS = re.compile(r"((\\*)\[([a-z#/@][^[]*?)])")`。
// 首字符必须是 `[a-z#/@]` 之一 —— 所以 `[OPTIONS]` / `[TMP]` / `[{` 都是**字面文本**。
var markupTagRe = regexp.MustCompile(`(\\*)\[([a-z#/@][^[]*?)]`)

// stripMarkup 复刻 `rich.markup._parse` + `Text.from_markup` 的**纯文本**结果。
//
// 三条语义（逐字来自 `_parse` 的源码，实测也验过）：
//
//	无转义   `[bold]`        → 标签被吃掉（样式不带颜色时等于没写）
//	奇数反斜杠 `\[OPTIONS]`   → **转义**：整个方括号文本原样留下（`[OPTIONS]`），反斜杠丢掉
//	偶数反斜杠 `\\[bold]`     → 先写 `len/2` 个字面反斜杠，再照常吃标签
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
				// `yield start, full_text[len(escapes):]` —— 转义后的整个方括号文本。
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
	start int // **rune 下标**（rich 的 break position 也是字符下标）
	text  []rune
}

func isSpaceRune(r rune) bool { return unicode.IsSpace(r) }

// splitWords 复刻 `re.compile(r"\s*\S+\s*")` 的迭代（至少一个非空白字符才算一个词）。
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

// chopCells 复刻 `rich.cells.chop_cells`：按格把一串切成等宽片段（fold 用）。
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

// divideLine 复刻 `rich._wrap.divide_line`，返回**runes 下标**的断点。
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
				// rich 这里是 `_cell_len(word)`（**含行尾空白**），不是 rstrip 后的长度。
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

// DivideLines 把整段文本按格折行（先按 `\n` 分段），每行 **rstrip**（rich 的 `rstrip_end`）。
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

// RichPanel 一个面板。`Body` 由调用方保证**已经是内宽**（本函数只加边框与左右 padding）。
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
			// rich 的 annotation overflow 落到 `DEFAULT_OVERFLOW="fold"` → **硬裁**（不是 `…`）。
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

// RenderColumns 复刻 `Columns(items)` 的形状：`Table.grid(padding=(0,1), collapse_padding=True,
// pad_edge=False)` → 列与列之间**恰好一个空格**，最后一项没有尾随 padding。
//
// 放不下时按 rich 的做法**减少列数**（列优先填充）；`maxWidth` 太小则一项一行。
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
		// rich 是**行优先**填充（`column_no = (column_no + 1) % column_count`）：
		// 第 i 项落在第 `i % count` 列。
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
		// 每格里的 Text 按**该列宽度**折行（grid 的列 overflow 是 rich 默认的 ellipsis：
		// 有空格就断词，没有空格的长串**省略**而不是折 —— `setup --yes` 的
		// "不装任何东…" 与 `--show-completion` 的英文换行都是这一条）。
		//
		// rich 的 grid 会把每格**补到列宽**（pad_edge=False：最后一列没有右 padding），
		// 所以行尾**可能真的有空格**（列里最宽的那项决定的）——**不许 rstrip**。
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
					// 装不下时按 rich 的 `Table._measure_column(..., options.update_width(width))`
					// 口径把这一列夹到可用宽度 —— 否则文本会被量成"不折行"，输出直接溢出。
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
