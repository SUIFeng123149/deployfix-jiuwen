package intake

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
)

// Params 是"模板参数"的**有序**表（参考实现是 dict：顺序 = 模板声明顺序）。
//
// 为什么不能直接用 `map[string]string`：`generate_project` 会把它整份写进
// `.deployfix-scaffold.json` 的 `params` 段 —— 那是**落盘文件的形状**（人也会看、也会手改），
// 键序由模板声明顺序决定（docs §10.4 第 49 条）。
type Params struct {
	keys   []string
	values map[string]string
}

// NewParams 建一个空的有序参数表。
func NewParams() *Params { return &Params{values: map[string]string{}} }

// ParamsFrom 按给定顺序建表（`pairs` 是 key, value, key, value, …）。
func ParamsFrom(pairs ...string) *Params {
	out := NewParams()
	for i := 0; i+1 < len(pairs); i += 2 {
		out.Set(pairs[i], pairs[i+1])
	}
	return out
}

// Set 设值：键已存在则就地替换（保持原位置，与 Python dict 一致）。
func (p *Params) Set(key, value string) *Params {
	if p.values == nil {
		p.values = map[string]string{}
	}
	if _, ok := p.values[key]; !ok {
		p.keys = append(p.keys, key)
	}
	p.values[key] = value
	return p
}

// Get 取值（缺失 → 空串；Python 的 `d.get(k, "")`）。
func (p *Params) Get(key string) string {
	if p == nil {
		return ""
	}
	return p.values[key]
}

// Has 判断键存在（区分"没写"与"写了空串"）。
func (p *Params) Has(key string) bool {
	if p == nil {
		return false
	}
	_, ok := p.values[key]
	return ok
}

// Keys 返回键（声明顺序）。
func (p *Params) Keys() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.keys...)
}

// Len 键的个数。
func (p *Params) Len() int {
	if p == nil {
		return 0
	}
	return len(p.keys)
}

// AsMap 折成 `map[string]any`（`services.RenderPlaceholders` 吃这种）。
func (p *Params) AsMap() map[string]any {
	out := map[string]any{}
	if p == nil {
		return out
	}
	for _, key := range p.keys {
		out[key] = p.values[key]
	}
	return out
}

// AsStringMap 折成 `map[string]string`（敏感数据仓的入参）。
func (p *Params) AsStringMap() map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	for _, key := range p.keys {
		out[key] = p.values[key]
	}
	return out
}

// Object 折成保序 JSON 对象（落盘 / 当响应体时用）。
func (p *Params) Object() *pyjson.Object {
	out := pyjson.NewObject()
	if p == nil {
		return out
	}
	for _, key := range p.keys {
		out.Set(key, p.values[key])
	}
	return out
}

// Clone 复制一份（`dict(public)` 的等价物）。
func (p *Params) Clone() *Params {
	out := NewParams()
	if p == nil {
		return out
	}
	for _, key := range p.keys {
		out.Set(key, p.values[key])
	}
	return out
}

// Param 是交互参数：`Key` 同时是模板渲染变量名。
//
// v0.49.0（用户报的）：模板自带的额外设置（Flink 版本、MinIO 账号密码）要**问用户**，
// 而且密码类不能明文落到项目/日志/会话里。
type Param struct {
	// Key 参数名（= 模板渲染变量名）。
	Key string
	// Label 界面上的标题（缺省 = Key）。
	Label string
	// Default 默认值（密值不回传）。
	Default string
	// Choices 选项（非空时界面用下拉框）。
	Choices []string
	// Kind `text` | `select` | `password`（界面据此选控件）。
	Kind string
	// Secret 敏感值——只写 `~/.deployfix/secrets/`，工程里只留 `${env}` 引用。
	Secret bool
	// Env 密值对应的环境变量名。
	Env string
	// Required 必填（没填不许开始部署）。
	Required bool
	// Hint 界面说明。
	Hint string
	// SaveHint "请自行保存"提醒。
	SaveHint string
}

