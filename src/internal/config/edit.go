package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"deployfix/src/internal/pyjson"
)

// 配置写入内核（v0.43.0：设置页 / `config set` 共用）。
//
// 设计取舍：**不做结构化重写整个文件**。config.toml 是用户可能手改过、带注释的文档，
// 任何"解析→序列化"都会把注释与顺序抹掉（Python 侧 tomllib 只读、标准库没有保序写）。
// 所以这里一律**行级改**：定位段与键，只替换那一行的值，其余字节原样保留；找不到键就插到
// 段头（段不存在且允许建段时追加一个空段）。写前备份一次（`.bak` 只留最早那份原始配置）。

// TOMLValue 把 Go 值渲染成 TOML 字面量（只覆盖我们支持的标量/字符串数组）。
//
// 与 Python `toml_value` 逐条对齐，**包括它的怪癖**：`nil` 会被 str() 成 `"None"`
// （调用方不该传 nil；这里保持一致以免出现"看似更合理但不一致"的行为）。
func TOMLValue(value any) string {
	switch x := value.(type) {
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(x)
	case int8:
		return strconv.FormatInt(int64(x), 10)
	case int16:
		return strconv.FormatInt(int64(x), 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float32:
		return pyjson.FormatFloat(float64(x))
	case float64:
		return pyjson.FormatFloat(x)
	case json.Number:
		return x.String()
	case []any:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = TOMLValue(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []string:
		parts := make([]string, len(x))
		for i, item := range x {
			parts[i] = TOMLValue(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		text := fmt.Sprintf("%v", value)
		text = strings.ReplaceAll(text, `\`, `\\`)
		text = strings.ReplaceAll(text, `"`, `\"`)
		return `"` + text + `"`
	}
}

// splitTrailingComment 把一行拆成 (代码, 行尾注释)：注释必须保留（用户手写的说明不能被改掉）。
// 与 Python 一致：只看**单个前置反斜杠**判断引号是否转义，且在字符串外才认 `#`。
func splitTrailingComment(line string) (string, string) {
	body := strings.TrimSuffix(line, "\n")
	inString := false
	for idx, char := range body {
		switch {
		case char == '"' && (idx == 0 || body[idx-1] != '\\'):
			inString = !inString
		case char == '#' && !inString:
			return body[:idx], body[idx:]
		}
	}
	return body, ""
}

// sectionSpan 返回 `[section]` 段的范围 [start, end)（end = 下一个 `[` 开头行）。
func sectionSpan(lines []string, section string) (int, int, bool) {
	header := "[" + section + "]"
	start := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == header {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, 0, false
	}
	end := len(lines)
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimLeftFunc(lines[i], unicode.IsSpace), "[") {
			end = i
			break
		}
	}
	return start, end, true
}

// lookupUserValue 在解析后的用户配置里取 (section,key)；不存在返回 (nil,false)。
func lookupUserValue(userCfg map[string]any, section, key string) (any, bool) {
	node, ok := userCfg[section]
	if !ok {
		return nil, false
	}
	table, ok := node.(map[string]any)
	if !ok {
		return nil, false
	}
	value, ok := table[key]
	return value, ok
}

// applyScalar 在行数组里就地改一个标量键；返回 (新行数组, 是否改动)。
func applyScalar(lines []string, section, key string, value any, createSection bool) ([]string, bool, error) {
	rendered := TOMLValue(value)
	start, end, found := sectionSpan(lines, section)
	if !found {
		if !createSection {
			return lines, false, NewConfigError(
				"配置里没有 [%s] 段：先用 deployfix init 生成，或手加该段再改", section)
		}
		if len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "\n") {
			lines[len(lines)-1] += "\n"
		}
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
			lines = append(lines, "\n")
		}
		lines = append(lines, "["+section+"]\n")
		lines = append(lines, key+" = "+rendered+"\n")
		return lines, true, nil
	}

	for idx := start + 1; idx < end; idx++ {
		stripped := strings.TrimSpace(lines[idx])
		if stripped == "" || strings.HasPrefix(stripped, "#") {
			continue
		}
		name := ""
		if before, _, ok := strings.Cut(stripped, "="); ok {
			name = strings.TrimSpace(before)
		}
		if name != key {
			continue
		}
		code, comment := splitTrailingComment(lines[idx])
		indent := code[:len(code)-len(strings.TrimLeftFunc(code, unicode.IsSpace))]
		newline := indent + key + " = " + rendered
		if comment != "" {
			newline += " " + strings.TrimSpace(comment) // 用户手写的行尾注释保留
		}
		newline += "\n"
		if newline == lines[idx] {
			return lines, false, nil
		}
		lines[idx] = newline
		return lines, true, nil
	}

	insertAt := end
	for insertAt > start+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
		insertAt-- // 插在段尾（段内最后一个非空行之后）
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:insertAt]...)
	out = append(out, key+" = "+rendered+"\n")
	out = append(out, lines[insertAt:]...)
	return out, true, nil
}

