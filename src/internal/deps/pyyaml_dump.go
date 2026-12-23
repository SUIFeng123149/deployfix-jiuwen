package deps

// PyYAML `safe_dump` 的**子集**实现 —— `generate_deps_compose` 落盘的 `deployfix-deps.yml`
// 会被用户提交进仓库、被 `docker compose -f` 直接读，所以它的**字节形状是契约**：
// 缩进、序列在键下的位置、空容器的 flow 形状（`{}` / `[]`）、以及每个标量**用不用引号**。
//
// 参考实现是 `yaml.safe_dump(compose, allow_unicode=True, sort_keys=False)`
// （PyYAML ≥5.1 的 `default_flow_style=False`）。本文件是 PyYAML `emitter.py` 的**逐段移植**，
// 只做它实际用到的那个子集：
//
//	块映射 / 块序列 / 空容器的 flow 形状 / 三种标量风格（plain、单引号、双引号）
//
// 三处关键点（都是"看着像细节、其实是判据"）：
//
//  1. **`best_width = 80` 的折行**：plain 与单引号标量在**单个空格**处折行
//     （`write_plain` / `write_single_quoted` 里那个 `self.column > self.best_width`）；
//  2. **标量风格由"隐式解析器"决定**，不是"看着像数字就加引号"：
//     `'123456'` / `'false'` / `'2024-01-01'` / `'.inf'` / `'1:30'` 会被加引号
//     —— 因为 plain 形式会被解析成 int / bool / timestamp / float / 六十进制整数（见 `resolvesNonStr`）；
//  3. **空容器走 flow 形状**（`services: {}`），非空的走块形状 ——
//     所以"一条依赖都没有"与"有一条"的产物形状完全不同。
//
// **登记在案**：`allow_unicode=True`（与参考实现一致）；制表符 / 控制字符 / `\x7f` 走双引号
// 并转义（与 `write_double_quoted` 逐字一致）；`\uFEFF` 与代理对区间按 `special_characters` 判定处理。

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"deployfix/src/internal/pyjson"
)

// bestIndent / bestWidth 照 PyYAML 的默认值（`yaml.dump` 不传就是这些）。
const (
	bestIndent = 2
	bestWidth  = 80
)

// yamlEmitter 是 PyYAML `Emitter` 里"写"的那一半（状态机换成了对值树的直接递归）。
type yamlEmitter struct {
	buf strings.Builder

	indent    int
	indentSet bool
	indents   []int

	column     int
	whitespace bool
	indention  bool

	rootContext      bool
	sequenceContext  bool
	mappingContext   bool
	simpleKeyContext bool

	flowLevel int
}

// DumpYAML 把保序值树按 PyYAML `safe_dump(..., allow_unicode=True, sort_keys=False)` 落成文本。
//
// 末尾那个 `writeIndent()` 是 `expect_document_end` 里那一句 —— **产物恒以换行结尾**
// （少了它，落盘的 `deployfix-deps.yml` 与参考实现差一个字节）。
func DumpYAML(value any) string {
	emitter := &yamlEmitter{whitespace: true, indention: true}
	emitter.expectNode(value, true)
	emitter.writeIndent()
	return emitter.buf.String()
}

// ── 状态机（照 emitter.py 的 expect_* 逐段翻译）───────────────────────────────

func (e *yamlEmitter) write(data string) { e.buf.WriteString(data) }

func (e *yamlEmitter) writeLineBreak(data string) {
	e.whitespace = true
	e.indention = true
	e.column = 0
	e.write(data)
}

func (e *yamlEmitter) writeIndicator(indicator string, needWhitespace bool,
	whitespace bool, indention bool) {
	data := indicator
	if !e.whitespace && needWhitespace {
		data = " " + indicator
	}
	e.whitespace = whitespace
	e.indention = e.indention && indention
	e.column += utf8.RuneCountInString(data)
	e.write(data)
}

func (e *yamlEmitter) writeIndent() {
	indent := 0
	if e.indentSet {
		indent = e.indent
	}
	if !e.indention || e.column > indent || (e.column == indent && !e.whitespace) {
		e.writeLineBreak("\n")
	}
	if e.column < indent {
		e.whitespace = true
		e.write(strings.Repeat(" ", indent-e.column))
		e.column = indent
	}
}

func (e *yamlEmitter) increaseIndent(flow bool, indentless bool) {
	e.indents = append(e.indents, e.indent)
	if !e.indentSet {
		if flow {
			e.indent = bestIndent
		} else {
			e.indent = 0
		}
		e.indentSet = true
	} else if !indentless {
		e.indent += bestIndent
	}
}