// Public 给界面/CLI 的字段（**secret 参数的 default 一律不回传**，避免默认密码外泄）。
//
// 键序 = 参考实现 dict 字面量的顺序：key / label / default / choices / type / secret /
// env / required / hint / save_hint（`/api/meta` 的 `templates` 段是响应体，键序是契约）。
func (p Param) Public() *pyjson.Object {
	def := p.Default
	if p.Secret {
		def = ""
	}
	choices := make([]any, 0, len(p.Choices))
	for _, choice := range p.Choices {
		choices = append(choices, choice)
	}
	kind := p.Kind
	switch {
	case p.Secret:
		kind = "password"
	case len(p.Choices) > 0:
		kind = "select"
	}
	env := p.Env
	if env == "" && p.Secret {
		env = strings.ToUpper(p.Key)
	}
	saveHint := p.SaveHint
	if saveHint == "" && p.Secret {
		saveHint = DefaultSecretSaveHint
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", p.Key),
		pyjson.F("label", p.Label),
		pyjson.F("default", def),
		pyjson.F("choices", choices),
		pyjson.F("type", kind),
		pyjson.F("secret", p.Secret),
		pyjson.F("env", env),
		pyjson.F("required", p.Required),
		pyjson.F("hint", p.Hint),
		pyjson.F("save_hint", saveHint),
	)
}

// Dump 是**原始** 10 个字段（`dataclasses.fields` 的等价物，只进金标、不进响应体）。
func (p Param) Dump() *pyjson.Object {
	choices := make([]any, 0, len(p.Choices))
	for _, choice := range p.Choices {
		choices = append(choices, choice)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("key", p.Key),
		pyjson.F("label", p.Label),
		pyjson.F("default", p.Default),
		pyjson.F("choices", choices),
		pyjson.F("kind", p.Kind),
		pyjson.F("secret", p.Secret),
		pyjson.F("env", p.Env),
		pyjson.F("required", p.Required),
		pyjson.F("hint", p.Hint),
		pyjson.F("save_hint", p.SaveHint),
	)
}

// RenderedProject 是模板渲染结果（纯数据，便于单测）。
type RenderedProject struct {
	// Files 相对路径 → 内容（**保序**：落盘顺序是契约）。
	Files *pyjson.Object
	// Images 用到的镜像（第一个会作为 `{image}` 暴露给文件内容）。
	Images []string
	// Port 宿主端口（nil = 模板没声明，`ports` 段就是空表）。
	Port *int
	// HealthURL 健康检查地址（"" = 模板没给）。
	HealthURL string
	// MemMB 建议内存（MB）。
	MemMB int
	// DiskGB 建议磁盘（GB）。
	DiskGB float64
	// Notes 给用户看的注意事项。
	Notes []string
}

// Meta 生成工程随附的元数据（`component` / 镜像 / 端口 / 健康地址 / 资源）。
//
// 键序 = 参考实现 dict 字面量顺序：component / images / ports / health_url / mem_mb / disk_gb。
func (r *RenderedProject) Meta(component string) *pyjson.Object {
	images := make([]any, 0, len(r.Images))
	for _, image := range r.Images {
		images = append(images, image)
	}
	ports := []any{}
	if r.Port != nil && *r.Port != 0 {
		ports = append(ports, *r.Port)
	}
	return pyjson.NewObjectFrom(
		pyjson.F("component", component),
		pyjson.F("images", images),
		pyjson.F("ports", ports),
		pyjson.F("health_url", r.HealthURL),
		pyjson.F("mem_mb", r.MemMB),
		pyjson.F("disk_gb", r.DiskGB),
	)
}

// FileNames 返回文件相对路径（声明顺序）。
func (r *RenderedProject) FileNames() []string {
	if r == nil || r.Files == nil {
		return nil
	}
	out := make([]string, 0, r.Files.Len())
	for _, field := range r.Files.Fields() {
		out = append(out, field.Key)
	}
	return out
}

// NewRendered 建一份渲染结果（`port` 传 nil 表示模板没声明端口）。
func NewRendered(files []pyjson.Field, images []string, port *int, healthURL string,
	memMB int, diskGB float64, notes []string) *RenderedProject {
	obj := pyjson.NewObject()
	for _, field := range files {
		obj.Set(field.Key, field.Value)
	}
	if images == nil {
		images = []string{}
	}
	if notes == nil {
		notes = []string{}
	}
	return &RenderedProject{Files: obj, Images: images, Port: port, HealthURL: healthURL,
		MemMB: memMB, DiskGB: diskGB, Notes: notes}
}

// BuildFunc 渲染一个模板（参数 → 工程内容）。
type BuildFunc func(params *Params) (*RenderedProject, error)

// Template 一个内置组件模板。
type Template struct {
	// Key 唯一标识（= 目录名 / URL 段）。
	Key string
	// Title 界面标题。
	Title string
	// Aliases 自然语言别名（**不含 key 自己**）。
	Aliases []string
	// Params 交互参数（声明顺序 = 界面顺序 = 落盘 `params` 的键序）。
	Params []Param
	// Description 一句话说明。
	Description string
	// Category 分类（database / cache / queue / …）。
	Category string

	build BuildFunc
}