// providerKeyOrder 是 `[[<section>.providers]]` 块内的键序（固定，便于 diff 与人工核对）。
var providerKeyOrder = []string{"name", "base_url", "model", "api_key", "priority"}

// renderProviders 渲染 `[[<section>.providers]]` 块列表。
func renderProviders(providers []map[string]any, section string) []string {
	out := []string{}
	for _, provider := range providers {
		out = append(out, "[["+section+".providers]]\n")
		for _, key := range providerKeyOrder {
			value, ok := provider[key]
			if !ok || isBlankProviderValue(value) {
				continue
			}
			out = append(out, key+" = "+TOMLValue(value)+"\n")
		}
		out = append(out, "\n")
	}
	if len(out) > 0 && out[len(out)-1] == "\n" {
		out = out[:len(out)-1] // 不留多余空行（后面的内容自带分隔）
	}
	return out
}

// applyProviders 整段重写 `[[<section>.providers]]` 块列表；其余内容（含注释）原样保留。
// 返回 (新行数组, 是否改动) —— 内容相同则原样返回、不写盘（幂等）。
func applyProviders(lines []string, providers []map[string]any, section string) ([]string, bool) {
	header := "[[" + section + ".providers]]"
	starts := []int{}
	for i, line := range lines {
		if strings.TrimSpace(line) == header {
			starts = append(starts, i)
		}
	}
	if len(starts) == 0 {
		out := append([]string{}, lines...)
		if len(out) > 0 && !strings.HasSuffix(out[len(out)-1], "\n") {
			out[len(out)-1] += "\n"
		}
		if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "\n")
		}
		out = append(out, renderProviders(providers, section)...)
		out = append(out, "\n")
		return out, true
	}
	first := starts[0]
	last := len(lines)
	for idx := starts[len(starts)-1] + 1; idx < len(lines); idx++ {
		if strings.HasPrefix(strings.TrimLeftFunc(lines[idx], unicode.IsSpace), "[") {
			last = idx
			break
		}
	}
	for last-1 > first && strings.TrimSpace(lines[last-1]) == "" {
		last-- // 连同块后空行一起替换
	}
	newBlock := append(renderProviders(providers, section), "\n")
	if reflect.DeepEqual(lines[first:last], newBlock) {
		return lines, false
	}
	out := append([]string{}, lines[:first]...)
	out = append(out, newBlock...)
	out = append(out, lines[last:]...)
	return out, true
}

// isBlankProviderValue 对应 Python 的 `value in ("", None)`（0/false 都算有值）。
func isBlankProviderValue(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		return text == ""
	}
	return false
}

// WriteConfigValues 批量写配置（一次读、一次写、一次备份）；返回**真正改动**的人类可读项。
//
// scalars: [(段, 键, 值)]；providers: 整段重写 `[[<section>.providers]]`（nil = 不动）。
// 幂等：值与现状一致时不算改动（也就不写、不备份）。
func WriteConfigValues(path string, scalars [][3]any, providers []map[string]any, section string, createSections bool) ([]string, error) {
	if path == "" {
		path = ConfigPathOf(nil)
	}
	if _, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		// v0.56.16：不再把「文件不存在」当错误 —— 缺就按默认模板先生成（幂等），然后照常行级改。
		if _, err := EnsureUserConfig(path); err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	original := string(raw)
	userCfg, err := ParseTOML(original, path)
	if err != nil {
		return nil, &ConfigError{Msg: fmt.Sprintf("%s 解析失败（先修好它再改）", path)}
	}

	lines := splitLinesKeepEnds(original)
	changed := []string{}
	for _, item := range scalars {
		sec, _ := item[0].(string)
		key, _ := item[1].(string)
		value := item[2]
		if current, ok := lookupUserValue(userCfg, sec, key); ok && valueEqual(current, value) {
			continue // 已经是这个值：不动（幂等）
		}
		var touched bool
		lines, touched, err = applyScalar(lines, sec, key, value, createSections)
		if err != nil {
			return nil, err
		}
		if touched {
			changed = append(changed, sec+"."+key)
		}
	}

	if providers != nil {
		var currentRows []map[string]any
		if node, ok := userCfg[section].(map[string]any); ok {
			currentRows = asProviderRows(node["providers"])
		}
		normalized := normalizeRows(providers)
		currentNormalized := normalizeRows(currentRows)
		if !rowsEqual(normalized, currentNormalized) {
			var touched bool
			lines, touched = applyProviders(lines, providers, section)
			if touched {
				changed = append(changed, section+".providers")
			}
		}
	}

	if len(changed) == 0 {
		return []string{}, nil
	}
	backup := withBackupSuffix(path)
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		if err := os.WriteFile(backup, []byte(original), 0o644); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		return nil, err
	}
	return changed, nil
}

