package intake

import (
	"embed"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"deployfix/src/internal/pyjson"
	"deployfix/src/internal/pytext"
	"deployfix/src/internal/services"
)

// 16 个内置模板 TOML 的**逐字节副本**（`testdata/golden/templates/regen.py` 拷进来的，
// sha256 冻在 `templates` 域金标的 `constants.resources_sha256` 里）。
//
// 为什么是副本而不是 `go:embed` 源码目录：Go 的 embed 只能嵌**本包目录树下**的文件，
// 而 `src/deployfix/intake/templates/` 在 Python 包里 —— 与 `internal/services` 的
// 三个资源表同一个做法（regen 拷 + sha256 防漂移）。
//
//go:embed templates/*.toml
var templateFiles embed.FS

// TemplateDirName 是模板目录名（参考实现的 `_TEMPLATE_DIR.name`）。
const TemplateDirName = "templates"

// TemplateFiles 返回 16 个内置模板的文件名（**排序**，= 注册顺序）。
func TemplateFiles() []string {
	entries, err := fs.ReadDir(templateFiles, TemplateDirName)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

// TemplateFS 是模板目录的**读面**（参考实现是 `folder.is_dir()` + `sorted(folder.glob("*.toml"))`
// + `path.read_text()` 三问）。
//
// 它**不是** `FS`：模板目录是仓库里的**数据文件**、不是"这台机器"的状态，所以真实现读 embed
// 副本、假件读用例里那棵树，而且两边的计数口径也不一样（见 `Stats`）。
type TemplateFS interface {
	// IsDir = `folder.is_dir()`。
	IsDir(dir string) bool
	// GlobTOML = `sorted(folder.glob("*.toml"))`（返回**名字**，已排序）。
	GlobTOML(dir string) []string
	// ReadText = `path.read_text(encoding="utf-8")`。
	ReadText(dir, name string) (string, error)
	// Stats 返回"真读**仓库数据文件**"的次数（glob / read）。
	//
	// 假文件系统的实现恒返回 (0, 0)：那一路的读取已经逐条进了金标的 `calls`
	// （docs §10.4 第 84 条 —— 放行的那条路要单独计数，否则"读了几次"没有观测点）。
	Stats() (globs, reads int)
}

// embeddedTemplates 是 `TemplateFS` 的生产实现（读 `go:embed` 的 16 个副本）。
type embeddedTemplates struct{ globs, reads int }

// EmbeddedTemplateFS 返回一个**全新的**（计数从零开始）embed 读面。
func EmbeddedTemplateFS() TemplateFS { return &embeddedTemplates{} }

func (e *embeddedTemplates) IsDir(dir string) bool {
	info, err := fs.Stat(templateFiles, dir)
	return err == nil && info.IsDir()
}

func (e *embeddedTemplates) GlobTOML(dir string) []string {
	e.globs++
	entries, err := fs.ReadDir(templateFiles, dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".toml") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	return names
}

func (e *embeddedTemplates) ReadText(dir, name string) (string, error) {
	e.reads++
	data, err := fs.ReadFile(templateFiles, dir+"/"+name)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (e *embeddedTemplates) Stats() (int, int) { return e.globs, e.reads }

// Registry 是加载好（并可选自检过）的模板注册表 —— 参考实现那个模块级 `TEMPLATES`。
type Registry struct {
	templates []*Template
	// Globs / Reads 是加载过程中"真读仓库数据文件"的次数（进金标）。
	Globs int
	Reads int
}

// Templates 返回全部模板（**注册顺序** = 文件名字典序）。
func (r *Registry) Templates() []*Template { return r.templates }

// Keys 返回模板 key（注册顺序）。
func (r *Registry) Keys() []string {
	out := make([]string, 0, len(r.templates))
	for _, tpl := range r.templates {
		out = append(out, tpl.Key)
	}
	return out
}

// Get 按 key 精确取模板（**大小写不敏感**，与 `get_template` 一致）。
func (r *Registry) Get(key string) *Template {
	low := strings.ToLower(strings.TrimSpace(key))
	for _, tpl := range r.templates {
		if strings.ToLower(tpl.Key) == low {
			return tpl
		}
	}
	return nil
}

// NewRegistry 用一批已构造好的模板建注册表（金标/单测造合成注册表用）。
func NewRegistry(templates ...*Template) *Registry {
	return &Registry{templates: templates}
}

// LoadTemplates 加载 `*.toml`（**按文件名排序**，保证注册顺序稳定）。
//
// 三处报错文案逐字照抄（用户看得见）：目录不存在 / 目录为空 / 单个模板的问题（后者由
// `TemplateFromTOML` 抛）。
func LoadTemplates(fsys TemplateFS, dir string) (*Registry, error) {
	used := dir
	if used == "" {
		used = TemplateDirName
	}
	if !fsys.IsDir(used) {
		return nil, &TemplateError{Message: "模板目录不存在：" + used}
	}
	names := fsys.GlobTOML(used)
	templates := make([]*Template, 0, len(names))
	for _, name := range names {
		text, err := fsys.ReadText(used, name)
		if err != nil {
			return nil, err
		}
		data, order, err := parseTemplateTOML(text)
		if err != nil {
			return nil, err
		}
		tpl, err := TemplateFromTOML(data, filepath.Join(used, name), order)
		if err != nil {
			return nil, err
		}
		templates = append(templates, tpl)
	}
	if len(templates) == 0 {
		return nil, &TemplateError{Message: "模板目录为空：" + used}
	}
	globs, reads := fsys.Stats()
	return &Registry{templates: templates, Globs: globs, Reads: reads}, nil
}

// parseTemplateTOML 解析一份模板 TOML，并返回 `[files]` 段里那些键的**声明顺序**。
//
// 为什么需要第二个返回值：参考实现是 Python dict（保序），`files` 的顺序就是**落盘顺序**
// 与 `/api/templates/{key}/preview` 响应体里 `files` 的键序 —— 而 Go 的
// `map[string]any` 没有顺序。BurntSushi 的 `MetaData.Keys()` 给的是**文件里的声明顺序**。
func parseTemplateTOML(text string) (map[string]any, []string, error) {
	var data map[string]any
	md, err := toml.Decode(text, &data)
	if err != nil {
		return nil, nil, err
	}
	order := []string{}
	for _, key := range md.Keys() {
		if len(key) == 2 && key[0] == "files" {
			order = append(order, key[1])
		}
	}
	return data, order, nil
}

// templateHooks 是"需要条件逻辑"的模板钩子（TOML 里 `hook = "<name>"` 时用它渲染）。
var templateHooks = map[string]BuildFunc{"flink": buildFlink}

// hooksRepr 复刻 `sorted(HOOKS)` 的 Python repr（`['flink']`），进错误文案。
func hooksRepr() string {
	names := make([]string, 0, len(templateHooks))
	for name := range templateHooks {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, pytext.Repr(name))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// sourceName 复刻 `source.name`、sourceStem 复刻 `source.stem`（宿主路径语义，与 `Path` 一致）。
func sourceName(source string) string { return filepath.Base(source) }

func sourceStem(source string) string {
	base := filepath.Base(source)
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return base
	}
	return base[:dot]
}

// renderText 复刻 `_render_text`：只替换 `{IDENT}` 形式的占位符（`services.render_placeholders`）。
//
// **不能用 `str.format_map`**：它会把 mongo 探测里的 `{ping:1}` 当成"带格式说明的占位符"
// 吞掉，也会动 `${VAR}` 里的部分（`services.RenderPlaceholders` 的注释里有实测）。
func renderText(text string, params *Params) string {
	return services.RenderPlaceholders(text, params.AsMap())
}

// declarativeBuilder 复刻 `_declarative_builder`：TOML 声明式渲染
// （`facts` 镜像/端口/健康/资源 + `files` 相对路径 → 内容）。
func declarativeBuilder(data map[string]any, source string, fileOrder []string) BuildFunc {
	return func(params *Params) (*RenderedProject, error) {
		facts, _ := dictOf(data["facts"])
		images := []string{}
		for _, raw := range listOf(facts["images"]) {
			images = append(images, renderText(pyStr(raw), params))
		}
		// `{image}` 暴露给文件内容：TOML 里写 `image: {image}`，镜像始终来自注册表
		context := params.Clone()
		if len(images) > 0 && !context.Has("image") {
			context.Set("image", images[0])
		}
		filesMap, _ := dictOf(data["files"])
		files := pyjson.NewObject()
		for _, name := range fileOrder {
			files.Set(name, renderText(pyOrStr(filesMap[name], ""), context))
		}
		if files.Len() == 0 {
			return nil, &TemplateError{Message: sourceName(source) + ": 既没有 files 也没有 hook"}
		}
		numeric := []int{}
		for _, raw := range listOf(facts["ports"]) {
			// 参考实现把 `_render_text(port, params)` **调了两次**（一次进 `int()`、一次进
			// `isdigit()`）。它是纯函数（不读机器），所以这里只调一次 —— 结果等价，
			// 与 §10.4 第 83 条那条"Python 默认参数先求值"的坑无关。
			text := pyStr(renderText(pyStr(raw), params))
			if !asciiDigits(text) {
				continue
			}
			number, err := strconv.Atoi(text)
			if err != nil {
				return nil, intLiteralError(text)
			}
			numeric = append(numeric, number)
		}
		var port *int
		if len(numeric) > 0 {
			value := numeric[0]
			port = &value
		}
		notes := []string{}
		for _, raw := range listOf(data["notes"]) {
			notes = append(notes, renderText(pyStr(raw), context))
		}
		return NewRendered(files.Fields(), images, port,
			renderText(pyOrStr(facts["health_url"], ""), params),
			intOf(facts["mem_mb"]), floatOf(facts["disk_gb"]), notes), nil
	}
}

// TemplateFromTOML 复刻 `template_from_toml`：TOML → Template（`hook` 为空时用声明式渲染）。
//
// `service = "<key>"` 时，镜像取自 `services/registry.py`（**单一事实来源**，工作区铁律 4）；
// 端口默认值仍由 TOML 的 params 声明（用户可见的默认值），由一致性测试守住不漂移。
func TemplateFromTOML(data map[string]any, source string, fileOrder []string) (*Template, error) {
	key := pyOrStr(data["key"], sourceStem(source))
	hook := pyOrStr(data["hook"], "")
	var build BuildFunc
	if hook != "" {
		fn, ok := templateHooks[hook]
		if !ok {
			return nil, &TemplateError{Message: sourceName(source) + ": 未知钩子 " +
				pytext.Repr(hook) + "（可用：" + hooksRepr() + "）"}
		}
		build = fn
	} else {
		if serviceKey := pyOrStr(data["service"], ""); serviceKey != "" {
			spec := services.ServiceSpecFor(serviceKey)
			if spec == nil {
				return nil, &TemplateError{Message: sourceName(source) + ": 未知服务 " +
					pytext.Repr(serviceKey)}
			}
			facts, _ := dictOf(data["facts"])
			patched := map[string]any{}
			for name, value := range facts {
				patched[name] = value
			}
			if len(listOf(patched["images"])) == 0 && spec.Image != "" {
				patched["images"] = []any{spec.Image}
			}
			next := map[string]any{}
			for name, value := range data {
				next[name] = value
			}
			next["facts"] = patched
			data = next
		}
		build = declarativeBuilder(data, source, fileOrder)
	}

	params := []Param{}
	for _, raw := range listOf(data["params"]) {
		item, ok := dictOf(raw)
		if !ok {
			continue
		}
		rawKey, ok := item["key"]
		if !ok {
			// 参考实现这里是 `item["key"]` → KeyError（冒泡）。Go 给一条点名文件与字段的
			// TemplateError（真表里每个 param 都有 key）。
			return nil, &TemplateError{Message: sourceName(source) + ": [[params]] 缺 key"}
		}
		paramKey := pyStr(rawKey)
		choices := []string{}
		for _, choice := range listOf(item["choices"]) {
			choices = append(choices, pyStr(choice))
		}
		kind := pyOrStr(item["type"], pyOrStr(item["kind"], "text"))
		params = append(params, Param{
			Key:      paramKey,
			Label:    pyOrStr(item["label"], paramKey),
			Default:  pyOrStr(item["default"], ""),
			Choices:  choices,
			Kind:     kind,
			Secret:   truthyOf(item["secret"]),
			Env:      pyOrStr(item["env"], ""),
			Required: truthyOf(item["required"]),
			Hint:     pyOrStr(item["hint"], ""),
			SaveHint: pyOrStr(item["save_hint"], ""),
		})
	}

	aliases := []string{}
	for _, alias := range listOf(data["aliases"]) {
		aliases = append(aliases, pyStr(alias))
	}
	return &Template{
		Key:         key,
		Title:       pyOrStr(data["title"], key),
		Aliases:     aliases,
		Params:      params,
		Description: pyOrStr(data["description"], ""),
		Category:    pyOrStr(data["category"], "other"),
		build:       build,
	}, nil
}
