// Package pyyaml 是 Go 侧**唯一**的 YAML 解析入口：逐一复刻 PyYAML `yaml.safe_load`
// 能观察到的语义（隐式类型解析、重复键、锚点/别名、合并键、多文档、块标量、未知标签）。
//
// # 为什么需要它（而不是"用 encoding/json 凑"或"手写解析器"）
//
// 参考实现的三条链都走 `yaml.safe_load`：`deploy_detect.derive_health_targets`（compose 健康目标）、
// `k8s_parse`（工作负载名/命名空间）、`scaffold.generate_with_llm`（LLM 生成的 compose）。
// 手写 YAML 解析器不现实（块标量、flow、锚点、多文档、缩进规则、隐式类型），所以本层
// **引入成熟第三方库做结构解析**（`gopkg.in/yaml.v3`，纯 Go、无 cgo、Apache-2.0/MIT 双许可），
// 但**类型解析不交给它** —— yaml.v3 按 YAML 1.2 解析（`yes`/`no` 是字符串、`1e3` 是浮点、
// `1:30` 是字符串），而 PyYAML 按 YAML 1.1（`yes`/`no`/`on`/`off` 是布尔、`1e3` 是字符串、
// `1:30` 是 90）。这些差异**会进入用户可见行为**（compose 里 `restart: no` 是真值判定、
// 端口写法、k8s 里的 `namespace: no`），所以本包把 v3 的隐式标签**整个丢掉**，
// 只借它的**结构**（节点树 + 引号/块标量/锚点的标记），类型按 PyYAML 的解析器表自己算。
//
// # 与 PyYAML 的对齐面（逐条都有单测/金标）
//
//   - **隐式解析表**逐字照抄 `yaml/resolver.py`（bool / float / int / merge / null / timestamp /
//     value 七个解析器 + 每个解析器的"首字符"分派 + 注册顺序）；
//   - **引号与块标量**（`"1"` / `'1'` / `|` / `>`）一律是字符串（PyYAML 的 `implicit[0]` 为假）；
//   - **显式标签**（`!!str` / `!!int` / …）按标签构造（yaml.v3 的 `TaggedStyle` 位能区分
//     "显式写的标签"与"隐式解析出来的标签"—— 这正是 v3 唯一比 PyYAML 多给的信息）；
//   - **重复键**：后来者覆盖、位置取首次出现（Python dict 语义）；
//   - **合并键** `<<`（映射 / 映射列表，列表按 PyYAML 的 `submerge.reverse()` 处理）；
//   - **多文档**：`safe_load` 只接受单文档，多文档报错（yaml.v3 会**静默只给第一份**，
//     所以这里显式再 Decode 一次来判断）；
//   - **未知标签**：报错（PyYAML 的 `construct_undefined`），不是静默当字符串。
//
// # 登记在案的差异（详见 `testdata/golden/yaml/allowed_differences.json` 与 docs §12.17）
//
//   - `!!timestamp`：PyYAML 构造 `datetime.date`/`datetime`，本包**保留原文本字符串**
//     （三个消费点都只做"有值/没值"判定，真 datetime 也进不了 JSON 契约）；
//   - `!!binary`：PyYAML 给 `bytes`，本包给原始 base64 文本；
//   - `!!set` / `!!omap` / `!!pairs`：PyYAML 构造 Python 专有对象，本包**报错**
//     （宁可不给，也不给一个进不了契约的假值）；
//   - 非字符串键的碰撞（`1` 与 `true` 在 Python dict 里是同一个键）：本包按 `str(key)`
//     分开存（与金标 regen 的 `jsonable` 同口径，但与 Python dict 的哈希语义不同）。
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

// ── PyYAML 的隐式解析器表（`yaml/resolver.py` 逐字）────────────────────────────
//
// PyYAML 的做法：按标量的**首字符**取一组解析器（**注册顺序**），第一个正则命中者胜。
// 注册顺序是 bool → float → int → merge → null → timestamp → value（空串另走 null）。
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
	reBool = regexp.MustCompile(`^(?:yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF)$`)
	// float（注意 PyYAML 的 re.X：模式里的空白被忽略，指数的符号是**必需**的）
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

// implicitResolver 是一个隐式解析器：首字符集合 + 正则 + 标签（**声明序 = 优先级**）。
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
	// PyYAML 自己也说这条"只是文档"（裸标量不可能以 `!`/`&`/`*` 开头，那三个字符是标签与
	// 别名/锚点的起始符）—— 照抄整张表是为了让 `Constants()` 与参考实现的表**逐条对得上**。
	{tagYAML, "!&*", reYAML},
}

// boolWord 是 `construct_yaml_bool` 取值表里的一项（**顺序即 PyYAML 的 dict 字面量顺序**）。
type boolWord struct {
	Word  string
	Value bool
}

// pyBoolWordList 是 PyYAML `SafeConstructor.bool_values` 的**声明序**（金标 constants 段对账）。
var pyBoolWordList = []boolWord{
	{"yes", true}, {"no", false},
	{"true", true}, {"false", false},
	{"on", true}, {"off", false},
}

// pyBoolWords 是 `construct_yaml_bool` 的取值表（**大小写敏感**：PyYAML 先把正文 `.lower()`
// 再查表，所以 `YES`/`Yes` 都算；而 `yEs` 因为 lowering 之后是 `yes`…… 注意 PyYAML 的
// `construct_yaml_bool` 对**任何匹配了布尔正则**的标量都 lowering 查表，所以这三种拼写都在）。
var pyBoolWords = func() map[string]bool {
	out := map[string]bool{}
	for _, item := range pyBoolWordList {
		out[item.Word] = item.Value
		out[strings.ToUpper(item.Word[:1])+item.Word[1:]] = item.Value
		out[strings.ToUpper(item.Word)] = item.Value
	}
	return out
}()