func (e *yamlEmitter) popIndent() {
	if len(e.indents) == 0 {
		return
	}
	e.indent = e.indents[len(e.indents)-1]
	e.indents = e.indents[:len(e.indents)-1]
}

func (e *yamlEmitter) expectNode(value any, root bool) {
	e.expectNodeIn(value, root, false, false, false)
}

func (e *yamlEmitter) expectNodeIn(value any, root, sequence, mapping, simpleKey bool) {
	e.rootContext = root
	e.sequenceContext = sequence
	e.mappingContext = mapping
	e.simpleKeyContext = simpleKey
	switch typed := value.(type) {
	case *pyjson.Object:
		if e.flowLevel > 0 || typed.Len() == 0 {
			e.expectFlowMapping(typed)
		} else {
			e.expectBlockMapping(typed)
		}
	case []any:
		if e.flowLevel > 0 || len(typed) == 0 {
			e.expectFlowSequence(typed)
		} else {
			e.expectBlockSequence(typed)
		}
	default:
		e.expectScalar(typed)
	}
}

func (e *yamlEmitter) expectScalar(value any) {
	e.increaseIndent(true, false)
	e.processScalar(value)
	e.popIndent()
}

func (e *yamlEmitter) expectBlockSequence(items []any) {
	// indentless = (self.mapping_context and not self.indention)
	// —— 这正是"序列项与它的键**同缩进**"（`    ports:` 下面 `    - 3306:3306`）的来源。
	indentless := e.mappingContext && !e.indention
	e.increaseIndent(false, indentless)
	for _, item := range items {
		e.writeIndent()
		e.writeIndicator("-", true, false, true)
		e.expectNodeIn(item, false, true, false, false)
	}
	e.popIndent()
}

func (e *yamlEmitter) expectBlockMapping(mapping *pyjson.Object) {
	e.increaseIndent(false, false)
	for _, field := range mapping.Fields() {
		e.expectBlockMappingKey(field)
	}
	e.popIndent()
}

func (e *yamlEmitter) expectBlockMappingKey(field pyjson.Field) {
	e.writeIndent()
	if !checkSimpleKey(field.Key) {
		// 本层的数据里没有"复杂键"（键全是固定字面量 / 服务名），照 PyYAML 的显式键写法兜底。
		e.writeIndicator("?", true, false, true)
		e.expectNodeIn(field.Key, false, false, true, false)
		e.writeIndent()
		e.writeIndicator(":", true, false, true)
		e.expectNodeIn(field.Value, false, false, true, false)
		return
	}
	e.expectNodeIn(field.Key, false, false, true, true)
	e.writeIndicator(":", false, false, false)
	e.expectNodeIn(field.Value, false, false, true, false)
}

func (e *yamlEmitter) expectFlowMapping(mapping *pyjson.Object) {
	e.writeIndicator("{", true, true, false)
	e.flowLevel++
	e.increaseIndent(true, false)
	for index, field := range mapping.Fields() {
		if index > 0 {
			e.writeIndicator(",", false, false, false)
		}
		e.expectNodeIn(field.Key, false, false, true, true)
		e.writeIndicator(":", false, false, false)
		e.expectNodeIn(field.Value, false, false, true, false)
	}
	e.popIndent()
	e.flowLevel--
	e.writeIndicator("}", false, false, false)
}

func (e *yamlEmitter) expectFlowSequence(items []any) {
	e.writeIndicator("[", true, true, false)
	e.flowLevel++
	e.increaseIndent(true, false)
	for index, item := range items {
		if index > 0 {
			e.writeIndicator(",", false, false, false)
		}
		e.expectNodeIn(item, false, true, false, false)
	}
	e.popIndent()
	e.flowLevel--
	e.writeIndicator("]", false, false, false)
}

func checkSimpleKey(key string) bool {
	if key == "" {
		return false
	}
	analysis := analyzeScalar(key, true)
	return utf8.RuneCountInString(key) < 128 && !analysis.multiline
}

// ── 标量：选风格 → 写 ────────────────────────────────────────────────────────

const (
	stylePlain  = byte(0)
	styleSingle = byte('\'')
	styleDouble = byte('"')
)

func (e *yamlEmitter) processScalar(value any) {
	text, implicit0 := representScalar(value)
	style := e.chooseScalarStyle(text, implicit0)
	split := !e.simpleKeyContext
	switch style {
	case styleSingle:
		e.writeSingleQuoted(text, split)
	case styleDouble:
		e.writeDoubleQuoted(text, split)
	default:
		e.writePlain(text, split)
	}
}

