package cli

import (
	"strings"
)

// ── help 渲染（typer 的 rich_format_help 口径，逐字节）─────────────────────────
//
// 参考实现（`typer/rich_utils.py::rich_format_help`）的形状：
//
//	Padding(usage, 1)                       → 上/下各一行 80 空格，中间那一行两侧各 1 空格
//	Padding(Align(help_text), (0,1,1,1))    → 帮助段落（左侧 1 空格 + 右侧补到 80）+ 一行空
//	Panel(表格, title_align="left")         → Arguments / Options / Commands 三段
//
// 三张表都是 `Table(show_header=False, expand=True, box=None, padding=(0,1), pad_edge=False)`，
// 内宽恒 = 终端宽 - 2（面板左右各 1 空格）。**最后一列是"吃剩余宽度"的那一列**
// （rich 里它是 `Columns`/`ratio` 的弹性列）：实测列宽 = 内宽 - 其余列的实测宽之和，
// 这条已用参考实现逐例量过（见 `_scratch/round_p3_2/probe_widths_all.sh` 的原始输出）。
//
// 单元格的换行/截断口径（rich 15）：
//
//	divide_line(text, w, fold=false) + 每行 rstrip + truncate(w, overflow)
//
// `overflow` 是"列级"的：Options/Commands 面板的列**没有**显式 overflow → rich 的默认
// `ellipsis` → 中英混排里"没有空格的长串"**不折行、直接省略成 `…`**（金标里
// `setup --yes` 的"不装任何东…"与 `remote doctor` 的"…东 …"就是这条）。
// `templates` / `config list` 的表**显式**写了 `overflow="fold"` → 那种表才会折行。

// helpLines 渲染某个节点的 `--help`，返回**物理行**（不含行尾换行）。
func helpLines(deps Deps, node *treeNode, path []string) []string {
	width := deps.width()
	avail := width - 4 // 面板：`│ ` + 内宽 + ` │` → 内宽 = width-4
	if avail < 8 {
		avail = 8
	}
	progPath := deps.ProgName
	if len(path) > 0 {
		progPath += " " + strings.Join(path, " ")
	}
	blank := strings.Repeat(" ", width)
	usage := "Usage: " + progPath
	if node.UsageSuffix != "" {
		usage += " " + node.UsageSuffix
	}

	lines := []string{blank, padRightCells(" "+usage, width), blank}

	if text := helpTextLines(node.Help); len(text) > 0 {
		for _, logical := range text {
			wrapped := DivideLines(logical, width-2, true)
			if len(wrapped) == 0 {
				wrapped = []string{""}
			}
			for _, line := range wrapped {
				lines = append(lines, " "+padRightCells(TruncateCells(line, width-2, "fold"), width-2)+" ")
			}
		}
		lines = append(lines, blank)
	}

	params := visibleParams(node)
	if panel := optionPanelLines(deps, params, "Arguments", "argument", avail); panel != nil {
		lines = append(lines, RenderPanel(RichPanel{Title: "Arguments", TitleAlign: "left", Body: panel}, width)...)
	}
	if panel := optionPanelLines(deps, params, "Options", "option", avail); panel != nil {
		lines = append(lines, RenderPanel(RichPanel{Title: "Options", TitleAlign: "left", Body: panel}, width)...)
	}
	if len(node.Subs) > 0 {
		if panel := commandsPanelLines(node, avail); panel != nil {
			lines = append(lines, RenderPanel(RichPanel{Title: "Commands", TitleAlign: "left", Body: panel}, width)...)
		}
	}
	return lines
}

// helpTextLines 复刻 `_get_help_text`：首段**换行折成空格**，其余段落按 `\n\n` 分段保留换行，
// 中间插一行空行（`yield Text("")`）。`\f` 之后的内容丢掉。
func helpTextLines(help string) []string {
	text := cleandoc(help)
	if index := strings.Index(text, "\f"); index >= 0 {
		text = text[:index]
	}
	if text == "" {
		return nil
	}
	paragraphs := strings.Split(text, "\n\n")
	first := strings.ReplaceAll(paragraphs[0], "\n", " ")
	out := []string{StripMarkup(strings.TrimSpace(first))}
	if len(paragraphs) > 1 {
		out = append(out, "")
		rest := strings.Join(paragraphs[1:], "\n\n")
		// `\b` 前缀（"这一段不要折行"）在参考实现里只影响 markdown 模式，rich 模式下原样。
		for _, line := range strings.Split(rest, "\n") {
			out = append(out, StripMarkup(line))
		}
	}
	return out
}