// splitLinesKeepEnds 等价 Python 的 `str.splitlines(keepends=True)`（`\n` 结尾保留）。
func splitLinesKeepEnds(text string) []string {
	if text == "" {
		return []string{}
	}
	out := []string{}
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			out = append(out, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// withBackupSuffix 对应 Python 的 `path.with_suffix(path.suffix + ".bak")`：
// `config.toml` → `config.toml.bak`。
func withBackupSuffix(path string) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + ext + ".bak"
}

// asProviderRows 把解码出来的 providers（[]map[string]any 或 []any）统一成行列表。
func asProviderRows(value any) []map[string]any {
	switch rows := value.(type) {
	case []map[string]any:
		return rows
	case []any:
		out := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if table, ok := row.(map[string]any); ok {
				out = append(out, table)
			}
		}
		return out
	default:
		return nil
	}
}

// normalizeRows 丢掉空值字段（对应 Python 的 `{k: v for k, v in row.items() if v not in ("", None)}`）。
func normalizeRows(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		clean := map[string]any{}
		for k, v := range row {
			if isBlankProviderValue(v) {
				continue
			}
			clean[k] = v
		}
		out = append(out, clean)
	}
	return out
}

// rowsEqual 按键值比较两组行（键序无关，数字按值 —— Python 的 dict == dict 语义）。
func rowsEqual(a, b []map[string]any) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if len(a[i]) != len(b[i]) {
			return false
		}
		for k, va := range a[i] {
			vb, ok := b[i][k]
			if !ok || !valueEqual(va, vb) {
				return false
			}
		}
	}
	return true
}

