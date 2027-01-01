package toolchain

import (
	"strings"

	"deployfix/src/internal/pyjson"
)

const DefaultToolsDir = "~/.deployfix/tools"

var WrapperFiles = map[string]string{"maven": "mvnw", "gradle": "gradlew"}

// Need 是 `NEED_MAP` 的一项：`local` 子类的运行时检查项与工具链检查项。
type Need struct {
	Requires []string
	Tools    []string
}

var NeedMap = map[string]Need{
	"maven":  {Requires: []string{"java"}, Tools: []string{"maven"}},
	"gradle": {Requires: []string{"java"}, Tools: []string{"gradle"}},
	"node":   {Requires: []string{"node"}, Tools: []string{"npm"}},
	"python": {Requires: []string{"python"}, Tools: []string{}},
	"go":     {Requires: []string{"go"}, Tools: []string{}},
	"rust":   {Requires: []string{}, Tools: []string{"cargo"}},
	"dotnet": {Requires: []string{}, Tools: []string{"dotnet"}},
	"php":    {Requires: []string{"php"}, Tools: []string{}},
	"make":   {Requires: []string{}, Tools: []string{"make"}},
	"ruby":   {Requires: []string{"ruby"}, Tools: []string{"ruby"}},
}

func HasDownloadableArchive(spec *Spec) bool {
	if spec == nil {
		return false
	}
	return len(spec.URLs) > 0 || len(spec.VersionURLs) > 0
}

func ToolsDir(deps Deps, config map[string]any) string {
	section := sectionOf(config, "toolchain")
	raw := DefaultToolsDir
	if value, ok := section["dir"]; ok && truthyOf(value) { // `str(cfg.get("dir") or "…")`
		raw = pyStr(value)
	}
	return PosixJoin(deps.ExpandUser(raw))
}

func ShimDir(deps Deps, config map[string]any) string {
	return PosixJoin(ToolsDir(deps, config), "bin")
}

func InstallDir(deps Deps, spec *Spec, config map[string]any) string {
	return PosixJoin(ToolsDir(deps, config), spec.Key+"-"+spec.Version)
}

func AutoInstallEnabled(config map[string]any) bool {
	section := sectionOf(config, "toolchain")
	value, ok := section["auto_install"]
	if !ok {
		return true
	}
	return truthyOf(value)
}

type Plan struct {
	Key            string
	Title          string
	Kind           string // wrapper | host | user | install | container | none
	Detail         string
	BinDir         *string
	HostVersion    *string
	UserVersion    *string
	ContainerImage string
	Installable    bool
	Wrapper        string
	Notes          []string
}

func (p *Plan) OK() bool {
	switch p.Kind {
	case "wrapper", "host", "user", "container":
		return true
	}
	return false
}

var PlanLabels = map[string]string{
	"wrapper":   "项目自带 wrapper",
	"host":      "本机",
	"user":      "用户级安装",
	"install":   "待自动安装",
	"container": "容器兜底",
	"none":      "不可用",
}

func (p *Plan) Label() string {
	if label, ok := PlanLabels[p.Kind]; ok {
		return label
	}
	return p.Kind
}

func (p *Plan) Dump() *pyjson.Object {
	return pyjson.NewObjectFrom(
		pyjson.F("key", p.Key),
		pyjson.F("title", p.Title),
		pyjson.F("kind", p.Kind),
		pyjson.F("detail", p.Detail),
		pyjson.F("bin_dir", optionalString(p.BinDir)),
		pyjson.F("host_version", optionalString(p.HostVersion)),
		pyjson.F("user_version", optionalString(p.UserVersion)),
		pyjson.F("container_image", p.ContainerImage),
		pyjson.F("installable", p.Installable),
		pyjson.F("wrapper", p.Wrapper),
		pyjson.F("notes", pyjson.AsList(p.Notes)),
	)
}

type ResolveOptions struct {
	Host            *HostProbe
	DockerAvailable *bool
	RuntimeOK       map[string]bool
}