// Constants 返回本层照抄 PyYAML 的**常量表**（`testdata/golden/yaml` 的 `constants` 段对账用）。
//
// 为什么正则原文也算契约（docs §10.4 第 103 条）：隐式解析表决定"哪个文本算布尔/整数/时间戳"，
// 改一个字符就会让形态判定静默换答案，而用例未必覆盖到那一个组合。
// 参考侧的 PyYAML 模式是 `re.X` 多行写法（空白被正则忽略），所以两侧都按"字符类深度"归一
// （`[ \t]` 里的空格是**语义**，不能一起吃掉 —— 见 regen.py 的 `_collapse`）。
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

// ImplicitTag 是**只给单测/诊断用**的隐式解析入口（生产走 `SafeLoad`，别直接用它构造值）。
func ImplicitTag(text string) string { return resolveImplicit(text) }

// resolveImplicit 复刻 `Resolver.resolve` 对**无显式标签的裸标量**那一半。
//
// 空串直接走 null（PyYAML 用 `yaml_implicit_resolvers[”]`），其余按首字符取解析器组。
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

// SafeLoad 复刻 `yaml.safe_load(text)`：文本 → Python 值（Go 形状）。
//
// 返回的形状：映射 → `*pyjson.Object`（**保序** —— compose 的服务顺序是契约）、
// 序列 → `[]any`、字符串 → `string`、布尔 → `bool`、整数 → `int64`（超出 int64 给
// `json.Number` 十进制文本，保任意精度）、浮点 → `float64`、null → `nil`。
//
// 空文本 → `nil, nil`（PyYAML：`safe_load("")` 是 `None`）。
func SafeLoad(text string) (any, error) {
	decoder := yaml.NewDecoder(strings.NewReader(text))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if err == io.EOF {
			return nil, nil // 空流 → None
		}
		return nil, errf("%s", err.Error())
	}
	// **多文档必须报错**：PyYAML 的 `safe_load` 只接受单文档（ComposerError），
	// 而 yaml.v3 的 Unmarshal 会静默只给第一份 —— 这里显式再解一次。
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

// tagged 判断节点是不是**显式写了标签**（yaml.v3 的 `TaggedStyle` 位；这是 v3 比 PyYAML
// 多给的一条信息，也是本包唯一用到 v3「类型侧」结论的地方）。
func tagged(node *yaml.Node) bool { return node.Style&yaml.TaggedStyle != 0 }

// quoted 判断标量是不是引号/块标量写的（PyYAML 的 `implicit[0]` 为假 → 一律字符串）。
func quoted(node *yaml.Node) bool {
	return node.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|
		yaml.LiteralStyle|yaml.FoldedStyle) != 0
}

// scalarTag 算一个标量的**有效标签**（PyYAML 口径）：
// 显式标签用标签本身；引号/块标量给 str；裸标量走隐式解析表。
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
		// `!!value`（裸 `=`）在 PyYAML 的 `flatten_mapping` 里被改成 str 之后才有构造器；
		// 出现在**值**的位置时 PyYAML 同样没有构造器 → 报错（见下面 default 分支）。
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
		// **有意差异**：PyYAML 构造 datetime/date；这里保留原文本（见包注释）。
		return text, nil
	case tagBinary:
		// **有意差异**：PyYAML 构造 bytes；这里保留原始 base64 文本。
		return text, nil
	case tagMerge:
		// PyYAML 的 SafeConstructor 没有 merge 构造器：出现在值位置的 `<<` 会报错。
		return nil, errf("could not determine a constructor for the tag 'tag:yaml.org,2002:merge'")
	case tagSet, tagOmap, tagPairs:
		// **有意差异**：PyYAML 构造 set / 元组列表；这里明确报错（不给进不了契约的假值）。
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

// flatten 复刻 `SafeConstructor.flatten_mapping`：把 `<<` 合并键展开成"合并来的键值对 +
// 自己的键值对"（合并来的排在**前面** → 自己的值覆盖它，位置取合并那一次）。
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
			// PyYAML: `submerge.reverse()` —— **后面的映射优先**（同一个键以最后一个为准）。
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

// key 把映射键折成字符串（与金标 regen 的 `jsonable` 同口径：`str(key)`）。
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

// parseInt 复刻 `construct_yaml_int`：去下划线 → 取符号 → 0b/0x/0 开头八进制/六十进制/十进制。
//
// 超出 int64 时返回 `json.Number`（**十进制**文本）：Python 的 int 是任意精度，
// 而 JSON 契约里那种大整数本来就是"十进制字面量"（`json.dumps` 也这么打）。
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

// invalidInt 复刻 Python `int("abc")` 的报错文案。
func invalidInt(text string) error {
	return errf("invalid literal for int() with base 10: %s", pyQuote(text))
}

// parseFloat 复刻 `construct_yaml_float`：去下划线 → 小写 → 取符号 → `.inf` / `.nan` /
// 六十进制 / 十进制。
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

// PyFloatStr 复刻 CPython 的 `str(float)`（= `repr(float)`）：最短往返 + 定点/科学计数
// 的切换阈值是**十进制小数点位置**（`-4 < decpt <= 16` 走定点），不是 Go `%g` 的
// "有效位数"阈值 —— 两者在 `1e15` / `1e-5` 处分道扬镳（`1e15` 在 Python 是
// `1000000000000000.0`，Go 的 `%g` 给 `1e+15`）。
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

// pyQuote 复刻 Python `repr(str)`（错误文案里用；与 `pytext.Repr` 同口径）。
func pyQuote(text string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), "'", `\'`) + "'"
}