// commandHelpLines 复刻 `_make_command_help`：**只取第一段**，rich 模式下单换行原样保留。
func commandHelpLines(help string) []string {
	text := cleandoc(help)
	if text == "" {
		return nil
	}
	first := strings.Split(text, "\n\n")[0]
	first = strings.ReplaceAll(first, "\b\n", "")
	return strings.Split(StripMarkup(strings.TrimSpace(first)), "\n")
}

// visibleParams 是 `obj.get_params(ctx)` 里没被隐藏的那些（tree.go 已按 click 的顺序记好）。
func visibleParams(node *treeNode) []treeParam {
	out := make([]treeParam, 0, len(node.Params))
	for _, param := range node.Params {
		if param.Hidden {
			continue
		}
		out = append(out, param)
	}
	return out
}

// optionPanelLines 渲染一个参数面板（Arguments / Options）的**表格部分**（不含面板边框）。
//
// rows 的 6 个格子依次是：长选项 / 短选项 / 次要长选项 / 次要短选项 / 类型格 / 帮助格；
// 只要有**一个**参数是必填的，参考实现会在**最前面**再插一列星号（`any(required_rows)`）。
func optionPanelLines(deps Deps, params []treeParam, panelName, kind string, avail int) []string {
	selected := make([]treeParam, 0, len(params))
	for _, param := range params {
		if param.Kind != kind {
			continue
		}
		name := param.Panel
		if name == "" {
			name = defaultPanelName(kind)
		}
		if name == panelName {
			selected = append(selected, param)
		}
	}
	if len(selected) == 0 {
		return nil
	}

	required := false
	for _, param := range selected {
		if param.Required {
			required = true
		}
	}
	columns := 6
	if required {
		columns = 7
	}

	cells := make([][]string, 0, len(selected))
	for _, param := range selected {
		row := []string{param.LongOpts, param.ShortOpts, param.NegLongOpts, param.NegShortOpts, param.TypesText}
		if required {
			row = append([]string{""}, row...)
			if param.Required {
				row[0] = "*"
			}
		}
		cells = append(cells, row)
	}

	// 先量其余列（含 padding），最后一列（帮助格）吃剩余宽度 —— 与 rich 的弹性列同解。
	widths := make([]int, columns)
	prefix := 0
	for index := 0; index < columns-1; index++ {
		padLeft, padRight := 1, 1
		if index == 0 {
			padLeft = 0
		}
		best := 0
		for _, row := range cells {
			if size := CellLen(row[index]) + padLeft + padRight; size > best {
				best = size
			}
		}
		if best < 1 {
			best = 1
		}
		widths[index] = best
		prefix += best
	}
	last := avail - prefix
	if last < 2 {
		last = 2
	}
	widths[columns-1] = last

	// 帮助格 = `rich.columns.Columns(HelpItems)`，可用内容宽 = 列宽 - 左 padding。
	helpWidth := last - 1
	rows := make([][][]string, 0, len(cells))
	for index, row := range cells {
		lineSets := make([][]string, 0, columns)
		for column := 0; column < columns; column++ {
			switch {
			case column == columns-1:
				items := selected[index].HelpItems
				if len(items) == 0 {
					lineSets = append(lineSets, []string{""})
					continue
				}
				lineSets = append(lineSets, RenderColumns(items, helpWidth))
			default:
				lineSets = append(lineSets, []string{row[column]})
			}
		}
		rows = append(rows, lineSets)
	}
	_ = deps
	return layoutTable(widths, rows, avail)
}

