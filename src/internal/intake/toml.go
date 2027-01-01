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

const TemplateDirName = "templates"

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

type TemplateFS interface {
	// IsDir = `folder.is_dir()`。
	IsDir(dir string) bool
	GlobTOML(dir string) []string
	// ReadText = `path.read_text(encoding="utf-8")`。
	ReadText(dir, name string) (string, error)
	Stats() (globs, reads int)
}

// embeddedTemplates 是 `TemplateFS` 的生产实现（读 `go:embed` 的 16 个副本）。
type embeddedTemplates struct{ globs, reads int }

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

type Registry struct {
	templates []*Template
	Globs     int
	Reads     int
}

func (r *Registry) Templates() []*Template { return r.templates }

// Keys 返回模板 key（注册顺序）。
func (r *Registry) Keys() []string {
	out := make([]string, 0, len(r.templates))
	for _, tpl := range r.templates {
		out = append(out, tpl.Key)
	}
	return out
}

func (r *Registry) Get(key string) *Template {
	low := strings.ToLower(strings.TrimSpace(key))
	for _, tpl := range r.templates {
		if strings.ToLower(tpl.Key) == low {
			return tpl
		}
	}
	return nil
}

func NewRegistry(templates ...*Template) *Registry {
	return &Registry{templates: templates}
}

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

func sourceName(source string) string { return filepath.Base(source) }

func sourceStem(source string) string {
	base := filepath.Base(source)
	dot := strings.LastIndex(base, ".")
	if dot <= 0 {
		return base
	}
	return base[:dot]
}

func renderText(text string, params *Params) string {
	return services.RenderPlaceholders(text, params.AsMap())
}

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
