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
	Kind   string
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
	Files  *pyjson.Object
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

type BuildFunc func(params *Params) (*RenderedProject, error)

// Template 一个内置组件模板。
type Template struct {
	// Key 唯一标识（= 目录名 / URL 段）。
	Key string
	// Title 界面标题。
	Title   string
	Aliases []string
	// Params 交互参数（声明顺序 = 界面顺序 = 落盘 `params` 的键序）。
	Params []Param
	// Description 一句话说明。
	Description string
	// Category 分类（database / cache / queue / …）。
	Category string

	build BuildFunc
}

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

func (t *Template) Build(params *Params) (*RenderedProject, error) {
	return t.build(params)
}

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
	Files   []string
	// SecretsPath 密值文件落点（nil = 这次没有密值）。
	SecretsPath *string
	SecretVars  []string
	// StartHint 给用户看的启动提示（"" = 没有密值）。
	StartHint string
	// SaveHint 给用户看的保存提醒（"" = 没有密值）。
	SaveHint string
}

// ── Python 值语义小工具 ─────────────────────────────────────────────────────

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

func pyRepr(value any) string {
	if text, ok := value.(string); ok {
		return pytext.Repr(text)
	}
	return pyStr(value)
}

func orStr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func pyOrStr(value any, fallback string) string {
	if !truthyOf(value) {
		return fallback
	}
	return pyStr(value)
}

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

func strList(value any) []string {
	items := listOf(value)
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, pyStr(item))
	}
	return out
}

func intLiteralError(text string) error {
	return &TemplateError{Message: "invalid literal for int() with base 10: " +
		pytext.Repr(text)}
}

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