// NewTemplate 按字段建一个模板（**合成注册表**用：金标的 `validate_templates` 组与验收程序
// 都要造"有问题的注册表"）。
//
// 这里的 `build` 是个**响亮的桩**（调用即报"没有 build"）而不是静默成功值 —— 它只服务
// "自检 / 别名匹配"这两件事，真要渲染必须用 `TemplateFromTOML` / `LoadTemplates`。
func NewTemplate(key, title string, aliases []string, params []Param,
	description, category string) *Template {
	if aliases == nil {
		aliases = []string{}
	}
	if params == nil {
		params = []Param{}
	}
	return &Template{Key: key, Title: title, Aliases: aliases, Params: params,
		Description: description, Category: category,
		build: func(*Params) (*RenderedProject, error) {
			return nil, &TemplateError{Message: "模板 " + key +
				" 没有 build（合成模板只用于注册表自检与别名匹配）"}
		}}
}

// Build 按参数渲染（`build` 永不导出：参考实现里它也是数据类里的一个字段）。
func (t *Template) Build(params *Params) (*RenderedProject, error) {
	return t.build(params)
}

// AllAliases 返回 (key, *aliases)（参考实现的匹配与自检都从它出发）。
func (t *Template) AllAliases() []string {
	out := make([]string, 0, len(t.Aliases)+1)
	out = append(out, t.Key)
	out = append(out, t.Aliases...)
	return out
}

// TemplateMatch 一次匹配结果：哪个模板、命中哪个别名、得分（越大越可信）。
type TemplateMatch struct {
	// Template 命中的模板。
	Template *Template
	// Alias 命中的那个别名（原始大小写，来自模板声明）。
	Alias string
	// Score `100 + len` （ASCII）或 `100 + len*2`（CJK）。
	Score int
}

// ScaffoldResult 一次工程生成的结果。
type ScaffoldResult struct {
	// Root 工程根目录。
	Root string
	// Project 渲染结果。
	Project *RenderedProject
	// Files 落盘的文件（**相对路径**，含末尾的 META_NAME；顺序 = 落盘顺序）。
	Files []string
	// SecretsPath 密值文件落点（nil = 这次没有密值）。
	SecretsPath *string
	// SecretVars 这次真正存下来的密值变量名（**排序后**）。
	SecretVars []string
	// StartHint 给用户看的启动提示（"" = 没有密值）。
	StartHint string
	// SaveHint 给用户看的保存提醒（"" = 没有密值）。
	SaveHint string
}

// ── Python 值语义小工具 ─────────────────────────────────────────────────────