// commandsPanelLines 渲染 Commands 面板的表格部分。
//
// 第一列固定宽 `cmd_len`（**所有面板里最长的命令名**）+ 不折行；第二列 `ratio=10` 吃剩余宽度。
// 描述文本 = `short_help or help` 的第一段；overflow 是 rich 的默认 `ellipsis`
// （中文长句没有空格 → 不折行、直接 `…`，这是金标里逐字可见的形状）。
func commandsPanelLines(node *treeNode, avail int) []string {
	subs := make([]*treeNode, 0, len(node.Subs))
	cmdLen := 0
	for _, sub := range node.Subs {
		if sub.Hidden {
			continue
		}
		subs = append(subs, sub)
		if size := CellLen(sub.Name); size > cmdLen {
			cmdLen = size
		}
	}
	if len(subs) == 0 {
		return nil
	}
	name := "Commands"
	_ = name
	col0 := cmdLen + 1 // 第一列无左 padding、右 padding 1
	col1 := avail - col0
	if col1 < 2 {
		col1 = 2
	}
	rows := make([][][]string, 0, len(subs))
	for _, sub := range subs {
		text := sub.ShortHelp
		if text == "" {
			text = sub.Help
		}
		lines := []string{}
		for _, logical := range commandHelpLines(text) {
			lines = append(lines, cellLines(logical, col1-1, "ellipsis")...)
		}
		if len(lines) == 0 {
			lines = []string{""}
		}
		rows = append(rows, [][]string{{sub.Name}, lines})
	}
	return layoutTable([]int{col0, col1}, rows, avail)
}

// layoutTable 把"每列已量好宽度 + 每格已分好行"的表铺成物理行。
//
// 每列的左右 padding 与 rich 的 `Table(padding=(0,1), pad_edge=False)` 同解：
// **首列没有左 padding、末列没有右 padding**，其余各 1；行内**顶对齐**
// （rich 的 `Column.vertical` 默认 top）：短格子用空行补齐到本次行高。
func layoutTable(widths []int, rows [][][]string, avail int) []string {
	pads := make([][2]int, len(widths))
	for index := range widths {
		left, right := 1, 1
		if index == 0 {
			left = 0
		}
		if index == len(widths)-1 {
			right = 0
		}
		pads[index] = [2]int{left, right}
	}
	out := []string{}
	for _, row := range rows {
		height := 1
		for _, cell := range row {
			if len(cell) > height {
				height = len(cell)
			}
		}
		for line := 0; line < height; line++ {
			var builder strings.Builder
			for column, width := range widths {
				content := ""
				if column < len(row) && line < len(row[column]) {
					content = row[column][line]
				}
				pad := pads[column]
				builder.WriteString(strings.Repeat(" ", pad[0]))
				builder.WriteString(padRightCells(content, width-pad[0]-pad[1]))
				builder.WriteString(strings.Repeat(" ", pad[1]))
			}
			text := builder.String()
			if size := CellLen(text); size < avail {
				text = padRightCells(text, avail)
			}
			out = append(out, text)
		}
	}
	return out
}

// renderErrorPanel 是 click 的错误面板（`rich_format_error` 的那一段）：
// `╭─ Error ─…─╮` + 消息（按内宽折行 ± 截断）+ `╰─…─╯`。
func renderErrorPanel(deps Deps, message string) []string {
	width := deps.width()
	inner := width - 4
	if inner < 8 {
		inner = 8
	}
	wrapped := DivideLines(message, inner, true)
	if len(wrapped) == 0 {
		wrapped = []string{""}
	}
	body := make([]string, 0, len(wrapped))
	for _, line := range wrapped {
		body = append(body, padRightCells(TruncateCells(line, inner, "fold"), inner))
	}
	return RenderPanel(RichPanel{Title: "Error", TitleAlign: "left", Body: body}, width)
}

func defaultPanelName(kind string) string {
	if kind == "argument" {
		return "Arguments"
	}
	return "Options"
}

// padRightCells 把一行右侧补到 width 个 cell（CJK 按 2 格算）。
func padRightCells(text string, width int) string {
	size := CellLen(text)
	if size >= width {
		return text
	}
	return text + strings.Repeat(" ", width-size)
}

// cleandoc 复刻 `inspect.cleandoc`：按非空行的最小缩进去缩进，再去掉首尾空行。
func cleandoc(text string) string {
	lines := strings.Split(text, "\n")
	indent := -1
	for _, line := range lines[1:] {
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		size := len(line) - len(trimmed)
		if indent < 0 || size < indent {
			indent = size
		}
	}
	if indent > 0 {
		for index := 1; index < len(lines); index++ {
			if len(lines[index]) >= indent {
				lines[index] = lines[index][indent:]
			} else {
				lines[index] = strings.TrimLeft(lines[index], " \t")
			}
		}
	}
	if len(lines) > 0 {
		lines[0] = strings.TrimSpace(lines[0])
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	return strings.Join(lines, "\n")
}