// representScalar 复刻 safe_dump 的 `represent_*` 与 `Serializer.serialize_node` 里
// `implicit = (node.tag == detected_tag), ...` 的那一半。
func representScalar(value any) (string, bool) {
	switch typed := value.(type) {
	case nil:
		return "null", true
	case bool:
		if typed {
			return "true", true
		}
		return "false", true
	case string:
		return typed, !resolvesNonStr(typed)
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case float64:
		return pyYAMLFloat(typed), true
	default:
		text, err := pyjson.Serialize(value)
		if err != nil {
			return "", true
		}
		return text, true
	}
}

// pyYAMLFloat 复刻 PyYAML `SafeRepresenter.represent_float`（`yaml.safe_dump` 的浮点分支）。
//
// **为什么这里不该直接调 `pyjson.FormatFloat` / `FormatRepr`**（判据不同、不许硬改）：
// PyYAML 不是"把 repr 原样写出去"，它在 repr 之上还有两步（源码逐字照抄）：
//
//	value = repr(data).lower()
//	if '.' not in value and 'e' in value:
//	    value = value.replace('e', '.0e', 1)
//
// 于是 `1e16` 落盘成 `1.0e+16`（不是 `1e+16`）、`1e-05` 成 `1.0e-05`、`5e-324` 成 `5.0e-324`
// —— 这三处**当前实现（Go `'g'` 档裸输出）全错**，而既有 `deps` 域金标一条都没覆盖
// （实测：deps 的 compose 模板里没有任何浮点标量 ⇒ 那个分支是"没人看过的活代码"）。
// 另外非有限值 PyYAML 走 `.nan` / `.inf` / `-.inf`（**不是** `json.dumps` 的 `NaN`/`Infinity`）。
//
// 所以这一处：**repr 那一段**收敛到共享原语 `pyjson.FormatRepr`（唯一实现），
// **PyYAML 自己的两步**留在原地、并在这里点名登记。守卫：`pyfloat_test.go`
// （期望值来自真 PyYAML 的 `represent_float`，见 `_scratch/round_p3_9/gen_float_tables.py`）。
func pyYAMLFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return ".nan"
	case math.IsInf(f, 1):
		return ".inf"
	case math.IsInf(f, -1):
		return "-.inf"
	}
	// `repr(float)` 对有限值不会出现大写字母（指数是 `e`），所以 PyYAML 源码里那个 `.lower()`
	// 在这一档是恒等变换 —— 照抄它会给人"这里还有一层判据"的错觉，故不写，只在这里点明。
	text := pyjson.FormatRepr(f)
	if !strings.Contains(text, ".") && strings.Contains(text, "e") {
		text = strings.Replace(text, "e", ".0e", 1)
	}
	return text
}

// chooseScalarStyle 复刻 `Emitter.choose_scalar_style()`（canonical=false、无显式 style）。
func (e *yamlEmitter) chooseScalarStyle(text string, implicit0 bool) byte {
	analysis := analyzeScalar(text, true)
	if implicit0 {
		if !(e.simpleKeyContext && (analysis.empty || analysis.multiline)) &&
			((e.flowLevel > 0 && analysis.allowFlowPlain) ||
				(e.flowLevel == 0 && analysis.allowBlockPlain)) {
			return stylePlain
		}
	}
	if analysis.allowSingleQuoted && !(e.simpleKeyContext && analysis.multiline) {
		return styleSingle
	}
	return styleDouble
}

// writePlain 复刻 `Emitter.write_plain`（含 `best_width` 处那个"单空格折行"）。
func (e *yamlEmitter) writePlain(text string, split bool) {
	if text == "" {
		return
	}
	if !e.whitespace {
		e.column++
		e.write(" ")
	}
	e.whitespace = false
	e.indention = false

	runes := []rune(text)
	spaces := false
	breaks := false
	start, end := 0, 0
	for end <= len(runes) {
		var ch rune
		hasCh := end < len(runes)
		if hasCh {
			ch = runes[end]
		}
		switch {
		case spaces:
			if !hasCh || ch != ' ' {
				if start+1 == end && e.column > bestWidth && split {
					e.writeIndent()
					e.whitespace = false
					e.indention = false
				} else {
					e.emitSlice(runes, start, end)
				}
				start = end
			}
		case breaks:
			if !hasCh || !isBreak(ch) {
				if runes[start] == '\n' {
					e.writeLineBreak("\n")
				}
				for _, br := range runes[start:end] {
					e.writeLineBreak(string(br))
				}
				e.writeIndent()
				e.whitespace = false
				e.indention = false
				start = end
			}
		default:
			if !hasCh || ch == ' ' || isBreak(ch) {
				e.emitSlice(runes, start, end)
				start = end
			}
		}
		if hasCh {
			spaces = ch == ' '
			breaks = isBreak(ch)
		} else {
			spaces = false
			breaks = false
		}
		end++
	}
}