// pyStr 复刻 Python 的 `str(value)`（模板渲染与占位符替换取的就是它）。
//
// 两个易错点（docs §10.4）：浮点要按 Python 的 repr（`1.0` 不是 `1`）；JSON 解出来的数字是
// `json.Number`，不能落到 `%v` 的默认分支。
func pyStr(value any) string {
	switch item := value.(type) {
	case nil:
		return "None"
	case string:
		return item
	case bool:
		if item {
			return "True"
		}
		return "False"
	case int:
		return strconv.Itoa(item)
	case int64:
		return strconv.FormatInt(item, 10)
	case float64:
		return pyjson.FormatFloat(item)
	case float32:
		return pyjson.FormatFloat(float64(item))
	case json.Number:
		return item.String()
	case []string:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pytext.Repr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []any:
		parts := make([]string, 0, len(item))
		for _, entry := range item {
			parts = append(parts, pyRepr(entry))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case *pyjson.Object:
		if item == nil {
			return "None"
		}
		parts := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			parts = append(parts, pytext.Repr(field.Key)+": "+pyRepr(field.Value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case map[string]any:
		keys := make([]string, 0, len(item))
		for key := range item {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			parts = append(parts, pytext.Repr(key)+": "+pyRepr(item[key]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return fmt.Sprintf("%v", value)
}

// pyRepr 复刻 Python 的 `repr(value)`（只用到字符串与数字那两档）。
func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return pytext.Repr(text)
	}
	return pyStr(value)
}

// orStr 复刻 `a or b`（Python 里空串 / None / 0 / 空容器都是"假"）。
func orStr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// pyOrStr 复刻 `str(x or fallback)`：先做 Python 真值判定，再 `str()`。
//
// 与 `orStr` 的区别就在"x 不是字符串"时：`0` / `None` / 空列表都该落到兜底，
// 而 `str(None)` 会给出 `"None"` 这种**看起来像有值**的结果。
func pyOrStr(value any, fallback string) string {
	if !truthyOf(value) {
		return fallback
	}
	return pyStr(value)
}

// truthyOf 复刻 Python 的真值判定（`facts.get("images")` 那类判据）。
func truthyOf(value any) bool {
	switch item := value.(type) {
	case nil:
		return false
	case bool:
		return item
	case string:
		return item != ""
	case json.Number:
		number, err := item.Float64()
		return err != nil || number != 0
	case float64:
		return item != 0
	case int:
		return item != 0
	case int64:
		return item != 0
	case []any:
		return len(item) > 0
	case []string:
		return len(item) > 0
	case map[string]any:
		return len(item) > 0
	case *pyjson.Object:
		return item != nil && item.Len() > 0
	}
	return true
}

// listOf 复刻 `x or ()` 之后的可迭代语义（非列表 → 空表）。
//
// **三种切片都要认**：金标/JSON 解出来的是 `[]any`，而 TOML 解出来的 `[[params]]`
// 是 `[]map[string]any`（真表就走这一条 —— 只认 `[]any` 会让**整张参数表变空**，
// 于是 `{port}` 这类占位符全都不被替换、`Param.public` 全空）。
func listOf(value any) []any {
	switch item := value.(type) {
	case []any:
		return item
	case []string:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []map[string]any:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	case []*pyjson.Object:
		out := make([]any, 0, len(item))
		for _, entry := range item {
			out = append(out, entry)
		}
		return out
	}
	return nil
}

// dictOf 认**两种容器**：保序对象与普通 map（docs §10.4 第 76 条）。
//
// 金标里解出来的 dict 是 `*pyjson.Object`，而纯构造出来的是 `map[string]any` —— 只认一种
// 就会在另一边上**静默拿到零值**。
func dictOf(value any) (map[string]any, bool) {
	switch item := value.(type) {
	case map[string]any:
		return item, true
	case *pyjson.Object:
		if item == nil {
			return nil, false
		}
		out := make(map[string]any, item.Len())
		for _, field := range item.Fields() {
			out[field.Key] = field.Value
		}
		return out, true
	case map[string]string:
		out := make(map[string]any, len(item))
		for key, entry := range item {
			out[key] = entry
		}
		return out, true
	}
	return nil, false
}

// dictKeys 返回 dict 的键（保序对象给声明序，普通 map 给**排序**后的键 —— 后者本就无序）。
func dictKeys(value any) []string {
	if item, ok := value.(*pyjson.Object); ok && item != nil {
		out := make([]string, 0, item.Len())
		for _, field := range item.Fields() {
			out = append(out, field.Key)
		}
		return out
	}
	if item, ok := dictOf(value); ok {
		out := make([]string, 0, len(item))
		for key := range item {
			out = append(out, key)
		}
		sort.Strings(out)
		return out
	}
	return nil
}

// intOf 复刻 `int(x or 0)`（模板 facts 里的数字；认 int64 / float64 / json.Number / 字符串）。
func intOf(value any) int {
	switch item := value.(type) {
	case int:
		return item
	case int64:
		return int(item)
	case float64:
		return int(item)
	case json.Number:
		if number, err := item.Int64(); err == nil {
			return int(number)
		}
		if number, err := item.Float64(); err == nil {
			return int(number)
		}
	case string:
		if number, err := strconv.Atoi(strings.TrimSpace(item)); err == nil {
			return number
		}
	}
	return 0
}

// floatOf 复刻 `float(x or 0.0)`。
func floatOf(value any) float64 {
	switch item := value.(type) {
	case float64:
		return item
	case float32:
		return float64(item)
	case int:
		return float64(item)
	case int64:
		return float64(item)
	case json.Number:
		if number, err := item.Float64(); err == nil {
			return number
		}
	case string:
		if number, err := strconv.ParseFloat(strings.TrimSpace(item), 64); err == nil {
			return number
		}
	}
	return 0
}

// strList 复刻"元组/列表里的每一项都 str() 一遍"。
func strList(value any) []string {
	items := listOf(value)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStr(item))
	}
	return out
}

// intLiteralError 复刻 Python `int("abc")` 的报错文案（`_build_flink` 的 ui_port 会走到）。
func intLiteralError(text string) error {
	return &TemplateError{Message: "invalid literal for int() with base 10: " +
		pytext.Repr(text)}
}

// asciiDigits 复刻 `str.isdigit()` 在**真表**上的行为（`{"{port}"}` 这类占位符渲染后都是
// ASCII 数字）。**登记在案**：Python 的 `isdigit()` 还认上标之类的 Unicode 数字
// （真表里不会出现；`int("²")` 反而会抛，所以 Go 这里只认 ASCII 是更安全的一侧）。
func asciiDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, char := range text {
		if char < '0' || char > '9' {
			return false
		}
	}
	return true
}
