package compose

import (
	"path/filepath"
	"strings"

	"deployfix/src/internal/pyjson"
)

// 本文件是 M2 · A5 / A6 的**只读发现面**：给定一个 compose 主文件，回答两件事 ——
//
//  1. **这个工程事实上由哪几份文件组成**（主文件 + compose 自己会自动加载的覆盖文件，A6）；
//  2. **这个文件里声明了哪些 profile、哪个服务属于哪个 profile**（A5）。
//
// # 为什么发现放在 compose 包而不是各层各写一份
//
// 卡上那句「部署与验证必须用同一份 argv —— 这是防假红的唯一办法」在实现上的落点就是**只有
// 一个解析器**：`intake`（画像）、`verify`（验证）、`deployed`（界面上启停）都调这里的
// `Discover`，谁都不许自己再解析一遍 compose 文件。两边各拼一份 argv 会造出最常见的假红：
// 启动带了 `--profile frontend`、验证没带 ⇒ `compose ps` 看不到那个服务 ⇒ 判「没有容器在跑」。
//
// # 只读、不猜（本文件唯一的纪律）
//
//   - profile 的**声明**只能来自 compose 文件本身：`services.<svc>.profiles` 是 compose spec
//     的正式位置。实测（docker compose v5.7.1）：顶层 `profiles:` **不是** spec 允许的键，
//     写了会直接报 `additional properties 'profiles' not allowed`。所以归属映射一律按
//     **服务级**读；顶层若真的出现（老版本或别的工具的习惯写法），只把名字收进 `Declared`
//     （回答「有哪些 profile」），**绝不**用它去猜某个服务属于哪个 profile。
//   - 文件读不到 / YAML 坏 / 形状不对 ⇒ 那些表是空的（**不编**）。错误不抛：发现失败不该
//     让部署本身失败（与 `intake/siblings.go` 同一条既有纪律）。
//   - 不自动选 profile：`Declared` 是"有哪些"，`Invocation.Profiles` 是"用户选了哪些"，
//     两者**不许互相推导**（自动全选会把"用户只想起默认档"变成"起全部"）。

// ProjectFS 是发现面需要的**两个只读**文件系统问法。
//
// 故意只有两个：多一个写方法就等于给这一层开了一条不该有的路（`intake.DetectFS` 那边
// 也是同一个纪律）。生产实现是 `os.Stat` + `os.ReadFile`；单测/金标喂假件。
type ProjectFS interface {
	// IsFile = `Path(p).is_file()`。
	IsFile(path string) bool
	// ReadText = `Path(p).read_text(encoding="utf-8", errors="ignore")`（失败返回 error）。
	ReadText(path string) (string, error)
}

// YAMLLoader 是 YAML 解析缝（生产 = `pyyaml.SafeLoad`；**不读机器**，任何闸门下都能用）。
//
// 类型故意与 `intake.YAMLLoader` 逐字相同，于是两个包之间传函数不需要包一层适配。
type YAMLLoader func(text string) (any, error)

// ProfileGroup 是一个 profile 与它声明归属的服务（**按文件里的声明序**）。
type ProfileGroup struct {
	// Name profile 名。
	Name string
	// Services 声明属于这个 profile 的服务名（保序、去重）。
	Services []string
}

// Project 是一个 compose 工程的只读画像（A5 / A6）。
//
// 零值 = **没有任何发现**（不设 `COMPOSE_FILE`、不加 `--profile`，与今天逐字节相同）。
type Project struct {
	// File 主文件（调用方给的那个；空串 = 没有）。
	File string
	// Files 主文件 + 同目录下确实存在的覆盖文件（主文件在第一位）。
	// **只有 1 项 = 单文件工程**（这时 `COMPOSE_FILE` 一个字节都不该设）。
	Files []string
	// Profiles profile 名 → 声明归属的服务（声明序）。
	Profiles []ProfileGroup
	// Declared 文件里显式声明过的全部 profile 名（服务级 ∪ 顶层，声明序去重）。
	Declared []string
}

// OverrideNames 是 compose 自己**自动加载**的覆盖文件名（四份，跨平台同规）。
//
// 只认这四份，不猜 `*.override.yml` 之类的自定义名：多带一份用户没打算带的文件比少带更危险。
var OverrideNames = []string{
	"docker-compose.override.yml",
	"docker-compose.override.yaml",
	"compose.override.yml",
	"compose.override.yaml",
}

// Discover 读一个 compose 工程的只读画像：`primary` 是调用方已经定位好的主文件
// （`intake.FindCompose` 的结论 / 登记行里的 `entry`），空串 ⇒ 返回零值。
//
// 读盘次数：**主文件一次 + 每个候选覆盖文件名一次 IsFile**（命中才再读一次）。
func Discover(fs ProjectFS, yaml YAMLLoader, primary string) Project {
	project := Project{}
	if fs == nil || yaml == nil || strings.TrimSpace(primary) == "" {
		return project
	}
	project.File = primary
	project.Files = FilesOf(fs, primary)
	text, err := fs.ReadText(primary)
	if err != nil {
		return project // 读不到 ⇒ 表全空（不编）
	}
	loaded, err := yaml(text)
	if err != nil {
		return project // YAML 坏 ⇒ 同上（发现失败不算部署失败）
	}
	doc, ok := loaded.(*pyjson.Object)
	if !ok {
		return project
	}
	project.parse(doc)
	return project
}

// FilesOf 返回"这个 compose 工程事实上由哪几份文件组成"：主文件 + 同目录下确实存在的覆盖文件。
//
// 主文件恒在第一位；覆盖文件恰好就是主文件时不重复列。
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
	// ① 顶层 `profiles:`（spec 不认，但老写法/别的工具会写）：只收名字，不猜归属。
	for _, name := range StringList(fieldValue(doc, "profiles")) {
		p.addDeclared(name)
	}
	// ② `services.<svc>.profiles`（compose spec 的正式位置）：收名字 + 记归属。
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

// attachService 把服务挂到 profile 下（profile 不存在就按**首次出现**建一组）。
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

// Invocation 把"发现结论"翻成"这一次要带的文件清单 + profile 选择"。
//
// `profiles` 是**用户显式选择**的那一份（空 ⇒ 全不选）。发现出来的 `Declared` **不**参与 ——
// 那是"有哪些"，不是"选了哪些"。
func (p Project) Invocation(profiles []string) Invocation {
	extras := []string{}
	if len(p.Files) > 1 {
		extras = append(extras, p.Files[1:]...)
	}
	return Invocation{File: p.File, Extras: extras, Profiles: profiles}
}

// StringList 把 YAML 里的"字符串列表"折成 `[]string`（**只认已经解析好的形状**）：
//
//   - `[]any`（pyyaml 解出来的序列）→ 每个元素是字符串才收；
//   - 单个字符串 → 收它自己（有些写法把单元素写成标量）；
//   - 其它形状（表 / 数字 / null）→ 空列表（不猜）。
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

// fieldValue 取保序对象里的一格（不存在 ⇒ nil）。
func fieldValue(object *pyjson.Object, key string) any {
	if object == nil {
		return nil
	}
	value, _ := object.Get(key)
	return value
}