// writeSingleQuoted 复刻 `Emitter.write_single_quoted`（`'` 双写 + 折行 + 换行处理）。
func (e *yamlEmitter) writeSingleQuoted(text string, split bool) {
	e.writeIndicator("'", true, false, false)
	runes := []rune(text)
	spaces := false
	breaks := false
	start, end := 0, 0
	for end <= len(runes) {
		var ch rune
		hasCh := end < len(runes)
		if hasCh {
			ch = runes[end]
		}
		switch {
		case spaces:
			if !hasCh || ch != ' ' {
				if start+1 == end && e.column > bestWidth && split &&
					start != 0 && end != len(runes) {
					e.writeIndent()
				} else {
					e.emitSlice(runes, start, end)
				}
				start = end
			}
		case breaks:
			if !hasCh || !isBreak(ch) {
				if runes[start] == '\n' {
					e.writeLineBreak("\n")
				}
				for _, br := range runes[start:end] {
					e.writeLineBreak(string(br))
				}
				e.writeIndent()
				start = end
			}
		default:
			if !hasCh || ch == ' ' || isBreak(ch) || ch == '\'' {
				if start < end {
					e.emitSlice(runes, start, end)
					start = end
				}
			}
		}
		if hasCh && ch == '\'' {
			e.column += 2
			e.write("''")
			start = end + 1
		}
		if hasCh {
			spaces = ch == ' '
			breaks = isBreak(ch)
		} else {
			spaces = false
			breaks = false
		}
		end++
	}
	e.writeIndicator("'", false, false, false)
}

// escapeReplacements 照抄 `Emitter.ESCAPE_REPLACEMENTS`。
var escapeReplacements = map[rune]string{
	0x00: "0", 0x07: "a", 0x08: "b", 0x09: "t", 0x0A: "n", 0x0B: "v",
	0x0C: "f", 0x0D: "r", 0x1B: "e", '"': "\"", '\\': "\\",
	0x85: "N", 0xA0: "_", 0x2028: "L", 0x2029: "P",
}

// writeDoubleQuoted 复刻 `Emitter.write_double_quoted`（`allow_unicode=True`）。
func (e *yamlEmitter) writeDoubleQuoted(text string, split bool) {
	e.writeIndicator("\"", true, false, false)
	runes := []rune(text)
	start, end := 0, 0
	for end <= len(runes) {
		var ch rune
		hasCh := end < len(runes)
		if hasCh {
			ch = runes[end]
		}
		if !hasCh || ch == '"' || ch == '\\' || ch == 0x85 || ch == 0x2028 ||
			ch == 0x2029 || ch == 0xFEFF || !doubleQuotable(ch) {
			if start < end {
				e.emitSlice(runes, start, end)
				start = end
			}
			if hasCh {
				var data string
				if replacement, present := escapeReplacements[ch]; present {
					data = "\\" + replacement
				} else if ch <= 0xFF {
					data = "\\x" + upperHex(int(ch), 2)
				} else if ch <= 0xFFFF {
					data = "\\u" + upperHex(int(ch), 4)
				} else {
					data = "\\U" + upperHex(int(ch), 8)
				}
				e.column += utf8.RuneCountInString(data)
				e.write(data)
				start = end + 1
			}
		}
		if 0 < end && end < len(runes)-1 && (ch == ' ' || start >= end) &&
			e.column+(end-start) > bestWidth && split {
			data := string(runes[start:end]) + "\\"
			if start < end {
				start = end
			}
			e.column += utf8.RuneCountInString(data)
			e.write(data)
			e.writeIndent()
			e.whitespace = false
			e.indention = false
			if start < len(runes) && runes[start] == ' ' {
				e.column++
				e.write("\\")
			}
		}
		end++
	}
	e.writeIndicator("\"", false, false, false)
}

func (e *yamlEmitter) emitSlice(runes []rune, start int, end int) {
	chunk := string(runes[start:end])
	e.column += utf8.RuneCountInString(chunk)
	e.write(chunk)
}

func doubleQuotable(ch rune) bool {
	if ch >= 0x20 && ch <= 0x7E {
		return true
	}
	return (ch >= 0xA0 && ch <= 0xD7FF) || (ch >= 0xE000 && ch <= 0xFFFD)
}

// isBreak 是 YAML 的四种换行（`\n` / `\x85` / `\u2028` / `\u2029`）。
func isBreak(ch rune) bool {
	return ch == '\n' || ch == 0x85 || ch == 0x2028 || ch == 0x2029
}

const upperHexDigits = "0123456789ABCDEF"

func upperHex(value int, width int) string {
	out := make([]byte, 0, width)
	for index := width - 1; index >= 0; index-- {
		out = append(out, upperHexDigits[(value>>(4*index))&0xF])
	}
	return string(out)
}
