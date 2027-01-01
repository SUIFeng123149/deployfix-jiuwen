package compose

import (
	"path/filepath"
	"strings"

	"deployfix/src/internal/pyjson"
)

type ProjectFS interface {
	// IsFile = `Path(p).is_file()`。
	IsFile(path string) bool
	// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`（失败返回 error）。
	ReadText(path string) (string, error)
}

type YAMLLoader func(text string) (any, error)

type ProfileGroup struct {
	// Name profile 名。
	Name string
	// Services 声明属于这个 profile 的服务名（保序、去重）。
	Services []string
}

type Project struct {
	// File 主文件（调用方给的那个；空串 = 没有）。
	File     string
	Files    []string
	Profiles []ProfileGroup
	// Declared 文件里显式声明过的全部 profile 名（服务级 ∪ 顶层，声明序去重）。
	Declared []string
}

var OverrideNames = []string{
	"docker-compose.override.yml",
	"docker-compose.override.yaml",
	"compose.override.yml",
	"compose.override.yaml",
}

func Discover(fs ProjectFS, yaml YAMLLoader, primary string) Project {
	project := Project{}
	if fs == nil || yaml == nil || strings.TrimSpace(primary) == "" {
		return project
	}
	project.File = primary
	project.Files = FilesOf(fs, primary)
	text, err := fs.ReadText(primary)
	if err != nil {
		return project
	}
	loaded, err := yaml(text)
	if err != nil {
		return project
	}
	doc, ok := loaded.(*pyjson.Object)
	if !ok {
		return project
	}
	project.parse(doc)
	return project
}

func FilesOf(fs ProjectFS, primary string) []string {
	files := []string{}
	if fs == nil || strings.TrimSpace(primary) == "" {
		return files
	}
	files = append(files, primary)
	dir := filepath.Dir(primary)
	for _, name := range OverrideNames {
		candidate := filepath.Join(dir, name)
		if candidate == primary || !fs.IsFile(candidate) {
			continue
		}
		files = append(files, candidate)
	}
	return files
}

// parse 把解析好的 YAML 文档折成声明表（只读，不改 project 之外的任何东西）。
func (p *Project) parse(doc *pyjson.Object) {
	for _, name := range StringList(fieldValue(doc, "profiles")) {
		p.addDeclared(name)
	}
	services, _ := fieldValue(doc, "services").(*pyjson.Object)
	if services == nil {
		return
	}
	for _, field := range services.Fields() {
		spec, ok := field.Value.(*pyjson.Object)
		if !ok {
			continue
		}
		for _, name := range StringList(fieldValue(spec, "profiles")) {
			p.addDeclared(name)
			p.attachService(name, field.Key)
		}
	}
}

// addDeclared 记一个声明过的 profile 名（保序去重；空名不记）。
func (p *Project) addDeclared(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, seen := range p.Declared {
		if seen == name {
			return
		}
	}
	p.Declared = append(p.Declared, name)
}

func (p *Project) attachService(profile string, service string) {
	profile = strings.TrimSpace(profile)
	service = strings.TrimSpace(service)
	if profile == "" || service == "" {
		return
	}
	for index := range p.Profiles {
		if p.Profiles[index].Name != profile {
			continue
		}
		for _, seen := range p.Profiles[index].Services {
			if seen == service {
				return
			}
		}
		p.Profiles[index].Services = append(p.Profiles[index].Services, service)
		return
	}
	p.Profiles = append(p.Profiles, ProfileGroup{Name: profile, Services: []string{service}})
}

func (p Project) Invocation(profiles []string) Invocation {
	extras := []string{}
	if len(p.Files) > 1 {
		extras = append(extras, p.Files[1:]...)
	}
	return Invocation{File: p.File, Extras: extras, Profiles: profiles}
}

func StringList(value any) []string {
	switch typed := value.(type) {
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case string:
		return []string{typed}
	default:
		return nil
	}
}

func fieldValue(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}
