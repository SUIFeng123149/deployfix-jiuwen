package pyyaml

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"gopkg.in/yaml.v3"
)

// Error 是一次 `safe_load` 失败（消息文本只作诊断，契约里掩码成 `<EXC>`）。
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

// errf 造一条解析错误。
func errf(format string, args ...any) error {
	return &Error{Message: fmt.Sprintf(format, args...)}
}

const (
	tagNull      = "!!null"
	tagBool      = "!!bool"
	tagInt       = "!!int"
	tagFloat     = "!!float"
	tagMerge     = "!!merge"
	tagTimestamp = "!!timestamp"
	tagValue     = "!!value"
	tagStr       = "!!str"
	tagBinary    = "!!binary"
	tagSet       = "!!set"
	tagOmap      = "!!omap"
	tagPairs     = "!!pairs"
	tagSeq       = "!!seq"
	tagMap       = "!!map"
	tagYAML      = "!!yaml"

	// tagPrefix 是 PyYAML/本层标签的公共前缀（`Constants()` 里对账用）。
	tagPrefix = "tag:yaml.org,2002:"
)

var (
	// bool：`yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF`
	reBool  = regexp.MustCompile(`^(?:yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF)$`)
	reFloat = regexp.MustCompile(`^(?:[-+]?(?:[0-9][0-9_]*)\.[0-9_]*(?:[eE][-+][0-9]+)?|\.[0-9][0-9_]*(?:[eE][-+][0-9]+)?|[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
	// int（含 0b / 0 开头八进制 / 0x / 六十进制）
	reInt = regexp.MustCompile(`^(?:[-+]?0b[0-1_]+|[-+]?0[0-7_]+|[-+]?(?:0|[1-9][0-9_]*)|[-+]?0x[0-9a-fA-F_]+|[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+)$`)
	// merge：只有裸 `<<`
	reMerge = regexp.MustCompile(`^(?:<<)$`)
	// null：`~` / `null` / `Null` / `NULL` / 空串
	reNull = regexp.MustCompile(`^(?:~|null|Null|NULL|)$`)
	// timestamp（PyYAML 的 re.X 里那两组空白同样被忽略）
	reTimestamp = regexp.MustCompile(`^(?:[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]|[0-9][0-9][0-9][0-9]-[0-9][0-9]?-[0-9][0-9]?(?:[Tt]|[ \t]+)[0-9][0-9]?:[0-9][0-9]:[0-9][0-9](?:\.[0-9]*)?(?:[ \t]*(?:Z|[-+][0-9][0-9]?(?::[0-9][0-9])?))?)$`)
	// value：只有裸 `=`
	reValue = regexp.MustCompile(`^(?:=)$`)
	// yaml：PyYAML 那条"只作文档"的解析器（裸标量不可能以 `!&*` 开头）
	reYAML = regexp.MustCompile(`^(?:!|&|\*)$`)
)

type implicitResolver struct {
	tag   string
	first string
	re    *regexp.Regexp
}

var implicitResolvers = []implicitResolver{
	{tagBool, "yYnNtTfFoO", reBool},
	{tagFloat, "-+0123456789.", reFloat},
	{tagInt, "-+0123456789", reInt},
	{tagMerge, "<", reMerge},
	{tagNull, "~nN", reNull},
	{tagTimestamp, "0123456789", reTimestamp},
	{tagValue, "=", reValue},
	{tagYAML, "!&*", reYAML},
}

type boolWord struct {
	Word  string
	Value bool
}

var pyBoolWordList = []boolWord{
	{"yes", true}, {"no", false},
	{"true", true}, {"false", false},
	{"on", true}, {"off", false},
}

var pyBoolWords = func() map[string]bool {
	out := map[string]bool{}
	for _, item := range pyBoolWordList {
		out[item.Word] = item.Value
		out[strings.ToUpper(item.Word[:1])+item.Word[1:]] = item.Value
		out[strings.ToUpper(item.Word)] = item.Value
	}
	return out
}()

func Constants() *pyjson.Object {
	words := make([]any, 0, len(pyBoolWordList))
	for _, item := range pyBoolWordList {
		words = append(words, []any{item.Word, item.Value})
	}
	return pyjson.NewObjectFrom(
		pyjson.F("TAG_PREFIX", tagPrefix),
		pyjson.F("IMPLICIT_PATTERNS", pyjson.NewObjectFrom(
			pyjson.F("bool", reBool.String()),
			pyjson.F("float", reFloat.String()),
			pyjson.F("int", reInt.String()),
			pyjson.F("merge", reMerge.String()),
			pyjson.F("null", reNull.String()),
			pyjson.F("timestamp", reTimestamp.String()),
			pyjson.F("value", reValue.String()),
			pyjson.F("yaml", reYAML.String()),
		)),
		pyjson.F("BOOL_WORDS", words),
	)
}

func ImplicitTag(text string) string { return resolveImplicit(text) }

func resolveImplicit(text string) string {
	if text == "" {
		return tagNull
	}
	first := text[0]
	for _, resolver := range implicitResolvers {
		if !strings.ContainsRune(resolver.first, rune(first)) {
			continue
		}
		if resolver.re.MatchString(text) {
			return resolver.tag
		}
	}
	return tagStr
}

// ── 对外入口 ────────────────────────────────────────────────────────────────

func SafeLoad(text string) (any, error) {
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if err == io.EOF {
			return nil, nil
		}
		return nil, errf("%s", err.Error())
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errf("expected a single document in the stream")
	}
	converter := &converter{}
	return converter.node(&document)
}

// converter 持有一次解析的状态（递归深度护栏）。
type converter struct {
	depth int
}

const maxDepth = 200

// node 把一个 yaml 节点转成 Python 值形状。
func (c *converter) node(node *yaml.Node) (any, error) {
	if node == nil {
		return nil, nil
	}
	c.depth++
	defer func() { c.depth-- }()
	if c.depth > maxDepth {
		return nil, errf("found unconstructable recursive node")
	}
	switch node.Kind {
	case yaml.DocumentNode:
		if len(node.Content) == 0 {
			return nil, nil
		}
		return c.node(node.Content[0])
	case yaml.AliasNode:
		return c.node(node.Alias)
	case yaml.ScalarNode:
		return c.scalar(node)
	case yaml.SequenceNode:
		if tagged(node) {
			if tag := normalTag(node.Tag); tag != tagSeq {
				return nil, errf("could not determine a constructor for the tag '%s'", node.Tag)
			}
		}
		out := make([]any, 0, len(node.Content))
		for _, item := range node.Content {
			value, err := c.node(item)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	case yaml.MappingNode:
		return c.mapping(node)
	}
	return nil, errf("未知的 YAML 节点类型 %d", node.Kind)
}

func tagged(node *yaml.Node) bool { return node.Style&yaml.TaggedStyle != 0 }

func quoted(node *yaml.Node) bool {
	return node.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|
		yaml.LiteralStyle|yaml.FoldedStyle) != 0
}

func scalarTag(node *yaml.Node) string {
	if tagged(node) && node.Tag != "" {
		return normalTag(node.Tag)
	}
	if quoted(node) {
		return tagStr
	}
	return resolveImplicit(node.Value)
}

// normalTag 把 yaml.v3 的短标签（`!!int`）与长标签（`tag:yaml.org,2002:int`）归一。
func normalTag(tag string) string {
	const prefix = "tag:yaml.org,2002:"
	if strings.HasPrefix(tag, prefix) {
		return "!!" + strings.TrimPrefix(tag, prefix)
	}
	return tag
}

// scalar 按有效标签构造一个标量值。
func (c *converter) scalar(node *yaml.Node) (any, error) {
	tag := scalarTag(node)
	text := node.Value
	switch tag {
	case tagStr, tagValue:
		if tag == tagValue {
			return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:value'")
		}
		return text, nil
	case tagNull:
		return nil, nil
	case tagBool:
		if value, ok := pyBoolWords[text]; ok {
			return value, nil
		}
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:bool'（%q 不是 PyYAML 的布尔拼写）", text)
	case tagInt:
		return parseInt(text)
	case tagFloat:
		return parseFloat(text)
	case tagTimestamp:
		return text, nil
	case tagBinary:
		return text, nil
	case tagMerge:
		// PyYAML 的 SafeConstructor 没有 merge 构造器：出现在值位置的 `<<` 会报错。
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:merge'")
	case tagSet, tagOmap, tagPairs:
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:%s'", strings.TrimPrefix(tag, "!!"))
	case tagSeq:
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:seq'（标量上的 !!seq）")
	case tagMap:
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:map'（标量上的 !!map）")
	}
	return nil, errf("could not determine a constructor for the tag '%s'", node.Tag)
}

// mapping 构造映射：先按 PyYAML 的 `flatten_mapping` 展开合并键，再按顺序落进保序对象。
func (c *converter) mapping(node *yaml.Node) (*pyjson.Object, error) {
	if tagged(node) {
		if tag := normalTag(node.Tag); tag != tagMap {
			return nil, errf("could not determine a constructor for the tag '%s'", node.Tag)
		}
	}
	pairs, err := c.flatten(node)
	if err != nil {
		return nil, err
	}
	out := pyjson.NewObject()
	for index := 0; index+1 < len(pairs); index += 2 {
		key, err := c.key(pairs[index])
		if err != nil {
			return nil, err
		}
		value, err := c.node(pairs[index+1])
		if err != nil {
			return nil, err
		}
		out.Set(key, value) // 重复键：就地覆盖（Python dict 语义）
	}
	return out, nil
}

func (c *converter) flatten(node *yaml.Node) ([]*yaml.Node, error) {
	merge := []*yaml.Node{}
	own := []*yaml.Node{}
	for index := 0; index+1 < len(node.Content); index += 2 {
		keyNode, valueNode := node.Content[index], node.Content[index+1]
		if scalarTag(keyNode) != tagMerge || keyNode.Kind != yaml.ScalarNode {
			own = append(own, keyNode, valueNode)
			continue
		}
		target := valueNode
		if target.Kind == yaml.AliasNode {
			target = target.Alias
		}
		switch target.Kind {
		case yaml.MappingNode:
			sub, err := c.flatten(target)
			if err != nil {
				return nil, err
			}
			merge = append(merge, sub...)
		case yaml.SequenceNode:
			groups := make([][]*yaml.Node, 0, len(target.Content))
			for _, item := range target.Content {
				resolved := item
				if resolved.Kind == yaml.AliasNode {
					resolved = resolved.Alias
				}
				if resolved.Kind != yaml.MappingNode {
					return nil, errf("expected a mapping for merging, but found %s",
						kindName(resolved.Kind))
				}
				sub, err := c.flatten(resolved)
				if err != nil {
					return nil, err
				}
				groups = append(groups, sub)
			}
			for index := len(groups) - 1; index >= 0; index-- {
				merge = append(merge, groups[index]...)
			}
		default:
			return nil, errf("expected a mapping or list of mappings for merging, but found %s",
				kindName(target.Kind))
		}
	}
	return append(merge, own...), nil
}

func (c *converter) key(node *yaml.Node) (string, error) {
	value, err := c.node(node)
	if err != nil {
		return "", err
	}
	switch item := value.(type) {
	case string:
		return item, nil
	case bool:
		if item {
			return "True", nil
		}
		return "False", nil
	case nil:
		return "None", nil
	case int64:
		return strconv.FormatInt(item, 10), nil
	case json.Number:
		return item.String(), nil
	case float64:
		return PyFloatStr(item), nil
	}
	return "", errf("unhashable type: '%s'", goTypeName(value))
}

// kindName 给合并键的错误文案用（PyYAML 的 `node.id`：scalar/sequence/mapping）。
func kindName(kind yaml.Kind) string {
	switch kind {
	case yaml.ScalarNode:
		return "scalar"
	case yaml.SequenceNode:
		return "sequence"
	case yaml.MappingNode:
		return "mapping"
	}
	return "unknown"
}

// goTypeName 给"不可哈希的键"的错误文案用。
func goTypeName(value any) string {
	switch value.(type) {
	case []any:
		return "list"
	case *pyjson.Object:
		return "dict"
	}
	return fmt.Sprintf("%T", value)
}

// ── Python 的 int()/float() 构造语义 ─────────────────────────────────────────

func parseInt(text string) (any, error) {
	plain := strings.ReplaceAll(text, "_", "")
	sign := int64(1)
	if strings.HasPrefix(plain, "-") {
		sign = -1
	}
	if strings.HasPrefix(plain, "-") || strings.HasPrefix(plain, "+") {
		plain = plain[1:]
	}
	if plain == "" {
		return nil, invalidInt(text)
	}
	number := new(big.Int)
	switch {
	case plain == "0":
		return int64(0), nil
	case strings.HasPrefix(plain, "0b"):
		if _, ok := number.SetString(plain[2:], 2); !ok {
			return nil, invalidInt(text)
		}
	case strings.HasPrefix(plain, "0x"):
		if _, ok := number.SetString(plain[2:], 16); !ok {
			return nil, invalidInt(text)
		}
	case strings.HasPrefix(plain, "0"):
		if _, ok := number.SetString(plain, 8); !ok {
			return nil, invalidInt(text)
		}
	case strings.Contains(plain, ":"):
		// 六十进制（`1:30` = 90）
		total := new(big.Int)
		base := big.NewInt(1)
		parts := strings.Split(plain, ":")
		for index := len(parts) - 1; index >= 0; index-- {
			digit, ok := new(big.Int).SetString(parts[index], 10)
			if !ok {
				return nil, invalidInt(text)
			}
			total.Add(total, new(big.Int).Mul(digit, base))
			base.Mul(base, big.NewInt(60))
		}
		number = total
	default:
		if _, ok := number.SetString(plain, 10); !ok {
			return nil, invalidInt(text)
		}
	}
	if sign < 0 {
		number.Neg(number)
	}
	if number.IsInt64() {
		return number.Int64(), nil
	}
	return json.Number(number.String()), nil
}

func invalidInt(text string) error {
	return errf("invalid literal for int() with base 10: %s", pyQuote(text))
}

func parseFloat(text string) (float64, error) {
	plain := strings.ToLower(strings.ReplaceAll(text, "_", ""))
	sign := 1.0
	if strings.HasPrefix(plain, "-") {
		sign = -1
	}
	if strings.HasPrefix(plain, "-") || strings.HasPrefix(plain, "+") {
		plain = plain[1:]
	}
	switch {
	case plain == ".inf":
		return sign * math.Inf(1), nil
	case plain == ".nan":
		return math.NaN(), nil
	case strings.Contains(plain, ":"):
		total, base := 0.0, 1.0
		parts := strings.Split(plain, ":")
		for index := len(parts) - 1; index >= 0; index-- {
			digit, err := strconv.ParseFloat(parts[index], 64)
			if err != nil {
				return 0, errf("could not convert string to float: %s", pyQuote(text))
			}
			total += digit * base
			base *= 60
		}
		return sign * total, nil
	}
	value, err := strconv.ParseFloat(plain, 64)
	if err != nil {
		return 0, errf("could not convert string to float: %s", pyQuote(text))
	}
	return sign * value, nil
}

func PyFloatStr(value float64) string {
	switch {
	case math.IsNaN(value):
		return "nan"
	case math.IsInf(value, 1):
		return "inf"
	case math.IsInf(value, -1):
		return "-inf"
	}
	scientific := strconv.FormatFloat(value, 'e', -1, 64) // 形如 -1.25e+05
	mantissa, exponentText, _ := strings.Cut(scientific, "e")
	exponent, _ := strconv.Atoi(exponentText)
	negative := strings.HasPrefix(mantissa, "-")
	mantissa = strings.TrimPrefix(mantissa, "-")
	digits := strings.Replace(mantissa, ".", "", 1)
	point := exponent + 1 // 小数点在 digits 里的位置（decpt）
	var out string
	if point > 16 || point <= -4 {
		// 科学计数：`<d>[.<rest>]e[+-]<两位指数>`（指数是 decpt-1）
		head := digits[:1]
		rest := digits[1:]
		out = head
		if rest != "" {
			out += "." + rest
		}
		power := point - 1
		sign := "+"
		if power < 0 {
			sign = "-"
			power = -power
		}
		out += fmt.Sprintf("e%s%02d", sign, power)
	} else {
		switch {
		case point <= 0:
			out = "0." + strings.Repeat("0", -point) + digits
		case point >= len(digits):
			out = digits + strings.Repeat("0", point-len(digits)) + ".0"
		default:
			out = digits[:point] + "." + digits[point:]
		}
	}
	if negative {
		out = "-" + out
	}
	return out
}

func pyQuote(text string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", `\'`) + "'"
}