// valueEqual 比较两个值是否"等价"，并归一数字类型（json.Number / int / int64 / float64）。
func valueEqual(a, b any) bool {
	na, aIsNum := numericValue(a)
	nb, bIsNum := numericValue(b)
	if aIsNum || bIsNum {
		return aIsNum && bIsNum && sameNumber(na, nb)
	}
	switch x := a.(type) {
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !valueEqual(x[i], y[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			other, ok := y[k]
			if !ok || !valueEqual(v, other) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

// numericValue 把各种数字类型归一成 (isInt, int64, float64)。
func numericValue(v any) (numeric, bool) {
	switch x := v.(type) {
	case int:
		return numeric{isInt: true, i: int64(x)}, true
	case int64:
		return numeric{isInt: true, i: x}, true
	case float64:
		return numeric{f: x}, true
	case float32:
		return numeric{f: float64(x)}, true
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return numeric{isInt: true, i: n}, true
		}
		if f, err := x.Float64(); err == nil {
			return numeric{f: f}, true
		}
		return numeric{}, false
	default:
		return numeric{}, false
	}
}

type numeric struct {
	isInt bool
	i     int64
	f     float64
}

func sameNumber(a, b numeric) bool {
	if a.isInt && b.isInt {
		return a.i == b.i
	}
	fa, fb := a.f, b.f
	if a.isInt {
		fa = float64(a.i)
	}
	if b.isInt {
		fb = float64(b.i)
	}
	return fa == fb
}

// SetConfigValue 改一个标量（`deployfix config set` / 设置页共用）；返回是否有改动。
func SetConfigValue(section, key string, value any, path string) (bool, error) {
	changed, err := WriteConfigValues(path, [][3]any{{section, key, value}}, nil, "llm", true)
	if err != nil {
		return false, err
	}
	return len(changed) > 0, nil
}

// SetLLMAPIKey 把 API key 写进配置文件的 provider 块（**行级替换，保留注释与格式**）。
//
// 规则（与 Python 侧一致）：
//   - 目标块：`providerName` 指定则用它，否则**第一个非 ollama 的** `[[llm.providers]]`；
//   - 块内没有 `api_key` 行时，插到该块的 `name = ...` 之后；
//   - 写前把原文件备份成 `<name>.bak`（幂等：同样的 key 不重复写、不重复备份）；
//   - 找不到 provider 块 → `*ConfigError` 并提示 `deployfix init`。
func SetLLMAPIKey(apiKey, path, providerName string) (string, error) {
	if path == "" {
		path = ConfigPathOf(nil) // **调用时**解析，别用导入期常量
	}
	if _, err := os.Stat(path); err != nil {
		return "", &ConfigError{Msg: fmt.Sprintf("%s 不存在：先运行 deployfix init 生成默认配置", path)}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	original := string(raw)
	lines := splitLinesKeepEnds(original)

	type block struct {
		begin, end int
		name       string
	}
	blocks := []block{}
	start := -1
	for idx, line := range lines {
		stripped := strings.TrimSpace(line)
		if strings.HasPrefix(stripped, "[[llm.providers]]") {
			if start >= 0 {
				blocks = append(blocks, block{start, idx, blockName(lines, start, idx)})
			}
			start = idx
			continue
		}
		if strings.HasPrefix(stripped, "[") && start >= 0 {
			blocks = append(blocks, block{start, idx, blockName(lines, start, idx)})
			start = -1
		}
	}
	if start >= 0 {
		blocks = append(blocks, block{start, len(lines), blockName(lines, start, len(lines))})
	}
	if len(blocks) == 0 {
		return "", &ConfigError{Msg: fmt.Sprintf("%s 里没有 [[llm.providers]] 块：先运行 deployfix init", path)}
	}

	target := -1
	if providerName != "" {
		for i, b := range blocks {
			if b.name == providerName {
				target = i
				break
			}
		}
	}
	if target < 0 {
		for i, b := range blocks {
			if b.name != "ollama" {
				target = i
				break
			}
		}
	}
	if target < 0 {
		return "", &ConfigError{Msg: fmt.Sprintf("%s 里没有可写入的非 ollama provider：先运行 deployfix init", path)}
	}

	begin, end := blocks[target].begin, blocks[target].end
	newline := fmt.Sprintf("api_key = \"%s\"\n", apiKey)
	replaced := false
	for idx := begin; idx < end; idx++ {
		if strings.HasPrefix(strings.TrimSpace(lines[idx]), "api_key") {
			if strings.TrimSpace(lines[idx]) == strings.TrimSpace(newline) {
				return path, nil // 已经是这个值：幂等返回，不备份
			}
			lines[idx] = indentOf(lines[idx]) + newline
			replaced = true
			break
		}
	}
	if !replaced {
		insertAt := begin + 1
		for idx := begin; idx < end; idx++ {
			if strings.HasPrefix(strings.TrimSpace(lines[idx]), "name") {
				insertAt = idx + 1
				break
			}
		}
		prev := ""
		if insertAt > 0 {
			prev = lines[insertAt-1]
		}
		out := make([]string, 0, len(lines)+1)
		out = append(out, lines[:insertAt]...)
		out = append(out, indentOf(prev)+newline)
		out = append(out, lines[insertAt:]...)
		lines = out
	}

	backup := withBackupSuffix(path)
	if _, err := os.Stat(backup); os.IsNotExist(err) {
		if err := os.WriteFile(backup, []byte(original), 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func indentOf(line string) string {
	return line[:len(line)-len(strings.TrimLeftFunc(line, unicode.IsSpace))]
}

func blockName(lines []string, begin, end int) string {
	for idx := begin; idx < end; idx++ {
		stripped := strings.TrimSpace(lines[idx])
		if strings.HasPrefix(stripped, "name") {
			if _, after, ok := strings.Cut(stripped, "="); ok {
				return strings.Trim(strings.TrimSpace(after), `"'`)
			}
			return ""
		}
	}
	return ""
}