func Resolve(deps Deps, key string, root *string, config map[string]any, opts ResolveOptions) (*Plan, error) {
	deps.Require()
	spec, err := deps.Specs.Get(key)
	if err != nil {
		return nil, err
	}
	if spec == nil {
		return nil, nil
	}
	plan := &Plan{
		Key:            spec.Key,
		Title:          spec.Title,
		Kind:           "none",
		Detail:         "",
		ContainerImage: spec.ContainerImage,
	}

	// T0：项目自带 wrapper（只对 maven/gradle 存在；`root` 为空就不看）。
	wrapper := WrapperFiles[spec.Key]
	if root != nil && wrapper != "" && deps.FS.IsFile(PosixJoin(*root, wrapper)) {
		plan.Kind = "wrapper"
		plan.Wrapper = wrapper
		plan.Detail = "项目自带 ./" + wrapper + "（版本由项目决定，优先使用）"
		return plan, nil
	}

	// T1：本机 PATH（版本 ≥ min_version 才算满足）。
	host := HostProbe{}
	if opts.Host != nil {
		host = *opts.Host
	} else {
		host = HostTool(deps, spec)
	}
	plan.HostVersion = host.Version
	if host.Exe != nil && *host.Exe != "" && VersionOK(host.Version, spec.MinVersion) {
		plan.Kind = "host"
		plan.Detail = "本机 " + spec.Executable + " " + orDefault(host.Version, "（版本未知）")
		return plan, nil
	}

	// T2：用户级安装（已经解包好的）。
	if userBase := InstalledTool(deps, spec, config); userBase != nil {
		binDir := PosixJoin(*userBase, spec.Bin)
		exePath := PosixJoin(binDir, spec.Executable)
		plan.Kind = "user"
		plan.BinDir = &binDir
		plan.UserVersion = ProbeVersion(deps, spec, &exePath)
		plan.Detail = "用户级 " + spec.Key + " " + spec.Version + "（" + *userBase + "）"
		return plan, nil
	}

	if host.Exe != nil && *host.Exe != "" && host.Version != nil && *host.Version != "" {
		plan.Notes = append(plan.Notes,
			"本机 "+spec.Executable+" "+*host.Version+" < 要求 "+spec.MinVersion)
	}

	runtimes := opts.RuntimeOK
	missing := []string{}
	for _, name := range spec.Requires {
		present := deps.Which(name) != ""
		if given, ok := runtimes[name]; ok {
			present = given
		}
		if !present {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		plan.Notes = append(plan.Notes,
			"缺少运行时 "+strings.Join(missing, ", ")+"（容器兜底自带）")
	}

	platformOK := false
	if !HasDownloadableArchive(spec) {
		plan.Notes = append(plan.Notes,
			"这条工具链没有登记可下载的归档 —— 自动安装不可用，只走容器兜底或手动安装")
	} else if AutoInstallEnabled(config) && len(missing) == 0 {
		platformOK = PlatformArchiveAvailable(deps, spec)
		if !platformOK {
			plan.Notes = append(plan.Notes,
				"这条工具链登记了归档，但没有适用于本平台（"+deps.Platform.System()+"/"+deps.Platform.Machine()+
					"）的那一份 —— 自动安装不可用，只走容器兜底或手动安装")
		}
	}
	if platformOK {
		plan.Kind = "install"
		plan.Installable = true
		plan.Detail = "将自动安装 " + spec.Key + " " + spec.Version + " 到 " +
			InstallDir(deps, spec, config) + "（免 root，约 9MB）"
		return plan, nil
	}

	// T3：容器兜底。
	dockerAvailable := false
	if opts.DockerAvailable != nil {
		dockerAvailable = *opts.DockerAvailable
	} else {
		dockerAvailable = deps.Which("docker") != ""
	}
	if dockerAvailable && spec.ContainerImage != "" {
		plan.Kind = "container"
		plan.Detail = "用容器构建：" + spec.ContainerImage + "（挂载项目目录，产物回写）"
		return plan, nil
	}

	plan.Detail = "本机无 " + spec.Executable + "，且自动安装/容器兜底均不可用"
	return plan, nil
}

func ResolveForProject(deps Deps, root *string, config map[string]any, localHint string,
	opts ResolveOptions, host map[string]HostProbe) ([]*Plan, error) {
	deps.Require()
	need, ok := NeedMap[localHint]
	if !ok {
		need = Need{}
	}
	out := []*Plan{}
	for _, key := range need.Tools {
		step := opts
		step.Host = nil
		if probe, ok := host[key]; ok {
			step.Host = &probe
		}
		plan, err := Resolve(deps, key, root, config, step)
		if err != nil {
			return out, err
		}
		if plan != nil {
			out = append(out, plan)
		}
	}
	return out, nil
}

func orDefault(value *string, fallback string) string {
	if value == nil || *value == "" {
		return fallback
	}
	return *value
}

func optionalString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}
